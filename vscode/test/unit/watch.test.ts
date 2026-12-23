// watch is kept running: restarted when it exits, at most 3 times in 3
// minutes, then given up on; and stopped by closing its stdin. The children
// are real processes; only the clock is the test's.
import * as assert from 'node:assert/strict';
import { MAX_RESTARTS, RESTART_WINDOW_MS, WatchLine, WatchSupervisor } from '../../src/watch';
import { SPAWNING_MS } from './support';

/** A watch stand-in: node running code, which reads stdin like watch does. */
function supervisor(code: string, now: () => number, events: { lines: WatchLine[]; logs: string[]; gaveUp: string[]; spawns?: number }): WatchSupervisor {
  return new WatchSupervisor({
    binary: process.execPath,
    argv: ['-e', code],
    cwd: () => process.cwd(),
    now,
    onLine: (l) => events.lines.push(l),
    onGiveUp: (r) => events.gaveUp.push(r),
    onLog: (m) => events.logs.push(m),
    onSpawn: () => {
      events.spawns = (events.spawns ?? 0) + 1;
    },
  });
}

/** Waits until cond holds, polling, for at most ms. */
async function until(cond: () => boolean, ms = 10000): Promise<void> {
  const end = Date.now() + ms;
  while (!cond()) {
    if (Date.now() > end) {
      throw new Error('timed out');
    }
    await new Promise((r) => setTimeout(r, 20));
  }
}

const crashes = "process.stdout.write(JSON.stringify({v:1,type:'runs_changed'})+'\\n'); process.exit(3)";
const waitsForStdin = "process.stdout.write(JSON.stringify({v:1,type:'config_changed'})+'\\n'); process.stdin.resume(); process.stdin.on('end', () => process.exit(0))";

describe('watch supervisor', () => {
  it('restarts watch at most 3 times in 3 minutes, then gives up once, reporting each start', async () => {
    const ev = { lines: [] as WatchLine[], logs: [] as string[], gaveUp: [] as string[], spawns: 0 };
    const w = supervisor(crashes, () => 1000, ev);
    w.start();
    await until(() => ev.gaveUp.length === 1);
    // The first run and its 3 restarts each wrote their line, and no more ran.
    await until(() => ev.lines.length === MAX_RESTARTS + 1);
    assert.equal(ev.gaveUp.length, 1);
    assert.equal(w.pid, undefined);
    assert.match(ev.gaveUp[0], /4 times in 3 minutes/);
    // The first start and each automatic restart were reported.
    assert.equal(ev.spawns, MAX_RESTARTS + 1);
    // The fix action starts it again, with a fresh allowance.
    w.restartNow();
    await until(() => ev.gaveUp.length === 2);
    await until(() => ev.lines.length === 2 * (MAX_RESTARTS + 1));
    // restartNow's start and its own restarts were reported too.
    assert.equal(ev.spawns, 2 * (MAX_RESTARTS + 1));
    w.dispose();
  }).timeout(SPAWNING_MS);

  it('keeps restarting when the exits are more than 3 minutes apart', async () => {
    let clock = 0;
    const ev = { lines: [] as WatchLine[], logs: [] as string[], gaveUp: [] as string[] };
    // Each look at the clock is a minute and a half later, so by the next
    // exit every earlier restart is out of the 3-minute window.
    const w = supervisor(crashes, () => (clock += RESTART_WINDOW_MS / 2), ev);
    w.start();
    await until(() => ev.lines.length >= 8);
    w.dispose();
    assert.equal(ev.gaveUp.length, 0);
  }).timeout(SPAWNING_MS);

  it('stops watch by closing its stdin, and does not restart it', async () => {
    const ev = { lines: [] as WatchLine[], logs: [] as string[], gaveUp: [] as string[] };
    const w = supervisor(waitsForStdin, () => 0, ev);
    w.start();
    await until(() => ev.lines.length === 1);
    assert.deepEqual(ev.lines[0], { v: 1, type: 'config_changed' });
    const pid = w.pid;
    assert.ok(pid);
    w.dispose();
    await until(() => !alive(pid));
    assert.equal(w.pid, undefined);
    assert.equal(ev.gaveUp.length, 0);
    assert.ok(!ev.logs.some((l) => l.includes('ended')), ev.logs.join('\n'));
  });
});

function alive(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
}
