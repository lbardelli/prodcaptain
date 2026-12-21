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
  params?: { name: string; required: boolean; default?: string }[];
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
