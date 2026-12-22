// The extension in VS Code, against a real prodcaptain binary built from this
// checkout (.vscode-test.mjs): it finds the binary on PATH, keeps watch
// running, feeds the sidebar from home, routes webview messages through the
// command table, and opens transient terminals from Go-supplied specs.
import * as assert from 'node:assert/strict';
import { execFile } from 'node:child_process';
import { realpathSync, rmSync, writeFileSync } from 'node:fs';
import * as vscode from 'vscode';
import { request, Request, toArgv } from '../../src/commandTable';
import type { Api, RunRefresh } from '../../src/extension';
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

  it('feeds the sidebar from home --json', async () => {
    const a = await api();
    await a.ready();
    const roots = await until(() => (a.sidebar.roots.length > 0 ? a.sidebar.roots : undefined));
    assert.deepEqual(roots.map((r) => r.id), ['workflows', 'runs']);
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
    const config = p.handleMessage({ type: 'navigate', route: { screen: 'config' } });
    await until(() => pending.length === 2);
    // The newer read, config, finishes first; the older, home, after it.
    pending[1].resolve({ v: 1, result: { screen: 'config' } });
    pending[0].resolve({ v: 1, result: { screen: 'home' } });
    await Promise.all([home, config]);
    const posted = p.posted.filter((m) => m.type === 'snapshot');
    assert.deepEqual(posted.map((m) => m.type === 'snapshot' && m.route.screen), ['config']);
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

  it("asks before the sidebar's Abandon closes a run, and abandons nothing when the operator keeps it", async () => {
    const a = await api();
    const { act, confirm } = a;
    const asked: string[] = [];
    const sent: string[][] = [];
    let answer = false;
    a.confirm = (message) => {
      asked.push(message);
      return Promise.resolve(answer);
    };
    a.act = (r) => {
      sent.push(toArgv(r));
      return Promise.resolve({ v: 1, result: {} });
    };
    try {
      const item = { id: 'run:r1', label: 'run-skill r1', kind: 'run', run_id: 'r1', actions: [{ id: 'abandon', argv: ['abandon', 'r1'] }] };
      await vscode.commands.executeCommand('prodcaptain.abandon', item);
      assert.deepEqual(sent, [], 'kept: nothing is sent');
      answer = true;
      await vscode.commands.executeCommand('prodcaptain.abandon', item);
      assert.deepEqual(sent, [['abandon', 'r1', '--json']]);
      assert.equal(asked.length, 2);
      assert.match(asked[0], /run-skill r1 for good/);
      // Stop asks nothing.
      await vscode.commands.executeCommand('prodcaptain.stop', { ...item, actions: [{ id: 'stop', argv: ['stop', 'r1'] }] });
      assert.deepEqual(sent.at(-1), ['stop', 'r1', '--json']);
      assert.equal(asked.length, 2);
    } finally {
      a.act = act;
      a.confirm = confirm;
    }
  });

  it('opens a journey-builder run started or re-run from the sidebar on its Journey builder screen (J9.1), and sends the screen of a run deleted there to Home', async () => {
    const a = await api();
    const { act, confirm } = a;
    a.confirm = () => Promise.resolve(true);
    a.act = (r) => {
      const argv = toArgv(r);
      const workflow = argv[0] === 'run' ? argv[1] : 'journey-builder';
      if (argv[0] === 'delete') {
        return Promise.resolve(argv[1] === 'kept' ? { v: 1, error: { kind: 'invalid_input', message: 'abandon it first' } } : { v: 1, result: { run_id: argv[1], deleted: true } });
      }
      return Promise.resolve({ v: 1, run_id: `new-${workflow}`, result: { run_id: `new-${workflow}`, workflow } });
    };
    const item = (kind: string, label: string, id: string, argv: string[]) => ({ id: `${kind}:${label}`, label, kind, run_id: kind === 'run' ? label : undefined, actions: [{ id, argv }] });
    try {
      await a.panel.handleMessage({ type: 'navigate', route: { screen: 'home' } });
      await vscode.commands.executeCommand('prodcaptain.startWorkflow', item('workflow', 'run-skill', 'run', ['run', 'run-skill']));
      assert.deepEqual(a.panel.current, { screen: 'home' }, "another workflow's start opens no screen");
      await vscode.commands.executeCommand('prodcaptain.startWorkflow', item('workflow', 'journey-builder', 'run', ['run', 'journey-builder']));
      assert.deepEqual(a.panel.current, { screen: 'journeys', runId: 'new-journey-builder' });
      await a.panel.handleMessage({ type: 'navigate', route: { screen: 'home' } });
      await vscode.commands.executeCommand('prodcaptain.rerun', item('run', 'jb0', 'rerun', ['rerun', 'jb0']));
      assert.deepEqual(a.panel.current, { screen: 'journeys', runId: 'new-journey-builder' });

      // A delete from the sidebar: of another run, or refused, the screen
      // stays; of the run it shows, it goes back to Home.
      await vscode.commands.executeCommand('prodcaptain.delete', item('run', 'other', 'delete', ['delete', 'other']));
      await vscode.commands.executeCommand('prodcaptain.delete', item('run', 'kept', 'delete', ['delete', 'kept']));
      assert.deepEqual(a.panel.current, { screen: 'journeys', runId: 'new-journey-builder' });
      await vscode.commands.executeCommand('prodcaptain.delete', item('run', 'new-journey-builder', 'delete', ['delete', 'new-journey-builder']));
      assert.deepEqual(a.panel.current, { screen: 'home' });
    } finally {
      a.act = act;
      a.confirm = confirm;
    }
  });

  it('acts on every run selected in the sidebar that allows it, asking once for abandon and delete, and skipping the others', async () => {
    const a = await api();
    const { act, confirm } = a;
    const asked: string[] = [];
    const sent: string[][] = [];
    let answer = false;
    a.confirm = (message) => {
      asked.push(message);
      return Promise.resolve(answer);
    };
    a.act = (r) => {
      const argv = toArgv(r);
      sent.push(argv);
      // The abandon of the first run fails, and the second one's throws: the
      // run after them is still abandoned.
      if (argv.join(' ') === 'abandon r2 --json') {
        return Promise.reject(new Error('prodcaptain exited'));
      }
      return Promise.resolve(argv.join(' ') === 'abandon r1 --json' ? { v: 1, error: { kind: 'run_active', message: 'r1 runs', next: 'prodcaptain stop r1' } } : { v: 1, result: {} });
    };
    const run = (id: string, ...allowed: string[]) => ({ id: `run:${id}`, label: `develop-issue ${id}`, kind: 'run', run_id: id, actions: allowed.map((x) => ({ id: x, argv: [x, id] })) });
    const selected = [run('r1', 'rerun', 'delete', 'abandon'), run('r2', 'abandon'), run('r3', 'stop'), run('r4', 'abandon'), { id: 'runs:waiting', label: 'Waiting for you (1)', kind: 'group', actions: [] }];
    try {
      // Kept: nothing is sent, once asked for them all.
      await vscode.commands.executeCommand('prodcaptain.abandon', selected[0], selected);
      assert.deepEqual(sent, []);
      assert.deepEqual(asked, ["Abandon 3 runs for good? Abandon can't be undone. 2 selected items don't allow it and are skipped."]);
      answer = true;
      const outcome = await vscode.commands.executeCommand<{ done: string[]; skipped: number; failed: { run: string }[] }>('prodcaptain.abandon', selected[1], selected);
      assert.deepEqual(sent, [['abandon', 'r1', '--json'], ['abandon', 'r2', '--json'], ['abandon', 'r4', '--json']]);
      assert.deepEqual([outcome.done, outcome.skipped, outcome.failed.map((f) => f.run)], [['r4'], 2, ['r1', 'r2']]);
      assert.equal(asked.length, 2);

      // The screen of a run deleted among several goes back to Home.
      sent.length = 0;
      await a.panel.handleMessage({ type: 'navigate', route: { screen: 'run', runId: 'r1' } });
      const deleted = await vscode.commands.executeCommand<{ done: string[]; skipped: number }>('prodcaptain.delete', selected[0], selected);
      assert.deepEqual(sent, [['delete', 'r1', '--json']]);
      assert.deepEqual([deleted.done, deleted.skipped], [['r1'], 4]);
      assert.match(asked[2], /^Delete 1 runs' folders\? This can't be undone\./);
      assert.deepEqual(a.panel.current, { screen: 'home' });

      // Stop asks nothing.
      sent.length = 0;
      await vscode.commands.executeCommand('prodcaptain.stop', selected[2], selected);
      assert.deepEqual(sent, [['stop', 'r3', '--json']]);
      assert.equal(asked.length, 3);

      // A click on an item outside the selection acts on that item alone, as one item does.
      sent.length = 0;
      await vscode.commands.executeCommand('prodcaptain.delete', run('r9', 'delete'), selected);
      assert.deepEqual(sent, [['delete', 'r9', '--json']]);
      assert.match(asked[3], /^Delete the folder of develop-issue r9\?/);

      // None of them allows it: refused, nothing sent, nothing asked.
      sent.length = 0;
      await vscode.commands.executeCommand('prodcaptain.delete', selected[1], selected.slice(1));
      assert.deepEqual(sent, []);
      assert.equal(asked.length, 4);
    } finally {
      a.act = act;
      a.confirm = confirm;
    }
  });

  it("draws the sidebar's run groups, which open nothing, and lets several runs be selected", async () => {
    const a = await api();
    await a.ready();
    const runItem = { id: 'run:r1', label: 'develop-issue at review', kind: 'run', status: 'abandoned', run_id: 'r1', actions: [{ id: 'delete', argv: ['delete', 'r1'] }] };
    const group = { id: 'runs:abandoned', label: 'Abandoned (1)', kind: 'group', actions: [], children: [runItem] };
    const tree = a.sidebar.getTreeItem(group);
    assert.equal(tree.label, 'Abandoned (1)');
    assert.equal(tree.collapsibleState, vscode.TreeItemCollapsibleState.Expanded);
    assert.equal(tree.command, undefined);
    assert.deepEqual(a.sidebar.getChildren(group), [runItem]);
    const item = a.sidebar.getTreeItem(runItem);
    assert.equal(item.command?.command, 'prodcaptain.openRun');
    assert.equal(item.contextValue, 'run|:delete:');
    assert.equal(item.description, 'abandoned');
    assert.ok(a.sidebar.view && a.sidebar.canSelectMany, 'the sidebar takes several runs at once');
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

  it('goes back to Home from the screen of a run prodcaptain no longer finds, deleted from a terminal or gone any other way', async () => {
    const a = await api();
    await a.ready();
    for (const screen of ['run', 'journeys'] as const) {
      await a.panel.handleMessage({ type: 'navigate', route: { screen, runId: '20990101-000000-abcdef' } });
      assert.deepEqual(a.panel.current, { screen: 'home' }, `the ${screen} screen of a missing run`);
      const last = a.panel.posted.at(-1);
      assert.ok(last?.type === 'snapshot' && last.route.screen === 'home' && !last.envelope.error, JSON.stringify(last));
    }
  });

  it('opens a started run on its canvas, and a started journey-builder run on its Journey builder screen (J9.1)', async () => {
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
      await p.handleMessage({ type: 'navigate', route: { screen: 'config' } });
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
    await p.handleMessage({ type: 'navigate', route: { screen: 'config' } });
    assert.deepEqual(p.posted, [{ type: 'snapshot-failed', route: { screen: 'config' }, message: 'prodcaptain printed no JSON envelope' }]);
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
      const message = await until(() => (a.sidebar.view?.message?.includes('older than this extension') ? a.sidebar.view.message : undefined), 30000, 'the old binary to be reported');
      assert.equal((await a.ready()).status, 'mismatch');
      assert.match(message, /Rebuild or update prodcaptain, then choose Find Again/);
      assert.doesNotMatch(message, /usage:/);
      assert.equal(a.watch, undefined);
      assert.equal(a.runner, undefined);
    } finally {
      await settings.update('path', undefined, vscode.ConfigurationTarget.Global);
      await until(() => a.runner);
      assert.equal((await a.ready()).status, 'ok');
      await until(() => (a.sidebar.roots.length > 0 ? true : undefined));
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
      await until(() => a.sidebar.view?.message?.includes('older than this extension'), 30000, 'the sidebar to say so');
      assert.deepEqual(a.sidebar.roots, []);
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
      await until(() => (a.sidebar.roots.length > 0 ? true : undefined));
    }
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
      await until(() => a.sidebar.view?.message?.includes('not an executable file'));
      const read = next(a.onDidReadHome, 'the overtaken Home read');
      finish({ v: 1, result: { sidebar: [{ id: 'stale', label: 'stale', kind: 'section', actions: [] }] } });
      await read;
      assert.deepEqual(a.sidebar.roots, []);
      assert.match(a.sidebar.view?.message ?? '', /not an executable file/);
    } finally {
      // The fix: clear the setting, and the binary on PATH is found again.
      await settings.update('path', undefined, vscode.ConfigurationTarget.Global);
      await until(() => a.runner);
      assert.equal((await a.ready()).status, 'ok');
      await until(() => (a.sidebar.roots.length > 0 ? true : undefined));
    }
  });
});
