// The one WebviewPanel, with its serializer and router (ADR-007). The panel
// shows one route at a time. Each time the webview loads, or becomes visible
// again (retainContextWhenHidden is off, so it reloads), it asks for a fresh
// snapshot, which the shim reads from prodcaptain. Messages from the webview are
// checked by the router before anything runs.
import { randomBytes } from 'node:crypto';
import * as vscode from 'vscode';
import { Refusal } from './commandTable';
import { parseMessage, parseRoute, Route, snapshotRequest } from './router';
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
  | { type: 'result'; envelope: Envelope }
  | { type: 'refused'; message: string }
  | { type: 'failed'; message: string };

export class PanelManager implements vscode.WebviewPanelSerializer<{ route?: unknown }> {
  private panel: vscode.WebviewPanel | undefined;
  private route: Route = { screen: 'home' };
  /** Counts snapshot requests, so only the latest one's answer is posted. */
  private snapshots = 0;
  /** The number of the snapshot request whose answer was posted last. */
  private postedRequest = 0;
  /** How many snapshot requests have had their answer, posted or not. */
  private answered = 0;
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
        await this.post({ type: 'refused', message: e.message });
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
      case 'action':
        try {
          await this.post({ type: 'result', envelope: await this.host.act(msg.request) });
        } catch (e) {
          await this.post({ type: 'failed', message: (e as Error).message });
        }
        await this.sendSnapshot();
        return;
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
    panel.webview.html = html(randomBytes(16).toString('base64'), panel.webview.cspSource);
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
      m = { type: 'snapshot', route, envelope: await this.host.read(snapshotRequest(route)) };
    } catch (e) {
      m = { type: 'failed', message: (e as Error).message };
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
 * The webview's page: a nonce-based CSP, and a script that asks for a
 * snapshot on load, keeps its route as the serializer's state, and shows what
 * the shim sends. The screens themselves are drawn by a later webview bundle.
 */
function html(nonce: string, cspSource: string): string {
  return `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="UTF-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src ${cspSource}; style-src ${cspSource} 'nonce-${nonce}'; script-src 'nonce-${nonce}';">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>ProdCaptain</title>
<style nonce="${nonce}">
body { font-family: var(--vscode-font-family); color: var(--vscode-foreground); }
nav button { margin-right: 4px; }
pre { white-space: pre-wrap; word-break: break-word; }
</style>
</head>
<body>
<nav>
<button data-screen="home">Home</button><button data-screen="config">Config</button><button data-screen="journeys">Journeys</button>
</nav>
<h1 id="title">ProdCaptain</h1>
<p id="notice"></p>
<pre id="body"></pre>
<script nonce="${nonce}">
const vscode = acquireVsCodeApi();
const title = document.getElementById('title');
const notice = document.getElementById('notice');
const body = document.getElementById('body');
for (const b of document.querySelectorAll('nav button')) {
  b.addEventListener('click', () => vscode.postMessage({ type: 'navigate', route: { screen: b.dataset.screen } }));
}
window.addEventListener('message', (e) => {
  const m = e.data;
  if (m.type === 'snapshot') {
    vscode.setState({ route: m.route });
    title.textContent = m.route.screen === 'run' ? 'Run ' + m.route.runId : m.route.screen;
    notice.textContent = m.envelope.error ? m.envelope.error.message : '';
    body.textContent = JSON.stringify(m.envelope.result ?? null, null, 2);
  } else if (m.type === 'refused' || m.type === 'failed') {
    notice.textContent = m.message;
  } else if (m.type === 'result' && m.envelope.error) {
    notice.textContent = m.envelope.error.message;
  }
});
vscode.postMessage({ type: 'ready' });
</script>
</body>
</html>`;
}
