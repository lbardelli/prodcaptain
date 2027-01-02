// The extension in VS Code, against a real prodcaptain binary built from this
// checkout (.vscode-test.mjs): it finds the binary on PATH, keeps watch
// running, feeds the sidebar from home, routes webview messages through the
// command table, and opens transient terminals from Go-supplied specs.
import * as assert from 'node:assert/strict';
import { execFile } from 'node:child_process';
import { readFileSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import * as vscode from 'vscode';
import { request, Request, toArgv } from '../../src/commandTable';
import { BASE_SCHEME } from '../../src/extension';
import type { Api, RunRefresh } from '../../src/extension';
import type { WatchLine } from '../../src/watch';
import type { RunRow } from '../../src/sidebar';
import { PanelManager, PanelMessage } from '../../src/panel';
import { Envelope, parseEnvelope } from '../../src/runner';
import { api, until } from './support';

const binary = process.env.PRODCAPTAIN_TEST_BINARY ?? '';

/** Settles the next time event fires; fails after ms. */
function next<T>(event: vscode.Event<T>, what: string, ms = 30000): Promise<T> {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => {
      d.dispose();
      reject(new Error(`timed out waiting for ${what}`));
    }, ms);
    const d = event((v) => {
      clearTimeout(timer);
      d.dispose();
      resolve(v);
    });
  });
}

/**
 * Settles once a Home read and a panel snapshot that both started after the
 * next watch line of this type have finished: reads already running when
 * the line came, such as those a watch start began, don't count. Fails after
 * ms.
 */
function readAfterLine(a: Api, type: string, what: string, ms = 30000): Promise<void> {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => {
      line.dispose();
      reject(new Error(`timed out waiting for ${what}`));
    }, ms);
    // The shim begins its reads for the line after this listener runs, so
    // the counts taken here are those of the reads already running.
    const line = a.onWatchLine((l) => {
      if (l.type === type) {
        line.dispose();
        clearTimeout(timer);
        readsAfter(a, a.homeReadsStarted, a.panel.snapshotsStarted, what, ms).then(resolve, reject);
      }
    });
  });
}

/**
 * Settles once a Home read numbered above home and a panel snapshot numbered
 * above panel have finished: reads that started after those counts were
 * taken. Fails after ms.
 */
function readsAfter(a: Api, home: number, panel: number, what: string, ms = 30000): Promise<void> {
  let homeDone = false;
  const read = a.onDidReadHome((n) => {
    homeDone ||= n > home;
  });
  return until(() => homeDone && a.panel.lastPostedSnapshot > panel, ms)
    .then(
      () => undefined,
      () => {
        throw new Error(`timed out waiting for a Home read and a panel snapshot that start after ${what}`);
      },
    )
    .finally(() => read.dispose());
}

/** Waits until no Home read or panel snapshot is running. */
function idle(a: Api): Promise<unknown> {
  return until(() => a.homeReadsStarted === a.homeReadsFinished && a.panel.snapshotsStarted === a.panel.snapshotsFinished);
}

/**
 * Settles when the next watch line of this type comes, if by then a Home
 * read numbered above home and a panel snapshot numbered above panel have
 * both started; fails if either hasn't, or after ms. The shim begins its
 * reads for the line after this listener runs, so only reads begun before
 * the line, at the watch's start, count.
 */
function startedBeforeLine(a: Api, home: number, panel: number, type: string, what: string, ms = 30000): Promise<void> {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => {
      line.dispose();
      reject(new Error(`timed out waiting for ${what}`));
    }, ms);
    const line = a.onWatchLine((l) => {
      if (l.type !== type) {
        return;
      }
      line.dispose();
      clearTimeout(timer);
      if (a.homeReadsStarted > home && a.panel.snapshotsStarted > panel) {
        resolve();
      } else {
        reject(new Error(`by ${what}, Home reads started went ${home} → ${a.homeReadsStarted} and panel snapshots ${panel} → ${a.panel.snapshotsStarted}; want both to have gone up when the watch started`));
      }
    });
  });
}

/** Marks now in the messages the panel posted, and gives those posted since: it keeps only the last ones. */
function postedSince(a: Api): () => PanelMessage[] {
  const last = a.panel.posted.at(-1);
  return () => a.panel.posted.slice(last ? a.panel.posted.lastIndexOf(last) + 1 : 0);
}

/** Runs the real binary with argv exactly as given, past the command table. */
function raw(argv: string[]): Promise<ReturnType<typeof parseEnvelope>> {
  return new Promise((resolve) => {
    execFile(binary, argv, (_err, stdout, stderr) => resolve(parseEnvelope({ code: null, signal: null, stdout, stderr })));
  });
}

describe('extension against a real prodcaptain', function () {
  this.timeout(120000);

  it('finds prodcaptain on PATH and checks version --json', async () => {
    const a = await api();
    const found = await a.ready();
    assert.equal(found.status, 'ok', JSON.stringify(found));
    assert.equal(found.status === 'ok' && realpathSync(found.binary), realpathSync(binary));
  });

  it('feeds the sidebar and the status bar from home --json', async () => {
    const a = await api();
    await a.ready();
    const home = await until(() => a.sidebar.latest);
    assert.ok(Array.isArray(home.sidebar?.groups), JSON.stringify(home).slice(0, 200));
    assert.equal(typeof home.waiting, 'number');
    const n = home.waiting ?? 0;
    await until(() => a.statusBar.text.includes('ProdCaptain:'));
    assert.equal(a.statusBar.text, n > 0 ? `$(bell-dot) ProdCaptain: ${n} waiting for you` : '$(check) ProdCaptain: nothing waiting');
    assert.equal(a.statusBar.backgroundColor === undefined, n === 0, 'amber only when a run waits');
    // Both cases, whatever this workspace holds: Home's recorded answer with
    // runs waiting, then with none, through the shim's own Home read.
    const runner = a.runner!;
    const run = runner.run.bind(runner);
    const recorded = JSON.parse(readFileSync(join(__dirname, '..', '..', '..', '..', 'testdata', 'viewmodels', 'home.json'), 'utf8')) as Envelope & { result: { waiting: number } };
    try {
      for (const waiting of [2, 0]) {
        runner.run = (r: Request) => (r.spec.id === 'home' ? Promise.resolve({ ...recorded, result: { ...recorded.result, waiting } }) : run(r));
        await vscode.commands.executeCommand('prodcaptain.refresh');
        await until(() => a.statusBar.text.includes(waiting > 0 ? `${waiting} waiting` : 'nothing waiting'));
        assert.equal(a.statusBar.text, waiting > 0 ? `$(bell-dot) ProdCaptain: ${waiting} waiting for you` : '$(check) ProdCaptain: nothing waiting');
        assert.equal(
          (a.statusBar.backgroundColor as vscode.ThemeColor | undefined)?.id,
          waiting > 0 ? 'statusBarItem.warningBackground' : undefined,
          `${waiting} waiting: amber only when a run waits`,
        );
      }
    } finally {
      runner.run = run;
      await vscode.commands.executeCommand('prodcaptain.refresh');
    }
    // A click runs its command, which opens Home.
    await a.panel.handleMessage({ type: 'navigate', route: { screen: 'settings' } });
    await vscode.commands.executeCommand(a.statusBar.command as string);
    assert.deepEqual(a.panel.current, { screen: 'home' });
  });

  it('sends free text starting with -- to the binary as a value', async () => {
    const a = await api();
    await a.ready();
    assert.ok(a.runner);
    // As a value, --json is the node to resume from: the run is looked for.
    const asValue = await a.runner.run(request('resume-from', { run: 'no-such-run', node: '--json' }));
    assert.equal(asValue.error?.kind, 'run_not_found', JSON.stringify(asValue));
    // Read as a flag, the same text leaves --from without a value.
    const asFlag = await raw(['resume', 'no-such-run', '--from', '--json', '--json']);
    assert.equal(asFlag.error?.kind, 'invalid_input', JSON.stringify(asFlag));
  });

  it('refuses a webview message outside the command table, and runs one inside it', async () => {
    const a = await api();
    await a.ready();
    for (const argv of [['internal', 'drive', '/tmp/x', 'state.json'], ['step', 'complete'], ['stop', 'r1', '--foreground']]) {
      await a.panel.handleMessage({ type: 'action', argv });
      const last = a.panel.posted[a.panel.posted.length - 1];
      assert.equal(last.type, 'refused', JSON.stringify(argv));
    }
    const since = postedSince(a);
    await a.panel.handleMessage({ type: 'action', argv: ['stop', 'no-such-run'] });
    const result = since().find((m) => m.type === 'result');
    assert.ok(result && result.type === 'result');
    assert.equal(result.envelope.error?.kind, 'run_not_found');
  });

  it('opens the panel, whose webview asks for a snapshot', async () => {
    const a = await api();
    await a.ready();
    const since = postedSince(a);
    await vscode.commands.executeCommand('prodcaptain.openHome');
    assert.ok(a.panel.isOpen);
    // The webview's own ready message brings the snapshot.
    const snap = await until(() => since().find((m) => m.type === 'snapshot'));
    assert.ok(snap.type === 'snapshot');
    assert.equal(snap.route.screen, 'home');
    assert.equal(snap.envelope.v, 1);
  });

  it("loads a file the operator chooses for a long value through text-file, and posts nothing to load when none is chosen (#189)", async () => {
    const a = await api();
    await a.ready();
    await vscode.commands.executeCommand('prodcaptain.openHome');
    const dir = realpathSync(tmpdir());
    const file = join(dir, `prodcaptain-overview-${process.pid}.md`);
    writeFileSync(file, '# Export\n\n- Markdown\n- JSON\n');
    const empty = join(dir, `prodcaptain-empty-${process.pid}.md`);
    writeFileSync(empty, '');
    const choose = a.chooseFile.bind(a);
    let chosen: string | undefined;
    a.chooseFile = async () => chosen;
    try {
      const since = postedSince(a);
      chosen = file;
      await a.panel.handleMessage({ type: 'choose-file', param: 'goal' });
      const loaded = since().find((m) => m.type === 'file-chosen');
      assert.equal(loaded?.type === 'file-chosen' && loaded.param, 'goal');
      assert.deepEqual(loaded?.type === 'file-chosen' && loaded.envelope?.result, { name: `prodcaptain-overview-${process.pid}.md`, text: '# Export\n\n- Markdown\n- JSON\n' });

      const refused = postedSince(a);
      chosen = empty;
      await a.panel.handleMessage({ type: 'choose-file', param: 'goal' });
      const why = refused().find((m) => m.type === 'file-chosen');
      assert.equal(why?.type === 'file-chosen' && why.envelope?.error?.kind, 'invalid_input');
      assert.equal(why?.type === 'file-chosen' && why.envelope?.error?.message.endsWith('is empty'), true);

      const cancelled = postedSince(a);
      chosen = undefined;
      await a.panel.handleMessage({ type: 'choose-file', param: 'goal' });
      assert.deepEqual(cancelled(), [{ type: 'file-chosen', param: 'goal' }]);
    } finally {
      a.chooseFile = choose;
      rmSync(file, { force: true });
      rmSync(empty, { force: true });
    }
  });

  it('reads Start a run again on a change of settings, never on a change of runs', async () => {
    const a = await api();
    await a.ready();
    await vscode.commands.executeCommand('prodcaptain.openHome');
    await a.panel.handleMessage({ type: 'navigate', route: { screen: 'start' } });
    await idle(a);
    const runner = a.runner!;
    const run = runner.run.bind(runner);
    const read: string[] = [];
    runner.run = (r: Request) => {
      read.push(r.spec.id);
      return run(r);
    };
    const line = (l: WatchLine) => (a as unknown as { watchLine(l: WatchLine): void }).watchLine(l);
    try {
      // Checked at once: on a slow machine the page may still say it has
      // loaded, or a line of the real watch come, and either reads Start.
      const [home, panel] = [a.homeReadsStarted, a.panel.snapshotsStarted];
      line({ v: 1, type: 'runs_changed' });
      assert.deepEqual([a.homeReadsStarted, a.panel.snapshotsStarted], [home + 1, panel], 'a change of runs reads Home, and not Start');
      await until(() => read.includes('home'));
      await idle(a);
      read.length = 0;
      const start = a.panel.snapshotsStarted;
      line({ v: 1, type: 'config_changed' });
      assert.equal(a.panel.snapshotsStarted, start + 1, 'a change of settings reads Start again');
      await until(() => read.includes('home-readiness'));
    } finally {
      runner.run = run;
      await idle(a);
      await vscode.commands.executeCommand('prodcaptain.openHome');
    }
  });

  it("shows on Settings that live updates stopped, when the watch gives up", async () => {
    const a = await api();
    await a.ready();
    const w = a.watch!;
    await vscode.commands.executeCommand('prodcaptain.openSettings');
    await idle(a);
    const since = postedSince(a);
    // The watch gives up as after its last failed restart.
    Object.defineProperty(w, 'givenUp', { value: true, configurable: true });
    try {
      // The give-up itself reads Settings again, before it asks anything: no
      // later watch line is needed.
      const before = a.panel.snapshotsStarted;
      void (a as unknown as { watchGaveUp(reason: string): Promise<void> }).watchGaveUp('live updates stopped in a test');
      assert.equal(a.panel.snapshotsStarted, before + 1, 'giving up reads Settings again');
      const snap = await until(() => since().find((m) => m.type === 'snapshot' && m.route.screen === 'settings'));
      assert.equal(snap.type === 'snapshot' && snap.connection?.live, 'stopped');
    } finally {
      delete (w as unknown as { givenUp?: boolean }).givenUp;
      await idle(a);
      await vscode.commands.executeCommand('prodcaptain.openHome');
    }
  });

  it('keeps one watch running, restarts it when it dies, and reads Home and the panel at each start', async () => {
    const a = await api();
    await a.ready();
    await vscode.commands.executeCommand('prodcaptain.openHome');
    const w = a.watch;
    assert.ok(w);

    // An automatic restart: watch dies, a new one starts, and both are read
    // again, at the start and again once the new watch's first line says it
    // has noted what is there, so no change in between is lost.
    const first = await until(() => w.pid);
    const restarts = w.recentRestarts;
    // Nothing is being read, so the reads a watch start asks for begin at once.
    await idle(a);
    let spawnRead = startedBeforeLine(a, a.homeReadsStarted, a.panel.snapshotsStarted, 'runs_changed', "the restarted watch's first line");
    let readyRead = readAfterLine(a, 'runs_changed', "the restarted watch's first line");
    process.kill(first, 'SIGKILL');
    const second = await until(() => (w.pid !== undefined && w.pid !== first ? w.pid : undefined));
    assert.equal(w.recentRestarts, restarts + 1);
    await spawnRead;
    await readyRead;

    // The fix action's restart is read again the same way.
    await idle(a);
    spawnRead = startedBeforeLine(a, a.homeReadsStarted, a.panel.snapshotsStarted, 'runs_changed', 'the first line of the watch restartWatch started');
    readyRead = readAfterLine(a, 'runs_changed', 'the first line of the watch restartWatch started');
    await vscode.commands.executeCommand('prodcaptain.restartWatch');
    await until(() => (w.pid !== undefined && w.pid !== second ? w.pid : undefined));
    await spawnRead;
    await readyRead;

    // A change to a setting reaches the shim as a watch line. A new watch
    // says nothing when it has read the settings, so the change is made
    // again, with another value, until one lands after that read.
    let seen = false;
    const d = a.onWatchLine((l) => {
      seen ||= l.type === 'config_changed';
    });
    try {
      const end = Date.now() + 30000;
      for (let i = 0; !seen; i++) {
        assert.ok(Date.now() < end, 'no config_changed line within 30 s');
        const set = await raw(['config', 'set', 'budgets.remediation', String(3 + (i % 2)), '--json']);
        assert.equal(set.error, undefined, JSON.stringify(set));
        await until(() => seen, 1500).catch(() => undefined);
      }
    } finally {
      d.dispose();
    }
  });

  it('posts only the latest snapshot when reads finish out of order', async () => {
    const pending: { r: Request; resolve: (e: Envelope) => void }[] = [];
    // A host whose reads the test finishes, in the order it chooses.
    const p = new PanelManager(vscode.Uri.file(process.cwd()), {
      read: (r) => new Promise<Envelope>((resolve) => pending.push({ r, resolve })),
      act: () => Promise.reject(new Error('no actions here')),
      log: () => undefined,
    });
    const home = p.handleMessage({ type: 'navigate', route: { screen: 'home' } });
    const config = p.handleMessage({ type: 'navigate', route: { screen: 'settings' } });
    await until(() => pending.length === 2);
    // The newer read, settings, finishes first; the older, home, after it.
    pending[1].resolve({ v: 1, result: { screen: 'settings' } });
    pending[0].resolve({ v: 1, result: { screen: 'home' } });
    await Promise.all([home, config]);
    const posted = p.posted.filter((m) => m.type === 'snapshot');
    assert.deepEqual(posted.map((m) => m.type === 'snapshot' && m.route.screen), ['settings']);
  });

  it("never posts, after an action's outcome, a read that started before the action finished", async () => {
    const reads: ((e: Envelope) => void)[] = [];
    let finish: (e: Envelope) => void = () => undefined;
    const p = new PanelManager(vscode.Uri.file(process.cwd()), {
      read: () => new Promise<Envelope>((resolve) => reads.push(resolve)),
      act: () => new Promise<Envelope>((resolve) => (finish = resolve)),
      log: () => undefined,
    });
    // A webview takes its time to take a message: the action's outcome is still being posted when the earlier read ends.
    const delivered: string[] = [];
    let taken: () => void = () => undefined;
    const fake = {
      visible: true,
      webview: {
        options: {},
        html: '',
        cspSource: 'test',
        asWebviewUri: (u: vscode.Uri) => u,
        onDidReceiveMessage: () => ({ dispose: () => undefined }),
        postMessage: (m: PanelMessage) => {
          delivered.push(m.type === 'snapshot' ? `snapshot ${(m.envelope.result as { read?: string }).read}` : m.type);
          return m.type === 'result' ? new Promise<boolean>((resolve) => (taken = () => resolve(true))) : Promise.resolve(true);
        },
      },
      onDidChangeViewState: () => ({ dispose: () => undefined }),
      onDidDispose: () => ({ dispose: () => undefined }),
      dispose: () => undefined,
    };
    await p.deserializeWebviewPanel(fake as unknown as vscode.WebviewPanel, { route: { screen: 'settings' } });
    const ready = p.handleMessage({ type: 'ready' });
    await until(() => reads.length === 1);
    reads[0]({ v: 1, result: { read: 'first' } });
    await ready;
    // A read of Settings is under way when the action starts, and ends while its outcome is being posted.
    const before = p.handleMessage({ type: 'navigate', route: { screen: 'settings' } });
    await until(() => reads.length === 2);
    const action = p.handleMessage({ type: 'action', argv: ['stop', 'r1'], id: 1 });
    finish({ v: 1, result: { id: 'r1' } });
    await until(() => delivered.includes('result'));
    reads[1]({ v: 1, result: { read: 'before' } });
    await before;
    taken();
    await until(() => reads.length === 3);
    reads[2]({ v: 1, result: { read: 'after' } });
    await action;
    assert.deepEqual(delivered, ['snapshot first', 'result', 'snapshot after']);
  });

  it("answers each action with the id it carried: its result, its failure, or the router's refusal", async () => {
    const p = new PanelManager(vscode.Uri.file(process.cwd()), {
      read: () => Promise.resolve({ v: 1, result: {} }),
      act: (r) => (r.spec.id === 'stop' ? Promise.resolve({ v: 1, result: { id: 'r1' } }) : Promise.reject(new Error('abandon failed'))),
      log: () => undefined,
    });
    await p.handleMessage({ type: 'action', argv: ['stop', 'r1'], id: 1 });
    await p.handleMessage({ type: 'action', argv: ['abandon', 'r1'], id: 2 });
    await p.handleMessage({ type: 'action', argv: ['internal', 'drive'], id: 3 });
    const outcomes = p.posted.filter((m) => m.type !== 'snapshot');
    assert.deepEqual(
      outcomes.map((m) => [m.type, 'id' in m ? m.id : undefined]),
      [
        ['result', 1],
        ['failed', 2],
        ['refused', 3],
      ],
    );
  });

  it('posts an action\'s outcome to a webview only once it is ready, holding it while the panel is hidden or loading (#189)', async () => {
    const p = new PanelManager(vscode.Uri.file(process.cwd()), {
      read: () => Promise.resolve({ v: 1, result: {} }),
      act: () => Promise.resolve({ v: 1, run_id: 'r9', result: { workflow: 'feature-intake' } }),
      log: () => undefined,
    });
    // VS Code's postMessage resolves false for a hidden webview that keeps
    // no context, and true for a live one, listening yet or not.
    let live = true;
    let hidden: ((e: { webviewPanel: { visible: boolean } }) => void) | undefined;
    const delivered: PanelMessage[] = [];
    const fake = {
      visible: true,
      webview: {
        options: {},
        html: '',
        cspSource: 'test',
        asWebviewUri: (u: vscode.Uri) => u,
        onDidReceiveMessage: () => ({ dispose: () => undefined }),
        postMessage: (m: PanelMessage) => {
          if (live) {
            delivered.push(m);
          }
          return Promise.resolve(live);
        },
      },
      onDidChangeViewState: (f: (e: { webviewPanel: { visible: boolean } }) => void) => {
        hidden = f;
        return { dispose: () => undefined };
      },
      onDidDispose: () => ({ dispose: () => undefined }),
      dispose: () => undefined,
    };
    const results = () => delivered.filter((m) => m.type === 'result').map((m) => (m.type === 'result' ? m.id : undefined));
    const start = (id: number) => p.handleMessage({ type: 'action', argv: ['run', 'feature-intake'], params: { goal: 'A goal' }, id });
    // A listening webview says it received each outcome it had (#81).
    const receive = (id: number) => p.handleMessage({ type: 'received', id });
    await p.deserializeWebviewPanel(fake as unknown as vscode.WebviewPanel, { route: { screen: 'start', workflow: 'feature-intake' } });
    await p.handleMessage({ type: 'ready' });
    await start(6);
    assert.deepEqual(results(), [6], 'a ready webview gets the outcome at once');
    await receive(6);

    // Shown again, the webview is live but still loading: postMessage says
    // true, yet no listener has it. The outcome waits for its ready.
    hidden?.({ webviewPanel: { visible: false } });
    await start(7);
    assert.deepEqual(results(), [6], 'nothing goes to a webview that is not ready');
    delivered.length = 0;
    await p.handleMessage({ type: 'ready' });
    assert.deepEqual(
      delivered.map((m) => [m.type, 'id' in m ? m.id : undefined, m.type === 'snapshot' ? m.pending : undefined]),
      [
        ['snapshot', undefined, [7]],
        ['result', 7, undefined],
        ['snapshot', undefined, [7]],
      ],
      'the snapshot naming the action still to answer, the outcome it missed, then the read that follows an outcome, still naming it until the webview says it received it (#81)',
    );
    await receive(7);

    // Not delivered at all: VS Code dropped it, and the next load gets it.
    live = false;
    await start(8);
    live = true;
    delivered.length = 0;
    await p.handleMessage({ type: 'ready' });
    assert.deepEqual(results(), [8], 'an outcome VS Code dropped');
    await receive(8);
    // Once received, the next load does not get it again.
    delivered.length = 0;
    await p.handleMessage({ type: 'ready' });
    assert.deepEqual(results(), [], 'each outcome once');
    assert.deepEqual(delivered.map((m) => m.type), ['snapshot'], 'with nothing held, one read');

    // VS Code reloads a visible webview without hiding it (Developer: Reload
    // Webviews): postMessage says true, yet the new load has no listener. The
    // outcome it never said it received goes to that load's ready (#81).
    await start(9);
    assert.deepEqual(results(), [9], 'posted to the load VS Code is replacing');
    delivered.length = 0;
    await p.handleMessage({ type: 'ready' });
    assert.deepEqual(results(), [9], 'posted again to the load that said ready');
    assert.deepEqual(
      delivered.filter((m) => m.type === 'snapshot').map((m) => (m.type === 'snapshot' ? m.pending : undefined)),
      [[9], [9]],
      'named as pending until received: the read after the replay, before the webview says so, still names it',
    );
    await receive(9);
    delivered.length = 0;
    await p.handleMessage({ type: 'ready' });
    assert.deepEqual(results(), [], 'received, it is not posted again');
  });

  it('holds an outcome for the next load when the panel is hidden while a ready reads its snapshot (#81)', async () => {
    let answer: (e: Envelope) => void = () => undefined;
    let reads = 0;
    const p = new PanelManager(vscode.Uri.file(process.cwd()), {
      // The second read, the ready's, waits until the test lets it finish.
      read: () => (++reads === 2 ? new Promise<Envelope>((resolve) => (answer = resolve)) : Promise.resolve({ v: 1, result: {} })),
      act: () => Promise.resolve({ v: 1, run_id: 'r5', result: { workflow: 'feature-intake' } }),
      log: () => undefined,
    });
    let hidden: ((e: { webviewPanel: { visible: boolean } }) => void) | undefined;
    const delivered: PanelMessage[] = [];
    const fake = {
      visible: true,
      webview: {
        options: {},
        html: '',
        cspSource: 'test',
        asWebviewUri: (u: vscode.Uri) => u,
        onDidReceiveMessage: () => ({ dispose: () => undefined }),
        postMessage: (m: PanelMessage) => {
          delivered.push(m);
          return Promise.resolve(true);
        },
      },
      onDidChangeViewState: (f: (e: { webviewPanel: { visible: boolean } }) => void) => {
        hidden = f;
        return { dispose: () => undefined };
      },
      onDidDispose: () => ({ dispose: () => undefined }),
      dispose: () => undefined,
    };
    const results = () => delivered.filter((m) => m.type === 'result').map((m) => (m.type === 'result' ? m.id : undefined));
    await p.deserializeWebviewPanel(fake as unknown as vscode.WebviewPanel, { route: { screen: 'start', workflow: 'feature-intake' } });
    await p.handleMessage({ type: 'ready' });
    // Hidden, then shown: that load says ready, and the panel is hidden again while it reads.
    hidden?.({ webviewPanel: { visible: false } });
    const stale = p.handleMessage({ type: 'ready' });
    hidden?.({ webviewPanel: { visible: false } });
    answer({ v: 1, result: {} });
    await stale;
    // The next load has no listener yet: an outcome now is held, not posted.
    await p.handleMessage({ type: 'action', argv: ['run', 'feature-intake'], params: { goal: 'A goal' }, id: 5 });
    assert.deepEqual(results(), [], 'nothing goes to a load that has not said ready');
    await p.handleMessage({ type: 'ready' });
    assert.deepEqual(results(), [5], 'the load that said ready gets it');
    await p.handleMessage({ type: 'received', id: 5 });
  });

  it('names in each snapshot the actions that will still answer, so a webview that loaded again waits for them (#81)', async () => {
    let finish: (e: Envelope) => void = () => undefined;
    const p = new PanelManager(vscode.Uri.file(process.cwd()), {
      read: () => Promise.resolve({ v: 1, result: {} }),
      act: () => new Promise<Envelope>((resolve) => (finish = resolve)),
      log: () => undefined,
    });
    const delivered: PanelMessage[] = [];
    const fake = {
      visible: true,
      webview: {
        options: {},
        html: '',
        cspSource: 'test',
        asWebviewUri: (u: vscode.Uri) => u,
        onDidReceiveMessage: () => ({ dispose: () => undefined }),
        postMessage: (m: PanelMessage) => {
          delivered.push(m);
          return Promise.resolve(true);
        },
      },
      onDidChangeViewState: () => ({ dispose: () => undefined }),
      onDidDispose: () => ({ dispose: () => undefined }),
      dispose: () => undefined,
    };
    const pending = () => delivered.filter((m) => m.type === 'snapshot').map((m) => (m.type === 'snapshot' ? m.pending : undefined));
    await p.deserializeWebviewPanel(fake as unknown as vscode.WebviewPanel, { route: { screen: 'settings' } });
    await p.handleMessage({ type: 'ready' });
    const acting = p.handleMessage({ type: 'action', argv: ['ci', 'variable', 'local', '--profile=sample', '--confirm=o/sample'], id: 4 });
    delivered.length = 0;
    await p.handleMessage({ type: 'ready' });
    assert.deepEqual(pending(), [[4]], 'a load while the action runs is told it will answer');
    delivered.length = 0;
    finish({ v: 1, result: {} });
    await acting;
    assert.deepEqual(pending(), [[4]], 'answered, it is still named until the webview says it received it');
    await p.handleMessage({ type: 'received', id: 4 });
    delivered.length = 0;
    await p.handleMessage({ type: 'navigate', route: { screen: 'settings' } });
    assert.deepEqual(pending(), [undefined], 'received, it waits no more');
  });

  /**
   * Shows rows as the latest Home, once no read is running: the run
   * commands act only on what the latest Home allows. Restores the real
   * Home with the next read.
   */
  async function seed(a: Api, rows: RunRow[]): Promise<void> {
    await idle(a);
    a.sidebar.update({ sidebar: { groups: [{ id: 'seeded', label: 'Seeded', runs: rows }] }, waiting: 0 });
  }

  /** A run row whose Go-listed actions are allowed, each its own command. */
  function row(id: string, ...allowed: string[]): RunRow {
    return { run_id: id, workflow: 'develop-issue', title: 'Develop an issue', display_status: 'stopped', actions: allowed.map((x) => ({ id: x, argv: [x, id] })) };
  }

  /** Replaces act, confirm and pickRuns for fn, recording what is sent and asked. */
  async function stubbed(a: Api, fn: (s: { sent: string[][]; asked: [string, string][]; answer: (yes: boolean) => void }) => Promise<void>, act?: (argv: string[]) => Promise<Envelope>): Promise<void> {
    const saved = { act: a.act, confirm: a.confirm, pickRuns: a.pickRuns };
    const sent: string[][] = [];
    const asked: [string, string][] = [];
    let yes = false;
    a.confirm = (message, button) => {
      asked.push([message, button]);
      return Promise.resolve(yes);
    };
    a.act = (r) => {
      const argv = toArgv(r);
      sent.push(argv);
      return act ? act(argv) : Promise.resolve({ v: 1, result: {} });
    };
    try {
      await fn({ sent, asked, answer: (v) => (yes = v) });
    } finally {
      Object.assign(a, saved);
      void vscode.commands.executeCommand('prodcaptain.refresh');
    }
  }

  it("asks before Abandon closes a run, in the design's words, and abandons nothing when the operator keeps it", async () => {
    const a = await api();
    await a.ready();
    await stubbed(a, async ({ sent, asked, answer }) => {
      await seed(a, [row('r1', 'abandon', 'stop')]);
      await vscode.commands.executeCommand('prodcaptain.abandon', 'r1');
      assert.deepEqual(sent, [], 'kept: nothing is sent');
      answer(true);
      await vscode.commands.executeCommand('prodcaptain.abandon', 'r1');
      assert.deepEqual(sent, [['abandon', 'r1', '--json']]);
      assert.equal(asked.length, 2);
      assert.match(asked[0][0], /^Abandon Develop an issue r1\? Abandon closes the run for good: it can't be resumed\..*Stop keeps it for later\.$/);
      assert.equal(asked[0][1], 'Yes, abandon it');
      // Stop asks nothing.
      await vscode.commands.executeCommand('prodcaptain.stop', 'r1');
      assert.deepEqual(sent.at(-1), ['stop', 'r1', '--json']);
      assert.equal(asked.length, 2);
      // A run the latest Home doesn't let do it is refused: nothing is sent.
      await vscode.commands.executeCommand('prodcaptain.delete', 'r1');
      await vscode.commands.executeCommand('prodcaptain.stop', 'r-unknown');
      assert.equal(sent.length, 2);
    });
  });

  it('picks the runs from those that allow the action when the command palette names none', async () => {
    const a = await api();
    await a.ready();
    await stubbed(a, async ({ sent, answer }) => {
      answer(true);
      await seed(a, [row('r1', 'stop'), row('r2', 'rerun'), row('r3', 'stop')]);
      const offered: string[][] = [];
      a.pickRuns = (_title, runs, many) => {
        offered.push([String(many), ...runs.map((r) => r.run_id)]);
        return Promise.resolve(runs.map((r) => r.run_id));
      };
      await vscode.commands.executeCommand('prodcaptain.stop');
      await vscode.commands.executeCommand('prodcaptain.rerun');
      assert.deepEqual(offered, [
        ['true', 'r1', 'r3'],
        ['false', 'r2'],
      ]);
      assert.deepEqual(sent, [['stop', 'r1', '--json'], ['stop', 'r3', '--json'], ['rerun', 'r2', '--json']]);
    });
  });

  it('opens a journey-builder run re-run outside the panel on its Journey builder screen (J9.1), and sends the screen of a run deleted there to Home', async () => {
    const a = await api();
    await a.ready();
    await stubbed(
      a,
      async ({ answer }) => {
        answer(true);
        await seed(a, [row('jb0', 'rerun'), row('other', 'delete'), row('kept', 'delete'), row('new-journey-builder', 'delete')]);
        await a.panel.handleMessage({ type: 'navigate', route: { screen: 'home' } });
        await vscode.commands.executeCommand('prodcaptain.rerun', 'jb0');
        assert.deepEqual(a.panel.current, { screen: 'journeys', runId: 'new-journey-builder' });
        // A delete of another run, or a refused one, leaves the screen; of the run it shows, it goes back to Home.
        await vscode.commands.executeCommand('prodcaptain.delete', 'other');
        await vscode.commands.executeCommand('prodcaptain.delete', 'kept');
        assert.deepEqual(a.panel.current, { screen: 'journeys', runId: 'new-journey-builder' });
        await vscode.commands.executeCommand('prodcaptain.delete', 'new-journey-builder');
        assert.deepEqual(a.panel.current, { screen: 'home' });
      },
      (argv) => {
        if (argv[0] === 'delete') {
          return Promise.resolve(argv[1] === 'kept' ? { v: 1, error: { kind: 'invalid_input', message: 'abandon it first' } } : { v: 1, result: { run_id: argv[1], deleted: true } });
        }
        return Promise.resolve({ v: 1, run_id: 'new-journey-builder', result: { run_id: 'new-journey-builder', workflow: 'journey-builder' } });
      },
    );
  });

  it('acts on every run the sidebar selected that allows it, asking once for abandon and delete, and skipping the others (J5.9)', async () => {
    const a = await api();
    await a.ready();
    await stubbed(
      a,
      async ({ sent, asked, answer }) => {
        await seed(a, [row('r1', 'rerun', 'delete', 'abandon'), row('r2', 'abandon'), row('r3', 'stop'), row('r4', 'abandon')]);
        const all = ['r1', 'r2', 'r3', 'r4', 'r-gone'];
        // Kept: nothing is sent, once asked for them all.
        await a.sidebar.receive({ type: 'bulk', action: 'abandon', runs: all });
        assert.deepEqual(sent, []);
        assert.deepEqual(asked, [
          [
            "Abandon 3 runs? Abandon closes each run for good: it can't be resumed. Their files, commits and pull requests stay. Stop keeps them for later. 2 selected runs don't allow it and are skipped.",
            'Yes, abandon them',
          ],
        ]);
        answer(true);
        const outcome = await vscode.commands.executeCommand<{ done: string[]; skipped: number; failed: { run: string }[] }>('prodcaptain.abandon', all);
        assert.deepEqual(sent, [['abandon', 'r1', '--json'], ['abandon', 'r2', '--json'], ['abandon', 'r4', '--json']]);
        assert.deepEqual([outcome.done, outcome.skipped, outcome.failed.map((f) => f.run)], [['r4'], 2, ['r1', 'r2']]);

        // The screen of a run deleted among several goes back to Home.
        sent.length = 0;
        await a.panel.handleMessage({ type: 'navigate', route: { screen: 'run', runId: 'r1' } });
        const deleted = await vscode.commands.executeCommand<{ done: string[]; skipped: number }>('prodcaptain.delete', all);
        assert.deepEqual(sent, [['delete', 'r1', '--json']]);
        assert.deepEqual([deleted.done, deleted.skipped], [['r1'], 4]);
        // One run left to act on is asked about as one run, by its name.
        assert.deepEqual(asked[2], [
          "Delete the folder of Develop an issue r1? This can't be undone. Git and GitHub keep what it delivered. 4 selected runs don't allow it and are skipped.",
          'Yes, delete it',
        ]);
        assert.deepEqual(a.panel.current, { screen: 'home' });

        // So is Abandon, with Stop as the way to keep it.
        sent.length = 0;
        answer(false);
        await a.sidebar.receive({ type: 'bulk', action: 'abandon', runs: ['r2', 'r3'] });
        assert.deepEqual(sent, []);
        assert.deepEqual(asked.at(-1), [
          "Abandon Develop an issue r2? Abandon closes the run for good: it can't be resumed. Its files, commits and pull request stay. Stop keeps it for later. 1 selected run doesn't allow it and is skipped.",
          'Yes, abandon it',
        ]);
        answer(true);

        // Stop asks nothing.
        sent.length = 0;
        await a.sidebar.receive({ type: 'bulk', action: 'stop', runs: all });
        assert.deepEqual(sent, [['stop', 'r3', '--json']]);
        assert.equal(asked.length, 4);

        // None of them allows it: refused, nothing sent, nothing asked; the sidebar says why.
        sent.length = 0;
        await a.sidebar.receive({ type: 'bulk', action: 'delete', runs: ['r2', 'r3'] });
        assert.deepEqual(sent, []);
        assert.equal(asked.length, 4);
        assert.deepEqual(a.sidebar.posted.at(-1), { type: 'failed', message: 'none of the 2 selected runs allows delete' });
      },
      (argv) => {
        // The abandon of the first run fails, and the second one's throws: the run after them is still abandoned.
        if (argv.join(' ') === 'abandon r2 --json') {
          return Promise.reject(new Error('prodcaptain exited'));
        }
        return Promise.resolve(argv.join(' ') === 'abandon r1 --json' ? { v: 1, error: { kind: 'run_active', message: 'r1 runs', next: 'prodcaptain stop r1' } } : { v: 1, result: {} });
      },
    );
  });

  it('draws the sidebar webview from the same bundle, and opens the panel from its navigation', async () => {
    const a = await api();
    await a.ready();
    await vscode.commands.executeCommand('workbench.view.extension.prodcaptain');
    await until(() => a.sidebar.view, 30000, 'the sidebar view');
    const home = await until(() => a.sidebar.posted.find((m) => (m as { type?: string }).type === 'home'), 30000, "the sidebar's Home");
    assert.ok((home as { home?: unknown }).home, JSON.stringify(home).slice(0, 200));
    assert.match(a.sidebar.view!.webview.html, /<body data-view="sidebar">/);
    // Each load of the webview, as when the view is shown again, reads Home
    // afresh: a stopped watch may have left the last read old.
    await idle(a);
    const started = a.homeReadsStarted;
    await a.sidebar.receive({ type: 'ready' });
    await until(() => a.homeReadsFinished > started && a.homeReadsStarted > started, 30000, 'a Home read after the load');
    await a.sidebar.receive({ type: 'navigate', route: { screen: 'settings' } });
    assert.deepEqual(a.panel.current, { screen: 'settings' });
    // A message the router refuses runs nothing.
    await a.sidebar.receive({ type: 'action', argv: ['internal', 'drive'] });
    assert.equal((a.sidebar.posted.at(-1) as { type: string }).type, 'refused');
  });

  it("opens a gate document in the editor: a changed one as a diff against the manifest's base, a pull request's against the merge's text, and refuses a path the gate doesn't list, a diff without its base or a document with no text", async () => {
    const a = await api();
    await a.ready();
    const read = (a as unknown as { read: (r: Request) => Promise<Envelope> }).read;
    const file = vscode.Uri.file(`${process.cwd()}/package.json`).fsPath;
    const gate = {
      documents: [
        { path: 'docs/architecture.md', name: 'architecture.md', file, open: 'diff', base: 'the base text\n' },
        { path: 'docs/journeys.md', name: 'journeys.md', file, open: 'file' },
        // A diff Go gives no base text for would show the document as new.
        { path: 'docs/nobase.md', name: 'nobase.md', file, open: 'diff' },
        // A pull request's gate (J3b.7): the merge's text, never a worktree file.
        { path: 'docs/merged.md', name: 'merged.md', file: '', open: 'diff', base: 'the base text\n', text: 'the merge text\n' },
        { path: 'docs/added.md', name: 'added.md', file: '', open: 'file', text: 'only in the merge\n' },
        { path: 'docs/unread.md', name: 'unread.md', file: '', open: 'none' },
      ],
    };
    (a as unknown as { read: unknown }).read = () => Promise.resolve({ v: 1, result: { gate } });
    try {
      assert.equal(await a.openDoc('r1', 'docs/architecture.md'), 'diff');
      const tab = await until(() => vscode.window.tabGroups.activeTabGroup.activeTab?.input as vscode.TabInputTextDiff | undefined);
      assert.ok(tab instanceof vscode.TabInputTextDiff, 'a diff editor');
      assert.equal(tab.original.scheme, BASE_SCHEME);
      assert.equal((await vscode.workspace.openTextDocument(tab.original)).getText(), 'the base text\n');
      assert.equal(tab.modified.fsPath, file);
      assert.equal(await a.openDoc('r1', 'docs/journeys.md'), 'file');
      await assert.rejects(a.openDoc('r1', 'docs/elsewhere.md'), /lists no document docs\/elsewhere\.md/);
      await assert.rejects(a.openDoc('r1', 'docs/nobase.md'), /gives no base text for docs\/nobase\.md/);
      // R3-1: a pull request's document opens against the merge's text, read-only.
      assert.equal(await a.openDoc('r1', 'docs/merged.md'), 'diff');
      const merged = await until(() => {
        const input = vscode.window.tabGroups.activeTabGroup.activeTab?.input;
        return input instanceof vscode.TabInputTextDiff && input.modified.path === '/docs/merged.md' ? input : undefined;
      });
      assert.equal(merged.modified.scheme, BASE_SCHEME);
      assert.equal((await vscode.workspace.openTextDocument(merged.original)).getText(), 'the base text\n');
      assert.equal((await vscode.workspace.openTextDocument(merged.modified)).getText(), 'the merge text\n');
      assert.equal(await a.openDoc('r1', 'docs/added.md'), 'file');
      const added = vscode.window.activeTextEditor?.document;
      assert.equal(added?.uri.scheme, BASE_SCHEME);
      assert.equal(added?.getText(), 'only in the merge\n');
      await assert.rejects(a.openDoc('r1', 'docs/unread.md'), /has no text of docs\/unread\.md to open/);
      // A base the shim no longer holds, as after a window reload, is read
      // again from the run's gate, never shown empty.
      const lost = (path: string) => vscode.Uri.from({ scheme: BASE_SCHEME, path: `/${path}`, query: 'run=r1&n=999999' });
      assert.equal((await vscode.workspace.openTextDocument(lost('docs/architecture.md'))).getText(), 'the base text\n');
      await assert.rejects(Promise.resolve(vscode.workspace.openTextDocument(lost('docs/nobase.md'))));
      await assert.rejects(Promise.resolve(vscode.workspace.openTextDocument(lost('docs/elsewhere.md'))));
      const lostMerge = (path: string) => vscode.Uri.from({ scheme: BASE_SCHEME, path: `/${path}`, query: 'run=r1&side=merge&n=999998' });
      assert.equal((await vscode.workspace.openTextDocument(lostMerge('docs/merged.md'))).getText(), 'the merge text\n');
      await assert.rejects(Promise.resolve(vscode.workspace.openTextDocument(lostMerge('docs/architecture.md'))));
    } finally {
      (a as unknown as { read: unknown }).read = read;
      await vscode.commands.executeCommand('workbench.action.closeAllEditors');
    }
  });

  it("opens the profile's user_journey document as Home names it, and nothing outside the project's worktree (J9.6)", async () => {
    const a = await api();
    await a.ready();
    const read = (a as unknown as { read: (r: Request) => Promise<Envelope> }).read;
    const home = (document: unknown) => () => Promise.resolve({ v: 1, result: { project: { worktree: process.cwd() }, journeys: { document } } });
    try {
      (a as unknown as { read: unknown }).read = home('package.json');
      const file = vscode.Uri.file(`${process.cwd()}/package.json`).fsPath;
      assert.equal(await a.openJourneysDocument(), file);
      const tab = await until(() => vscode.window.tabGroups.activeTabGroup.activeTab?.input as vscode.TabInputText | undefined);
      assert.equal(tab instanceof vscode.TabInputText && tab.uri.fsPath === file, true, 'the document in the editor');
      // Another project's journeys (issue 182): opened in its worktree.
      const holder = resolve(process.cwd(), 'webview');
      (a as unknown as { read: unknown }).read = () => Promise.resolve({ v: 1, result: { project: { worktree: process.cwd() }, journeys: { document: 'App.tsx', worktree: holder } } });
      assert.equal(await a.openJourneysDocument(), vscode.Uri.file(`${holder}/App.tsx`).fsPath);
      (a as unknown as { read: unknown }).read = home('../outside.md');
      await assert.rejects(a.openJourneysDocument(), /not inside the project's worktree/);
      (a as unknown as { read: unknown }).read = home(undefined);
      await assert.rejects(a.openJourneysDocument(), /names no user_journey document/);
    } finally {
      (a as unknown as { read: unknown }).read = read;
      await vscode.commands.executeCommand('workbench.action.closeAllEditors');
    }
  });

  it("goes back to Home once the run its screen shows is deleted, and stays on another run's", async () => {
    const p = new PanelManager(vscode.Uri.file(process.cwd()), {
      read: () => Promise.resolve({ v: 1, result: {} }),
      act: (r) => Promise.resolve(r.values.run === 'kept' ? { v: 1, error: { kind: 'run_active', message: 'not closed' } } : { v: 1, result: { run_id: r.values.run, deleted: true } }),
      log: () => undefined,
    });
    await p.handleMessage({ type: 'navigate', route: { screen: 'run', runId: 'r1' } });
    await p.handleMessage({ type: 'action', argv: ['delete', 'r2'], id: 1 });
    assert.deepEqual(p.current, { screen: 'run', runId: 'r1' });
    await p.handleMessage({ type: 'navigate', route: { screen: 'run', runId: 'kept' } });
    await p.handleMessage({ type: 'action', argv: ['delete', 'kept'], id: 2 });
    assert.deepEqual(p.current, { screen: 'run', runId: 'kept' }, 'a refused delete stays');
    await p.handleMessage({ type: 'navigate', route: { screen: 'run', runId: 'r1' } });
    await p.handleMessage({ type: 'action', argv: ['delete', 'r1'], id: 3 });
    assert.deepEqual(p.current, { screen: 'home' });
  });

  it('numbers each navigation to a form, so each opens the form again and a refresh of it does not (R2-2), and restores a panel without its form (R3-2)', async () => {
    // Numbered from the clock: a window restart never reuses a number the
    // webview's state may hold.
    const started = Date.now();
    const p = new PanelManager(vscode.Uri.file(process.cwd()), {
      read: () => Promise.resolve({ v: 1, result: {} }),
      act: () => Promise.resolve({ v: 1, result: {} }),
      log: () => undefined,
    });
    const route = { screen: 'run', runId: 'r1', form: 'add_check' } as const;
    const navigation = () => {
      const last = p.posted.at(-1);
      return last?.type === 'snapshot' ? last.navigation : undefined;
    };
    await p.handleMessage({ type: 'navigate', route });
    const first = navigation();
    const before = p.posted.length;
    // A reloaded webview reads the same route again: no new navigation.
    await p.handleMessage({ type: 'ready' });
    assert.equal(p.posted.length > before, true, 'a snapshot after ready');
    const refreshed = navigation();
    await p.handleMessage({ type: 'navigate', route });
    assert.deepEqual([first !== undefined, refreshed === first, navigation() !== first], [true, true, true], `navigations ${first}, ${refreshed}, ${navigation()}`);
    assert.equal((first ?? 0) > started, true, `the first navigation ${first} after ${started}`);
    await p.handleMessage({ type: 'navigate', route: { screen: 'run', runId: 'r1' } });
    assert.equal(navigation(), undefined, 'a route with no form carries no navigation');

    // VS Code restores the panel at startup with the route it kept: its
    // screen, not the form it opened before.
    const restored = new PanelManager(vscode.Uri.file(process.cwd()), {
      read: () => Promise.resolve({ v: 1, result: {} }),
      act: () => Promise.resolve({ v: 1, result: {} }),
      log: () => undefined,
    });
    const fake = {
      visible: true,
      webview: {
        options: {},
        html: '',
        cspSource: 'test',
        asWebviewUri: (u: vscode.Uri) => u,
        onDidReceiveMessage: () => ({ dispose: () => undefined }),
        postMessage: () => Promise.resolve(true),
      },
      onDidChangeViewState: () => ({ dispose: () => undefined }),
      onDidDispose: () => ({ dispose: () => undefined }),
      dispose: () => undefined,
    };
    await restored.deserializeWebviewPanel(fake as unknown as vscode.WebviewPanel, { route });
    assert.deepEqual(restored.current, { screen: 'run', runId: 'r1' });
  });

  it('goes back to Home from the screen of a run prodcaptain no longer finds, deleted from a terminal or gone any other way', async () => {
    const a = await api();
    await a.ready();
    for (const screen of ['run', 'journeys', 'contracts'] as const) {
      await a.panel.handleMessage({ type: 'navigate', route: { screen, runId: '20990101-000000-abcdef' } });
      assert.deepEqual(a.panel.current, { screen: 'home' }, `the ${screen} screen of a missing run`);
      const last = a.panel.posted.at(-1);
      assert.ok(last?.type === 'snapshot' && last.route.screen === 'home' && !last.envelope.error, JSON.stringify(last));
    }
  });

  it("opens a started run on its canvas, a started journey-builder run on its Journey builder screen (J9.1), and an approve-contracts run where its gate shows in place: on Journeys when started there (J9.7), else on Contracts (J11.2, J11.3)", async () => {
    const p = new PanelManager(vscode.Uri.file(process.cwd()), {
      read: () => Promise.resolve({ v: 1, result: {} }),
      act: (r) => Promise.resolve({ v: 1, run_id: `r-${r.values.workflow}`, result: { run_id: `r-${r.values.workflow}`, workflow: r.values.workflow } }),
      log: () => undefined,
    });
    await p.handleMessage({ type: 'action', argv: ['run', 'run-skill'], id: 1 });
    assert.deepEqual(p.current, { screen: 'run', runId: 'r-run-skill' });
    await p.handleMessage({ type: 'navigate', route: { screen: 'home' } });
    await p.handleMessage({ type: 'action', argv: ['run', 'journey-builder'], id: 2 });
    assert.deepEqual(p.current, { screen: 'journeys', runId: 'r-journey-builder' });
    // Review and approve, the Journeys screen's main action.
    await p.handleMessage({ type: 'navigate', route: { screen: 'journeys' } });
    await p.handleMessage({ type: 'action', argv: ['run', 'approve-contracts'], params: { documents: 'docs/journeys.md' }, id: 3 });
    assert.deepEqual(p.current, { screen: 'journeys', runId: 'r-approve-contracts' });
    // Review and approve on the Contracts screen, and a blocked run's on its own screen.
    for (const [from, params] of [
      [{ screen: 'contracts' }, { documents: 'docs/adr/ADR-001.md' }],
      [{ screen: 'run', runId: 'r-blocked' }, { for: 'r-blocked' }],
    ] as const) {
      await p.handleMessage({ type: 'navigate', route: from });
      await p.handleMessage({ type: 'action', argv: ['run', 'approve-contracts'], params, id: 4 });
      assert.deepEqual(p.current, { screen: 'contracts', runId: 'r-approve-contracts' }, JSON.stringify(from));
    }
  });

  it('opens Contracts from the command palette, and a contract document it lists to open, and nothing else (J11.1)', async () => {
    const a = await api();
    await a.ready();
    await vscode.commands.executeCommand('prodcaptain.openContracts');
    assert.deepEqual(a.panel.current, { screen: 'contracts' });
    const read = (a as unknown as { read: (r: Request) => Promise<Envelope> }).read;
    const contracts = (documents: unknown[]) => () => Promise.resolve({ v: 1, result: { project: { worktree: process.cwd() }, documents } });
    try {
      (a as unknown as { read: unknown }).read = contracts([{ path: 'package.json', open: true }, { path: 'README.md', open: false }, { path: '../outside.md', open: true }]);
      const file = vscode.Uri.file(`${process.cwd()}/package.json`).fsPath;
      assert.equal(await a.openContract('package.json'), file);
      const tab = await until(() => vscode.window.tabGroups.activeTabGroup.activeTab?.input as vscode.TabInputText | undefined);
      assert.equal(tab instanceof vscode.TabInputText && tab.uri.fsPath === file, true, 'the document in the editor');
      await assert.rejects(a.openContract('README.md'), /lists no document README.md to open/);
      await assert.rejects(a.openContract('tsconfig.json'), /lists no document tsconfig.json/);
      await assert.rejects(a.openContract('../outside.md'), /not inside the project's worktree/);
      // Another project's contracts (issue 182): opened in the worktree contracts names as their source.
      const holder = resolve(process.cwd(), 'webview');
      (a as unknown as { read: unknown }).read = () =>
        Promise.resolve({ v: 1, result: { project: { worktree: process.cwd() }, source: { id: 'design', worktree: holder }, documents: [{ path: 'App.tsx', open: true }] } });
      assert.equal(await a.openContract('App.tsx'), vscode.Uri.file(`${holder}/App.tsx`).fsPath);
    } finally {
      (a as unknown as { read: unknown }).read = read;
      await vscode.commands.executeCommand('workbench.action.closeAllEditors');
    }
  });

  it("opens a secret-scan finding at its line in the run's worktree, says when only the scanned tree holds it, and opens nothing else (issue 322)", async () => {
    const a = await api();
    await a.ready();
    const read = (a as unknown as { read: (r: Request) => Promise<Envelope> }).read;
    const cwd = process.cwd();
    const finding = (place: string, open: string, file?: string) => ({ place, line: Number(place.split(':')[1]), open, file, open_note: `only the scanned tree t1 holds ${place}` });
    try {
      (a as unknown as { read: unknown }).read = () =>
        Promise.resolve({
          v: 1,
          result: {
            worktree: cwd,
            secret_review: {
              findings: [finding('package.json:3', 'file', `${cwd}/package.json`), finding('README.md:1', 'tree'), finding('x.json:1', 'file', resolve(cwd, '..', 'x.json'))],
            },
          },
        });
      assert.equal(await a.openFinding('r1', 'package.json:3'), 'file');
      const editor = await until(() => (vscode.window.activeTextEditor?.document.uri.fsPath === vscode.Uri.file(`${cwd}/package.json`).fsPath ? vscode.window.activeTextEditor : undefined));
      assert.equal(editor.selection.active.line, 2, 'the cursor on the finding\'s line');
      assert.equal(await a.openFinding('r1', 'README.md:1'), 'tree');
      await assert.rejects(a.openFinding('r1', 'other.json:1'), /lists no finding other.json:1/);
      await assert.rejects(a.openFinding('r1', 'x.json:1'), /not inside the run's worktree/);
    } finally {
      (a as unknown as { read: unknown }).read = read;
      await vscode.commands.executeCommand('workbench.action.closeAllEditors');
    }
  });

  it('shows the Start a run another window left for this project once, and nothing left for another project or long ago (issue 182)', async () => {
    const a = await api();
    await a.ready();
    const state = (a as unknown as { context: vscode.ExtensionContext }).context.globalState;
    const here = vscode.workspace.workspaceFolders![0].uri.fsPath;
    const route = { screen: 'start', workflow: 'feature-intake', values: { goal: 'Export the summary, as JSON' } };
    try {
      await vscode.commands.executeCommand('prodcaptain.openHome');
      await state.update('prodcaptain.pendingStart', { worktree: '/elsewhere', route, at: Date.now() });
      assert.equal(await a.openPending(), false, "another project's");
      assert.deepEqual(a.panel.current, { screen: 'home' });
      assert.equal(state.get('prodcaptain.pendingStart') !== undefined, true, "kept for the other project's window");

      await state.update('prodcaptain.pendingStart', { worktree: here, route, at: Date.now() - 11 * 60 * 1000 });
      assert.equal(await a.openPending(), false, 'left long ago');
      assert.equal(state.get('prodcaptain.pendingStart') === undefined, true, 'an old one is dropped');

      await state.update('prodcaptain.pendingStart', { worktree: here, route: { screen: 'start', workflow: 'Feature intake' }, at: Date.now() });
      await assert.rejects(a.openPending(), /names a workflow by its name/);
      assert.equal(state.get('prodcaptain.pendingStart') === undefined, true, 'a refused one is dropped');
      assert.deepEqual(a.panel.current, { screen: 'home' });

      await state.update('prodcaptain.pendingStart', { worktree: here, route, at: Date.now() });
      assert.equal(await a.openPending(), true);
      assert.deepEqual(a.panel.current, route);
      assert.equal(state.get('prodcaptain.pendingStart') === undefined, true, 'shown once');
      assert.equal(await a.openPending(), false);

      // Or the Contracts screen, where a review for a run of the linked project starts (R4-1).
      await state.update('prodcaptain.pendingStart', { worktree: here, route: { screen: 'contracts' }, at: Date.now() });
      assert.equal(await a.openPending(), true);
      assert.deepEqual(a.panel.current, { screen: 'contracts' });
      // For the run whose review opened it, which its main action then reviews (R5-1).
      const forRun = { screen: 'contracts', for: '20261224-000000-abcdef' };
      await state.update('prodcaptain.pendingStart', { worktree: here, route: forRun, at: Date.now() });
      assert.equal(await a.openPending(), true);
      assert.deepEqual(a.panel.current, forRun);
    } finally {
      await state.update('prodcaptain.pendingStart', undefined);
    }
  });

  for (const [command, one, another] of [
    ['run', 'run-skill', 'review-pr'],
    ['rerun', 'r1', 'r2'],
  ]) {
    it(`refuses a second ${command} of ${one} until the first has its outcome, also after the screen or the webview changed`, async () => {
      const acts: { resolve: (e: Envelope) => void; reject: (e: Error) => void }[] = [];
      // A host whose actions the test finishes.
      const p = new PanelManager(vscode.Uri.file(process.cwd()), {
        read: () => Promise.resolve({ v: 1, result: {} }),
        act: () => new Promise<Envelope>((resolve, reject) => acts.push({ resolve, reject })),
        log: () => undefined,
      });
      const start = (what: string, id: number) => p.handleMessage({ type: 'action', argv: [command, what], id });
      const refused = () => p.posted.flatMap((m) => (m.type === 'refused' ? [m.id] : []));
      const first = start(one, 1);
      await p.handleMessage({ type: 'navigate', route: { screen: 'settings' } });
      await p.handleMessage({ type: 'navigate', route: { screen: 'home' } });
      void start(one, 2);
      await until(() => refused().length === 1, 5000, 'start 2 to be refused');
      await p.handleMessage({ type: 'ready' });
      void start(one, 3);
      await until(() => refused().length === 2, 5000, 'start 3 to be refused');
      assert.deepEqual(refused(), [2, 3]);
      assert.equal(acts.length, 1, 'only the first start runs');
      // Another one starts meanwhile.
      const other = start(another, 4);
      assert.equal(acts.length, 2);
      // Each outcome, a failure or a result, allows the next start.
      acts[0].reject(new Error('no answer'));
      await first;
      const second = start(one, 5);
      assert.equal(acts.length, 3);
      acts[2].resolve({ v: 1, result: {} });
      await second;
      const third = start(one, 6);
      assert.equal(acts.length, 4);
      acts[1].resolve({ v: 1, result: {} });
      acts[3].resolve({ v: 1, result: {} });
      await Promise.all([other, third]);
      assert.deepEqual(refused(), [2, 3]);
    });
  }

  it('posts a failed read as the route having no snapshot, not as a failed action', async () => {
    const p = new PanelManager(vscode.Uri.file(process.cwd()), {
      read: () => Promise.reject(new Error('prodcaptain printed no JSON envelope')),
      act: () => Promise.reject(new Error('no actions here')),
      log: () => undefined,
    });
    await p.handleMessage({ type: 'navigate', route: { screen: 'settings' } });
    assert.deepEqual(p.posted, [{ type: 'snapshot-failed', route: { screen: 'settings' }, message: 'prodcaptain printed no JSON envelope' }]);
  });

  it("runs an action in a folder only when it is one of the workspace's", async () => {
    const a = await api();
    await a.ready();
    await assert.rejects(() => a.act(request('version'), '/not/a/workspace/folder'), /is not a folder of this workspace/);
    const env = await a.act(request('version'), a.folders()[0]);
    assert.equal(env.error, undefined, JSON.stringify(env));
  });

  it('opens the terminal a real account login answers with, as transient', async () => {
    const a = await api();
    await a.ready();
    const opened = next(vscode.window.onDidOpenTerminal, 'the sign-in terminal');
    // PRODCAPTAIN_CLAUDE is a stub in the test host, so the sign-in in the
    // terminal fails at once instead of starting a real one.
    const env = await a.act(request('account-login', { provider: 'claude', n: '1' }));
    assert.equal(env.error, undefined, JSON.stringify(env));
    const spec = (env.result as { terminal: { shellPath: string; shellArgs: string[] } }).terminal;
    assert.equal(realpathSync(spec.shellPath), realpathSync(binary));
    const t = await opened;
    const o = t.creationOptions as vscode.TerminalOptions;
    assert.equal(o.isTransient, true);
    assert.equal(o.shellPath, spec.shellPath);
    assert.deepEqual(o.shellArgs, spec.shellArgs);
    assert.deepEqual(spec.shellArgs, ['account', 'login', 'claude', '1']);
    t.dispose();
  });

  it('opens a Go-supplied terminal for a run as transient, and reads the run when it closes', async () => {
    const a = await api();
    await a.ready();
    const refreshed = new Promise<RunRefresh>((resolve) => {
      const d = a.onDidRefreshRun((r) => {
        d.dispose();
        resolve(r);
      });
    });
    const t = a.openTerminal({ name: 'test', shellPath: binary, shellArgs: ['version'], cwd: process.cwd(), env: {} }, 'no-such-run');
    assert.equal((t.creationOptions as vscode.TerminalOptions).isTransient, true);
    t.dispose();
    const r = await refreshed;
    assert.equal(r.runId, 'no-such-run');
    assert.equal(r.envelope?.error?.kind, 'run_not_found');
    // A spec that runs anything but this binary is refused.
    assert.throws(() => a.openTerminal({ name: 'x', shellPath: '/bin/sh', shellArgs: [], cwd: '/', env: {} }), /not/);
  });

  it('shows the fix for a prodcaptain older than its commands, and starts no watch', async () => {
    const a = await api();
    await a.ready();
    const settings = vscode.workspace.getConfiguration('prodcaptain');
    try {
      await settings.update('path', process.env.PRODCAPTAIN_TEST_OLD_BINARY, vscode.ConfigurationTarget.Global);
      const message = await until(() => (a.sidebar.message?.includes('older than this extension') ? a.sidebar.message : undefined), 30000, 'the old binary to be reported');
      assert.equal((await a.ready()).status, 'mismatch');
      assert.match(message, /Rebuild or update prodcaptain, then choose Find Again/);
      assert.doesNotMatch(message, /usage:/);
      assert.equal(a.watch, undefined);
      assert.equal(a.runner, undefined);
    } finally {
      await settings.update('path', undefined, vscode.ConfigurationTarget.Global);
      await until(() => a.runner);
      assert.equal((await a.ready()).status, 'ok');
      await until(() => a.sidebar.latest);
    }
  });

  it("refuses a Home without the webview's fields from a prodcaptain whose Home failed when it was looked for, and draws Home again after the fix", async () => {
    const a = await api();
    await a.ready();
    const flaky = process.env.PRODCAPTAIN_TEST_FLAKY_HOME_BINARY ?? '';
    const fails = process.env.PRODCAPTAIN_TEST_HOME_FAILS ?? '';
    const settings = vscode.workspace.getConfiguration('prodcaptain');
    /** The last message the panel posted for this screen. */
    const last = (screen: string) => [...a.panel.posted].reverse().find((m) => (m.type === 'snapshot' || m.type === 'snapshot-failed') && m.route.screen === screen);
    writeFileSync(fails, '');
    try {
      await settings.update('path', flaky, vscode.ConfigurationTarget.Global);
      // Its Home fails when it is looked for, so it is taken.
      await until(() => a.runner?.binary === flaky, 30000, 'the flaky-Home binary to be taken');
      assert.equal((await a.ready()).status, 'ok');
      await idle(a);
      // The profile is repaired: its Home now succeeds, in the old shape.
      rmSync(fails);
      for (const screen of ['home', 'journeys'] as const) {
        a.panel.show({ screen });
        const m = await until(() => {
          const l = last(screen);
          return l?.type === 'snapshot-failed' && l.message.includes('older than this extension') ? l : undefined;
        }, 30000, `${screen} to be refused`);
        assert.match(m.type === 'snapshot-failed' ? m.message : '', /Rebuild or update prodcaptain, then choose Find Again/);
      }
      await vscode.commands.executeCommand('prodcaptain.refresh');
      await until(() => a.sidebar.message?.includes('older than this extension'), 30000, 'the sidebar to say so');
      assert.deepEqual(a.sidebar.runs, []);
    } finally {
      rmSync(fails, { force: true });
      // The fix: a current prodcaptain, the one on PATH, is found again, and
      // Home is drawn from it.
      await settings.update('path', undefined, vscode.ConfigurationTarget.Global);
      await until(() => a.runner?.binary === binary, 30000, 'the binary on PATH');
      assert.equal((await a.ready()).status, 'ok');
      a.panel.show({ screen: 'home' });
      const drawn = await until(() => {
        const l = last('home');
        return l?.type === 'snapshot' && l.envelope.error === undefined ? l : undefined;
      }, 30000, 'Home to be drawn');
      assert.ok((drawn.type === 'snapshot' ? (drawn.envelope.result as { design_backlog?: unknown }) : {}).design_backlog);
      await until(() => a.sidebar.latest);
    }
  });

  it('refuses Settings from a prodcaptain whose config get has no Local CI notice, and offers the fix (#81)', async () => {
    const a = await api();
    await a.ready();
    await idle(a);
    const real = a.runner!;
    const last = () => [...a.panel.posted].reverse().find((m) => (m.type === 'snapshot' || m.type === 'snapshot-failed') && m.route.screen === 'settings');
    // A prodcaptain from before #81: its Home has every field, its Settings no notice.
    const old = {
      binary,
      run: async (r: Parameters<typeof real.run>[0]) => {
        const env = await real.run(r);
        if (r.spec.id !== 'config-get' || env.error) {
          return env;
        }
        const result = { ...(env.result as Record<string, unknown>) };
        delete result.local_ci_notice;
        return { ...env, result };
      },
    };
    (a as unknown as { runner: unknown }).runner = old;
    try {
      a.panel.show({ screen: 'settings' });
      const m = await until(() => {
        const l = last();
        return l?.type === 'snapshot-failed' && l.message.includes('older than this extension') ? l : undefined;
      }, 30000, 'Settings to be refused');
      assert.match(m.type === 'snapshot-failed' ? m.message : '', /Rebuild or update prodcaptain, then choose Find Again/);
    } finally {
      (a as unknown as { runner: unknown }).runner = real;
    }
    a.panel.show({ screen: 'home' });
    a.panel.show({ screen: 'settings' });
    const drawn = await until(() => {
      const l = last();
      return l?.type === 'snapshot' && l.envelope.error === undefined ? l : undefined;
    }, 30000, 'Settings to be drawn from the current prodcaptain');
    assert.equal(typeof (drawn.type === 'snapshot' ? (drawn.envelope.result as { local_ci_notice?: unknown }).local_ci_notice : undefined), 'string');
  });

  it('drops a Home read that a failed lookup of prodcaptain overtook', async () => {
    const a = await api();
    await a.ready();
    await idle(a);
    // A runner whose Home read the test finishes: it stands in for the
    // binary in use when prodcaptain.path changes while a read runs.
    let finish!: (e: Envelope) => void;
    const pending = new Promise<Envelope>((r) => (finish = r));
    (a as unknown as { runner: unknown }).runner = { binary, run: () => pending };
    const started = a.homeReadsStarted;
    void vscode.commands.executeCommand('prodcaptain.refresh');
    await until(() => a.homeReadsStarted > started);
    const settings = vscode.workspace.getConfiguration('prodcaptain');
    try {
      // prodcaptain.path now names no binary: the sidebar says so.
      await settings.update('path', '/nonexistent/prodcaptain', vscode.ConfigurationTarget.Global);
      await until(() => a.sidebar.message?.includes('not an executable file'));
      const read = next(a.onDidReadHome, 'the overtaken Home read');
      const stale = { run_id: 'stale', workflow: 'run-skill', display_status: 'running', actions: [] };
      const groups = [{ id: 'running', label: 'Running', runs: [stale] }];
      finish({ v: 1, result: { sidebar: { groups }, runs: { waiting: [], in_progress: [stale] }, waiting: 0, journeys: { list: [] }, design_backlog: {} } });
      await read;
      assert.deepEqual(a.sidebar.runs, []);
      assert.match(a.sidebar.message ?? '', /not an executable file/);
    } finally {
      // The fix: clear the setting, and the binary on PATH is found again.
      await settings.update('path', undefined, vscode.ConfigurationTarget.Global);
      await until(() => a.runner);
      assert.equal((await a.ready()).status, 'ok');
      await until(() => a.sidebar.latest);
    }
  });
});
