// Runs one prodcaptain command and reads its JSON envelope (ADR-006). It spawns
// the binary itself with an argv the command table built: never a shell, so
// no value is ever parsed by one.
import { spawn } from 'node:child_process';
import { Request, toArgv } from './commandTable';

/** The variable that tells a command it runs for the extension, and its value: runs ask in the box (ADR-019). */
export const ASK_ENV = 'PRODCAPTAIN_ASK';
export const ASK_IN_BOX = 'box';

/** The envelope version this extension reads. */
export const ENVELOPE_VERSION = 1;

export interface EnvelopeError {
  kind: string;
  message: string;
  next?: string;
  detail?: unknown;
}

/** The one JSON document a command prints under --json. */
export interface Envelope {
  v: number;
  run_id?: string;
  result?: unknown;
  error?: EnvelopeError;
}

/** What a process printed and how it ended. */
export interface Output {
  code: number | null;
  signal: NodeJS.Signals | null;
  stdout: string;
  stderr: string;
}

/** Where and how commands run. */
export interface RunnerOptions {
  binary: string;
  cwd: () => string;
  env?: NodeJS.ProcessEnv;
}

/** A command that answered with no envelope this extension can read. */
export class CommandFailure extends Error {
  constructor(message: string, readonly output?: Output) {
    super(message);
    this.name = 'CommandFailure';
  }
}

/** Spawns binary with argv, without a shell, and collects what it prints. */
export function execFile(binary: string, argv: readonly string[], cwd: string, env?: NodeJS.ProcessEnv): Promise<Output> {
  return new Promise((resolve, reject) => {
    const child = spawn(binary, [...argv], { cwd, env: env ?? process.env, shell: false, stdio: ['ignore', 'pipe', 'pipe'] });
    const out: Buffer[] = [];
    const err: Buffer[] = [];
    child.stdout.on('data', (b: Buffer) => out.push(b));
    child.stderr.on('data', (b: Buffer) => err.push(b));
    child.on('error', reject);
    child.on('close', (code, signal) => {
      resolve({ code, signal, stdout: Buffer.concat(out).toString('utf8'), stderr: Buffer.concat(err).toString('utf8') });
    });
  });
}

/** The envelope stdout holds; a failure when it holds none of this version. */
export function parseEnvelope(o: Output): Envelope {
  let doc: unknown;
  try {
    doc = JSON.parse(o.stdout);
  } catch {
    const why = o.stderr.trim() || o.stdout.trim() || `exit ${o.code ?? o.signal}`;
    throw new CommandFailure(`prodcaptain printed no JSON envelope: ${why}`, o);
  }
  if (typeof doc !== 'object' || doc === null || Array.isArray(doc)) {
    throw new CommandFailure('prodcaptain printed JSON that is not an envelope', o);
  }
  const env = doc as Envelope;
  if (env.v !== ENVELOPE_VERSION) {
    throw new CommandFailure(`prodcaptain answered in envelope version ${String(env.v)}; this extension reads version ${ENVELOPE_VERSION}`, o);
  }
  return env;
}

export class Runner {
  constructor(private readonly opts: RunnerOptions) {}

  get binary(): string {
    return this.opts.binary;
  }

  /**
   * Runs a request of the command table, in cwd or else the runner's folder,
   * and returns its envelope, error or not. Every command is told it runs for
   * the extension: a run it starts or resumes asks its questions in the
   * Run screen's box, never in a terminal (ADR-019).
   */
  async run(r: Request, cwd?: string): Promise<Envelope> {
    const env = { ...(this.opts.env ?? process.env), [ASK_ENV]: ASK_IN_BOX };
    return parseEnvelope(await execFile(this.opts.binary, toArgv(r), cwd ?? this.opts.cwd(), env));
  }
}
