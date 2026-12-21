// Test helpers: temporary folders, and an executable that records the argv
// it was started with, so a test sees exactly what reached the binary.
import { chmodSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

/** A new temporary folder, removed after the current test file. */
export function tempDir(): string {
  const d = mkdtempSync(join(tmpdir(), 'prodcaptain-vscode-unit-'));
  after(() => rmSync(d, { recursive: true, force: true }));
  return d;
}

/**
 * An executable at <dir>/<name> that answers like `prodcaptain --json` with the
 * argv it received as its result, in the envelope version v.
 */
export function argvEcho(dir: string, name = 'prodcaptain', v = 1): string {
  return script(dir, name, `process.stdout.write(JSON.stringify({ v: ${v}, result: { argv: process.argv.slice(2), version: 'test' } }) + '\\n');`);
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
