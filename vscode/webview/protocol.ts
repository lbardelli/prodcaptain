// What the webview receives and sends, and the view models it draws. Every
// value comes from a prodcaptain --json command, through the shim: the webview
// keeps no state of ProdCaptain's and decides nothing (ADR-006, P22). Each
// action it can send is one a view model listed, or a config set of a key
// the config view gave.
import type { PanelMessage } from '../src/panel';
import type { Route } from '../src/router';
import type { Envelope } from '../src/runner';

export type { Envelope, PanelMessage, Route };

/** What the webview posts to the shim, which checks it against its router. */
export type WebviewMessage =
  | { type: 'ready' }
  | { type: 'navigate'; route: Route }
  /** Asks for the list of the picker a view model's parameter names. */
  | { type: 'pick'; kind: string }
  /** id is this action's own number: its outcome comes back with it. */
  | { type: 'action'; argv: string[]; params?: Record<string, string>; id: number };

/** The part of VS Code's webview API the webview uses. */
export interface VsCodeApi {
  postMessage(message: WebviewMessage): void;
  setState(state: { route: Route }): void;
}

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
}

export interface CheckResult {
  id: string;
  status: string;
  summary: string;
  problems: Problem[];
}

/** `prodcaptain home --json`. */
export interface HomeView {
  project: { id: string; worktree: string; repo?: string; base_branch?: string } | null;
  setup?: Problem;
  progress: { runs: number; by_status: Record<string, number>; by_workflow: Record<string, Record<string, number>> };
  workflows: {
    name: string;
    description?: string;
    checks: CheckResult[];
    ready: boolean;
    actions: Action[];
  }[];
  newer_release: CheckResult;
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
}

/** `prodcaptain status <run> --json --graph`. */
export interface RunView {
  run_id: string;
  workflow: string;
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
  summary?: {
    handoff?: { summary: string; db_changes?: string[]; operator_actions?: string[] };
    answer?: { path: string; document: unknown };
  };
}

/** `prodcaptain config get --json`. */
export interface ConfigView {
  roles?: Record<string, Record<string, string | undefined>>;
  budgets?: Record<string, number>;
  models?: Record<string, { id: string; label?: string; efforts?: string[]; family?: string }[]>;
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
}
