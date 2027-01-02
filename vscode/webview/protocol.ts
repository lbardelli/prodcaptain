// What the webview receives and sends, and the view models it draws. Every
// value comes from a prodcaptain --json command, through the shim: the webview
// keeps no state of ProdCaptain's and decides nothing (ADR-006, P22). Each
// action it can send is one a view model listed, or a config set of a key
// the config view gave, or a profile set of such a key for the project it
// names.
import type { Connection, PanelMessage } from '../src/panel';
import type { BulkAction, HostCommand, Route, RunForm, StartRoute } from '../src/router';
import type { Envelope } from '../src/runner';

export type { BulkAction, Connection, Envelope, HostCommand, PanelMessage, Route, RunForm, StartRoute };

/** What the webview posts to the shim, which checks it against its router. */
export type WebviewMessage =
  | { type: 'ready' }
  /** Says an action's outcome arrived and what it needs of it is kept: the panel posts it again to a later load until then (#81). */
  | { type: 'received'; id: number }
  | { type: 'navigate'; route: Route }
  /** Asks for the list of the picker a view model's parameter names. */
  | { type: 'pick'; kind: string }
  /** Asks the shim for a file's text, for the long value named param (issue 189). */
  | { type: 'choose-file'; param: string }
  /** id is this action's own number: its outcome comes back with it. */
  /** folder: the workspace folder a setup workflow runs in, chosen on its form. */
  | { type: 'action'; argv: string[]; params?: Record<string, string>; id: number; folder?: string }
  /** Opens a document the contracts gate of a run lists, in the editor's diff view. */
  | { type: 'open-doc'; runId: string; path: string }
  /** Opens a contract document the Contracts screen lists, in the editor (J11.1). */
  | { type: 'open-contract'; path: string }
  /** Opens a secret-scan finding the run's review lists at its line, or says only the scanned tree holds it (J3.11, issue 322). */
  | { type: 'open-finding'; runId: string; place: string }
  /**
   * Opens the project that holds this project's contracts, in a window of its
   * own, on Start a run prefilled with start when given (issue 182).
   */
  | { type: 'open-project'; worktree: string; start?: StartRoute }
  /** One of the shim's own commands, which are not CLI commands. */
  | { type: 'host'; command: HostCommand }
  /** The sidebar's action on several selected runs (J5.9). */
  | { type: 'bulk'; action: BulkAction; runs: string[] };

/**
 * The one interface screens reach their host through (ADR-017): send a
 * message, keep the view state; snapshots arrive as window messages. Only
 * main.tsx binds it to VS Code.
 */
export interface VsCodeApi {
  postMessage(message: WebviewMessage): void;
  setState(state: ViewState): void;
  getState(): ViewState | undefined;
}

/**
 * What the panel keeps while it is hidden or shows another screen: its
 * route, and the values typed in Start a run's forms, by workflow, so a
 * goal is not lost (issue 189). A run that starts drops its workflow's values,
 * even when its outcome comes after the panel loads again.
 */
export interface ViewState {
  route: Route;
  drafts?: Record<string, Record<string, string>>;
  /** The hand-off each workflow's form last opened with, as JSON: it fills the form once. */
  handoffs?: Record<string, string>;
  /** The workflow of each run start sent and not yet answered, by action id. */
  starts?: Record<string, string>;
  /** The navigation whose form the panel last opened: a reload doesn't open it again (issue 198). */
  opened?: number;
  /** Settings' CI actions and what they answered, so a reload keeps them (issue 81). */
  ci?: SavedCI;
}

/** Settings' CI actions as a reload keeps them: the memo, and each action's outcome and, when it succeeded, its answer. */
export interface SavedCI {
  sent: number[];
  choices: Record<string, number>;
  read: string[];
  last?: number;
  waiting: boolean;
  outcomes: Record<string, boolean>;
  results: Record<string, unknown>;
}

/** What the shim posts to the sidebar: the latest Home, or why there is none. */
export type SidebarMessage =
  | { type: 'home'; home?: HomeView; message?: string; live: Connection['live'] }
  | { type: 'result'; envelope: Envelope; id?: number }
  | { type: 'refused' | 'failed'; message: string }
  | { type: 'route'; route: Route };

/** An action a view model allows now: a CLI command, as its argv. */
export interface Action {
  id: string;
  argv: string[];
  params?: Param[];
}

/** One value an action takes: its known values, or the picker that lists them, by number. */
export interface Param {
  name: string;
  required: boolean;
  default?: string;
  choices?: string[];
  pick?: string;
  /**
   * number: a whole number, else the field says hint. text: long text of
   * several lines, in a large box that also loads a file (issue 189).
   */
  format?: string;
  hint?: string;
  /** A line under the field, which says what to give. */
  help?: string;
}

/** One item of `prodcaptain pick issues|prs --json`. */
export interface Picked {
  number: number;
  title: string;
}

/** One thing a check found wrong, with its fix; action is the fix as a command the shim runs. */
export interface Problem {
  message: string;
  fix: string;
  action?: string[];
  /** The words of action's button, when Go gives them; else Fix it. */
  label?: string;
}

export interface CheckResult {
  id: string;
  status: string;
  summary: string;
  problems: Problem[];
}

/** An issue or pull request that cites a journey or its steps: ids are the IDs it cites. */
export interface Citation {
  kind: 'issue' | 'pr';
  number: number;
  title: string;
  url: string;
  state: string;
  ids: string[];
}

/** One step of a journey, with what the document gives of it, and what cites this step, open ones first. */
export interface JourneyStep {
  id: string;
  step: string;
  success?: string;
  edge_states?: string;
  priority?: string;
  cited_by: Citation[];
}

/** One journey of the user_journey document: its steps, its graph as Go drew it, and what cites it or its steps, open ones first. */
export interface Journey {
  id: string;
  title: string;
  steps: JourneyStep[];
  graph: JourneyGraph;
  cited_by: Citation[];
}

/**
 * The Journeys screen's main action for the document's approval, which Go
 * chose: review starts an approve-journeys run with argv; open_gate opens the
 * gate run_id already waits at, on screen.
 */
export interface JourneyMain {
  id: 'review' | 'open_gate' | 'setup';
  label: string;
  /** review: the command, with its params (the documents it approves). setup: the values Start a run is prefilled with. */
  argv?: string[];
  params?: Record<string, string>;
  /** open_gate: the run whose gate approves the document, and the screen that shows it. */
  run_id?: string;
  screen?: GateScreen;
  /** setup: the workflow Start a run opens on, the project it opens in when it isn't this one, and why. */
  workflow?: string;
  project?: string;
  worktree?: string;
  why?: string;
}

/** The screen that shows a run's contracts gate: Journeys or Contracts for an approve-contracts run, else its own. */
export type GateScreen = 'journeys' | 'contracts' | 'run';

/** The journeys of the project's user_journey document, as Home gives them (J9.6, J9.7). */
export interface HomeJourneys {
  document?: string;
  /** The project that holds the document, and its checkout, when it isn't this one (issue 182). */
  project?: string;
  worktree?: string;
  /** Why there are no journeys to show, or why the document was read only in part. */
  problem?: string;
  /** True when journeys.json renders to exactly the document: the graphs then have triggers, decisions, failures and success. */
  structured?: boolean;
  list: Journey[];
  /**
   * The document's contract approval: approved, changed (since), not_approved
   * or unknown, with the sentence that says what it means and what to do, and
   * the main action, when there is one.
   */
  approval?: { state: string; sha256?: string; record?: string; problem?: string; line?: string; main?: JourneyMain };
  /** Why the issues and pull requests citing the journeys couldn't be read. */
  citations_problem?: string;
  /** The journey-builder run still open, which the Journey builder screen shows. */
  builder?: { run_id: string; status: string };
}

/** One stage's runs, by status. */
export interface Stage {
  workflows: string[];
  runs: number;
  by_status: Record<string, number>;
}

export interface Workflow {
  name: string;
  description?: string;
  checks: CheckResult[];
  ready: boolean;
  actions: Action[];
  title: string;
  summary: string;
  readiness: ReadinessItem[];
  /** The start button's label: Start, or the fix it waits for. */
  start: string;
  not_ready?: string;
  /** A setup workflow, New project or Onboard existing project: its form asks which folder in a multi-root workspace. */
  setup?: boolean;
}

/**
 * The one blue button Go chose: an allowed action's ID, or a place on the
 * Run screen. approve_contracts, a run blocked on contract approvals, runs
 * argv with params; open_gate opens run_id's gate on screen (J11.3);
 * add_check opens the checks form, then runs argv with the check and params
 * (J1.4).
 */
export interface MainAction {
  id: string;
  label: string;
  short: string;
  url?: string;
  argv?: string[];
  params?: Record<string, string>;
  run_id?: string;
  screen?: GateScreen;
  /** For start: the workflow Start a run opens on, and the values its form is prefilled with. */
  workflow?: string;
  values?: Record<string, string>;
  /** For start: the project it opens in, when it isn't this one, such as the project that holds the contracts. */
  project?: string;
  worktree?: string;
  /** For add_check: the check its form starts with, which the project's last setup run found (issue 198). */
  check?: CheckDraft;
  /** For answer_setup: the check whose outstanding requirement the setup view opens at (J5.7, issue 350). */
  question?: string;
}

/**
 * One check as the checks form shows it (issue 198): its ID, the exact
 * command, the timeout in seconds, whether a delivery must pass it and
 * whether it needs the network; and, for one a setup run found, where.
 */
export interface CheckDraft {
  id: string;
  command: string;
  timeout_s: number;
  required: boolean;
  network: boolean;
  source?: string;
}

/** What checks.confirm parks with: the checks a setup run found, where, and the entries Go left out. */
export interface ChecksPark {
  kind: 'checks';
  step: string;
  source: string;
  candidates: CheckDraft[];
  problems: string[];
  /** What trying the permissions just given found (J1.8, issue 332), when the run asked them. */
  tried?: PermissionTrial[];
}

/** What trying one permission found: whether it works, and what was tried, with the fix when it doesn't. */
export interface PermissionTrial {
  id: string;
  works: boolean;
  text: string;
}

/** One permission the first run offers (J1.8, issue 332), by its flat ID, with what it allows. */
export interface PermissionChoice {
  id: string;
  group: 'downloads' | 'uses' | 'evidence';
  platform?: string;
  source?: string;
  text: string;
}

/**
 * What checks.confirm parks with on a project's first run, before the checks
 * (J1.8, issue 332): every permission, the mobile platforms found in the
 * project, and what the profile allows now.
 */
export interface PermissionsPark {
  kind: 'permissions';
  step: string;
  choices: PermissionChoice[];
  platforms: string[];
  allowed: string[];
}

/** An action a completed run hands off to: Start a run on its workflow, prefilled, and why (J1b.8). */
export interface NextAction {
  id: string;
  label: string;
  workflow: string;
  values: Record<string, string>;
  why: string;
  /** The project it opens in, when it isn't the run's: the one that holds the contracts. */
  project?: string;
  worktree?: string;
  /** The pull request an action with no workflow leads to: the contracts', until it is merged (issue 191). */
  url?: string;
  /** For Add a check: the check its form starts with (issue 198). */
  check?: CheckDraft;
}

/** The next-step bar: one sentence, its line, its tone and the main action. */
export interface NextStep {
  headline: string;
  line: string;
  tone: 'attention' | 'working' | 'problem' | 'stopped' | 'done';
  main?: MainAction;
  /** The one button beside the main one: Add a check, beside a review of documents (issue 198). */
  also?: MainAction;
}

/** The six display statuses (J5.1). */
export type DisplayStatus = 'waiting' | 'running' | 'stopped' | 'failed' | 'completed' | 'abandoned';

/** A run in the sidebar and on Home. */
export interface RunRow {
  run_id: string;
  workflow: string;
  title: string;
  status: string;
  display_status: DisplayStatus;
  state: string;
  next_step: NextStep;
  /** The one action the sidebar's row shows. */
  inline?: string;
  /** The label of the button that opens the run. */
  open: string;
  actions: Action[];
  /** A completed run with criteria not confirmed: listed under Waiting for you, with Record outcomes (J5.7, issue 289). */
  waiting?: boolean;
}

/** One item of the Ready to start list. */
export interface ReadinessItem {
  id: string;
  label: string;
  status: string;
  /** Every problem the check found, each with its fix. */
  problems: Problem[];
}

/** `prodcaptain home --json`. */
export interface HomeView {
  project: { id: string; worktree: string; repo?: string; base_branch?: string } | null;
  /**
   * How many contract documents need approval, with what that means: never amber (J11.1).
   * mapped is false when no contract role is mapped; main then sets the contracts up.
   */
  contracts?: { need: number; line: string; mapped?: boolean; main?: JourneyMain };
  setup?: Problem;
  progress: { runs: number; by_status: Record<string, number>; by_workflow: Record<string, Record<string, number>> };
  journeys: HomeJourneys;
  /** The Design and Backlog part: its runs, the plan items by publication status in the ledger, and the workflows whose cards it shows. */
  design_backlog: { design: Stage; backlog: Stage; issues: Record<string, number>; cards: string[] };
  /** The Docs progress (J6): the open issues with the docs label, null with a problem, and the date of the last completed doc triage, or "never". */
  docs?: Docs;
  workflows: Workflow[];
  newer_release: CheckResult;
  /** Dismisses the newer-release warning on Home; absent when there is none, or it was dismissed. */
  newer_release_dismiss?: Action;
  /** The operator dismissed this newer-release warning: Home doesn't show it. */
  newer_release_dismissed?: boolean;
  sidebar: { groups: { id: string; label: string; tone: string; count: number; runs: RunRow[] }[] };
  /** How many runs wait for the operator: the status bar's count. */
  waiting: number;
  runs: { waiting: RunRow[]; in_progress: RunRow[] };
  journey_drift?: { headline: string; line: string; cited_by: number[] };
}

/** Home's Docs progress (J6, D2), as Go counts it. */
export interface Docs {
  label?: string;
  open_issues: number | null;
  problem?: string;
  last_triage: string;
  last_triage_run?: string;
  cards: string[];
}

/** The journey graph Go draws from the draft: personas, journeys, and each journey's steps. */
export interface JourneyGraph {
  nodes: { id: string; kind: string; label: string; journey?: string; step?: string; persona?: string }[];
  edges: { from: string; to: string }[];
}

/** One step of a run's workflow, as Go computed it. */
export interface GraphNode {
  id: string;
  step: string;
  parent?: string;
  kind: string;
  label: string;
  state: string;
  role?: string;
  agent?: { role: string; provider: string; model?: string; effort?: string; account?: number };
  last_run?: { outcome: string; duration_ms: number; tokens?: { input: number; output: number; total: number } };
  iteration?: number;
  budget?: number;
  repair?: { attempts: number; budget: number; phase: string };
  badges: string[];
  actions: Action[];
  number?: number;
  card: { who?: string; status: string; tone: string; group?: string };
  /** The parked step's own main action. */
  main?: MainAction;
  /** Why each node action it doesn't offer now is unavailable, from Go. */
  unavailable?: Record<string, string>;
}

/** One document the contracts gate lists. */
export interface GateDoc {
  path: string;
  name: string;
  role: string;
  kind: 'contract' | 'reference';
  change: 'changed' | 'new' | 'unchanged';
  file: string;
  open: 'diff' | 'file' | 'none';
  base?: string;
  /** In a pull request's gate, its text as the merge would leave it. */
  text?: string;
  /** Why a changed document opens without its diff, or opens nothing. */
  note?: string;
  /** The journeys document's open questions, and what no journey covers. */
  open_questions?: string[];
  not_covered?: string[];
}

/** The pull request whose contract changes a gate approves (J3b.7). */
export interface GatePR {
  number: number;
  url: string;
  head: string;
  /** The head its readiness approved, when it differs from head. */
  ready_head?: string;
  /** The commits added since ready_head. */
  since?: string[];
  /** The contract documents it deletes. */
  deleted?: string[];
}

/**
 * One change a contracts gate explains (J3b.8, issue 321): the issue it
 * serves, with its title and link when known, the journey and the step it
 * adds, changes or removes, and what the operator sees or does there today
 * and after delivery, and why. A contract-only change names no step: today
 * and after are the obligation before and after.
 */
export interface Explained {
  issue: number;
  title?: string;
  url?: string;
  journey: string;
  step: string;
  change: 'added' | 'changed' | 'removed' | 'contract_only';
  today: string;
  /** Where today comes from: the code, the current contract, or neither, today saying what couldn't be established. */
  today_source: 'verified' | 'contract' | 'not_established';
  after: string;
  why: string;
}

/** The contracts gate a run waits at (J8.9). */
export interface GateView {
  title: string;
  line: string;
  manifest: string;
  manifest_sha256: string;
  git_sha: string;
  base_git_sha?: string;
  pr?: GatePR;
  /** What the changes mean for the operator, shown above the documents; absent when the run saved none. */
  explanation?: Explained[];
  explanation_line?: string;
  documents: GateDoc[];
  approve?: Action;
  footer: string;
}

/** `prodcaptain status <run> --json --graph`. */
export interface RunView {
  run_id: string;
  workflow: string;
  created_at: string;
  params?: Record<string, string>;
  project: string;
  worktree: string;
  dir: string;
  parent?: string;
  status: string;
  reason?: string;
  next?: string;
  /** Data is the park's own: the contracts gate's manifest and diff, or a question. */
  park?: { kind: string; step: string; reason: string; next?: string; data?: unknown };
  step?: string;
  allowed: Action[];
  graph: { nodes: GraphNode[]; edges: { from: string; to: string }[] };
  variables: { name: string; value: string | string[] | Record<string, string> }[];
  /** A journey-builder run's journey graph, as its last answer left it. */
  journeys?: JourneyGraph;
  /** The workflow's title, in plain words. */
  title: string;
  display_status: DisplayStatus;
  next_step: NextStep;
  /** When each run control the run doesn't allow becomes available. */
  unavailable: Record<string, string>;
  gate?: GateView;
  /** An approve-contracts run: what it did for the blocked run it was started for (J11.3). */
  continued?: Continued;
  /** A milestone run: its issues, warnings and report (J3b). */
  milestone?: MilestoneOutput;
  /** The actions a completed onboarding hands off to, the main action's first. */
  next_actions?: NextAction[];
  /** A completed onboarding's contract documents as they are now, with the project that holds them. */
  contracts?: RunContract[];
  summary?: {
    /** The pull request the run opened, once its summary is written. */
    pr?: { number: number; url: string } | null;
    handoff?: { summary: string; db_changes?: string[]; operator_actions?: string[] };
    answer?: { path: string; document: unknown };
  };
  /** The checks of the run's last certification, on check_tree, with their skipped tests (issue 289). */
  check_tree?: string;
  checks?: RecordedCheck[];
  /** The criteria the run couldn't confirm, listed after the merge too until each has its outcome (J3.10, issue 289). */
  criteria?: UnconfirmedCriterion[];
  /** What the run published on GitHub, from its run folder (issue 190). */
  publication?: Publication;
  /** The contract documents the run approved at its contracts gate (issue 190). */
  approved?: { path: string; role: string; changed: boolean }[];
  /** Whether the Output tab has something to show; a completed run without any doesn't offer Open output (issue 190). */
  has_output?: boolean;
  /** The GitHub issue the run works on, its title once a saved file gives it; absent for a run without a single issue (issue 320). */
  issue?: { number: number; title?: string };
  /** When the run first started, which a resume keeps; absent before its driver started (issue 320). */
  started_at?: string;
  /** The secret-scan findings the run waits on, or was set aside on (J3.11, issue 322). */
  secret_review?: SecretReview;
  /** The acceptance criteria the run found, before the implementation, to need a command the implementer can't execute, or why it couldn't check them (issue 68). */
  criteria_commands?: CriteriaCommands;
}

/** What a delivery found, before its implementation, of the criteria that need a command the implementer can't execute (issue 68): a warning, never a stop. */
export interface CriteriaCommands {
  /** Whether the step that reads the criteria answered. */
  checked: boolean;
  criteria: UnrunnableCriterion[];
  /** What kept it from checking, or what it left out. */
  warning?: string;
}

/** An acceptance criterion, the command that verifies it and why the implementer can't execute it (issue 68). */
export interface UnrunnableCriterion {
  criterion: string;
  command: string;
  reason: string;
}

/** A check's skipped tests: known, with their names, or unknown, with why; unknown is never none (issue 289). */
export interface SkippedTests {
  known: boolean;
  tests: string[];
  reason?: string;
}

/** An acceptance criterion the run couldn't confirm, and its outcome once recorded (J3.10, issue 289). */
export interface UnconfirmedCriterion {
  n: number;
  criterion: string;
  outcome: 'confirmed' | 'not-met' | null;
  note: string;
}

/** A criterion in words, as `prodcaptain status` says it. */
export function criterionText(c: UnconfirmedCriterion): string {
  if (c.outcome === null) {
    return `${c.n}. ${c.criterion}: not confirmed`;
  }
  return `${c.n}. ${c.criterion}: ${c.outcome}${c.note ? ` (${c.note})` : ''}`;
}

/** One check of a run's last certification (J3.5). */
export interface RecordedCheck {
  id: string;
  status: string;
  skipped?: SkippedTests;
  log?: string;
}

/** A check's skipped tests in words, as the CLI and the readiness comment say them. */
export function skippedText(s: SkippedTests): string {
  if (!s.known) {
    return `skipped tests unknown: ${s.reason ?? ''}`;
  }
  if (s.tests.length === 0) {
    return 'no test skipped';
  }
  return `${s.tests.length === 1 ? '1 test' : `${s.tests.length} tests`} skipped: ${s.tests.join(', ')}`;
}

/** What a run published: its issues, the Project, and what it created on GitHub (issue 190). */
export interface Publication {
  kind?: string;
  /** The run drafted issues to publish; without, as after onboarding's setup alone, only setup shows. */
  drafted: boolean;
  /** A step that sets up GitHub ran; only then does an empty setup mean nothing was missing. */
  set_up: boolean;
  issues: PublishedIssue[];
  created: number;
  reused: number;
  failed: number;
  pending: number;
  project?: { owner: string; number: number; url?: string; status: string };
  /** publish.place's result: placed, skipped without a Project, or absent before it ran. */
  placed?: string;
  setup: { where: string; labels: string[]; milestones: string[]; status_options: string[] }[];
  warnings: string[];
}

export interface PublishedIssue {
  item_id: string;
  repo: string;
  title: string;
  /** created, reused, failed or pending. */
  status: string;
  url?: string;
  number?: number;
  /** Only the operator does it, as the release-readiness issue. */
  operator: boolean;
  missing: string[];
}

/** `prodcaptain config get --json`. */
export interface ConfigView {
  roles?: Record<string, Record<string, string | undefined>>;
  budgets?: Record<string, number>;
  models?: Record<string, { id: string; label?: string; efforts?: string[]; family?: string }[]>;
  /** Where CI runs for every project (issue 325): hosted or local. */
  ci?: { mode?: string };
  keys: string[];
  providers: string[];
  model_fields: string[];
  accounts: {
    provider: string;
    n: number;
    label?: string;
    billing: string;
    order: number;
    refused?: string;
    actions: Action[];
  }[];
  /** The open folder's project, whose values win over these (issue 272); absent without one, and no_project says why. */
  project?: ConfigProject;
  no_project?: string;
  /** The CI setup of every project whose next run uses Local CI, read now, each ready or not (issue 81). */
  local_ci?: CISetup[];
  /** What the operator is told before turning Local CI on (issue 81). */
  local_ci_notice?: string;
}

/**
 * A project's CI setup for the mode its next run uses (J1.6, issue 81), as
 * config get, config set, profile set and ci status give it. In Local CI it
 * is ready only once every step but a note is done; on GitHub-hosted CI it
 * is not ready while the repository is still set up for Local CI.
 */
export interface CISetup {
  project: string;
  repo?: string;
  mode: 'hosted' | 'local';
  ready: boolean;
  steps: CIStep[];
}

/**
 * One step of a CI setup: done, missing (a run on Local CI is refused),
 * warning (the setup isn't ready) or note. action is the command that does
 * it, when ProdCaptain can, with label its button's words; confirm, when it
 * changes the repository on GitHub, names the repository and the change. A
 * step that needs a pull request says so, with the text to add.
 */
export interface CIStep {
  id: string;
  status: 'done' | 'missing' | 'warning' | 'note';
  message: string;
  fix?: string;
  action?: string[];
  label?: string;
  confirm?: { title: string; body: string; yes: string };
  pull_request?: boolean;
  text?: string;
}

/** What config set and profile set of ci.mode answer with (issue 81): the mode chosen, the notice, and each project it applies to. */
export interface CIReport {
  mode: 'hosted' | 'local';
  notice?: string;
  projects: CISetup[];
}

/**
 * The project's setup, as `prodcaptain setup --review --json` gives it (J1.7,
 * issue 350): what the operator allowed, what ProdCaptain worked out and
 * repaired, each outstanding requirement as a question with its answer
 * buttons and the deliveries waiting for it, the last known results, and the
 * view's buttons. Go decides every button and whether it is available.
 */
export interface SetupView {
  project: string;
  permissions: { id: string; allowed: boolean; text: string }[];
  worked_out: { text: string; source: string }[];
  repairs: { id: string; run: string; at: string; versions?: string; text: string }[];
  missing: SetupRequirement[];
  proposals: { check: string; text: string; from?: string; command?: string }[];
  diagnosis: SetupDiagnosis | null;
  /** The diagnosis or fix at work, with the check it is on, or null. */
  working: SetupWork | null;
  run_in_progress?: string;
  buttons: SetupButton[];
  /** What the command that answered did, when it changed something. */
  changed?: string;
  fix?: { fixed: { id: string; repair: string; state: string }[]; questions: { checks: string[]; text: string; answer: string }[] };
  continued?: string[];
}

export interface SetupRequirement {
  text: string;
  check: string;
  deliveries: { run: string; issue?: string; since: string }[];
  answers: SetupAnswer[];
}

/** A button of the setup view: the command it runs, or when it will be available. */
export interface SetupButton {
  id: string;
  label: string;
  argv: string[];
  available: boolean;
  when?: string;
}

export interface SetupAnswer extends SetupButton {
  params?: Record<string, string>;
}

export interface SetupWork {
  form: 'diagnose' | 'fix';
  for?: string;
  check?: string;
  n?: number;
  of?: number;
  waiting_for?: string;
  since: string;
}

export interface SetupDiagnosis {
  at: string;
  for?: string;
  checks: { id: string; required: boolean; state: 'ready' | 'repairable' | 'operator' | 'code'; reason: string; next?: string; repair?: string }[];
  uncovered: { id: string; command: string; runner: string; source: string; why: string }[];
}

/** Where a value a run pins comes from. */
export type ValueSource = 'project' | 'settings' | 'default';

/** The open folder's project on Settings: each key of keys as its next run pins it, and where that comes from. */
export interface ConfigProject {
  id: string;
  path: string;
  /** Null is no value: the CLI's own default. */
  values: Record<string, { value: string | number | null; source: ValueSource }>;
  /** The providers the profile lists its own models for, which replace the settings' lists for it. */
  model_lists: string[];
  /** Why a run of the project is refused with these values. */
  problem?: string;
}

/** One contract document on a completed onboarding's Run screen: its state now, and whether the run drafted it. */
export interface RunContract {
  role: string;
  path: string;
  state: string;
  missing?: boolean;
  drafted?: boolean;
  project: string;
}

/** One document of the Contracts screen: a contract document of the profile, or an ADR (J11.1). */
export interface ContractDoc {
  role: string;
  path: string;
  section?: string;
  sha256?: string;
  state: 'approved' | 'changed' | 'not_approved' | 'unknown';
  problem?: string;
  /** Its state with what it means, and its main action. */
  approval: { state: string; sha256?: string; problem?: string; line?: string; main?: JourneyMain };
  cited_by: Citation[];
  /** It may join a selection to review. */
  selectable: boolean;
  /** Open document opens it. */
  open: boolean;
  /** The project that holds it, and its checkout when that isn't this project. */
  project: string;
  worktree?: string;
  missing?: boolean;
}

/** `prodcaptain contracts --json`: the Contracts screen (J11.1, J11.2). */
export interface ContractsView {
  project: { id: string; worktree: string; repo?: string; base_branch?: string };
  lifecycle: string;
  line: string;
  documents: ContractDoc[];
  need: number;
  main?: JourneyMain;
  /** Reviews a selection: argv with param set to the chosen paths, separated by commas. */
  review?: { argv: string[]; param: string };
  citations_problem?: string;
  /** False when no contract role is mapped: main sets the contracts up. */
  mapped: boolean;
  /** The project that holds the documents, when it isn't this one. */
  source?: { id: string; worktree: string; repo?: string; base_branch?: string };
  /** Why the project that holds the contracts can't be read. */
  problem?: string;
}

/** A milestone run's output (J3b): each issue it picked and what became of it, each other open issue that waits and why (issue 203), its warnings, and its report. */
export interface MilestoneOutput {
  milestone: { number: number; title: string; url: string };
  issues: MilestoneIssue[];
  /** Absent from a view of a build before issue 203. */
  waiting?: { issue: number; title: string; reason: string }[];
  warnings: string[];
  /** The report on each open issue, before the first started (J3b.5). */
  report?: {
    at: string;
    issues: { issue: number; title: string; result: 'ready' | 'contract_approval' | 'unclear' | 'hidden_dependency'; why: string }[];
    warning?: string;
  };
  /** While the run waits for its account's usage limit to reset (J3b.3, issue 218): the issue it then resumes, its child run and when. The issue's reason says so too. */
  quota_wait?: { issue: number; title: string; child: string; retry_at?: string };
  /** The round that approves the contract changes the issues need, before the first one starts (J3b.8, issue 276), once the run decided it. Absent from a view of a build before issue 276. */
  round?: MilestoneRound;
  /** The milestone's release-candidate branch the run delivered to, with the link that compares it with the base branch (J3b.9, J3b.10, issue 324). Absent for a run that delivered to the base branch. */
  rc?: { branch: string; base: string; compare: string; described?: boolean };
  /** The promotion of the release-candidate branch to the base branch, once a promote-milestone run opened its pull request (J3b.11, issue 324). */
  promotion?: MilestonePromotion;
}

/** A release-candidate branch's promotion (J3b.11): its run and pull request, its state, the conflict that keeps it from merging, and once merged, the issues it closed, left open and left out, each with why. */
export interface MilestonePromotion {
  run: string;
  pr?: { number: number; url: string };
  state: 'open' | 'merged' | 'closed';
  conflict?: string;
  /** The merge commit, while the run waits for the operator to check a merge of other revisions than the ones it showed. It stays once the promotion is recorded. */
  moved?: string;
  commit?: string;
  closed?: number[];
  left_open?: { issue: number; title: string; reason: string }[];
  left_out?: { issue: number; title: string; reason: string }[];
}

/** A milestone run's round (J3b.8): none, and why; or its issues, whether the gate approved it, the documents it changed with their parts to be filled in later, its pull request, whether it is merged, and the issues whose contract changes it merged that the run didn't deliver. */
export interface MilestoneRound {
  needed: boolean;
  why?: string;
  issues: { issue: number; title: string; result: string; why: string }[];
  /** The issues that need no contract change, once the round's designer listed them (issue 288). */
  no_change?: number[];
  /** Each install or proof by hand an issue needs before its delivery, with the operator's answer: an issue with one not done yet waits (issue 288). */
  by_hand?: { issue: number; kind: 'install' | 'proof'; what: string; answer: 'done' | 'not_yet' }[];
  approved: boolean;
  docs: { path: string; later: string[] }[];
  pr?: { number: number; url: string };
  merged: boolean;
  undelivered: { issue: number; title: string; result: string; why: string }[];
}

/** One issue a milestone run picked: its state, its pull request, why, its saved changes and next action. */
export interface MilestoneIssue {
  issue: number;
  title: string;
  state: string;
  child?: string;
  pr?: { number: number; url: string };
  reason?: string;
  next?: string;
  patch?: string;
  /** The contract documents its pull request changed, merged without a separate approval: it only filled in what the round marked to be filled in later (issue 276). */
  filled?: string[];
  /** The contract documents its pull request changed, merged without a separate approval: it only added lines that describe the issue to the architecture, under ADR-027 (issue 288). */
  described?: string[];
  /** The secret-scan findings its child stopped on, by place, never by value: its run's review decides each (J3.11, issue 322). */
  secrets?: { path: string; line?: number; decision?: string; state: string }[];
}

/**
 * The review of the secret-scan findings a run waits on, or was set aside on
 * (J3.11, issue 322): each by its place and state, never its value, with the
 * commands that decide it, and where Open file opens it.
 */
export interface SecretReview {
  title: string;
  line: string;
  tree: string;
  base?: string;
  findings: SecretFinding[];
  footer: string;
}

/** One finding: open is 'file' when the worktree holds its line as scanned, else 'tree', which open_note explains. */
export interface SecretFinding {
  path: string;
  line?: number;
  place: string;
  decision?: 'threat' | 'false-positive';
  state: 'undecided' | 'remediate' | 'pending';
  status: string;
  open: 'file' | 'tree';
  file?: string;
  open_note?: string;
  /** threat and false_positive, each as its command; an env file has no false_positive. */
  actions: Action[];
}

/** What an approve-contracts run's contract.continue did for the run it was started for (J11.3). */
export interface Continued {
  for: string;
  continued: boolean;
  status?: string;
  line: string;
}
