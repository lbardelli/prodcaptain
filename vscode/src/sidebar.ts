// The sidebar (ADR-017): a webview view that draws the runs `prodcaptain home
// --json` groups, from the same bundle as the panel. Go decides every group,
// each run's status, sentence and the actions it allows; this posts the
// latest Home to the view and hands each message to the shim, after the
// router checked it.
import * as vscode from 'vscode';
import { Refusal } from './commandTable';
import type { Connection } from './panel';
import { pageHtml, webviewOptions } from './page';
import { parseMessage, Route, WebviewMessage } from './router';

export const SIDEBAR_VIEW = 'prodcaptain.sidebar';

/** An action a view model allows: its CLI command, as argv after the binary. */
export interface ViewAction {
  id: string;
  argv: string[];
  params?: { name: string; required: boolean; default?: string }[];
}

/** One run as Home lists it, with the parts the shim reads. */
export interface RunRow {
  run_id: string;
  workflow: string;
  title?: string;
  display_status: string;
  next_step?: { headline: string };
  actions: ViewAction[];
}

/** The parts of `prodcaptain home --json` the shim reads. */
export interface HomeSnapshot {
  sidebar?: { groups: { id: string; label: string; runs: RunRow[] }[] };
  waiting?: number;
  workflows?: { name: string; title?: string; summary?: string }[];
  setup?: { message: string; fix: string };
}

/** What the sidebar's messages ask of the shim. */
export interface SidebarHost {
  handle(msg: WebviewMessage, post: (m: unknown) => Thenable<boolean>): Promise<void>;
  log(message: string): void;
  /**
   * The webview has loaded, as it does each time the view becomes visible
   * again: the host reads Home afresh, since a stopped watch may have left
   * the last one old.
   */
  loaded(): void;
}

export class Sidebar implements vscode.WebviewViewProvider {
  private home: HomeSnapshot | undefined;
  private message_: string | undefined;
  private route: Route | undefined;
  private connection: Connection = { live: 'off' };
  view: vscode.WebviewView | undefined;
  /** Every message posted, for the tests' sake. */
  readonly posted: unknown[] = [];

  constructor(
    private readonly extensionUri: vscode.Uri,
    private readonly host: SidebarHost,
  ) {}

  resolveWebviewView(view: vscode.WebviewView): void {
    this.view = view;
    view.webview.options = webviewOptions(this.extensionUri);
    view.webview.html = pageHtml(view.webview, this.extensionUri, 'sidebar');
    view.webview.onDidReceiveMessage((raw) => {
      this.receive(raw).catch((e: Error) => this.host.log(`sidebar message failed: ${e.message}`));
    });
    view.onDidDispose(() => {
      if (this.view === view) {
        this.view = undefined;
      }
    });
  }

  /** The latest Home read, if the latest read succeeded. */
  get latest(): HomeSnapshot | undefined {
    return this.home;
  }

  /** What the sidebar says instead of runs: why there is no Home, or the setup problem. */
  get message(): string | undefined {
    return this.message_;
  }

  /** Every run of the latest Home, each once. */
  get runs(): RunRow[] {
    return (this.home?.sidebar?.groups ?? []).flatMap((g) => g.runs);
  }

  /** Shows a new Home, or a message when there is none to show, with the live updates' state. */
  update(home: HomeSnapshot | undefined, message?: string, connection?: Connection): void {
    this.home = home;
    this.message_ = message ?? (home?.setup ? `${home.setup.message}. Fix: ${home.setup.fix}` : undefined);
    if (connection) {
      this.connection = connection;
    }
    void this.postHome();
  }

  /** The live updates changed state: the sidebar's foot says so. */
  connect(connection: Connection): void {
    this.connection = connection;
    void this.postHome();
  }

  /** The panel shows route: the sidebar marks its screen or run. */
  select(route: Route): void {
    this.route = route;
    void this.post({ type: 'route', route });
  }

  private postHome(): Thenable<boolean> {
    return this.post({ type: 'home', home: this.home, live: this.connection.live, ...(this.message_ ? { message: this.message_ } : {}) });
  }

  private post(m: unknown): Thenable<boolean> {
    this.posted.push(m);
    if (this.posted.length > 100) {
      this.posted.shift();
    }
    return this.view?.webview.postMessage(m) ?? Promise.resolve(false);
  }

  /** Routes one message of the view; exported through the handler for the tests. */
  async receive(raw: unknown): Promise<void> {
    let msg: WebviewMessage;
    try {
      msg = parseMessage(raw);
    } catch (e) {
      if (e instanceof Refusal) {
        this.host.log(`refused a sidebar message: ${e.message}`);
        await this.post({ type: 'refused', message: e.message });
        return;
      }
      throw e;
    }
    if (msg.type === 'ready') {
      this.host.loaded();
      await this.postHome();
      if (this.route) {
        await this.post({ type: 'route', route: this.route });
      }
      return;
    }
    await this.host.handle(msg, (m) => this.post(m));
  }
}
