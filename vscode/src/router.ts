// What the webview may ask the shim, and what a command's result may ask it
// to open. Both come from outside the shim, so both are checked here before
// anything runs: a webview message must be one of these shapes, and its
// action one entry of the command table.
import { match, Refusal, request, Request } from './commandTable';

/** The panel's four screens (ADR-007). */
export const SCREENS = ['home', 'config', 'run', 'journeys'] as const;
export type Screen = (typeof SCREENS)[number];

/**
 * Where the panel is: a screen, and the run the run screen shows. The
 * journeys screen shows the journeys, or, with a run, that journey-builder
 * run's question beside its journey graph.
 */
export interface Route {
  screen: Screen;
  runId?: string;
}

export type WebviewMessage =
  /** The webview loaded, or became visible again, and wants a fresh snapshot. */
  | { type: 'ready' }
  | { type: 'navigate'; route: Route }
  /** The launch form wants a picker's list, by the kind the view model names. */
  | { type: 'pick'; kind: string; request: Request }
  /**
   * An action a view model offered, as its argv, with the operator's
   * parameter values; id, when given, comes back on the action's outcome.
   */
  | { type: 'action'; request: Request; id?: number };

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

/** A route the router can show; refused otherwise. */
export function parseRoute(v: unknown): Route {
  if (!isRecord(v) || !SCREENS.includes(v.screen as Screen)) {
    throw new Refusal(`a route names one of the screens ${SCREENS.join(', ')}`);
  }
  const screen = v.screen as Screen;
  if (screen === 'journeys' && v.runId === undefined) {
    return { screen };
  }
  if (screen !== 'run' && screen !== 'journeys') {
    return { screen };
  }
  // A run's screen reads `status <run> --graph`, so its run must fit the table.
  const runId = typeof v.runId === 'string' ? v.runId : '';
  request('status-graph', { run: runId });
  return { screen, runId };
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
    case 'navigate':
      return { type: 'navigate', route: parseRoute(raw.route) };
    case 'pick': {
      const kind = typeof raw.kind === 'string' ? raw.kind : '';
      return { type: 'pick', kind, request: request('pick', { kind }) };
    }
    case 'action': {
      const id = messageId(raw);
      if (raw.id !== undefined && id === undefined) {
        throw new Refusal('an action id is a whole number from 0');
      }
      const accepted = match(Array.isArray(raw.argv) ? raw.argv : [], stringRecord(raw.params, 'params'));
      return id === undefined ? { type: 'action', request: accepted } : { type: 'action', request: accepted, id };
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
    case 'journeys':
      return route.runId === undefined ? request('home') : request('status-graph', { run: route.runId });
    case 'config':
      return request('config-get');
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
