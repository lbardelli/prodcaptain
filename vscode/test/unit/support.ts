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
  const p = join(dir, name);
  writeFileSync(
    p,
    `#!${process.execPath}\nprocess.stdout.write(JSON.stringify({ v: ${v}, result: { argv: process.argv.slice(2), version: 'test' } }) + '\\n');\n`,
  );
  chmodSync(p, 0o755);
  return p;
}
