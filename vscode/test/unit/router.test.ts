// Webview messages are checked against the command table before anything
// runs, and a terminal spec must have the shape Go gives it.
import * as assert from 'node:assert/strict';
import { Refusal, toArgv } from '../../src/commandTable';
import { parseMessage, snapshotRequest, terminalSpec } from '../../src/router';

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
    const pick = parseMessage({ type: 'pick', kind: 'issues' });
    assert.deepEqual(pick.type === 'pick' && toArgv(pick.request), ['pick', 'issues', '--json']);
    assert.deepEqual(toArgv(snapshotRequest({ screen: 'run', runId: 'r1' })), ['status', 'r1', '--graph', '--json']);
    assert.deepEqual(toArgv(snapshotRequest({ screen: 'home' })), ['home', '--json']);
    assert.deepEqual(toArgv(snapshotRequest({ screen: 'config' })), ['config', 'get', '--json']);
  });

  it("reads the journeys from Home, and a journey-builder run's question and graph from its status", () => {
    assert.deepEqual(parseMessage({ type: 'navigate', route: { screen: 'journeys' } }), { type: 'navigate', route: { screen: 'journeys' } });
    const nav = parseMessage({ type: 'navigate', route: { screen: 'journeys', runId: 'r1' } });
    assert.deepEqual(nav, { type: 'navigate', route: { screen: 'journeys', runId: 'r1' } });
    assert.deepEqual(toArgv(snapshotRequest({ screen: 'journeys' })), ['home', '--json']);
    assert.deepEqual(toArgv(snapshotRequest({ screen: 'journeys', runId: 'r1' })), ['status', 'r1', '--graph', '--json']);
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

  it('reads a terminal spec, and refuses a malformed one', () => {
    const t = { name: 'Run r1: s', shellPath: '/bin/prodcaptain', shellArgs: ['resume', 'r1', '--attach'], cwd: '/w', env: { PRODCAPTAIN_HOME: '/h' } };
    assert.deepEqual(terminalSpec({ terminal: t }), t);
    assert.equal(terminalSpec({ id: 'r1' }), undefined);
    assert.throws(() => terminalSpec({ terminal: { ...t, shellArgs: 'resume r1' } }), Refusal);
    assert.throws(() => terminalSpec({ terminal: { ...t, env: { A: 1 } } }), Refusal);
  });
});
