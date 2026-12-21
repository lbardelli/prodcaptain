// The extension's integration tests (@vscode/test-cli): VS Code runs them
// with the extension loaded, against a real prodcaptain binary built from this
// checkout, with its own ProdCaptain home and an empty workspace.
import { defineConfig } from '@vscode/test-cli';
import { execFileSync } from 'node:child_process';
import { mkdirSync, mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { delimiter, dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const root = mkdtempSync(join(tmpdir(), 'prodcaptain-vscode-test-'));
const bin = join(root, 'bin');
const home = join(root, 'home');
const workspace = join(root, 'workspace');
for (const d of [bin, home, workspace]) {
  mkdirSync(d, { recursive: true });
}
execFileSync('go', ['build', '-o', join(bin, 'prodcaptain'), './cmd/prodcaptain'], { cwd: resolve(here, '..'), stdio: 'inherit' });

export default defineConfig({
  files: 'out/test/integration/**/*.test.js',
  version: '1.100.0',
  workspaceFolder: workspace,
  env: {
    PRODCAPTAIN_HOME: home,
    PRODCAPTAIN_TEST_BINARY: join(bin, 'prodcaptain'),
    // The binary is found on PATH, as an installed one would be. PATH holds
    // only it and the system folders, and the agent CLIs are /usr/bin/false,
    // so a sign-in terminal a test opens can't start a real sign-in.
    PATH: [bin, '/usr/bin', '/bin', '/usr/sbin', '/sbin'].join(delimiter),
    PRODCAPTAIN_CLAUDE: '/usr/bin/false',
    PRODCAPTAIN_CODEX: '/usr/bin/false',
  },
  mocha: { ui: 'bdd', timeout: 120000 },
});
