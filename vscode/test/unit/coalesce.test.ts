// A refresh asked for while one runs is never lost, however late it comes.
import * as assert from 'node:assert/strict';
import { coalesce } from '../../src/coalesce';

describe('coalesce', () => {
  it('runs again for a call made at any point while or just after a run ends', async () => {
    // Each offset is a number of microtask turns after the first run's work
    // finishes; one of them lands between the run's last check and its end.
    for (let turns = 0; turns < 12; turns++) {
      let release!: () => void;
      const gate = new Promise<void>((r) => (release = r));
      let runs = 0;
      const go = coalesce(async () => {
        runs++;
        if (runs === 1) {
          await gate;
        }
      });
      const first = go();
      release();
      for (let i = 0; i < turns; i++) {
        await Promise.resolve();
      }
      await go();
      await first;
      assert.equal(runs, 2, `a call ${turns} turns after the run's work was lost`);
    }
  });

  it('runs once more, not once per call, for calls made while it runs', async () => {
    let release!: () => void;
    const gate = new Promise<void>((r) => (release = r));
    let runs = 0;
    const go = coalesce(async () => {
      runs++;
      if (runs === 1) {
        await gate;
      }
    });
    const calls = [go(), go(), go(), go()];
    release();
    await Promise.all(calls);
    assert.equal(runs, 2);
  });
});
