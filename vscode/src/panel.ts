// The one WebviewPanel, with its serializer and router (ADR-007). The panel
// shows one route at a time. Each time the webview loads, or becomes visible
// again (retainContextWhenHidden is off, so it reloads), it asks for a fresh
// snapshot, which the shim reads from prodcaptain. Messages from the webview are
// checked by the router before anything runs.
import * as vscode from 'vscode';
import { Refusal, request } from './commandTable';
import { pageHtml, webviewOptions } from './page';
import { BulkAction, HostCommand, messageId, parseMessage, parseRoute, Route, Screen, snapshotRequest, StartRoute } from './router';
import { Envelope } from './runner';
import type { Request } from './commandTable';

export const VIEW_TYPE = 'prodcaptain.main';

/** The binary in use and the live updates' state, for Settings → Connection and the sidebar. */
export interface Connection {
  binary?: string;
  version?: string;
  /** on: watch runs; starting: it is (re)starting; stopped: it gave up; off: prodcaptain is not set up. */
  live: 'on' | 'starting' | 'stopped' | 'off';
}

/** What the panel needs from the rest of the shim. */
export interface PanelHost {
  read(r: Request): Promise<Envelope>;
  /**
   * Runs an action the router accepted, and opens any terminal it asks for:
   * in folder, a workspace folder the operator chose, else the first.
   */
  act(r: Request, folder?: string): Promise<Envelope>;
  log(message: string): void;
  /** Opens a document the run's contracts gate lists, read again from prodcaptain. */
  openDoc?(runId: string, path: string): Promise<void>;
  /** Opens a contract document the Contracts screen lists (J11.1). */
  openContract?(path: string): Promise<void>;
  /** Opens a finding of the run's secret-scan review at its line, or says only the scanned tree holds it (J3.11). */
  openFinding?(runId: string, place: string): Promise<void>;
  /** Opens the project that holds the contracts, in a window of its own (#182). */
  openProject?(worktree: string, start?: StartRoute): Promise<void>;
  /** Carries out one of the shim's own commands. */
  hostCommand?(c: HostCommand): Promise<void>;
  /** An action on several selected runs. */
  bulk?(action: BulkAction, runs: string[]): Promise<unknown>;
  /** The panel now shows route, so the sidebar can mark it. */
  routed?(route: Route): void;
  /** The binary and live updates, which Settings shows. */
  connection?(): Connection;
  /** The workspace folders, which a setup workflow's form offers in a multi-root workspace. */
  folders?(): string[];
  /** Asks the operator for a Markdown or text file, and gives its path; undefined when they cancel (#189). */
  chooseFile?(): Promise<string | undefined>;
}

/** What the shim posts to the webview. */
export type PanelMessage =
  | { type: 'snapshot'; route: Route; envelope: Envelope; connection?: Connection; folders?: string[]; navigation?: number; pending?: number[] }
  /** The route's read failed, so there is no snapshot of it to draw. */
  | { type: 'snapshot-failed'; route: Route; message: string }
  /** A picker's list, or why it could not be read. */
  | { type: 'picked'; kind: string; envelope: Envelope }
  | { type: 'pick-failed'; kind: string; message: string }
  /**
   * The file chosen for a long value: `text-file`'s envelope, its name and
   * text or why it can't be used; no envelope when the operator chose none.
   */
  | { type: 'file-chosen'; param: string; envelope?: Envelope }
  | { type: 'file-failed'; param: string; message: string }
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
 * the journey graph (J9.1); an approve-contracts run where its contracts
 * gate shows in place, on the Journeys screen when it was started there
 * (J9.7), else on the Contracts screen (J11.2, J11.3); any other run on its
 * canvas.
 */
export function startedScreen(envelope: Envelope, from?: Route): Screen {
  switch ((envelope.result as { workflow?: unknown } | undefined)?.workflow) {
    case 'journey-builder':
      return 'journeys';
    case 'approve-contracts':
      return from?.screen === 'journeys' ? 'journeys' : 'contracts';
    default:
      return 'run';
  }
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
  /**
   * Counts the navigations: a route that opens a form (issue 198) opens it
   * once per navigation, never again on a refresh or a reload of the same
   * one. It starts from the clock, so no number recurs after a restart.
   */
  private navigations = Date.now();
  /** The number of the snapshot request whose answer was posted last. */
  private postedRequest = 0;
  /**
   * The last snapshot request started before an action finished: its answer,
   * and that of any earlier one, may predate the action, so it is never posted
   * after the action's outcome.
   */
  private beforeAction = 0;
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
  /**
   * The outcomes of actions held for the next webview to load: VS Code drops
   * a message to a hidden webview that keeps no context, and a webview still
   * loading has no listener yet. They are posted once the webview is ready,
   * so a run start it sent still drops its values (issue 189).
   */
  private undelivered: PanelMessage[] = [];
  /**
   * The actions running now, by the id the webview gave them. A snapshot names
   * them, with those whose outcome is held, so a webview that loaded again
   * knows which of its actions will still answer.
   */
  private readonly acting = new Set<number>();
  /**
   * Whether the webview has said it is ready since it last loaded. It loads
   * again each time the panel is shown, as it keeps no context when hidden.
   */
  private ready = false;
  /**
   * Counts the webview's loads: each attach and each hide starts one. A ready
   * counts only for the load it came from, so a ready whose snapshot was still
   * being read when the panel was hidden never lets an outcome through to the
   * next load, which has no listener yet (#81).
   */
  private loads = 0;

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
    this.navigations++;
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
      // A restored panel shows its screen, not a form it opened before.
      const { form: _form, ...route } = parseRoute(state?.route);
      this.route = route;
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
      case 'ready': {
        const load = this.loads;
        await this.sendSnapshot();
        if (load !== this.loads) {
          // Hidden while it read: the outcomes stay held for the next load's ready.
          return;
        }
        this.ready = true;
        // Every outcome this load has not said it received, in order: it may
        // have gone to an earlier load that was not listening yet.
        const outcomes = [...this.undelivered];
        for (const m of outcomes) {
          if (load !== this.loads || !this.undelivered.includes(m)) {
            continue;
          }
          await this.panel?.webview.postMessage(m);
        }
        // A read follows each outcome, as after an action: one held while the webview loaded gets it now.
        if (outcomes.length > 0) {
          await this.sendSnapshot();
        }
        return;
      }
      case 'received':
        this.undelivered = this.undelivered.filter((m) => !('id' in m) || m.id !== msg.id);
        return;
      case 'navigate':
        this.route = msg.route;
        this.navigations++;
        await this.sendSnapshot();
        return;
      case 'open-doc':
      case 'open-contract':
      case 'open-finding':
      case 'open-project':
      case 'host':
      case 'bulk':
        try {
          const h = this.host;
          const done =
            msg.type === 'open-doc'
              ? h.openDoc?.(msg.runId, msg.path)
              : msg.type === 'open-contract'
                ? h.openContract?.(msg.path)
                : msg.type === 'open-finding'
                  ? h.openFinding?.(msg.runId, msg.place)
                  : msg.type === 'open-project'
                    ? h.openProject?.(msg.worktree, msg.start)
                    : msg.type === 'host'
                      ? h.hostCommand?.(msg.command)
                      : h.bulk?.(msg.action, msg.runs);
          if (done === undefined) {
            throw new Refusal(`this panel has no ${msg.type}`);
          }
          await done;
        } catch (e) {
          await this.post({ type: 'failed', message: (e as Error).message });
        }
        return;
      case 'pick':
        try {
          await this.post({ type: 'picked', kind: msg.kind, envelope: await this.host.read(msg.request) });
        } catch (e) {
          await this.post({ type: 'pick-failed', kind: msg.kind, message: (e as Error).message });
        }
        return;
      case 'choose-file':
        try {
          if (!this.host.chooseFile) {
            throw new Refusal('this panel has no file dialog');
          }
          const path = await this.host.chooseFile();
          const envelope = path === undefined ? undefined : await this.host.read(request('text-file', { path }));
          await this.post({ type: 'file-chosen', param: msg.param, ...(envelope ? { envelope } : {}) });
        } catch (e) {
          await this.post({ type: 'file-failed', param: msg.param, message: (e as Error).message });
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
        if (msg.id !== undefined) {
          this.acting.add(msg.id);
        }
        try {
          const from = this.route;
          const envelope = await this.host.act(msg.request, msg.folder).finally(() => {
            this.starting.delete(start ?? '');
            this.beforeAction = this.snapshots;
          });
          await this.post({ type: 'result', envelope, ...withId(msg.id) });
          // A deleted run has no screen left: a screen on it goes back to Home.
          if (msg.request.spec.id === 'delete' && !envelope.error) {
            this.leaveDeleted(msg.request.values.run);
          }
          // A new run opens on its screen, unless the operator has gone to
          // another screen meanwhile.
          if (start !== undefined && !envelope.error && envelope.run_id && this.route === from) {
            this.route = parseRoute({ screen: startedScreen(envelope, from), runId: envelope.run_id });
          }
        } catch (e) {
          await this.post({ type: 'failed', message: (e as Error).message, ...withId(msg.id) });
        } finally {
          this.acting.delete(msg.id ?? NaN);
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
    return { ...webviewOptions(this.extensionUri), retainContextWhenHidden: false };
  }

  private attach(panel: vscode.WebviewPanel): void {
    this.panel = panel;
    this.ready = false;
    this.loads++;
    panel.onDidChangeViewState((e) => {
      if (!e.webviewPanel.visible) {
        this.ready = false;
        this.loads++;
      }
    });
    panel.webview.html = pageHtml(panel.webview, this.extensionUri, 'panel');
    panel.webview.onDidReceiveMessage((m) => {
      this.handleMessage(m).catch((e: Error) => this.host.log(`webview message failed: ${e.message}`));
    });
    panel.onDidDispose(() => {
      if (this.panel === panel) {
        this.panel = undefined;
        // A closed panel's webview state is gone: nothing is left to answer.
        this.undelivered = [];
      }
    });
  }

  /**
   * Reads the current route and posts it. Reads can overlap (navigation,
   * actions, watch), and finish in any order: an answer is posted only when
   * no later request has started, so an older read never replaces a newer one,
   * and only when it started after the last action finished, so a read from
   * before an action never replaces what the action answered.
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
      const connection = route.screen === 'settings' ? this.host.connection?.() : undefined;
      // Start a run's setup forms ask which folder in a multi-root workspace.
      const folders = route.screen === 'start' ? this.host.folders?.() : undefined;
      m = {
        type: 'snapshot',
        route,
        envelope,
        ...(connection ? { connection } : {}),
        ...(folders && folders.length > 1 ? { folders } : {}),
        ...(route.form ? { navigation: this.navigations } : {}),
        ...this.pendingIds(),
      };
    } catch (e) {
      m = { type: 'snapshot-failed', route, message: (e as Error).message };
    }
    this.answered++;
    if (n === this.snapshots && n > this.beforeAction) {
      this.postedRequest = n;
      this.host.routed?.(route);
      await this.post(m);
    }
  }

  private async post(m: PanelMessage): Promise<void> {
    this.posted.push(m);
    if (this.posted.length > 100) {
      this.posted.shift();
    }
    // An action's outcome counts as received only by a webview that said it
    // is ready: VS Code's true means only that the webview was live.
    const outcome = (m.type === 'result' || m.type === 'refused' || m.type === 'failed') && m.id !== undefined;
    if (outcome && this.panel) {
      // Held until the webview says it received it: postMessage's true says
      // only that it was posted, not that a listener had it (#81).
      this.hold(m);
      if (!this.ready) {
        return;
      }
    }
    await this.panel?.webview.postMessage(m);
  }

  /** The actions that will still answer: running, or answered while the webview couldn't take it. */
  private pendingIds(): { pending?: number[] } {
    const held = this.undelivered.flatMap((m) => ('id' in m && typeof m.id === 'number' ? [m.id] : []));
    const pending = [...this.acting, ...held];
    return pending.length > 0 ? { pending } : {};
  }

  private hold(m: PanelMessage): void {
    this.undelivered.push(m);
    if (this.undelivered.length > 100) {
      this.undelivered.shift();
    }
  }
}
