// Finds the prodcaptain binary and checks that it speaks this extension's
// envelope and has the commands it reads: the prodcaptain.path setting, then
// PATH, then ~/.local/bin.
import { accessSync, constants, statSync } from 'node:fs';
import { homedir } from 'node:os';
import { delimiter, isAbsolute, join } from 'node:path';
import { request, toArgv } from './commandTable';
import { CommandFailure, ENVELOPE_VERSION, execFile, parseEnvelope, Runner } from './runner';

export type Located =
  | { status: 'ok'; binary: string; version: string }
  | { status: 'missing'; message: string }
  | { status: 'mismatch'; binary: string; message: string };

function isExecutable(p: string): boolean {
  try {
    if (!statSync(p).isFile()) {
      return false;
    }
    accessSync(p, constants.X_OK);
    return true;
  } catch {
    return false;
  }
}

/** Expands a leading ~ to home. */
function expandHome(p: string, home: string): string {
  return p === '~' ? home : p.startsWith('~/') ? join(home, p.slice(2)) : p;
}

/**
 * The binary to run: the setting when it is set, else the first prodcaptain on
 * PATH, else ~/.local/bin/prodcaptain. A setting that names no executable is
 * reported, never passed over for another binary.
 */
export function find(setting: string | undefined, pathEnv: string | undefined, home: string = homedir()): { binary?: string; problem?: string } {
  const set = setting?.trim();
  if (set) {
    const p = expandHome(set, home);
    if (!isAbsolute(p)) {
      return { problem: `the prodcaptain.path setting is "${set}": it must be an absolute path` };
    }
    return isExecutable(p) ? { binary: p } : { problem: `the prodcaptain.path setting names ${p}, which is not an executable file` };
  }
  for (const dir of (pathEnv ?? '').split(delimiter)) {
    if (dir && isAbsolute(dir)) {
      const p = join(dir, 'prodcaptain');
      if (isExecutable(p)) {
        return { binary: p };
      }
    }
  }
  const local = join(home, '.local', 'bin', 'prodcaptain');
  if (isExecutable(local)) {
    return { binary: local };
  }
  return { problem: 'no prodcaptain binary on PATH or in ~/.local/bin, and the prodcaptain.path setting is empty' };
}

/**
 * Whether the binary has no watch command: it answers an unknown command
 * with invalid_input and its usage text. watch is the newest command the
 * extension reads, so a binary that has it has the others too. A watch whose
 * stdin is closed, as here, only starts and ends; how it fails otherwise is
 * not a mismatch.
 */
async function lacksWatch(binary: string, cwd: string): Promise<boolean> {
  const out = await execFile(binary, toArgv(request('watch')), cwd);
  try {
    const { error } = parseEnvelope(out);
    return error?.kind === 'invalid_input' && error.message.startsWith('usage:');
  } catch {
    return false; // no single envelope: it ran
  }
}

/** What the shim says of a prodcaptain older than this extension: the fix is the same wherever it is found. */
export function tooOld(binary: string, version: string): string {
  return `${binary} (${version}) is older than this extension and lacks commands it needs. Rebuild or update prodcaptain, then choose Find Again, or run "ProdCaptain: Find the prodcaptain Binary Again"`;
}

/**
 * Whether a successful Home result lacks a field the webview reads: a
 * prodcaptain from before Home's Design and Backlog part, the journeys'
 * citations, the design system's run groups (ADR-017) or the Journeys
 * screen's drawing and step details (J9.6) answers `home --json` without
 * them.
 */
export function homeLacksFields(result: unknown): boolean {
  const home = (result ?? {}) as {
    design_backlog?: unknown;
    journeys?: { list?: { cited_by?: unknown; graph?: unknown; steps?: unknown }[] };
    sidebar?: { groups?: unknown };
    runs?: unknown;
    waiting?: unknown;
  };
  const list = Array.isArray(home.journeys?.list) ? home.journeys.list : [];
  return (
    typeof home.design_backlog !== 'object' ||
    home.design_backlog === null ||
    list.some((j) => !Array.isArray(j?.cited_by) || !isObject(j?.graph) || !stepsCited(j?.steps)) ||
    !Array.isArray(home.sidebar?.groups) ||
    typeof home.runs !== 'object' ||
    home.runs === null ||
    typeof home.waiting !== 'number'
  );
}

/**
 * Whether a successful Settings read lacks a field Settings reads: a
 * prodcaptain from before #81 answers `config get` with no Local CI notice,
 * so Settings would turn Local CI on without it.
 */
export function configLacksFields(result: unknown): boolean {
  const notice = ((result ?? {}) as { local_ci_notice?: unknown }).local_ci_notice;
  return typeof notice !== 'string' || notice.length === 0;
}

function isObject(v: unknown): boolean {
  return typeof v === 'object' && v !== null && !Array.isArray(v);
}

/** Whether every step of a journey is an object with its own citations. */
function stepsCited(steps: unknown): boolean {
  return Array.isArray(steps) && steps.every((s) => isObject(s) && Array.isArray((s as { cited_by?: unknown }).cited_by));
}

/**
 * Whether the binary's Home lacks a field the webview reads. A Home that
 * fails, or gives no single envelope, is not a mismatch here: the shim checks
 * each Home it reads later as well, once that Home succeeds.
 */
async function lacksHomeFields(binary: string, cwd: string): Promise<boolean> {
  const out = await execFile(binary, toArgv(request('home')), cwd);
  let result: unknown;
  try {
    const env = parseEnvelope(out);
    if (env.error) {
      return false;
    }
    result = env.result;
  } catch {
    return false;
  }
  return homeLacksFields(result);
}

/**
 * Finds the binary and checks it with `prodcaptain version --json`, and that it
 * is not one from before the commands and the Home fields the extension
 * reads: the envelope version is the same in both.
 */
export async function locate(setting: string | undefined, pathEnv: string | undefined, cwd: string, home: string = homedir()): Promise<Located> {
  const f = find(setting, pathEnv, home);
  if (!f.binary) {
    return { status: 'missing', message: f.problem ?? 'no prodcaptain binary' };
  }
  try {
    const env = await new Runner({ binary: f.binary, cwd: () => cwd }).run(request('version'));
    const version = (env.result as { version?: unknown } | undefined)?.version;
    if (env.error || typeof version !== 'string' || version === '') {
      return { status: 'mismatch', binary: f.binary, message: `${f.binary} version --json reported no version${env.error ? `: ${env.error.message}` : ''}` };
    }
    if ((await lacksWatch(f.binary, cwd)) || (await lacksHomeFields(f.binary, cwd))) {
      return { status: 'mismatch', binary: f.binary, message: tooOld(f.binary, version) };
    }
    return { status: 'ok', binary: f.binary, version };
  } catch (e) {
    const why = e instanceof CommandFailure ? e.message : `it could not be run: ${(e as Error).message}`;
    return { status: 'mismatch', binary: f.binary, message: `${f.binary} is not a prodcaptain this extension can use (envelope version ${ENVELOPE_VERSION}): ${why}` };
  }
}
