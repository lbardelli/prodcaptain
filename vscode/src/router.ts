// What the webview may ask the shim, and what a command's result may ask it
// to open. Both come from outside the shim, so both are checked here before
// anything runs: a webview message must be one of these shapes, and its
// action one entry of the command table.
import { match, Refusal, request, Request } from './commandTable';

/**
 * The panel's screens (ADR-007, ADR-017): Home, Start a run, a run,
 * Journeys, Contracts and Settings. The sidebar is not a screen: it is its
 * own view.
 */
export const SCREENS = ['home', 'start', 'run', 'journeys', 'contracts', 'settings'] as const;
export type Screen = (typeof SCREENS)[number];

/**
 * Where the panel is: a screen, and the run the run screen shows. The
 * journeys screen shows the journeys, or, with a run, that journey-builder
 * run's question beside its journey graph, or that approve-contracts run's
 * contracts gate (J9.7). The contracts screen shows the contract documents,
 * or, with a run, that approve-contracts run's gate (J11.1, J11.2); for a
 * run of another project blocked on them, its main action is the review
 * that continues that run (J11.3, issue 182). Start a
 * run may name the workflow it opens on, and the values its form is
 * prefilled with, as a run's hand-off gives them (J1b.8). A run's screen
 * may open on its Add a check form, as the sidebar's Add a check does
 * (J1.4, issue 198), or on its Output tab's criteria not confirmed, as
 * Record outcomes does (J5.7, issue 289). Settings may show the project's
 * setup view, inside it, at the question of one check's outstanding
 * requirement (J1.7, J5.7, issue 350).
 */
export interface Route {
  screen: Screen;
  runId?: string;
  for?: string;
  workflow?: string;
  values?: Record<string, string>;
  form?: RunForm;
  view?: SettingsView;
  question?: string;
}

/** The views inside Settings besides its scopes: the project's setup (issue 350). */
export type SettingsView = 'setup';
export const SETTINGS_VIEWS: readonly SettingsView[] = ['setup'];

/** A check's ID, as the profile takes it: the question a setup view opens at. */
const CHECK_ID = /^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/;

/** What a run's screen may open on. */
export type RunForm = 'add_check' | 'record_outcomes';
export const RUN_FORMS: readonly RunForm[] = ['add_check', 'record_outcomes'];

/**
 * The shim's own commands a screen may ask for: they are not CLI commands.
 * open-journeys-document opens the profile's user_journey document, which the
 * shim reads from Home, never a path the webview names (J9.6).
 */
export const HOST_COMMANDS = ['restart-watch', 'locate-binary', 'refresh', 'open-journeys-document'] as const;
export type HostCommand = (typeof HOST_COMMANDS)[number];

/** What the sidebar may do to several runs at once (J5.9). */
export const BULK_ACTIONS = ['stop', 'abandon', 'delete'] as const;
export type BulkAction = (typeof BULK_ACTIONS)[number];

/** The most runs one bulk message may name. */
export const BULK_MAX = 200;

export type WebviewMessage =
  /** The webview loaded, or became visible again, and wants a fresh snapshot. */
  | { type: 'ready' }
  /**
   * The webview has an action's outcome, and has kept what it needs of it:
   * until then the panel holds it, to post again to the next load (#81).
   */
  | { type: 'received'; id: number }
  | { type: 'navigate'; route: Route }
  /** The launch form wants a picker's list, by the kind the view model names. */
  | { type: 'pick'; kind: string; request: Request }
  /**
   * The launch form wants the text of a file for a long value, by the
   * parameter's name: the shim asks the operator to choose the file, and
   * prodcaptain reads it (#189).
   */
  | { type: 'choose-file'; param: string }
  /**
   * An action a view model offered, as its argv, with the operator's
   * parameter values; id, when given, comes back on the action's outcome.
   */
  | { type: 'action'; request: Request; id?: number; folder?: string }
  /**
   * A document the run's contracts gate lists, to open in the editor: the
   * shim reads the run again and opens only a document that gate lists.
   */
  | { type: 'open-doc'; runId: string; path: string }
  /**
   * A contract document the Contracts screen lists, to open in the editor:
   * the shim reads `contracts` again and opens only a document it lists as
   * one to open (J11.1).
   */
  | { type: 'open-contract'; path: string }
  /**
   * A finding of the run's secret-scan review, to open at its line: the shim
   * reads the run again and opens only a file its review names (J3.11).
   */
  | { type: 'open-finding'; runId: string; place: string }
  /**
   * The project that holds this project's contracts, to open in a window of
   * its own (#182): the shim reads `contracts` again and opens only the
   * project it names as their source.
   */
  | { type: 'open-project'; worktree: string; start?: StartRoute }
  | { type: 'host'; command: HostCommand }
  /** The sidebar's action on selected runs: each must allow it in the latest Home. */
  | { type: 'bulk'; action: BulkAction; runs: string[] };

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null && !Array.isArray(v);
}

function stringRecord(v: unknown, what: string): Record<string, string> {
  if (v === undefined) {
    return {};
  }
  if (!isRecord(v) || !Object.values(v).every((x) => typeof x === 'string')) {
    throw new Refusal(`${what} must map names to strings`);
  }
  return v as Record<string, string>;
}

/** A workflow name as Start a run takes it: one word of the run command. */
const WORKFLOW_NAME = /^[a-z0-9][a-z0-9-]{0,63}$/;

/** A parameter name of a workflow, as a prefilled value names it. */
const PARAM_NAME = /^[a-z][a-z0-9_]{0,63}$/;

/**
 * The most values one route prefills, and the longest value: as long as the
 * longest file a long value is loaded from (MaxTextFile in
 * internal/app/textfile.go), so a goal loaded from a file can be handed on.
 */
const MAX_VALUES = 32;
const MAX_VALUE = 128 * 1024;

/** The values a route prefills Start a run's form with; refused otherwise. */
function routeValues(v: unknown): Record<string, string> {
  const values = stringRecord(v, 'the values Start a run is prefilled with');
  const names = Object.keys(values);
  if (names.length > MAX_VALUES || !names.every((n) => PARAM_NAME.test(n)) || !Object.values(values).every((x) => x.length <= MAX_VALUE)) {
    throw new Refusal(`Start a run is prefilled with at most ${MAX_VALUES} values, each named as a workflow parameter and at most ${MAX_VALUE} characters`);
  }
  return values;
}

/** A run ID the run commands take; refused otherwise. */
function runIdOf(v: unknown): string {
  const runId = typeof v === 'string' ? v : '';
  request('status-graph', { run: runId });
  return runId;
}

/**
 * What an opened project shows first (issue 182): Start a run on a workflow,
 * prefilled, or its Contracts screen, whose main action is then the review
 * that continues the run it is for, a run of the project that opened it.
 */
export type StartRoute = { screen: 'start'; workflow: string; values?: Record<string, string> } | { screen: 'contracts'; for?: string };

/** Whether route is one an opened project may show first (StartRoute). */
export function isStartRoute(route: Route): route is StartRoute {
  return (route.screen === 'start' && route.workflow !== undefined) || (route.screen === 'contracts' && route.runId === undefined);
}

/** A route the router can show; refused otherwise. */
export function parseRoute(v: unknown): Route {
  if (!isRecord(v) || !SCREENS.includes(v.screen as Screen)) {
    throw new Refusal(`a route names one of the screens ${SCREENS.join(', ')}`);
  }
  const screen = v.screen as Screen;
  if (v.for !== undefined && (screen !== 'contracts' || v.runId !== undefined)) {
    throw new Refusal('only the Contracts screen, without a run, is for a run waiting for its documents');
  }
  if (v.form !== undefined && (screen !== 'run' || !RUN_FORMS.includes(v.form as RunForm))) {
    throw new Refusal(`only a run's screen opens on a form, one of ${RUN_FORMS.join(', ')}`);
  }
  if (v.view !== undefined && (screen !== 'settings' || !SETTINGS_VIEWS.includes(v.view as SettingsView))) {
    throw new Refusal(`only Settings shows a view, one of ${SETTINGS_VIEWS.join(', ')}`);
  }
  if (v.question !== undefined && (v.view !== 'setup' || typeof v.question !== 'string' || !CHECK_ID.test(v.question))) {
    throw new Refusal("only the setup view opens at a question, by its check's ID");
  }
  if (screen === 'settings') {
    if (v.view === undefined) {
      return { screen };
    }
    return v.question === undefined ? { screen, view: 'setup' } : { screen, view: 'setup', question: v.question as string };
  }
  if (screen === 'start') {
    if (v.workflow === undefined) {
      if (v.values !== undefined) {
        throw new Refusal('Start a run is prefilled only for the workflow it names');
      }
      return { screen };
    }
    if (typeof v.workflow !== 'string' || !WORKFLOW_NAME.test(v.workflow)) {
      throw new Refusal('Start a run names a workflow by its name');
    }
    return v.values === undefined ? { screen, workflow: v.workflow } : { screen, workflow: v.workflow, values: routeValues(v.values) };
  }
  if (v.for !== undefined) {
    return { screen, for: runIdOf(v.for) };
  }
  if ((screen === 'journeys' || screen === 'contracts') && v.runId === undefined) {
    return { screen };
  }
  if (screen !== 'run' && screen !== 'journeys' && screen !== 'contracts') {
    return { screen };
  }
  // A run's screen reads `status <run> --graph`, so its run must fit the table.
  // A form is one of RUN_FORMS, as checked above.
  return v.form === undefined ? { screen, runId: runIdOf(v.runId) } : { screen, runId: runIdOf(v.runId), form: v.form as RunForm };
}

/**
 * The id an action message carries, so its outcome can be told apart from
 * another's: a whole number from 0, or none.
 */
export function messageId(raw: unknown): number | undefined {
  const id = isRecord(raw) ? raw.id : undefined;
  return Number.isSafeInteger(id) && (id as number) >= 0 ? (id as number) : undefined;
}

/** The message raw is; a Refusal when it is anything else. */
export function parseMessage(raw: unknown): WebviewMessage {
  if (!isRecord(raw) || typeof raw.type !== 'string') {
    throw new Refusal('a webview message is an object with a type');
  }
  switch (raw.type) {
    case 'ready':
      return { type: 'ready' };
    case 'received': {
      const id = messageId(raw);
      if (id === undefined) {
        throw new Refusal('a received message names its outcome by a whole number from 0');
      }
      return { type: 'received', id };
    }
    case 'navigate':
      return { type: 'navigate', route: parseRoute(raw.route) };
    case 'pick': {
      const kind = typeof raw.kind === 'string' ? raw.kind : '';
      return { type: 'pick', kind, request: request('pick', { kind }) };
    }
    case 'choose-file': {
      if (typeof raw.param !== 'string' || !PARAM_NAME.test(raw.param)) {
        throw new Refusal('choose-file names a workflow parameter');
      }
      return { type: 'choose-file', param: raw.param };
    }
    case 'action': {
      const id = messageId(raw);
      if (raw.id !== undefined && id === undefined) {
        throw new Refusal('an action id is a whole number from 0');
      }
      const accepted = match(Array.isArray(raw.argv) ? raw.argv : [], stringRecord(raw.params, 'params'));
      const msg: WebviewMessage = id === undefined ? { type: 'action', request: accepted } : { type: 'action', request: accepted, id };
      if (raw.folder === undefined) {
        return msg;
      }
      // A setup workflow's form names the workspace folder it runs in; the
      // shim runs it there only if it is one of the workspace's folders.
      if (accepted.spec.id !== 'run' || typeof raw.folder !== 'string' || !raw.folder.startsWith('/') || raw.folder.length > 4096) {
        throw new Refusal('only a run names a folder, by its absolute path');
      }
      return { ...msg, folder: raw.folder };
    }
    case 'open-doc': {
      const runId = runIdOf(raw.runId);
      if (typeof raw.path !== 'string' || raw.path === '' || raw.path.length > 4096) {
        throw new Refusal('open-doc names a document of the run\'s gate by its path');
      }
      return { type: 'open-doc', runId, path: raw.path };
    }
    case 'open-contract': {
      if (typeof raw.path !== 'string' || raw.path === '' || raw.path.length > 4096) {
        throw new Refusal('open-contract names a contract document by its path');
      }
      return { type: 'open-contract', path: raw.path };
    }
    case 'open-finding': {
      const runId = runIdOf(raw.runId);
      if (typeof raw.place !== 'string' || raw.place === '' || raw.place.length > 4096) {
        throw new Refusal("open-finding names a finding of the run's secret-scan review by its place");
      }
      return { type: 'open-finding', runId, place: raw.place };
    }
    case 'open-project': {
      if (typeof raw.worktree !== 'string' || !raw.worktree.startsWith('/') || raw.worktree.length > 4096) {
        throw new Refusal('open-project names a project by its absolute checkout path');
      }
      if (raw.start === undefined) {
        return { type: 'open-project', worktree: raw.worktree };
      }
      const start = parseRoute(raw.start);
      if (!isStartRoute(start)) {
        throw new Refusal('an opened project shows first only Start a run on a workflow, or its Contracts screen');
      }
      return { type: 'open-project', worktree: raw.worktree, start };
    }
    case 'host': {
      if (!HOST_COMMANDS.includes(raw.command as HostCommand)) {
        throw new Refusal(`a host command is one of ${HOST_COMMANDS.join(', ')}`);
      }
      return { type: 'host', command: raw.command as HostCommand };
    }
    case 'bulk': {
      if (!BULK_ACTIONS.includes(raw.action as BulkAction)) {
        throw new Refusal(`a bulk action is one of ${BULK_ACTIONS.join(', ')}`);
      }
      if (!Array.isArray(raw.runs) || raw.runs.length === 0 || raw.runs.length > BULK_MAX) {
        throw new Refusal(`a bulk action names from 1 to ${BULK_MAX} runs`);
      }
      const runs = [...new Set(raw.runs.map((r) => runIdOf(r)))];
      return { type: 'bulk', action: raw.action as BulkAction, runs };
    }
    default:
      throw new Refusal(`"${raw.type}" is not a webview message`);
  }
}

/** The read that gives a route its snapshot. */
export function snapshotRequest(route: Route): Request {
  switch (route.screen) {
    case 'home':
      return request('home');
    case 'start':
      return request('home-readiness');
    case 'journeys':
      return route.runId === undefined ? request('home') : request('status-graph', { run: route.runId });
    case 'contracts':
      if (route.runId !== undefined) {
        return request('status-graph', { run: route.runId });
      }
      return route.for === undefined ? request('contracts') : request('contracts-for', { run: route.for });
    case 'settings':
      return route.view === 'setup' ? request('setup-review') : request('config-get');
    case 'run':
      return request('status-graph', { run: route.runId ?? '' });
  }
}

/** A terminal spec, as Go supplies it: VS Code's TerminalOptions. */
export interface TerminalSpec {
  name: string;
  shellPath: string;
  shellArgs: string[];
  cwd: string;
  env: Record<string, string>;
}

/** The terminal a command's result asks for, if it asks for one. */
export function terminalSpec(result: unknown): TerminalSpec | undefined {
  if (!isRecord(result) || result.terminal === undefined) {
    return undefined;
  }
  const t = result.terminal;
  if (
    !isRecord(t) ||
    typeof t.name !== 'string' ||
    typeof t.shellPath !== 'string' ||
    !Array.isArray(t.shellArgs) ||
    !t.shellArgs.every((a) => typeof a === 'string') ||
    typeof t.cwd !== 'string'
  ) {
    throw new Refusal('the terminal prodcaptain asked for is not a terminal spec');
  }
  return { name: t.name, shellPath: t.shellPath, shellArgs: t.shellArgs as string[], cwd: t.cwd, env: stringRecord(t.env ?? {}, 'a terminal env') };
}
