// The extension's integration tests (@vscode/test-cli): VS Code runs them
// with the extension loaded, against a real prodcaptain binary built from this
// checkout, with its own ProdCaptain home and a workspace that is a project's
// checkout. A stub stands in for Claude Code, so a run goes end to end
// without an agent. The tests click the real webview through VS Code's
// debugging port, on this Mac only.
import { defineConfig } from '@vscode/test-cli';
import { execFileSync, spawnSync } from 'node:child_process';
import { chmodSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:net';
import { tmpdir } from 'node:os';
import { delimiter, dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
// The real path, as git names a checkout.
const root = realpathSync(mkdtempSync(join(tmpdir(), 'prodcaptain-vscode-test-')));
const bin = join(root, 'bin');
const home = join(root, 'home');
const workspace = join(root, 'workspace');
const work = join(root, 'claude');
for (const d of [bin, join(home, 'projects'), join(home, 'state'), workspace, work]) {
  mkdirSync(d, { recursive: true });
}
// Inside a check's own sandbox the seatbelt can't nest, so an editing run's
// preflight would refuse: there the tests build the same command with its
// sandbox self-test stood in for (ADR-014, Nesting).
const nests = spawnSync('/usr/bin/sandbox-exec', ['-p', '(version 1)(allow default)', '/usr/bin/true']).status === 0;
const command = nests ? './cmd/prodcaptain' : './vscode/test/integration/prodcaptain';
execFileSync('go', ['build', '-o', join(bin, 'prodcaptain'), command], { cwd: resolve(here, '..'), stdio: 'inherit' });

const claude = join(bin, 'claude-stub');
writeFileSync(claude, `#!${process.execPath}\nconst WORK = ${JSON.stringify(work)};\n${readFileSync(join(here, 'test', 'integration', 'claude.cjs'), 'utf8')}`);
chmodSync(claude, 0o755);

// A prodcaptain from before the commands the extension reads: it answers
// version, and any other command as the real one answers an unknown command.
const oldBinary = join(bin, 'prodcaptain-old');
const { stdout: unknown } = spawnSync(join(bin, 'prodcaptain'), ['no-such-command', '--json'], { encoding: 'utf8' });
const oldVersion = JSON.stringify({ v: 1, result: { version: 'old' } });
writeFileSync(oldBinary, `#!${process.execPath}\nprocess.stdout.write(process.argv[2] === 'version' ? ${JSON.stringify(oldVersion)} : ${JSON.stringify(unknown)});\n`);
chmodSync(oldBinary, 0o755);

// A prodcaptain whose Home has the base revision's shape, without the fields
// Home's Design and Backlog part and the journeys' citations added, and
// fails while the file homeFails exists, as on an invalid profile. Every
// other command is the real binary's.
const flakyHome = join(bin, 'prodcaptain-flaky-home');
const homeFails = join(root, 'home-fails');
writeFileSync(
  flakyHome,
  `#!${process.execPath}
const { spawnSync } = require('node:child_process');
const { existsSync } = require('node:fs');
const real = ${JSON.stringify(join(bin, 'prodcaptain'))};
const args = process.argv.slice(2);
if (args[0] !== 'home') {
  process.exitCode = spawnSync(real, args, { stdio: 'inherit' }).status ?? 1;
} else if (existsSync(${JSON.stringify(homeFails)})) {
  console.log(JSON.stringify({ v: 1, error: { kind: 'invalid_input', message: 'the project profile is invalid' } }));
  process.exitCode = 1;
} else {
  const out = spawnSync(real, args, { encoding: 'utf8' });
  const env = JSON.parse(out.stdout);
  delete env.result.design_backlog;
  for (const j of env.result.journeys?.list ?? []) delete j.cited_by;
  process.stdout.write(JSON.stringify(env) + '\\n');
  process.exitCode = out.status ?? 1;
}
`,
);
chmodSync(flakyHome, 0o755);

writeFileSync(join(workspace, 'notes.md'), 'notes\n');
const git = (...args) => execFileSync('git', ['-c', 'user.name=t', '-c', 'user.email=t@example.invalid', ...args], { cwd: workspace });
git('init', '-q');
git('add', '-A');
git('commit', '-q', '-m', 'first');
const checks = [{ id: 'true', command: '/usr/bin/true', timeout_s: 10, required: true }];
const profile = { version: 1, id: 'demo', worktree: workspace, lifecycle: 'inception', context: { docs: [] }, checks };
writeFileSync(join(home, 'projects', 'demo.json'), JSON.stringify(profile));
// The newest releases, as found now, so no run start asks a vendor.
const found = { version: '0.0.1', checked_at: new Date().toISOString() };
writeFileSync(join(home, 'state', 'cli-releases.json'), JSON.stringify({ releases: { claude: found, codex: found } }));

/** A port that is free now. */
const port = await new Promise((done) => {
  const s = createServer().listen(0, '127.0.0.1', () => {
    const { port } = s.address();
    s.close(() => done(port));
  });
});

export default defineConfig({
  files: 'out/test/integration/**/*.test.js',
  version: '1.100.0',
  workspaceFolder: workspace,
  // VS Code on macOS takes PATH and the rest from a login shell, where
  // ~/.local/bin, with an installed prodcaptain, can come first: the test host
  // keeps the env below instead.
  launchArgs: [`--remote-debugging-port=${port}`, '--force-disable-user-env'],
  env: {
    PRODCAPTAIN_HOME: home,
    PRODCAPTAIN_TEST_BINARY: join(bin, 'prodcaptain'),
    PRODCAPTAIN_TEST_OLD_BINARY: oldBinary,
    PRODCAPTAIN_TEST_FLAKY_HOME_BINARY: flakyHome,
    PRODCAPTAIN_TEST_HOME_FAILS: homeFails,
    PRODCAPTAIN_TEST_CLAUDE: work,
    PRODCAPTAIN_TEST_DEBUG_PORT: String(port),
    // The binary is found on PATH, as an installed one would be. PATH holds
    // only it and the system folders, and the agent CLIs are stubs, so a
    // sign-in terminal a test opens can't start a real sign-in.
    PATH: [bin, '/usr/bin', '/bin', '/usr/sbin', '/sbin'].join(delimiter),
    PRODCAPTAIN_CLAUDE: claude,
    PRODCAPTAIN_CODEX: '/usr/bin/false',
  },
  mocha: { ui: 'bdd', timeout: 120000 },
});
