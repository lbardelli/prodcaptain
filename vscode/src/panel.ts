// The one WebviewPanel, with its serializer and router (ADR-007). The panel
// shows one route at a time. Each time the webview loads, or becomes visible
// again (retainContextWhenHidden is off, so it reloads), it asks for a fresh
// snapshot, which the shim reads from prodcaptain. Messages from the webview are
// checked by the router before anything runs.
import { randomBytes } from 'node:crypto';
import * as vscode from 'vscode';
import { Refusal } from './commandTable';
import { messageId, parseMessage, parseRoute, Route, Screen, snapshotRequest } from './router';
import { Envelope } from './runner';
import type { Request } from './commandTable';

export const VIEW_TYPE = 'prodcaptain.main';

/** What the panel needs from the rest of the shim. */
export interface PanelHost {
  read(r: Request): Promise<Envelope>;
  /** Runs an action the router accepted, and opens any terminal it asks for. */
  act(r: Request): Promise<Envelope>;
  log(message: string): void;
}

/** What the shim posts to the webview. */
export type PanelMessage =
  | { type: 'snapshot'; route: Route; envelope: Envelope }
  /** The route's read failed, so there is no snapshot of it to draw. */
  | { type: 'snapshot-failed'; route: Route; message: string }
  /** A picker's list, or why it could not be read. */
  | { type: 'picked'; kind: string; envelope: Envelope }
  | { type: 'pick-failed'; kind: string; message: string }
  /** An action's outcome, each with the id the action carried, if any. */
  | { type: 'result'; envelope: Envelope; id?: number }
  | { type: 'refused'; message: string; id?: number }
  | { type: 'failed'; message: string; id?: number };

/**
 * The start of a new run that r asks for, which its envelope names: the
 * workflow to run, or the run to run again. Undefined for any other command.
 */
function startOf(r: Request): string | undefined {
  switch (r.spec.id) {
    case 'run':
      return `run ${r.values.workflow}`;
    case 'rerun':
      return `rerun ${r.values.run}`;
    default:
      return undefined;
  }
}

/**
 * The screen a run started from the extension opens on: a journey-builder
 * run on its Journey builder screen, where its first question shows beside
 * the journey graph (J9.1), any other run on its canvas.
 */
export function startedScreen(envelope: Envelope): Screen {
  return (envelope.result as { workflow?: unknown } | undefined)?.workflow === 'journey-builder' ? 'journeys' : 'run';
}

/** The id field of an outcome: the action's id, or nothing. */
function withId(id: number | undefined): { id?: number } {
  return id === undefined ? {} : { id };
}

export class PanelManager implements vscode.WebviewPanelSerializer<{ route?: unknown }> {
  private panel: vscode.WebviewPanel | undefined;
  private route: Route = { screen: 'home' };
  /** Counts snapshot requests, so only the latest one's answer is posted. */
  private snapshots = 0;
  /** The number of the snapshot request whose answer was posted last. */
  private postedRequest = 0;
  /** How many snapshot requests have had their answer, posted or not. */
  private answered = 0;
  /**
   * The starts of a run that have no outcome yet, by startOf. Kept here, as
   * the launch form and the Run screen lose their own state when the webview
   * reloads or shows another screen.
   */
  private readonly starting = new Set<string>();
  /** Every message posted, for the tests' and the output channel's sake. */
  readonly posted: PanelMessage[] = [];

  constructor(
    private readonly extensionUri: vscode.Uri,
    private readonly host: PanelHost,
  ) {}

  get current(): Route {
    return this.route;
  }

  /** How many snapshot requests have started. */
  get snapshotsStarted(): number {
    return this.snapshots;
  }

  /** How many snapshot requests have had their answer, posted or not. */
  get snapshotsFinished(): number {
    return this.answered;
  }

  /** The number of the snapshot request whose answer was posted last. */
  get lastPostedSnapshot(): number {
    return this.postedRequest;
  }

  get isOpen(): boolean {
    return this.panel !== undefined;
  }

  /** Shows the panel at route, creating it the first time. */
  show(route: Route): void {
    this.route = route;
    if (this.panel) {
      this.panel.reveal();
      void this.sendSnapshot();
      return;
    }
    const panel = vscode.window.createWebviewPanel(VIEW_TYPE, 'ProdCaptain', vscode.ViewColumn.One, this.options());
    this.attach(panel);
  }

  /** The serializer: restores the panel VS Code reopens with the window. */
  async deserializeWebviewPanel(panel: vscode.WebviewPanel, state: { route?: unknown } | undefined): Promise<void> {
    try {
      this.route = parseRoute(state?.route);
    } catch {
      this.route = { screen: 'home' };
    }
    panel.webview.options = this.options();
    this.attach(panel);
  }

  /**
   * A run was deleted, from this panel or the sidebar: a screen on it has
   * nothing left to show, so it goes back to Home.
   */
  runDeleted(runId: string | undefined): void {
    if (this.leaveDeleted(runId)) {
      void this.refresh();
    }
  }

  /** Sends the route Home when it shows the deleted run, and says whether it did. */
  private leaveDeleted(runId: string | undefined): boolean {
    if (runId === undefined || this.route.runId !== runId) {
      return false;
    }
    this.route = { screen: 'home' };
    return true;
  }

  /** Reads the current route again, when watch says something changed. */
  async refresh(): Promise<void> {
    if (this.panel) {
      await this.sendSnapshot();
    }
  }

  /** Routes one webview message; exported through the handler for the tests. */
  async handleMessage(raw: unknown): Promise<void> {
    let msg;
    try {
      msg = parseMessage(raw);
    } catch (e) {
      if (e instanceof Refusal) {
        this.host.log(`refused a webview message: ${e.message}`);
        await this.post({ type: 'refused', message: e.message, ...withId(messageId(raw)) });
        return;
      }
      throw e;
    }
    switch (msg.type) {
      case 'ready':
        await this.sendSnapshot();
        return;
      case 'navigate':
        this.route = msg.route;
        await this.sendSnapshot();
        return;
      case 'pick':
        try {
          await this.post({ type: 'picked', kind: msg.kind, envelope: await this.host.read(msg.request) });
        } catch (e) {
          await this.post({ type: 'pick-failed', kind: msg.kind, message: (e as Error).message });
        }
        return;
      case 'action': {
        const start = startOf(msg.request);
        if (start !== undefined) {
          if (this.starting.has(start)) {
            const message = `prodcaptain ${start} is already starting a run. Once that run shows in the sidebar, you can start another.`;
            await this.post({ type: 'refused', message, ...withId(msg.id) });
            return;
          }
          this.starting.add(start);
        }
        try {
          const from = this.route;
          const envelope = await this.host.act(msg.request).finally(() => this.starting.delete(start ?? ''));
          await this.post({ type: 'result', envelope, ...withId(msg.id) });
          // A deleted run has no screen left: a screen on it goes back to Home.
          if (msg.request.spec.id === 'delete' && !envelope.error) {
            this.leaveDeleted(msg.request.values.run);
          }
          // A new run opens on its screen, unless the operator has gone to
          // another screen meanwhile.
          if (start !== undefined && !envelope.error && envelope.run_id && this.route === from) {
            this.route = parseRoute({ screen: startedScreen(envelope), runId: envelope.run_id });
          }
        } catch (e) {
          await this.post({ type: 'failed', message: (e as Error).message, ...withId(msg.id) });
        }
        await this.sendSnapshot();
        return;
      }
    }
  }

  dispose(): void {
    this.panel?.dispose();
  }

  private options(): vscode.WebviewPanelOptions & vscode.WebviewOptions {
    return {
      enableScripts: true,
      retainContextWhenHidden: false,
      localResourceRoots: [vscode.Uri.joinPath(this.extensionUri, 'dist')],
    };
  }

  private attach(panel: vscode.WebviewPanel): void {
    this.panel = panel;
    const dist = (name: string) => panel.webview.asWebviewUri(vscode.Uri.joinPath(this.extensionUri, 'dist', name)).toString();
    panel.webview.html = html(randomBytes(16).toString('base64'), panel.webview.cspSource, dist('webview.js'), dist('webview.css'));
    panel.webview.onDidReceiveMessage((m) => {
      this.handleMessage(m).catch((e: Error) => this.host.log(`webview message failed: ${e.message}`));
    });
    panel.onDidDispose(() => {
      if (this.panel === panel) {
        this.panel = undefined;
      }
    });
  }

  /**
   * Reads the current route and posts it. Reads can overlap (navigation,
   * actions, watch), and finish in any order: an answer is posted only when
   * no later request has started, so an older read never replaces a newer one.
   */
  private async sendSnapshot(): Promise<void> {
    const n = ++this.snapshots;
    const route = this.route;
    let m: PanelMessage;
    try {
      const envelope = await this.host.read(snapshotRequest(route));
      // A run that no longer exists, deleted from a terminal or gone any
      // other way, has no screen left: its screen goes back to Home, unless
      // a later read or the operator has moved on meanwhile.
      if (route.runId !== undefined && envelope.error?.kind === 'run_not_found' && n === this.snapshots && this.route === route) {
        this.answered++;
        this.route = { screen: 'home' };
        return this.sendSnapshot();
      }
      m = { type: 'snapshot', route, envelope };
    } catch (e) {
      m = { type: 'snapshot-failed', route, message: (e as Error).message };
    }
    this.answered++;
    if (n === this.snapshots) {
      this.postedRequest = n;
      await this.post(m);
    }
  }

  private async post(m: PanelMessage): Promise<void> {
    this.posted.push(m);
    if (this.posted.length > 100) {
      this.posted.shift();
    }
    await this.panel?.webview.postMessage(m);
  }
}

/**
 * The webview's page: a nonce-based CSP, the styles, with the canvas's
 * (dist/webview.css), and the React bundle (dist/webview.js), which draws the screens from the snapshots the shim
 * posts. Nothing else loads: localResourceRoots is dist/ only.
 */
function html(nonce: string, cspSource: string, script: string, styles: string): string {
  return `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="UTF-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src ${cspSource}; style-src ${cspSource} 'nonce-${nonce}'; script-src 'nonce-${nonce}';">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>ProdCaptain</title>
<link rel="stylesheet" href="${styles}">
<style nonce="${nonce}">
body { font-family: var(--vscode-font-family); color: var(--vscode-foreground); }
nav button { margin-right: 4px; }
nav button[aria-current="page"] { font-weight: bold; }
pre { white-space: pre-wrap; word-break: break-word; }
.notice, [role="alert"] { color: var(--vscode-errorForeground); }
section { margin-bottom: 1.5em; }
ul.checks, ul.problems { list-style: none; padding-left: 0; }
ul.problems { padding-left: 1.5em; }
.mark { display: inline-block; width: 1.2em; font-weight: bold; }
.mark-ok { color: var(--vscode-testing-iconPassed); }
.mark-problem { color: var(--vscode-testing-iconFailed); }
.mark-warning { color: var(--vscode-editorWarning-foreground); }
.problem-message, .problem-fix { display: block; }
.workflow { border: 1px solid var(--vscode-panel-border); padding: 0.5em 1em; margin-bottom: 1em; }
.workflow.not-ready h3 { opacity: 0.7; }
label { display: inline-block; margin-right: 1em; }
.setting-label { display: inline-block; min-width: 6em; }
.setting { margin: 0.25em 0; }
input, select { background: var(--vscode-input-background); color: var(--vscode-input-foreground); border: 1px solid var(--vscode-input-border, transparent); }
dl { display: grid; grid-template-columns: max-content auto; gap: 0.25em 1em; }
dd { margin: 0; }
td, th { text-align: left; padding: 0.15em 1em 0.15em 0; }
</style>
</head>
<body>
<div id="root"></div>
<script nonce="${nonce}" src="${script}"></script>
</body>
</html>`;
}
