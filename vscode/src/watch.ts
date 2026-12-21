// Keeps one `prodcaptain watch --json` running for the window (ADR-006). watch
// exits when its stdin closes, so the shim holds stdin open and closes it to
// stop it. When it exits on its own, the shim restarts it, at most 3 times in
// 3 minutes; after that it gives up and the extension shows a fix action.
import { ChildProcessWithoutNullStreams, spawn } from 'node:child_process';
import { createInterface } from 'node:readline';

export const MAX_RESTARTS = 3;
export const RESTART_WINDOW_MS = 3 * 60 * 1000;

/** One line watch writes: {"v":1,"type":…}, or its final error envelope. */
export interface WatchLine {
  v: number;
  type?: string;
  run_id?: string;
  event?: unknown;
  error?: { kind: string; message: string };
}

export interface WatchOptions {
  binary: string;
  /** The arguments after the binary, from the command table. */
  argv: readonly string[];
  cwd: () => string;
  env?: NodeJS.ProcessEnv;
  onLine: (line: WatchLine) => void;
  /** Called once when watch exited too often; restartNow starts it again. */
  onGiveUp: (reason: string) => void;
  onLog?: (message: string) => void;
  /**
   * Called each time a watch process starts: the first, each restart and
   * restartNow. watch reports only changes after it has noted what is there,
   * which its first line, a runs_changed, says; the caller reads the current
   * state here and again on that line.
   */
  onSpawn?: () => void;
  /** The clock, in milliseconds; Date.now by default. */
  now?: () => number;
}

export class WatchSupervisor {
  private child: ChildProcessWithoutNullStreams | undefined;
  private restarts: number[] = [];
  private stopped = false;
  private gaveUp = false;
  private lastStderr = '';

  constructor(private readonly opts: WatchOptions) {}

  /** The running watch's process ID, if one is running. */
  get pid(): number | undefined {
    return this.child?.pid;
  }

  get givenUp(): boolean {
    return this.gaveUp;
  }

  /** The restarts that count against the limit now. */
  get recentRestarts(): number {
    this.prune();
    return this.restarts.length;
  }

  start(): void {
    this.stopped = false;
    this.gaveUp = false;
    this.spawn();
  }

  /** The fix action: forgets earlier restarts and starts watch again. */
  restartNow(): void {
    this.restarts = [];
    this.stopChild();
    this.start();
  }

  /** Stops watch by closing its stdin, and stops restarting it. */
  dispose(): void {
    this.stopped = true;
    this.stopChild();
  }

  private now(): number {
    return (this.opts.now ?? Date.now)();
  }

  private prune(): void {
    const since = this.now() - RESTART_WINDOW_MS;
    this.restarts = this.restarts.filter((t) => t > since);
  }

  private stopChild(): void {
    const c = this.child;
    this.child = undefined;
    if (c) {
      c.stdin.end();
      // watch exits when stdin closes; a watch that doesn't is killed.
      const timer = setTimeout(() => c.kill(), 2000);
      c.once('exit', () => clearTimeout(timer));
    }
  }

  private spawn(): void {
    const c = spawn(this.opts.binary, [...this.opts.argv], {
      cwd: this.opts.cwd(),
      env: this.opts.env ?? process.env,
      shell: false,
      stdio: ['pipe', 'pipe', 'pipe'],
    });
    this.child = c;
    this.lastStderr = '';
    c.stderr.on('data', (b: Buffer) => {
      this.lastStderr = (this.lastStderr + b.toString('utf8')).slice(-2000);
    });
    // Writing to the stdin of a watch that has exited is not an error here.
    c.stdin.on('error', () => undefined);
    createInterface({ input: c.stdout }).on('line', (text) => {
      let line: WatchLine;
      try {
        line = JSON.parse(text) as WatchLine;
      } catch {
        this.opts.onLog?.(`watch wrote a line that is not JSON: ${text}`);
        return;
      }
      if (line.error) {
        this.opts.onLog?.(`watch failed: ${line.error.message} (${line.error.kind})`);
      }
      this.opts.onLine(line);
    });
    let ended = false;
    const end = (why: string) => {
      if (ended) {
        return;
      }
      ended = true;
      if (this.child === c) {
        this.child = undefined;
      }
      this.exited(c, why);
    };
    c.on('error', (e) => end(`it could not start: ${e.message}`));
    c.on('exit', (code, signal) => end(`it exited with ${signal ?? `status ${code}`}`));
    this.opts.onSpawn?.();
  }

  private exited(c: ChildProcessWithoutNullStreams, why: string): void {
    if (this.stopped || this.child !== undefined) {
      // Stopped on purpose, or already replaced by a restart.
      return;
    }
    const reason = this.lastStderr.trim() ? `${why}: ${this.lastStderr.trim()}` : why;
    this.opts.onLog?.(`watch (pid ${c.pid ?? '?'}) ended: ${reason}`);
    this.prune();
    if (this.restarts.length >= MAX_RESTARTS) {
      this.gaveUp = true;
      this.opts.onGiveUp(`live updates stopped: watch ended ${MAX_RESTARTS + 1} times in 3 minutes; last, ${reason}`);
      return;
    }
    this.restarts.push(this.now());
    this.spawn();
  }
}
