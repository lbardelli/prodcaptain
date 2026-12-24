// The runner spawns the binary without a shell, with the table's argv, so
// free text reaches the binary as the value it is.
import * as assert from 'node:assert/strict';
import { match, request } from '../../src/commandTable';
import { ASK_IN_BOX, CommandFailure, parseEnvelope, Runner } from '../../src/runner';
import { argvEcho, tempDir } from './support';

describe('runner', () => {
  const dir = tempDir();

  it('passes free text starting with -- to the binary as one value', async () => {
    const r = new Runner({ binary: argvEcho(dir), cwd: () => dir });
    const cases: [ReturnType<typeof match>, string[]][] = [
      [request('resume-from', { run: 'r1', node: '--json' }), ['resume', 'r1', '--from=--json', '--json']],
      [match(['run', 'w'], { note: '--wait; $(touch x) `id`', empty: '' }), ['run', 'w', 'note=--wait; $(touch x) `id`', 'empty=', '--json']],
    ];
    for (const [req, want] of cases) {
      const env = await r.run(req);
      assert.deepEqual((env.result as { argv: string[] }).argv, want);
    }
  });

  // ADR-019: every command the extension runs is told so, and a run it starts
  // or resumes asks its questions in the box, whatever environment the
  // runner was given.
  it('tells every command it runs for the extension, which asks in the box', async () => {
    for (const env of [undefined, { ...process.env, PRODCAPTAIN_ASK: 'terminal' }]) {
      const r = new Runner({ binary: argvEcho(dir), cwd: () => dir, env });
      const answer = await r.run(request('resume', { run: 'r1' }));
      assert.equal((answer.result as { ask: string | null }).ask, ASK_IN_BOX);
    }
  });

  it('refuses an envelope of another version, and output that is no envelope', () => {
    assert.throws(() => parseEnvelope({ code: 0, signal: null, stdout: '{"v":2,"result":{}}', stderr: '' }), CommandFailure);
    assert.throws(() => parseEnvelope({ code: 1, signal: null, stdout: '', stderr: 'boom' }), /boom/);
    assert.throws(() => parseEnvelope({ code: 0, signal: null, stdout: '[1]', stderr: '' }), CommandFailure);
    const err = parseEnvelope({ code: 1, signal: null, stdout: '{"v":1,"error":{"kind":"run_not_found","message":"no run"}}', stderr: '' });
    assert.equal(err.error?.kind, 'run_not_found');
  });
});
