// Test helpers: temporary folders, and an executable that records the argv
// it was started with, so a test sees exactly what reached the binary.
import { chmodSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

/**
 * The time limit of a test that spawns node processes one after another, as
 * each locate (up to three) and each watch restart does. On a loaded machine,
 * as when the profile's checks run together, one spawn can take most of a
 * second, past mocha's 2 s default. A process that hangs still fails the test
 * at this limit.
 */
export const SPAWNING_MS = 15_000;

/** A new temporary folder, removed after the current test file. */
export function tempDir(): string {
  const d = mkdtempSync(join(tmpdir(), 'prodcaptain-vscode-unit-'));
  after(() => rmSync(d, { recursive: true, force: true }));
  return d;
}

/**
 * An executable at <dir>/<name> that answers like `prodcaptain --json` with the
 * argv it received as its result, in the envelope version v, with ask, the
 * PRODCAPTAIN_ASK it ran with (ADR-019). Its result also carries the Home fields
 * the extension checks, as a current prodcaptain's `home --json` does.
 */
export function argvEcho(dir: string, name = 'prodcaptain', v = 1): string {
  return script(
    dir,
    name,
    `process.stdout.write(JSON.stringify({ v: ${v}, result: { argv: process.argv.slice(2), ask: process.env.PRODCAPTAIN_ASK ?? null, version: 'test', journeys: { list: [] }, design_backlog: {}, sidebar: { groups: [] }, runs: { waiting: [], in_progress: [] }, waiting: 0 } }) + '\\n');`,
  );
}

/** An executable at <dir>/<name> that answers version, and home with result, as a prodcaptain of another Home shape. */
export function homeShape(dir: string, name: string, result: unknown): string {
  const answers = { version: { v: 1, result: { version: 'test' } }, home: { v: 1, result }, other: { v: 1, result: {} } };
  return script(dir, name, `const a = ${JSON.stringify(answers)};\nconsole.log(JSON.stringify(a[process.argv[2]] ?? a.other));`);
}

/** An executable at <dir>/<name> that answers version, and every other command with error. */
export function onlyVersion(dir: string, name: string, error: { kind: string; message: string }): string {
  const answers = { version: { v: 1, result: { version: 'test' } }, other: { v: 1, error } };
  return script(dir, name, `const a = ${JSON.stringify(answers)};\nconsole.log(JSON.stringify(process.argv[2] === 'version' ? a.version : a.other));`);
}

function script(dir: string, name: string, body: string): string {
  const p = join(dir, name);
  writeFileSync(p, `#!${process.execPath}\n${body}\n`);
  chmodSync(p, 0o755);
  return p;
}
