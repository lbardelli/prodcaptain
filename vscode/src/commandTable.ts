// The shim's fixed command table (ADR-006): the only prodcaptain commands the
// extension runs. Every argv it spawns is built here, from a table entry and
// the values a request gives, so a view model, a webview message or a typed
// value can never add a command or a flag. Free text never stands alone: it
// goes in as --flag=value, <name>=<value> or after --, so it reaches the
// binary as a value even when it starts with "--".

/** One element of a command's argv. */
export type Part =
  /** A fixed word: the command, a subcommand or a flag. */
  | { kind: 'literal'; value: string }
  /** An ID such as a run, a workflow or an account number: one argv element that never starts with "-". */
  | { kind: 'word'; name: string; choices?: readonly string[] }
  /** Free text for a flag, sent as one element: <flag>=<value>. */
  | { kind: 'value'; flag: string; name: string }
  /** Free text for a workflow's parameters, each sent as one element: <name>=<value>. */
  | { kind: 'params' }
  /** Free text for optional flags, each given one sent as one element: --<name>=<value>. */
  | { kind: 'options'; names: readonly string[] }
  /** Free text as the last argument, after --: it may be empty, or start with "-". */
  | { kind: 'rest'; name: string }
  /**
   * Free text the operator gives, not the view model: sent as the last
   * argument, after --, like rest. A view model's argv stops before it, and
   * names it in the action's params.
   */
  | { kind: 'payload'; name: string };

export interface CommandSpec {
  /** The table's own name for the entry. */
  readonly id: string;
  readonly parts: readonly Part[];
}

const lit = (value: string): Part => ({ kind: 'literal', value });
const word = (name: string, choices?: readonly string[]): Part => ({ kind: 'word', name, choices });

// Every permission ID `prodcaptain setup --allow` takes, as Go's
// profile.PermissionIDs lists them.
const PERMISSIONS: readonly string[] = [
  'downloads',
  'runtime',
  'hosted_ci',
  ...['ios', 'android'].flatMap((platform) => ['simulator', 'device', 'hosted_ci', 'person'].map((source) => `${platform}.${source}`)),
];

/**
 * The table. Each entry is a CLI command, as `prodcaptain <argv> --json`; the
 * runner adds --json. It holds the reads and actions of the architecture's
 * extension interface, and nothing an agent or the driver runs.
 */
export const COMMANDS: readonly CommandSpec[] = [
  // Reads.
  { id: 'version', parts: [lit('version')] },
  { id: 'doctor', parts: [lit('doctor')] },
  { id: 'home', parts: [lit('home')] },
  // Home with the whole Ready to start list, sign-ins included, for Start a run.
  { id: 'home-readiness', parts: [lit('home'), lit('--readiness')] },
  { id: 'runs', parts: [lit('runs')] },
  { id: 'status-graph', parts: [lit('status'), word('run'), lit('--graph')] },
  { id: 'config-get', parts: [lit('config'), lit('get')] },
  { id: 'config-get-key', parts: [lit('config'), lit('get'), word('key')] },
  { id: 'pick', parts: [lit('pick'), word('kind', ['issues', 'prs', 'milestones'])] },
  // The Contracts screen's view model (J11.1).
  { id: 'contracts', parts: [lit('contracts')] },
  // The same for a run of another project waiting for them: its review leads (J11.3).
  { id: 'contracts-for', parts: [lit('contracts'), { kind: 'value', flag: '--for', name: 'run' }] },
  // A file the operator chose for a long value, such as a goal: its name and text, or why it can't be used (#189).
  { id: 'text-file', parts: [lit('text-file'), { kind: 'rest', name: 'path' }] },
  { id: 'watch', parts: [lit('watch')] },
  // The setup view's snapshot: the project's setup as last known; it runs no check (J1.7, issue 350).
  { id: 'setup-review', parts: [lit('setup'), lit('--review')] },
  // Actions.
  { id: 'run', parts: [lit('run'), word('workflow'), { kind: 'params' }] },
  { id: 'stop', parts: [lit('stop'), word('run')] },
  { id: 'resume', parts: [lit('resume'), word('run'), { kind: 'options', names: ['role', 'provider', 'model', 'account'] }] },
  { id: 'resume-from', parts: [lit('resume'), word('run'), { kind: 'value', flag: '--from', name: 'node' }] },
  // An invalid handoff the run is blocked at goes back to the agent step that wrote it (#175).
  { id: 'resume-fix-handoff', parts: [lit('resume'), word('run'), lit('--fix-handoff')] },
  { id: 'rerun', parts: [lit('rerun'), word('run')] },
  // Recover the worktree of a run its checkout blocks: save its changes, clean it, resume (J5.10, issue 319).
  { id: 'recover', parts: [lit('recover'), word('run')] },
  // The same, removing the stale registration that holds the run's branch, once the operator confirms it.
  { id: 'recover-remove-stale', parts: [lit('recover'), word('run'), lit('--remove-stale')] },
  { id: 'abandon', parts: [lit('abandon'), word('run')] },
  { id: 'delete', parts: [lit('delete'), word('run')] },
  // The outcome of a criterion a completed run couldn't confirm, with the operator's note (J3.10, issue 289).
  { id: 'criteria', parts: [lit('criteria'), word('run'), word('n'), word('outcome', ['confirmed', 'not-met']), { kind: 'options', names: ['note'] }] },
  // The operator's decision on one secret-scan finding of a run, its place after -- (J3.11, issue 322).
  { id: 'secret-scan-review', parts: [lit('secret-scan'), lit('review'), word('run'), word('decision', ['threat', 'false-positive']), { kind: 'rest', name: 'place' }] },
  // The contracts gate, bound to the manifest sha256 it shows, and a question's answer (architecture, Human input).
  { id: 'approve', parts: [lit('approve'), word('run'), { kind: 'value', flag: '--sha256', name: 'sha256' }] },
  { id: 'answer', parts: [lit('answer'), word('run'), { kind: 'payload', name: 'answer' }] },
  { id: 'account-login', parts: [lit('account'), lit('login'), word('provider'), word('n')] },
  // A checkout no profile names: import the earlier profile Go found for it (J1.1).
  { id: 'profile-import', parts: [lit('profile'), lit('import'), word('file')] },
  // Add a check, as the operator confirmed it, then continue the run it names (J1.4, issue 198).
  { id: 'profile-add-check', parts: [lit('profile'), lit('add-check'), word('id'), { kind: 'options', names: ['command', 'timeout', 'optional', 'network', 'for'] }] },
  // Fix setup: diagnose a blocked run's own files, repair what ProdCaptain may, and continue the run (J1.7, issue 357).
  { id: 'setup-fix', parts: [lit('setup'), lit('--fix'), { kind: 'options', names: ['for'] }] },
  // The setup view's buttons (J1.7, issue 350): Diagnose, Stop, and the answer Allow <permission>, then the fix
  // that continues the deliveries waiting for it.
  { id: 'setup-diagnose', parts: [lit('setup'), lit('--diagnose')] },
  { id: 'setup-stop', parts: [lit('setup'), lit('--stop')] },
  ...PERMISSIONS.map((p): CommandSpec => ({ id: `setup-allow-${p}-fix`, parts: [lit('setup'), lit(`--allow=${p}`), lit('--fix'), { kind: 'options', names: ['for'] }] })),
  // Local CI's setup in Settings (J1.6, issue 81): allow hosted_ci for a project it lists, which changes nothing on GitHub.
  { id: 'setup-allow-hosted_ci-profile', parts: [lit('setup'), lit('--allow=hosted_ci'), { kind: 'value', flag: '--profile', name: 'profile' }] },
  // The repository's Actions variable PRODCAPTAIN_CI, set to local or deleted for hosted, once the operator confirms the
  // change Settings names; --confirm names the repository, as Go requires (J1.6, issue 81).
  {
    id: 'ci-variable',
    parts: [lit('ci'), lit('variable'), word('mode', ['local', 'hosted']), { kind: 'value', flag: '--profile', name: 'profile' }, { kind: 'value', flag: '--confirm', name: 'repo' }],
  },
  // Home stops showing the newer-release warning Go names by key, until its words change (SEC-2).
  { id: 'dismiss-newer-release', parts: [lit('dismiss'), lit('newer-release'), word('key')] },
  { id: 'config-set', parts: [lit('config'), lit('set'), word('key'), { kind: 'rest', name: 'value' }] },
  // One role field or budget of the project Settings names, over the settings; an empty value removes it (issue 272).
  { id: 'profile-set', parts: [lit('profile'), lit('set'), word('key'), { kind: 'value', flag: '--profile', name: 'profile' }, { kind: 'rest', name: 'value' }] },
];

/** A request the table accepted: its entry and the values it was given. */
export interface Request {
  readonly spec: CommandSpec;
  /** The word and value parts' values, by part name. */
  readonly values: Readonly<Record<string, string>>;
  /** The workflow parameters or the options, for an entry with a params or an options part. */
  readonly params: Readonly<Record<string, string>>;
}

/** A request the table refused. */
export class Refusal extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'Refusal';
  }
}

const PARAM_NAME = /^[A-Za-z_][A-Za-z0-9_.-]*$/;

/** A word is one argv element that can't be read as a flag. */
function isWord(s: string): boolean {
  return s !== '' && !s.startsWith('-') && !s.includes('\0');
}

function isText(s: unknown): s is string {
  return typeof s === 'string' && !s.includes('\0');
}

/** The entry with this ID, with its values; refused when they don't fit. */
export function request(id: string, values: Record<string, string> = {}, params: Record<string, string> = {}): Request {
  const spec = COMMANDS.find((c) => c.id === id);
  if (!spec) {
    throw new Refusal(`"${id}" is not a command of the extension's table`);
  }
  return check(spec, values, params);
}

function check(spec: CommandSpec, values: Record<string, string>, params: Record<string, string>): Request {
  const known = new Set<string>();
  let takesParams = false;
  let options: readonly string[] | undefined;
  for (const p of spec.parts) {
    switch (p.kind) {
      case 'word': {
        known.add(p.name);
        const v = values[p.name];
        if (!isText(v) || !isWord(v)) {
          throw new Refusal(`${spec.id} needs ${p.name} as one word that doesn't start with "-"`);
        }
        if (p.choices && !p.choices.includes(v)) {
          throw new Refusal(`${spec.id} takes ${p.name} ${p.choices.join(', ')}, not "${v}"`);
        }
        break;
      }
      case 'value':
      case 'rest': {
        known.add(p.name);
        if (!isText(values[p.name])) {
          throw new Refusal(`${spec.id} needs a ${p.name}`);
        }
        break;
      }
      case 'params':
        takesParams = true;
        break;
      case 'options':
        takesParams = true;
        options = p.names;
        break;
      case 'payload':
        takesParams = true;
        options = [p.name];
        if (!isText(params[p.name])) {
          throw new Refusal(`${spec.id} needs a ${p.name}`);
        }
        break;
    }
  }
  for (const k of Object.keys(values)) {
    if (!known.has(k)) {
      throw new Refusal(`${spec.id} takes no ${k}`);
    }
  }
  const names = Object.keys(params);
  if (names.length > 0 && !takesParams) {
    throw new Refusal(`${spec.id} takes no parameters`);
  }
  for (const n of names) {
    if (!PARAM_NAME.test(n) || !isText(params[n])) {
      throw new Refusal(`"${n}" is not a parameter name`);
    }
    if (options && !options.includes(n)) {
      throw new Refusal(`${spec.id} takes no ${n}`);
    }
  }
  return { spec, values: { ...values }, params: { ...params } };
}

/**
 * The request an action's argv makes: argv as a view model gives it (after
 * the binary, without --json), and the parameter values the operator gave.
 * It must be exactly one entry of the table, or it is refused.
 */
export function match(argv: readonly unknown[], params: Record<string, string> = {}): Request {
  if (!Array.isArray(argv) || argv.length === 0 || !argv.every(isText)) {
    throw new Refusal('an action is a list of words');
  }
  let last: Refusal | undefined;
  for (const spec of COMMANDS) {
    const values = bind(spec, argv as string[]);
    if (!values) {
      continue;
    }
    try {
      return check(spec, values, params);
    } catch (e) {
      last = e instanceof Refusal ? e : last;
    }
  }
  throw last ?? new Refusal(`"${(argv as string[]).join(' ')}" is not a command of the extension's table`);
}

/** The values argv gives each part of spec, or undefined when it doesn't fit. */
function bind(spec: CommandSpec, argv: string[]): Record<string, string> | undefined {
  const values: Record<string, string> = {};
  let i = 0;
  for (const p of spec.parts) {
    const s = argv[i];
    switch (p.kind) {
      case 'literal':
        if (s !== p.value) {
          return undefined;
        }
        i++;
        break;
      case 'word':
        if (s === undefined || !isWord(s)) {
          return undefined;
        }
        values[p.name] = s;
        i++;
        break;
      case 'value':
        if (s === p.flag && i + 1 < argv.length) {
          values[p.name] = argv[i + 1];
          i += 2;
        } else if (s !== undefined && s.startsWith(p.flag + '=')) {
          values[p.name] = s.slice(p.flag.length + 1);
          i++;
        } else {
          return undefined;
        }
        break;
      case 'params':
      case 'options':
      case 'payload':
        // A view model's action carries no parameter values: the operator
        // gives them, apart from argv.
        break;
      case 'rest':
        if (s !== '--' || i + 2 !== argv.length) {
          return undefined;
        }
        values[p.name] = argv[i + 1];
        i += 2;
        break;
    }
  }
  return i === argv.length ? values : undefined;
}

/**
 * The argv to spawn for a request: the binary's arguments, with --json. It
 * ends the argv, or comes just before a --, after which everything is a value.
 */
export function toArgv(r: Request): string[] {
  const out: string[] = [];
  const after: string[] = [];
  for (const p of r.spec.parts) {
    switch (p.kind) {
      case 'literal':
        out.push(p.value);
        break;
      case 'word':
        out.push(r.values[p.name]);
        break;
      case 'value':
        out.push(`${p.flag}=${r.values[p.name]}`);
        break;
      case 'params':
        for (const [n, v] of Object.entries(r.params)) {
          out.push(`${n}=${v}`);
        }
        break;
      case 'options':
        for (const [n, v] of Object.entries(r.params)) {
          out.push(`--${n}=${v}`);
        }
        break;
      case 'rest':
        after.push('--', r.values[p.name]);
        break;
      case 'payload':
        after.push('--', r.params[p.name]);
        break;
    }
  }
  out.push('--json', ...after);
  return out;
}
