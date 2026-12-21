// The extension in VS Code, against a real prodcaptain binary built from this
// checkout (.vscode-test.mjs): it finds the binary on PATH, keeps watch
// running, feeds the sidebar from home, routes webview messages through the
// command table, and opens transient terminals from Go-supplied specs.
import * as assert from 'node:assert/strict';
import { execFile } from 'node:child_process';
import { realpathSync } from 'node:fs';
import * as vscode from 'vscode';
import { request } from '../../src/commandTable';
import type { Api, RunRefresh } from '../../src/extension';
import { parseEnvelope } from '../../src/runner';

const binary = process.env.PRODCAPTAIN_TEST_BINARY ?? '';

async function api(): Promise<Api> {
  const ext = vscode.extensions.getExtension<Api>('prodcaptain.prodcaptain');
  assert.ok(ext, 'the extension is not installed in the test host');
  return ext.activate();
}

/** Waits until cond holds, polling, for at most ms. */
async function until<T>(cond: () => T | undefined | false, ms = 30000): Promise<T> {
  const end = Date.now() + ms;
  for (;;) {
    const v = cond();
    if (v) {
      return v;
    }
    if (Date.now() > end) {
      throw new Error('timed out');
    }
    await new Promise((r) => setTimeout(r, 50));
  }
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
    const before = a.panel.posted.length;
    await a.panel.handleMessage({ type: 'action', argv: ['stop', 'no-such-run'] });
    const result = a.panel.posted.slice(before).find((m) => m.type === 'result');
    assert.ok(result && result.type === 'result');
    assert.equal(result.envelope.error?.kind, 'run_not_found');
  });

  it('opens the panel, whose webview asks for a snapshot', async () => {
    const a = await api();
    await a.ready();
    const before = a.panel.posted.length;
    await vscode.commands.executeCommand('prodcaptain.openHome');
    assert.ok(a.panel.isOpen);
    // The webview's own ready message brings the snapshot.
    const snap = await until(() => a.panel.posted.slice(before).find((m) => m.type === 'snapshot'));
    assert.ok(snap.type === 'snapshot');
    assert.equal(snap.route.screen, 'home');
    assert.equal(snap.envelope.v, 1);
  });

  it('keeps one watch running, and restarts it when it dies', async () => {
    const a = await api();
    await a.ready();
    const w = a.watch;
    assert.ok(w);
    const first = await until(() => w.pid);
    process.kill(first, 'SIGKILL');
    const second = await until(() => (w.pid !== undefined && w.pid !== first ? w.pid : undefined));
    assert.notEqual(second, first);
    assert.equal(w.recentRestarts, 1);
    // A change to a setting reaches the shim as a watch line.
    const seen = new Promise<void>((resolve) => {
      const d = a.onWatchLine((l) => {
        if (l.type === 'config_changed') {
          d.dispose();
          resolve();
        }
      });
    });
    const set = await raw(['config', 'set', 'budgets.remediation', '3', '--json']);
    assert.equal(set.error, undefined, JSON.stringify(set));
    await seen;
  });

  it('opens a Go-supplied terminal as transient, and reads its run when it closes', async () => {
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
});
