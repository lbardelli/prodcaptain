// Webview messages are checked against the command table before anything
// runs, and a terminal spec must have the shape Go gives it.
import * as assert from 'node:assert/strict';
import { Refusal, toArgv } from '../../src/commandTable';
import { parseMessage, snapshotRequest, terminalSpec } from '../../src/router';
import type { Route } from '../../src/router';

describe('router', () => {
  it('refuses a webview action outside the command table', () => {
    const refused = [
      { type: 'action', argv: ['internal', 'drive', '/tmp/run', 'state.json'] },
      { type: 'action', argv: ['step', 'complete'] },
      { type: 'action', argv: ['check', 'go-test'] },
      { type: 'action', argv: ['stop', 'r1', '--wait'] },
      { type: 'action', argv: 'stop r1' },
      { type: 'action', argv: ['run', 'w'], params: { n: 1 } },
      { type: 'exec', argv: ['stop', 'r1'] },
      { type: 'navigate', route: { screen: 'shell' } },
      { type: 'pick', kind: 'repos' },
      { type: 'pick' },
      { type: 'navigate', route: { screen: 'run', runId: '--json' } },
      { type: 'navigate', route: { screen: 'run' } },
      { type: 'navigate', route: { screen: 'journeys', runId: '--json' } },
      { type: 'navigate', route: { screen: 'journeys', runId: 7 } },
      'stop r1',
      null,
    ];
    for (const m of refused) {
      assert.throws(() => parseMessage(m), Refusal, JSON.stringify(m));
    }
  });

  it('accepts a webview action of the table, and the snapshot reads', () => {
    const m = parseMessage({ type: 'action', argv: ['resume', 'r1', '--from', '--json'] });
    assert.equal(m.type, 'action');
    assert.deepEqual(m.type === 'action' && toArgv(m.request), ['resume', 'r1', '--from=--json', '--json']);
    assert.deepEqual(parseMessage({ type: 'ready' }), { type: 'ready' });
    const nav = parseMessage({ type: 'navigate', route: { screen: 'run', runId: 'r1' } });
    assert.deepEqual(nav, { type: 'navigate', route: { screen: 'run', runId: 'r1' } });
    // A run's screen opened on its Add a check form (issue 198); no other screen, and no other form.
    const form = { screen: 'run', runId: 'r1', form: 'add_check' };
    assert.deepEqual(parseMessage({ type: 'navigate', route: form }), { type: 'navigate', route: form });
    assert.deepEqual(toArgv(snapshotRequest({ screen: 'run', runId: 'r1', form: 'add_check' })), ['status', 'r1', '--graph', '--json']);
    // Or on its criteria not confirmed, as Record outcomes opens it (issue 289).
    const outcomes = { screen: 'run', runId: 'r1', form: 'record_outcomes' };
    assert.deepEqual(parseMessage({ type: 'navigate', route: outcomes }), { type: 'navigate', route: outcomes });
    for (const bad of [{ screen: 'run', runId: 'r1', form: 'answer' }, { screen: 'home', form: 'add_check' }, { screen: 'contracts', for: 'r1', form: 'add_check' }, { screen: 'home', form: 'record_outcomes' }]) {
      assert.throws(() => parseMessage({ type: 'navigate', route: bad }), Refusal, JSON.stringify(bad));
    }
    const pick = parseMessage({ type: 'pick', kind: 'issues' });
    assert.deepEqual(pick.type === 'pick' && toArgv(pick.request), ['pick', 'issues', '--json']);
    assert.deepEqual(toArgv(snapshotRequest({ screen: 'run', runId: 'r1' })), ['status', 'r1', '--graph', '--json']);
    assert.deepEqual(toArgv(snapshotRequest({ screen: 'home' })), ['home', '--json']);
    assert.deepEqual(toArgv(snapshotRequest({ screen: 'settings' })), ['config', 'get', '--json']);
    assert.deepEqual(toArgv(snapshotRequest({ screen: 'start', workflow: 'develop-issue' })), ['home', '--readiness', '--json']);
  });

  it('takes Start a run on a workflow, a gate document to open, a shim command and a bulk action, and refuses any other shape', () => {
    assert.deepEqual(parseMessage({ type: 'navigate', route: { screen: 'start', workflow: 'develop-issue' } }), {
      type: 'navigate',
      route: { screen: 'start', workflow: 'develop-issue' },
    });
    // A run's hand-off (J1b.8) opens Start a run on its workflow, prefilled.
    assert.deepEqual(parseMessage({ type: 'navigate', route: { screen: 'start', workflow: 'feature-intake', values: { goal: "Approve Bob's set" } } }), {
      type: 'navigate',
      route: { screen: 'start', workflow: 'feature-intake', values: { goal: "Approve Bob's set" } },
    });
    // A goal loaded from a file, as long as the longest file a long value takes, can be handed on (#189).
    const long = 'x'.repeat(128 * 1024);
    assert.deepEqual(parseMessage({ type: 'navigate', route: { screen: 'start', workflow: 'feature-intake', values: { goal: long } } }), {
      type: 'navigate',
      route: { screen: 'start', workflow: 'feature-intake', values: { goal: long } },
    });
    // A long value's file: the form names the parameter, never a path, which the operator chooses in the shim's dialog (#189).
    assert.deepEqual(parseMessage({ type: 'choose-file', param: 'goal', path: '/etc/passwd' }), { type: 'choose-file', param: 'goal' });
    assert.deepEqual(parseMessage({ type: 'open-doc', runId: 'r1', path: 'docs/architecture.md' }), { type: 'open-doc', runId: 'r1', path: 'docs/architecture.md' });
    assert.deepEqual(parseMessage({ type: 'host', command: 'restart-watch' }), { type: 'host', command: 'restart-watch' });
    // Open document names no path: the shim opens the profile's user_journey document, and only it.
    assert.deepEqual(parseMessage({ type: 'host', command: 'open-journeys-document', path: '/etc/passwd' }), { type: 'host', command: 'open-journeys-document' });
    assert.deepEqual(parseMessage({ type: 'bulk', action: 'abandon', runs: ['r1', 'r2', 'r1'] }), { type: 'bulk', action: 'abandon', runs: ['r1', 'r2'] });
    const refused = [
      { type: 'navigate', route: { screen: 'config' } },
      { type: 'navigate', route: { screen: 'start', workflow: '--json' } },
      { type: 'navigate', route: { screen: 'start', workflow: 'a b' } },
      { type: 'navigate', route: { screen: 'start', values: { issue: '9' } } },
      { type: 'navigate', route: { screen: 'start', workflow: 'develop-issue', values: { issue: 9 } } },
      { type: 'navigate', route: { screen: 'start', workflow: 'develop-issue', values: { '--json': '9' } } },
      { type: 'navigate', route: { screen: 'start', workflow: 'develop-issue', values: ['9'] } },
      { type: 'navigate', route: { screen: 'start', workflow: 'develop-issue', values: { goal: 'x'.repeat(128 * 1024 + 1) } } },
      { type: 'navigate', route: { screen: 'start', workflow: 'develop-issue', values: Object.fromEntries(Array.from({ length: 33 }, (_, i) => [`v${i}`, 'x'])) } },
      { type: 'choose-file' },
      { type: 'choose-file', param: '--json' },
      { type: 'choose-file', param: 7 },
      { type: 'open-doc', runId: '--json', path: 'docs/a.md' },
      { type: 'open-doc', runId: 'r1' },
      { type: 'open-doc', runId: 'r1', path: '' },
      { type: 'host', command: 'exec' },
      { type: 'bulk', action: 'rerun', runs: ['r1'] },
      { type: 'bulk', action: 'stop', runs: [] },
      { type: 'bulk', action: 'stop', runs: ['--json'] },
      { type: 'bulk', action: 'stop', runs: 'r1' },
      { type: 'bulk', action: 'stop', runs: Array.from({ length: 201 }, (_, i) => `r${i}`) },
    ];
    for (const m of refused) {
      assert.throws(() => parseMessage(m), Refusal, JSON.stringify(m).slice(0, 80));
    }
  });

  // Issue 350 (J1.7, J5.7): Settings shows the project's setup view, from
  // `setup --review`, which runs no check, at a check's question or at its
  // top; no other screen has a view, and a question is a check's ID.
  it("reads the setup view inside Settings from setup --review, at a check's question", () => {
    for (const route of [
      { screen: 'settings', view: 'setup' },
      { screen: 'settings', view: 'setup', question: 'ios-ui' },
      { screen: 'settings', view: 'setup', question: 'go.test_2' },
    ]) {
      assert.deepEqual(parseMessage({ type: 'navigate', route }), { type: 'navigate', route });
      assert.deepEqual(toArgv(snapshotRequest(route as Route)), ['setup', '--review', '--json']);
    }
    // Settings without the view stays the settings, whatever else the route holds.
    assert.deepEqual(parseMessage({ type: 'navigate', route: { screen: 'settings', runId: 'r1' } }), { type: 'navigate', route: { screen: 'settings' } });
    for (const bad of [
      { screen: 'home', view: 'setup' },
      { screen: 'run', runId: 'r1', view: 'setup' },
      { screen: 'settings', view: 'doctor' },
      { screen: 'settings', question: 'ios-ui' },
      { screen: 'settings', view: 'setup', question: '--json' },
      { screen: 'settings', view: 'setup', question: 'a b' },
      { screen: 'settings', view: 'setup', question: 7 },
    ]) {
      assert.throws(() => parseMessage({ type: 'navigate', route: bad }), Refusal, JSON.stringify(bad));
    }
  });

  it("reads the journeys from Home, and a journey-builder run's question and graph from its status", () => {
    assert.deepEqual(parseMessage({ type: 'navigate', route: { screen: 'journeys' } }), { type: 'navigate', route: { screen: 'journeys' } });
    const nav = parseMessage({ type: 'navigate', route: { screen: 'journeys', runId: 'r1' } });
    assert.deepEqual(nav, { type: 'navigate', route: { screen: 'journeys', runId: 'r1' } });
    assert.deepEqual(toArgv(snapshotRequest({ screen: 'journeys' })), ['home', '--json']);
    assert.deepEqual(toArgv(snapshotRequest({ screen: 'journeys', runId: 'r1' })), ['status', 'r1', '--graph', '--json']);
  });

  it("reads the Contracts screen from contracts, and an approve-contracts run's gate from its status (J11.1, J11.2)", () => {
    assert.deepEqual(parseMessage({ type: 'navigate', route: { screen: 'contracts' } }), { type: 'navigate', route: { screen: 'contracts' } });
    assert.deepEqual(parseMessage({ type: 'navigate', route: { screen: 'contracts', runId: 'r1' } }), { type: 'navigate', route: { screen: 'contracts', runId: 'r1' } });
    assert.deepEqual(toArgv(snapshotRequest({ screen: 'contracts' })), ['contracts', '--json']);
    assert.deepEqual(toArgv(snapshotRequest({ screen: 'contracts', runId: 'r1' })), ['status', 'r1', '--graph', '--json']);
    // For a run of another project waiting for them (R5-1).
    assert.deepEqual(toArgv(snapshotRequest({ screen: 'contracts', for: 'r1' })), ['contracts', '--for=r1', '--json']);
    // A contract document to open is named by its path alone; the shim checks it against contracts.
    assert.deepEqual(parseMessage({ type: 'open-contract', path: 'docs/adr/ADR-001.md', runId: 'r1' }), { type: 'open-contract', path: 'docs/adr/ADR-001.md' });
    // A secret-scan finding to open is named by its run and place; the shim checks both against the run's review (issue 322).
    assert.deepEqual(parseMessage({ type: 'open-finding', runId: 'r1', place: 'a.yaml:2', path: '/etc/passwd' }), { type: 'open-finding', runId: 'r1', place: 'a.yaml:2' });
    for (const m of [
      { type: 'open-finding', place: 'a.yaml:2' },
      { type: 'open-finding', runId: '--json', place: 'a.yaml:2' },
      { type: 'open-finding', runId: 'r1', place: '' },
      { type: 'open-finding', runId: 'r1', place: 7 },
      { type: 'navigate', route: { screen: 'contracts', runId: '--json' } },
      { type: 'open-contract' },
      { type: 'open-contract', path: '' },
      { type: 'open-contract', path: 7 },
      { type: 'open-contract', path: 'x'.repeat(4097) },
    ]) {
      assert.throws(() => parseMessage(m), Refusal, JSON.stringify(m).slice(0, 80));
    }
  });

  it('opens the project that holds the contracts by its absolute checkout, which the shim checks against contracts (#182)', () => {
    assert.deepEqual(parseMessage({ type: 'open-project', worktree: '/w/design', path: 'x' }), { type: 'open-project', worktree: '/w/design' });
    const start = { screen: 'start', workflow: 'feature-intake', values: { goal: 'Export the summary' } };
    assert.deepEqual(parseMessage({ type: 'open-project', worktree: '/w/design', start }), { type: 'open-project', worktree: '/w/design', start });
    // Its Contracts screen, where the review for a blocked run of this project starts (R4-1).
    const contracts = { screen: 'contracts' };
    assert.deepEqual(parseMessage({ type: 'open-project', worktree: '/w/design', start: contracts }), { type: 'open-project', worktree: '/w/design', start: contracts });
    // For the run whose review opened it, so its main action is that run's review (R5-1).
    const forRun = { screen: 'contracts', for: '20261224-000000-abcdef' };
    assert.deepEqual(parseMessage({ type: 'open-project', worktree: '/w/design', start: forRun }), { type: 'open-project', worktree: '/w/design', start: forRun });
    for (const bad of [
      { screen: 'home' },
      { screen: 'start' },
      { screen: 'contracts', runId: '20261224-000000-abcdef' },
      { screen: 'contracts', runId: '20261224-000000-abcdef', for: '20261224-000000-abcdef' },
      { screen: 'contracts', for: '--json' },
      { screen: 'contracts', for: 7 },
      { screen: 'start', workflow: 'feature-intake', for: '20261224-000000-abcdef' },
      { screen: 'start', workflow: 'Feature intake' }, { screen: 'start', workflow: 'feature-intake', values: { goal: 7 } }, 'start']) {
      assert.throws(() => parseMessage({ type: 'open-project', worktree: '/w/design', start: bad }), Refusal, JSON.stringify(bad));
    }
    for (const m of [{ type: 'open-project' }, { type: 'open-project', worktree: '' }, { type: 'open-project', worktree: 'w/design' }, { type: 'open-project', worktree: 7 }, { type: 'open-project', worktree: '/' + 'x'.repeat(4096) }]) {
      assert.throws(() => parseMessage(m), Refusal, JSON.stringify(m).slice(0, 80));
    }
  });

  it("keeps an action's id, so its outcome can be told apart, and refuses one that isn't a whole number", () => {
    const m = parseMessage({ type: 'action', argv: ['stop', 'r1'], id: 7 });
    assert.equal(m.type === 'action' && m.id, 7);
    const none = parseMessage({ type: 'action', argv: ['stop', 'r1'] });
    assert.equal(none.type === 'action' && none.id, undefined);
    for (const id of [-1, 1.5, '7', null, Number.MAX_SAFE_INTEGER + 1]) {
      assert.throws(() => parseMessage({ type: 'action', argv: ['stop', 'r1'], id }), Refusal, JSON.stringify(id));
    }
  });

  it("keeps the folder a setup workflow's run names, and refuses one on any other action or not an absolute path", () => {
    const m = parseMessage({ type: 'action', argv: ['run', 'onboard-project'], params: {}, id: 3, folder: '/work/site' });
    assert.ok(m.type === 'action' && m.folder === '/work/site' && m.id === 3);
    assert.deepEqual(m.type === 'action' && toArgv(m.request), ['run', 'onboard-project', '--json']);
    for (const bad of [
      { type: 'action', argv: ['stop', 'r1'], folder: '/work/site' },
      { type: 'action', argv: ['run', 'onboard-project'], folder: 'work/site' },
      { type: 'action', argv: ['run', 'onboard-project'], folder: '' },
      { type: 'action', argv: ['run', 'onboard-project'], folder: ['/work/site'] },
    ]) {
      assert.throws(() => parseMessage(bad), Refusal, JSON.stringify(bad));
    }
  });

  it('reads a terminal spec, and refuses a malformed one', () => {
    const t = { name: 'Run r1: s', shellPath: '/bin/prodcaptain', shellArgs: ['resume', 'r1', '--attach'], cwd: '/w', env: { PRODCAPTAIN_HOME: '/h' } };
    assert.deepEqual(terminalSpec({ terminal: t }), t);
    assert.equal(terminalSpec({ id: 'r1' }), undefined);
    assert.throws(() => terminalSpec({ terminal: { ...t, shellArgs: 'resume r1' } }), Refusal);
    assert.throws(() => terminalSpec({ terminal: { ...t, env: { A: 1 } } }), Refusal);
  });
});
