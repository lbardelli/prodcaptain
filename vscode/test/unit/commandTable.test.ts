// The command table holds only CLI commands (ADR-006), and builds argv so
// that free text is always a value.
import * as assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { COMMANDS, match, Refusal, request, toArgv } from '../../src/commandTable';

// The repository root, from out/test/unit.
const repo = join(__dirname, '..', '..', '..', '..');

/** The Go dispatcher's command table: each command and its subcommands. */
function cliCommands(): Map<string, string[] | null> {
  const src = readFileSync(join(repo, 'internal', 'app', 'commands.go'), 'utf8');
  const body = /var commands = map\[string\]\[\]string\{([\s\S]*?)\n\}/.exec(src);
  assert.ok(body, 'internal/app/commands.go has no commands table');
  const out = new Map<string, string[] | null>();
  for (const m of body[1].matchAll(/^\s*"([^"]+)":\s*(nil|\{([^}]*)\}),/gm)) {
    out.set(m[1], m[2] === 'nil' ? null : [...m[3].matchAll(/"([^"]+)"/g)].map((s) => s[1]));
  }
  assert.ok(out.size > 10, `read only ${out.size} commands from commands.go`);
  return out;
}

/** The CLI's usage text, which names every flag a command takes. */
function cliUsage(): string {
  const src = readFileSync(join(repo, 'internal', 'app', 'app.go'), 'utf8');
  const m = /const usage = `([\s\S]*?)`/.exec(src);
  assert.ok(m, 'internal/app/app.go has no usage');
  return m[1];
}

describe('command table', () => {
  it('holds only CLI commands, subcommands and flags', () => {
    const cli = cliCommands();
    const usage = cliUsage();
    for (const spec of COMMANDS) {
      const [first, second] = spec.parts;
      assert.equal(first.kind, 'literal', `${spec.id} starts with a command`);
      const command = first.kind === 'literal' ? first.value : '';
      assert.ok(cli.has(command), `${spec.id}: "${command}" is not a CLI command`);
      const subs = cli.get(command);
      if (subs) {
        const given = second?.kind === 'literal' ? [second.value] : second?.kind === 'word' ? (second.choices ?? []) : [];
        assert.ok(given.length > 0, `${spec.id}: ${command} needs a subcommand from ${subs.join(', ')}`);
        for (const s of given) {
          assert.ok(subs.includes(s), `${spec.id}: "${s}" is not a subcommand of ${command}`);
        }
      }
      for (const p of spec.parts) {
        const flags =
          p.kind === 'literal' && p.value.startsWith('-') ? [p.value] : p.kind === 'value' ? [p.flag] : p.kind === 'options' ? p.names.map((n) => `--${n}`) : [];
        for (const flag of flags) {
          // The usage names a permission's flag once, as --allow=<permission>.
          const named = flag.startsWith('--allow=') ? '--allow=<permission>' : `${flag}\\b`;
          assert.ok(new RegExp(`prodcaptain [^\\n]*\\b${command}\\b[^\\n]*${named}`).test(usage), `${spec.id}: ${command} takes no ${flag}`);
        }
      }
    }
  });

  it('holds none of the commands an agent or the driver runs', () => {
    const names = COMMANDS.map((c) => (c.parts[0].kind === 'literal' ? c.parts[0].value : ''));
    for (const c of ['internal', 'step', 'check', 'handoff', 'install-cli']) {
      assert.ok(!names.includes(c), `the table holds ${c}`);
    }
    // Of secret-scan, only the review of a run's findings, which only the
    // operator runs (issue 322): never the scan or allow, which agents run.
    const scans = COMMANDS.filter((c) => c.parts[0].kind === 'literal' && c.parts[0].value === 'secret-scan');
    assert.deepEqual(
      scans.map((c) => (c.parts[1]?.kind === 'literal' ? c.parts[1].value : '')),
      ['review'],
    );
  });

  it('accepts each action argv a view model gives, and rebuilds it with --json', () => {
    const cases: [string[], string[]][] = [
      [['run', 'develop-issue'], ['run', 'develop-issue', '--json']],
      [['stop', 'r1'], ['stop', 'r1', '--json']],
      [['resume', 'r1'], ['resume', 'r1', '--json']],
      [['rerun', 'r1'], ['rerun', 'r1', '--json']],
      [['abandon', 'r1'], ['abandon', 'r1', '--json']],
      [['resume', 'r1', '--from', 'review/challenge'], ['resume', 'r1', '--from=review/challenge', '--json']],
      [['resume', 'r1', '--fix-handoff'], ['resume', 'r1', '--fix-handoff', '--json']],
      // Issue 319: Recover the worktree, and removing the stale registration that holds the run's branch.
      [['recover', 'r1'], ['recover', 'r1', '--json']],
      [['recover', 'r1', '--remove-stale'], ['recover', 'r1', '--remove-stale', '--json']],
      [['status', 'r1', '--graph'], ['status', 'r1', '--graph', '--json']],
      [['account', 'login', 'claude', '2'], ['account', 'login', 'claude', '2', '--json']],
      [['profile', 'import', '/Users/me/.factory/projects/a b.json'], ['profile', 'import', '/Users/me/.factory/projects/a b.json', '--json']],
      [['dismiss', 'newer-release', '0123456789abcdef'], ['dismiss', 'newer-release', '0123456789abcdef', '--json']],
      [['pick', 'prs'], ['pick', 'prs', '--json']],
      [['contracts'], ['contracts', '--json']],
      [['contracts', '--for', 'r1'], ['contracts', '--for=r1', '--json']],
      [['approve', 'r1', '--sha256', 'a'.repeat(64)], ['approve', 'r1', `--sha256=${'a'.repeat(64)}`, '--json']],
      // Issue 272: a project's own value, after --, also an empty one or one that reads as a flag.
      [['profile', 'set', 'roles.reviewer.cli', '--profile=sample', '--', 'claude'], ['profile', 'set', 'roles.reviewer.cli', '--profile=sample', '--json', '--', 'claude']],
      [['profile', 'set', 'budgets.research', '--profile=sample', '--', ''], ['profile', 'set', 'budgets.research', '--profile=sample', '--json', '--', '']],
      [['profile', 'set', 'roles.reviewer.label', '--profile=sample', '--', '--json'], ['profile', 'set', 'roles.reviewer.label', '--profile=sample', '--json', '--', '--json']],
    ];
    for (const [argv, want] of cases) {
      assert.deepEqual(toArgv(match(argv)), want, argv.join(' '));
    }
  });

  it('refuses every argv outside the table', () => {
    const refused: unknown[][] = [
      ['internal', 'drive', '/tmp/run', 'state.json'],
      ['step', 'complete'],
      ['secret-scan'],
      ['rm', '-rf', '/'],
      ['stop', '--json'],
      ['stop', 'r1', '--foreground'],
      ['run', 'develop-issue', '--wait'],
      ['run', '--wait'],
      ['resume', 'r1', '--attach'],
      ['resume', 'r1', '--fix-handoff', '--from', 'n'],
      ['recover', 'r1', '--wait'],
      ['recover', '--remove-stale'],
      ['pick', 'repos'],
      ['config', 'set', 'k', 'v'],
      ['profile', 'show'],
      ['profile', 'import'],
      ['profile', 'import', '--network', 'deps'],
      ['profile', 'import', 'earlier.json', '--network=deps'],
      // A project's value names its project, and comes after --.
      ['profile', 'set', 'budgets.research', '--', '4'],
      ['profile', 'set', 'budgets.research', '--profile=sample', '4'],
      ['profile', 'set', '--profile=sample', '--', '4'],
      ['profile', 'set', 'budgets.research', '--profile=sample', '--', '4', '--for=r1'],
      ['dismiss', 'newer-release'],
      ['dismiss', 'newer-release', '--json'],
      ['dismiss', 'sign-in', 'k'],
      ['stop', 1],
      [],
    ];
    for (const argv of refused) {
      assert.throws(() => match(argv), Refusal, JSON.stringify(argv));
    }
    assert.throws(() => match(['stop', 'r1'], { x: 'y' }), Refusal, 'parameters on stop');
    assert.throws(() => match(['run', 'w'], { '--wait': 'y' }), Refusal, 'a parameter name that is a flag');
    assert.throws(() => match(['resume', 'r1'], { from: 'x' }), Refusal, 'an option resume lists elsewhere');
    assert.throws(() => match(['resume', 'r1'], { attach: '' }), Refusal, 'an option of the CLI the table leaves out');
    assert.throws(() => match(['resume', 'r1', '--from', 'n'], { role: 'reviewer' }), Refusal, 'options on resume --from');
  });

  // Issue 198: Add a check sends the check as options, each one element, so
  // a command with spaces or quotes stays one value.
  it('sends Add a check with the check as options, and refuses any other', () => {
    assert.deepEqual(
      toArgv(match(['profile', 'add-check', 'unit'], { command: "go test ./... && echo 'ok'", timeout: '120', optional: 'false', network: 'false', for: 'r1' })),
      ['profile', 'add-check', 'unit', "--command=go test ./... && echo 'ok'", '--timeout=120', '--optional=false', '--network=false', '--for=r1', '--json'],
    );
    assert.throws(() => match(['profile', 'add-check', 'unit'], { profile: 'other' }), Refusal, 'no other option');
    assert.throws(() => match(['profile', 'add-check', '--command=x']), Refusal, 'an ID that reads as a flag');
  });

  // Issue 357 (J1.7): Fix setup is `setup --fix --for=<run>`, and no other option.
  it('sends Fix setup for a run, and refuses any other option', () => {
    assert.deepEqual(toArgv(match(['setup', '--fix'], { for: 'r1' })), ['setup', '--fix', '--for=r1', '--json']);
    assert.throws(() => match(['setup', '--fix'], { allow: 'downloads' }), Refusal, 'no other option');
  });

  // Issue 350 (J1.7): the setup view reads `setup --review`, and its buttons
  // run Diagnose, Stop and the answer Allow <permission> with its fix; no other
  // form of setup is the extension's.
  it("sends the setup view's buttons, and refuses any other form of setup", () => {
    assert.deepEqual(toArgv(request('setup-review')), ['setup', '--review', '--json']);
    assert.deepEqual(toArgv(match(['setup', '--diagnose'])), ['setup', '--diagnose', '--json']);
    assert.deepEqual(toArgv(match(['setup', '--stop'])), ['setup', '--stop', '--json']);
    assert.deepEqual(toArgv(match(['setup', '--allow=downloads', '--fix'], { for: 'r1' })), ['setup', '--allow=downloads', '--fix', '--for=r1', '--json']);
    assert.deepEqual(toArgv(match(['setup', '--allow=downloads', '--fix'])), ['setup', '--allow=downloads', '--fix', '--json']);
    for (const p of ['runtime', 'hosted_ci', 'android.simulator', 'ios.person']) {
      assert.deepEqual(toArgv(match(['setup', `--allow=${p}`, '--fix'])), ['setup', `--allow=${p}`, '--fix', '--json']);
    }
    assert.throws(() => match(['setup', '--allow=windows.simulator', '--fix']), Refusal);
    for (const argv of [
      ['setup', '--allow=downloads'],
      ['setup', '--deny=downloads'],
      ['setup', '--allow=accounts', '--fix'],
      ['setup', '--confirm=unit'],
      ['setup', '--undo=temp-folder'],
      ['setup', '--diagnose', '--fix'],
    ]) {
      assert.throws(() => match(argv), Refusal, JSON.stringify(argv));
    }
    assert.throws(() => match(['setup', '--diagnose'], { for: 'r1' }), Refusal, 'Diagnose takes no option');
    assert.throws(() => match(['setup', '--stop'], { for: 'r1' }), Refusal, 'Stop takes no option');
  });

  // Issue 289 (J3.10): the outcome of a criterion not confirmed, its note one
  // element whatever it holds; only confirmed or not-met.
  it('sends the outcome of a criterion with its note as one option, and refuses any other outcome', () => {
    assert.deepEqual(toArgv(match(['criteria', 'r1', '2', 'not-met'], { note: '--fails on macOS 26' })), ['criteria', 'r1', '2', 'not-met', '--note=--fails on macOS 26', '--json']);
    assert.deepEqual(toArgv(match(['criteria', 'r1', '1', 'confirmed'])), ['criteria', 'r1', '1', 'confirmed', '--json']);
    assert.throws(() => match(['criteria', 'r1', '1', 'done']), Refusal, 'an outcome other than confirmed or not-met');
    assert.throws(() => match(['criteria', 'r1', '1', 'confirmed'], { reason: 'x' }), Refusal, 'an option other than note');
  });

  // Issue 322 (J3.11): the decision on one secret-scan finding, its place a
  // value after --, whatever it starts with; only threat or false-positive.
  it('sends the decision on a secret-scan finding with its place after --, and refuses any other decision', () => {
    assert.deepEqual(toArgv(match(['secret-scan', 'review', 'r1', 'threat', '--', 'conf/a.yaml:2'])), ['secret-scan', 'review', 'r1', 'threat', '--json', '--', 'conf/a.yaml:2']);
    assert.deepEqual(toArgv(match(['secret-scan', 'review', 'r1', 'false-positive', '--', '-x.yaml:1'])), ['secret-scan', 'review', 'r1', 'false-positive', '--json', '--', '-x.yaml:1']);
    assert.throws(() => match(['secret-scan', 'review', 'r1', 'ignore', '--', 'a.yaml:1']), Refusal, 'a decision other than threat or false-positive');
    assert.throws(() => match(['secret-scan', 'review', 'r1', 'threat', 'a.yaml:1']), Refusal, 'a place not after --');
    assert.throws(() => match(['secret-scan', 'allow', 'a.yaml:1']), Refusal, 'allow, which the extension never runs');
  });

  it("sends a resume's changes as --<name>=<value>, each one element", () => {
    assert.deepEqual(toArgv(match(['resume', 'r1'], { role: 'reviewer', model: '--json' })), ['resume', 'r1', '--role=reviewer', '--model=--json', '--json']);
  });

  it('sends free text that starts with -- as a value, never as a flag', () => {
    assert.deepEqual(toArgv(request('resume-from', { run: 'r1', node: '--json' })), ['resume', 'r1', '--from=--json', '--json']);
    assert.deepEqual(toArgv(match(['resume', 'r1', '--from', '--wait'])), ['resume', 'r1', '--from=--wait', '--json']);
    assert.deepEqual(toArgv(match(['run', 'w'], { note: '--foreground --wait' })), ['run', 'w', 'note=--foreground --wait', '--json']);
    // An ID can't be free text: one that would read as a flag is refused.
    assert.throws(() => request('stop', { run: '--json' }), Refusal);
  });

  it("sends a question's answer after --, with --json before it, and approve only with the gate's sha256", () => {
    for (const answer of ['{"action":"skip"}', '--json', '']) {
      assert.deepEqual(toArgv(match(['answer', 'r1'], { answer })), ['answer', 'r1', '--json', '--', answer]);
    }
    assert.throws(() => match(['answer', 'r1']), Refusal, 'an answer with no answer');
    assert.throws(() => match(['answer', 'r1'], { answer: 'x', text: 'y' }), Refusal, 'an answer with another parameter');
    assert.throws(() => match(['answer', 'r1', '--', 'x']), Refusal, 'an answer in the view model');
    assert.throws(() => match(['approve', 'r1']), Refusal, 'approve with no sha256');
    assert.throws(() => match(['approve', 'r1', '--sha256', 'a', '--wait']), Refusal, 'approve with another flag');
    assert.throws(() => match(['approve', 'r1', '--sha256', 'a'], { sha256: 'b' }), Refusal, 'approve with a parameter');
  });

  it('sends a config value after --, with --json before it', () => {
    for (const value of ['gpt-6.2-sol', '--json', '-x', '']) {
      assert.deepEqual(toArgv(match(['config', 'set', 'roles.reviewer.model', '--', value])), ['config', 'set', 'roles.reviewer.model', '--json', '--', value]);
    }
    assert.deepEqual(toArgv(request('config-set', { key: 'budgets.research', value: '4' })), ['config', 'set', 'budgets.research', '--json', '--', '4']);
    // A chosen file's path goes after -- too, even one that reads as a flag (#189).
    for (const path of ['/Users/me/Feature overview.md', '-x.md']) {
      assert.deepEqual(toArgv(request('text-file', { path })), ['text-file', '--json', '--', path]);
    }
    assert.throws(() => match(['text-file', '/etc/passwd']), Refusal, 'a path that is not after --');
    // The value is one argument, after --; the key is a word.
    for (const argv of [
      ['config', 'set', 'k', 'v'],
      ['config', 'set', 'k', '--', 'v', 'w'],
      ['config', 'set', 'k', '--'],
      ['config', 'set', '--json', '--', 'v'],
    ]) {
      assert.throws(() => match(argv), Refusal, JSON.stringify(argv));
    }
  });
});
