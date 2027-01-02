// The extension's entry point: a shim with no business logic (ADR-007,
// ADR-017). It finds prodcaptain, keeps one `prodcaptain watch --json` running,
// draws the sidebar, the status bar item and the panel from what prodcaptain
// returns, and runs only the commands of its table.
import { realpathSync } from 'node:fs';
import { homedir } from 'node:os';
import { isAbsolute, relative, resolve } from 'node:path';
import * as vscode from 'vscode';
import { match, Refusal, request, Request, toArgv } from './commandTable';
import { configLacksFields, homeLacksFields, locate, Located, tooOld } from './binary';
import { coalesce } from './coalesce';
import { Connection, PanelManager, startedScreen, VIEW_TYPE } from './panel';
import { BULK_ACTIONS, BulkAction, HostCommand, isStartRoute, parseRoute, Route, Screen, StartRoute, TerminalSpec, terminalSpec, WebviewMessage } from './router';
import { CommandFailure, Envelope, Runner } from './runner';
import { HomeSnapshot, RunRow, Sidebar, SIDEBAR_VIEW, ViewAction } from './sidebar';
import { WatchLine, WatchSupervisor } from './watch';

/** A run the shim read again after its terminal closed. */
export interface RunRefresh {
  runId: string;
  envelope?: Envelope;
  error?: string;
}

/** What an action on several runs did: each run it ran on, skipped or failed. */
export interface BulkOutcome {
  action: string;
  done: string[];
  skipped: number;
  failed: { run: string; message: string }[];
}

/** The run actions the command palette offers. */
const RUN_ACTIONS = ['stop', 'resume', 'rerun', 'abandon', 'delete'] as const;

/**
 * The confirmation of each action that can't be undone (ADR-017): what it
 * does, the reversible way out, and the words of the button that goes ahead.
 * Keep it always closes the question.
 */
const ASKS: Record<string, { one: (label: string) => string; many: (n: number) => string; yes: string; yesMany: string }> = {
  abandon: {
    one: (l) => `Abandon ${l}? Abandon closes the run for good: it can't be resumed. Its files, commits and pull request stay. Stop keeps it for later.`,
    many: (n) => `Abandon ${n} runs? Abandon closes each run for good: it can't be resumed. Their files, commits and pull requests stay. Stop keeps them for later.`,
    yes: 'Yes, abandon it',
    yesMany: 'Yes, abandon them',
  },
  delete: {
    one: (l) => `Delete the folder of ${l}? This can't be undone. Git and GitHub keep what it delivered.`,
    many: (n) => `Delete the folders of ${n} runs? This can't be undone. Git and GitHub keep what they delivered.`,
    yes: 'Yes, delete it',
    yesMany: 'Yes, delete them',
  },
};

/** The scheme of a gate document's base revision, which the diff editor opens. */
export const BASE_SCHEME = 'prodcaptain-base';

/** One document of a run's contracts gate, as `status --graph` lists it. */
interface GateDoc {
  path: string;
  name: string;
  file: string;
  open: 'diff' | 'file' | 'none';
  /** The document's text at the manifest's base commit: '' for a new one; absent when Go can't read it. */
  base?: string;
  /** In a pull request's gate, its text as the merge would leave it, shown read-only in place of file. */
  text?: string;
}

/** What activate returns: the shim's parts, for the integration tests. */
export interface Api {
  /** Settles once the binary has been looked for, at activation or after a fix. */
  ready(): Promise<Located>;
  readonly runner: Runner | undefined;
  readonly watch: WatchSupervisor | undefined;
  readonly panel: PanelManager;
  readonly sidebar: Sidebar;
  readonly statusBar: vscode.StatusBarItem;
  /**
   * Runs an action the table accepted, and opens the terminal it asks for: in
   * folder, which must be one of the workspace's, else the first.
   */
  act(r: Request, folder?: string): Promise<Envelope>;
  /** The workspace folders' paths, in the workspace's order. */
  folders(): string[];
  /** Opens a Go-supplied terminal; refused unless it runs this binary. */
  openTerminal(spec: TerminalSpec, runId?: string): vscode.Terminal;
  /** Opens a document the run's contracts gate lists: its diff against the base, or the file. */
  openDoc(runId: string, path: string): Promise<'diff' | 'file'>;
  /** Opens the profile's user_journey document, as Home names it, and returns its path (J9.6). */
  openJourneysDocument(): Promise<string>;
  /** Opens a contract document `contracts` lists as one to open, and returns its path (J11.1). */
  openContract(path: string): Promise<string>;
  /** Opens a finding of the run's secret-scan review at its line, or says only the scanned tree holds it (J3.11, issue 322). */
  openFinding(runId: string, place: string): Promise<'file' | 'tree'>;
  /** Opens the project `contracts` names as the source of its documents, once the operator agrees (#182). */
  openProject(worktree: string, start?: StartRoute): Promise<boolean>;
  /** Shows the Start a run another window left for this one, once (issue 182). */
  openPending(): Promise<boolean>;
  readonly onDidRefreshRun: vscode.Event<RunRefresh>;
  readonly onWatchLine: vscode.Event<WatchLine>;
  /** How many reads of `home --json` for the sidebar have started, and finished. */
  readonly homeReadsStarted: number;
  readonly homeReadsFinished: number;
  /** Fires after each read of `home --json` for the sidebar, with its start number. */
  readonly onDidReadHome: vscode.Event<number>;
  /** Asks the operator to confirm, answering whether they chose yes; the tests replace it. */
  confirm(message: string, yes: string): Promise<boolean>;
  /** Asks the operator to pick runs; the tests replace it. */
  pickRuns(title: string, runs: RunRow[], many: boolean): Promise<string[] | undefined>;
  /** Asks the operator for a Markdown or text file for a long value, anywhere on disk; the tests replace it (#189). */
  chooseFile(): Promise<string | undefined>;
  readonly connection: Connection;
}

class Shim implements Api {
  runner: Runner | undefined;
  watch: WatchSupervisor | undefined;
  readonly panel: PanelManager;
  readonly sidebar: Sidebar;
  readonly statusBar = vscode.window.createStatusBarItem('prodcaptain.waiting', vscode.StatusBarAlignment.Left, 50);
  private readonly output = vscode.window.createOutputChannel('ProdCaptain');
  private located: Promise<Located> = Promise.resolve({ status: 'missing', message: 'not looked for yet' });
  /** Counts setUp calls, so only the latest one starts watch. */
  private generation = 0;
  private readonly terminals = new Map<vscode.Terminal, string | undefined>();
  private readonly runRefreshed = new vscode.EventEmitter<RunRefresh>();
  private readonly watchLines = new vscode.EventEmitter<WatchLine>();
  private readonly homeRead = new vscode.EventEmitter<number>();
  private homeReads = 0;
  private homeReadsDone = 0;
  /** The version of the binary in use, as `version --json` gave it. */
  private version = '';
  /** Whether the too-old fix is on screen, so a refused Home shows it once. */
  private fixShown = false;
  /** The base revisions the diff editor shows, by their URI; the latest few only. */
  private readonly bases = new Map<string, string>();
  private baseCount = 0;
  readonly onDidRefreshRun = this.runRefreshed.event;
  readonly onWatchLine = this.watchLines.event;
  readonly onDidReadHome = this.homeRead.event;
  /** The re-reads the latest watch start began. */
  private spawnReads: Promise<unknown> = Promise.resolve();
  readonly refreshHome = coalesce(() => this.readHome());
  readonly refreshPanel = coalesce(() => this.panel.refresh());

  constructor(private readonly context: vscode.ExtensionContext) {
    this.panel = new PanelManager(context.extensionUri, {
      read: (r) => this.read(r),
      act: (r, folder) => this.act(r, folder),
      log: (m) => this.log(m),
      openDoc: async (runId, path) => void (await this.openDoc(runId, path)),
      openContract: async (path) => void (await this.openContract(path)),
      openFinding: async (runId, place) => void (await this.openFinding(runId, place)),
      openProject: async (worktree, start) => void (await this.openProject(worktree, start)),
      hostCommand: (c) => this.hostCommand(c),
      bulk: (action, runs) => this.runsAction(action, runs),
      routed: (route) => this.sidebar.select(route),
      connection: () => this.connection,
      folders: () => this.folders(),
      chooseFile: () => this.chooseFile(),
    });
    this.sidebar = new Sidebar(context.extensionUri, {
      handle: (msg, post) => this.sidebarMessage(msg, post),
      log: (m) => this.log(m),
      loaded: () => void this.refreshHome(),
    });
  }

  ready(): Promise<Located> {
    return this.located;
  }

  get connection(): Connection {
    const w = this.watch;
    const live = !this.runner || !w ? 'off' : w.givenUp ? 'stopped' : w.pid !== undefined ? 'on' : 'starting';
    return { binary: this.runner?.binary, version: this.version || undefined, live };
  }

  /** A modal warning whose one choice is yes, beside Keep it: true only when the operator picks yes. */
  async confirm(message: string, yes: string): Promise<boolean> {
    const keep: vscode.MessageItem = { title: 'Keep it', isCloseAffordance: true };
    const go: vscode.MessageItem = { title: yes };
    return (await vscode.window.showWarningMessage(message, { modal: true }, keep, go)) === go;
  }

  async chooseFile(): Promise<string | undefined> {
    const folder = vscode.workspace.workspaceFolders?.[0]?.uri;
    const picked = await vscode.window.showOpenDialog({
      title: 'Choose a file with the text',
      openLabel: 'Load its text',
      canSelectFiles: true,
      canSelectFolders: false,
      canSelectMany: false,
      filters: { 'Markdown and text': ['md', 'markdown', 'txt'] },
      ...(folder ? { defaultUri: folder } : {}),
    });
    return picked?.[0]?.fsPath;
  }

  async pickRuns(title: string, runs: RunRow[], many: boolean): Promise<string[] | undefined> {
    const items = runs.map((r) => ({ label: r.title ?? r.workflow, description: r.run_id, detail: r.next_step?.headline, run: r.run_id }));
    if (many) {
      return (await vscode.window.showQuickPick(items, { title, canPickMany: true }))?.map((i) => i.run);
    }
    const one = await vscode.window.showQuickPick(items, { title });
    return one ? [one.run] : undefined;
  }

  log(message: string): void {
    this.output.appendLine(message);
  }

  activate(): void {
    const ctx = this.context;
    this.statusBar.name = 'ProdCaptain: runs waiting for you';
    this.statusBar.command = 'prodcaptain.openHome';
    this.showWaiting(undefined);
    ctx.subscriptions.push(
      this.output,
      this.statusBar,
      this.runRefreshed,
      this.watchLines,
      this.homeRead,
      vscode.window.registerWebviewViewProvider(SIDEBAR_VIEW, this.sidebar),
      vscode.window.registerWebviewPanelSerializer(VIEW_TYPE, this.panel),
      vscode.workspace.registerTextDocumentContentProvider(BASE_SCHEME, { provideTextDocumentContent: (uri) => this.baseText(uri) }),
      vscode.window.onDidCloseTerminal((t) => this.terminalClosed(t)),
      vscode.workspace.onDidChangeConfiguration((e) => {
        if (e.affectsConfiguration('prodcaptain.path')) {
          void this.setUp();
        }
      }),
      this.command('prodcaptain.openHome', () => this.open({ screen: 'home' })),
      this.command('prodcaptain.startRun', (workflow?: unknown) => this.startRun(workflow)),
      this.command('prodcaptain.openJourneys', () => this.open({ screen: 'journeys' })),
      this.command('prodcaptain.openContracts', () => this.open({ screen: 'contracts' })),
      this.command('prodcaptain.openSettings', () => this.open({ screen: 'settings' })),
      // The project's setup view, inside Settings (J1.7, issue 350).
      this.command('prodcaptain.reviewSetup', () => this.open({ screen: 'settings', view: 'setup' })),
      this.command('prodcaptain.openRun', (runId?: unknown) => this.openRun(runId)),
      this.command('prodcaptain.refresh', () => this.hostCommand('refresh')),
      this.command('prodcaptain.locateBinary', () => this.setUp()),
      this.command('prodcaptain.restartWatch', () => this.hostCommand('restart-watch')),
      ...RUN_ACTIONS.map((id) => this.command(`prodcaptain.${id}`, (runs?: unknown) => this.runsAction(id, runs))),
      { dispose: () => this.watch?.dispose() },
    );
    void this.setUp();
    void this.openPending().catch((e: Error) => this.log(`the Start a run left for this window failed: ${e.message}`));
  }

  /** Registers a command whose refusals and failures are shown, not thrown. */
  private command(id: string, fn: (...args: never[]) => unknown): vscode.Disposable {
    return vscode.commands.registerCommand(id, async (...args: never[]) => {
      try {
        return await fn(...args);
      } catch (e) {
        void vscode.window.showErrorMessage(`ProdCaptain: ${(e as Error).message}`);
        this.log(`${id} failed: ${(e as Error).message}`);
        return undefined;
      }
    });
  }

  private cwd(): string {
    return vscode.workspace.workspaceFolders?.[0]?.uri.fsPath ?? homedir();
  }

  /** Finds the binary, and with it starts watch and reads Home. */
  setUp(): Promise<Located> {
    this.watch?.dispose();
    this.watch = undefined;
    this.runner = undefined;
    const setting = vscode.workspace.getConfiguration('prodcaptain').get<string>('path');
    const generation = ++this.generation;
    this.located = locate(setting, process.env.PATH, this.cwd()).then(async (found) => {
      if (generation !== this.generation) {
        return found; // a later setUp replaced this one
      }
      if (found.status !== 'ok') {
        this.log(found.message);
        this.sidebar.update(undefined, found.message, this.connection);
        this.showWaiting(undefined);
        void this.showFix(found.message);
        return found;
      }
      this.log(`using ${found.binary} (prodcaptain ${found.version})`);
      this.version = found.version;
      this.runner = new Runner({ binary: found.binary, cwd: () => this.cwd() });
      this.watch = new WatchSupervisor({
        binary: found.binary,
        argv: toArgv(request('watch')),
        cwd: () => this.cwd(),
        onLine: (l) => this.watchLine(l),
        onGiveUp: (reason) => void this.watchGaveUp(reason),
        onLog: (m) => this.log(m),
        onSpawn: () => this.watchStarted(),
      });
      this.watch.start();
      await this.spawnReads;
      return found;
    });
    return this.located;
  }

  /**
   * A watch process started: it reports only what changes after it has
   * noted what is there, so Home and the open panel are read again now, and
   * again on its first line, a runs_changed written once it has noted it.
   */
  private watchStarted(): void {
    this.spawnReads = Promise.all([this.refreshHome(), this.refreshPanel()]);
  }

  private async showFix(message: string): Promise<void> {
    const settings = 'Set prodcaptain.path';
    const again = 'Find Again';
    const pick = await vscode.window.showErrorMessage(`ProdCaptain: ${message}`, settings, again);
    if (pick === settings) {
      await vscode.commands.executeCommand('workbench.action.openSettings', 'prodcaptain.path');
    } else if (pick === again) {
      await this.setUp();
    }
  }

  private async watchGaveUp(reason: string): Promise<void> {
    this.log(reason);
    this.sidebar.connect(this.connection);
    // Settings' Connection section says live updates stopped, too.
    if (this.panel.current.screen === 'settings') {
      void this.refreshPanel();
    }
    const restart = 'Restart Live Updates';
    if ((await vscode.window.showWarningMessage(`ProdCaptain: ${reason}`, restart)) === restart) {
      this.watch?.restartNow();
    }
  }

  private watchLine(l: WatchLine): void {
    this.watchLines.fire(l);
    const route = this.panel.current;
    switch (l.type) {
      case 'runs_changed':
        void this.refreshHome();
        // Start a run shows no run, and its read asks gh and each account's
        // CLI: a change of runs doesn't read it again.
        if (route.screen !== 'start') {
          void this.refreshPanel();
        }
        break;
      case 'run_event':
        if (route.runId === l.run_id) {
          void this.refreshPanel();
        }
        break;
      case 'config_changed':
        void this.refreshHome();
        if (route.runId === undefined) {
          void this.refreshPanel();
        }
        break;
      case 'setup_changed':
        // A project's setup, or the diagnosis or fix at work, changed: the
        // setup view shows which check it is on (issue 350). A run it moves
        // on or parks says so with runs_changed.
        if (route.screen === 'settings' && route.view === 'setup') {
          void this.refreshPanel();
        }
        break;
    }
  }

  private requireRunner(): Runner {
    if (!this.runner) {
      throw new CommandFailure('prodcaptain is not set up: run "ProdCaptain: Find the prodcaptain Binary Again"');
    }
    return this.runner;
  }

  /**
   * Reads r. A Home, or a Settings read, that lacks a field the webview reads
   * is refused, never drawn: its prodcaptain is older than this extension,
   * though its Home failed, and so passed, when it was looked for, or answers
   * Home with every field and Settings without the Local CI notice (#81).
   */
  async read(r: Request): Promise<Envelope> {
    const runner = this.requireRunner();
    const env = await runner.run(r);
    const lacks = r.spec.id === 'home' || r.spec.id === 'home-readiness' ? homeLacksFields : r.spec.id === 'config-get' ? configLacksFields : undefined;
    const old = lacks ? this.oldHome(runner, env, lacks) : undefined;
    if (old) {
      throw new CommandFailure(old);
    }
    return env;
  }

  /**
   * The too-old message when env is a successful read that lacks a field the
   * webview reads; its fix is shown, once while it is on screen.
   */
  private oldHome(runner: Runner, env: Envelope, lacks: (result: unknown) => boolean = homeLacksFields): string | undefined {
    if (env.error || !lacks(env.result)) {
      return undefined;
    }
    const message = tooOld(runner.binary, this.version);
    this.log(message);
    if (!this.fixShown) {
      this.fixShown = true;
      void this.showFix(message).finally(() => (this.fixShown = false));
    }
    return message;
  }

  get homeReadsStarted(): number {
    return this.homeReads;
  }

  get homeReadsFinished(): number {
    return this.homeReadsDone;
  }

  /**
   * Reads Home for the sidebar and the status bar. A read that a later setUp
   * overtook, as when prodcaptain.path changed while it ran, is dropped,
   * success or failure: it came from a binary the shim no longer uses.
   */
  private async readHome(): Promise<void> {
    const runner = this.runner;
    if (!runner) {
      return;
    }
    const generation = this.generation;
    const n = ++this.homeReads;
    let home: HomeSnapshot | undefined;
    let message: string | undefined;
    try {
      const env = await runner.run(request('home'));
      message = env.error?.message ?? this.oldHome(runner, env);
      home = message === undefined ? (env.result as HomeSnapshot | undefined) : undefined;
    } catch (e) {
      message = (e as Error).message;
      this.log(`home failed: ${message}`);
    }
    if (generation === this.generation) {
      this.sidebar.update(home, message, this.connection);
      this.showWaiting(home?.waiting);
    } else {
      this.log('dropped a Home read from before prodcaptain was looked for again');
    }
    this.homeReadsDone++;
    this.homeRead.fire(n);
  }

  /** The status bar item: how many runs wait for the operator, in amber when any do (J5.7). */
  private showWaiting(n: number | undefined): void {
    const s = this.statusBar;
    if (n === undefined) {
      s.text = '$(circle-outline) ProdCaptain';
      s.tooltip = 'ProdCaptain: open Home';
      s.backgroundColor = undefined;
    } else {
      s.text = n > 0 ? `$(bell-dot) ProdCaptain: ${n} waiting for you` : '$(check) ProdCaptain: nothing waiting';
      s.tooltip = n > 0 ? `${n} ${n === 1 ? 'run waits' : 'runs wait'} for you. Open Home.` : 'No run waits for you. Open Home.';
      s.backgroundColor = n > 0 ? new vscode.ThemeColor('statusBarItem.warningBackground') : undefined;
    }
    s.show();
  }

  /** The workspace folders' paths, in the workspace's order. */
  folders(): string[] {
    return (vscode.workspace.workspaceFolders ?? []).map((f) => f.uri.fsPath);
  }

  async act(r: Request, folder?: string): Promise<Envelope> {
    // A folder from the webview is run in only if it is one of the workspace's.
    if (folder !== undefined && !this.folders().includes(folder)) {
      throw new Refusal(`${folder} is not a folder of this workspace`);
    }
    const env = await this.requireRunner().run(r, folder);
    this.log(`ran prodcaptain ${toArgv(r).join(' ')}: ${env.error ? `${env.error.kind}: ${env.error.message}` : 'ok'}`);
    if (env.error) {
      const next = env.error.next ? ` Next: ${env.error.next}` : '';
      void vscode.window.showErrorMessage(`ProdCaptain: ${env.error.message}${next}`);
    } else {
      const spec = terminalSpec(env.result);
      if (spec) {
        this.openTerminal(spec, r.values.run ?? env.run_id);
      }
    }
    void this.refreshHome();
    return env;
  }

  openTerminal(spec: TerminalSpec, runId?: string): vscode.Terminal {
    const binary = this.requireRunner().binary;
    let same = false;
    try {
      same = realpathSync(spec.shellPath) === realpathSync(binary);
    } catch {
      same = false;
    }
    if (!same) {
      throw new Refusal(`prodcaptain asked for a terminal that runs ${spec.shellPath}, not ${binary}`);
    }
    const t = vscode.window.createTerminal({
      name: spec.name,
      shellPath: spec.shellPath,
      shellArgs: spec.shellArgs,
      cwd: spec.cwd,
      env: spec.env,
      isTransient: true,
    });
    this.terminals.set(t, runId);
    t.show();
    return t;
  }

  /**
   * A terminal of the shim's closed: its run is read again. Nothing is
   * reported back; a step the terminal didn't finish stays parked.
   */
  private async terminalClosed(t: vscode.Terminal): Promise<void> {
    if (!this.terminals.has(t)) {
      return;
    }
    const runId = this.terminals.get(t);
    this.terminals.delete(t);
    void this.refreshHome();
    if (!runId) {
      return;
    }
    const refresh: RunRefresh = { runId };
    try {
      refresh.envelope = await this.read(request('status-graph', { run: runId }));
      const route = this.panel.current;
      if (route.runId === runId) {
        await this.refreshPanel();
      }
    } catch (e) {
      refresh.error = (e as Error).message;
      this.log(`reading run ${runId} after its terminal closed failed: ${refresh.error}`);
    }
    this.runRefreshed.fire(refresh);
  }

  /**
   * Opens a document the contracts gate of the run lists, as `status
   * --graph` gives it now: a changed or new document in the diff editor,
   * against its text at the manifest's base commit; any other in the editor.
   * In a pull request's gate, the right side is its text as the merge would
   * leave it, read-only, never the worktree's file. A path the gate doesn't
   * list is refused, and so is a diff without the base text, which would
   * show the whole document as new, and a document that opens nothing.
   */
  async openDoc(runId: string, path: string): Promise<'diff' | 'file'> {
    const doc = await this.gateDoc(runId, path);
    if (doc.open === 'none') {
      throw new Refusal(`the gate of run ${runId} has no text of ${path} to open`);
    }
    const right = typeof doc.text === 'string' ? this.keep(runId, doc.path, 'merge', doc.text) : vscode.Uri.file(doc.file);
    if (doc.open !== 'diff') {
      await vscode.window.showTextDocument(right, { preview: true });
      return 'file';
    }
    const base = this.keep(runId, doc.path, 'base', doc.base as string); // gateDoc refuses a diff without it
    await vscode.commands.executeCommand('vscode.diff', base, right, `${doc.name}: base ↔ this version`, { preview: true });
    return 'diff';
  }

  /** A read-only document of the run's gate, with the text kept for the provider. */
  private keep(runId: string, path: string, side: 'base' | 'merge', text: string): vscode.Uri {
    const which = side === 'merge' ? '&side=merge' : '';
    const uri = vscode.Uri.from({ scheme: BASE_SCHEME, path: `/${path}`, query: `run=${runId}${which}&n=${++this.baseCount}` });
    this.bases.set(uri.toString(), text);
    while (this.bases.size > 50) {
      this.bases.delete(this.bases.keys().next().value as string);
    }
    return uri;
  }

  /**
   * A document the contracts gate of the run lists, as `status --graph`
   * gives it now, refused unless the gate lists it; a diff, unless the gate
   * gives its base text, which would show the whole document as new.
   */
  private async gateDoc(runId: string, path: string): Promise<GateDoc> {
    const env = await this.read(request('status-graph', { run: runId }));
    if (env.error) {
      throw new CommandFailure(env.error.message);
    }
    const docs = (env.result as { gate?: { documents?: GateDoc[] } } | undefined)?.gate?.documents ?? [];
    const doc = docs.find((d) => d.path === path);
    // A document that opens nothing has neither a file nor text: openDoc says so.
    if (!doc || (doc.open !== 'none' && typeof doc.text !== 'string' && (typeof doc.file !== 'string' || !isAbsolute(doc.file)))) {
      throw new Refusal(`the gate of run ${runId} lists no document ${path}`);
    }
    if (doc.open === 'diff' && typeof doc.base !== 'string') {
      throw new Refusal(`the gate of run ${runId} gives no base text for ${path} to diff against`);
    }
    return doc;
  }

  /**
   * The base text a gate diff's left side shows, or a pull request's merge
   * text its right side shows: the one openDoc kept, or, once dropped or
   * after a window reload, read again from the run's gate. A document the
   * gate gives no such text for is refused, never shown empty.
   */
  async baseText(uri: vscode.Uri): Promise<string> {
    const kept = this.bases.get(uri.toString());
    if (kept !== undefined) {
      return kept;
    }
    const runId = new URLSearchParams(uri.query).get('run');
    const path = uri.path.replace(/^\//, '');
    if (!runId) {
      throw new Refusal(`${uri.toString()} names no run`);
    }
    const doc = await this.gateDoc(runId, path);
    if (new URLSearchParams(uri.query).get('side') === 'merge') {
      if (typeof doc.text !== 'string') {
        throw new Refusal(`the gate of run ${runId} gives no merge text for ${path}`);
      }
      return doc.text;
    }
    if (doc.open !== 'diff' || typeof doc.base !== 'string') {
      throw new Refusal(`the gate of run ${runId} gives no base text for ${path} to diff against`);
    }
    return doc.base;
  }

  /** The shim's own commands, from Settings → Connection or the sidebar. */
  private async hostCommand(c: HostCommand): Promise<void> {
    switch (c) {
      case 'refresh':
        await Promise.all([this.refreshHome(), this.refreshPanel()]);
        return;
      case 'restart-watch':
        this.watch?.restartNow();
        this.sidebar.connect(this.connection);
        await this.refreshPanel();
        return;
      case 'locate-binary':
        await this.setUp();
        await this.refreshPanel();
        return;
      case 'open-journeys-document':
        await this.openJourneysDocument();
        return;
    }
  }

  /**
   * Opens the profile's user_journey document in the editor (J9.6): the path
   * Home gives now, inside the worktree of the project that holds it, this
   * project's or the one it links (issue 182), and no other.
   */
  async openJourneysDocument(): Promise<string> {
    const env = await this.read(request('home'));
    if (env.error) {
      throw new CommandFailure(env.error.message);
    }
    const home = env.result as { project?: { worktree?: unknown } | null; journeys?: { document?: unknown; worktree?: unknown } } | undefined;
    const worktree = home?.journeys?.worktree ?? home?.project?.worktree;
    const doc = home?.journeys?.document;
    if (typeof worktree !== 'string' || !isAbsolute(worktree) || typeof doc !== 'string' || doc === '') {
      throw new Refusal('the profile names no user_journey document to open');
    }
    const file = resolve(worktree, doc);
    const rel = relative(worktree, file);
    if (rel === '' || rel.startsWith('..') || isAbsolute(rel)) {
      throw new Refusal(`the user_journey document ${doc} is not inside the project's worktree`);
    }
    await vscode.window.showTextDocument(vscode.Uri.file(file), { preview: false });
    return file;
  }

  /**
   * Opens a contract document in the editor (J11.1): one that `contracts`
   * lists now as one to open, inside the worktree of the project that holds
   * them, this project's or the one it links (issue 182), and no other.
   */
  async openContract(path: string): Promise<string> {
    const env = await this.read(request('contracts'));
    if (env.error) {
      throw new CommandFailure(env.error.message);
    }
    const view = env.result as { project?: { worktree?: unknown }; source?: { worktree?: unknown }; documents?: { path?: unknown; open?: unknown }[] } | undefined;
    const worktree = view?.source ? view.source.worktree : view?.project?.worktree;
    const doc = view?.documents?.find((d) => d.path === path && d.open === true);
    if (typeof worktree !== 'string' || !isAbsolute(worktree) || !doc) {
      throw new Refusal(`the Contracts screen lists no document ${path} to open`);
    }
    const file = resolve(worktree, path);
    const rel = relative(worktree, file);
    if (rel === '' || rel.startsWith('..') || isAbsolute(rel)) {
      throw new Refusal(`the contract document ${path} is not inside the project's worktree`);
    }
    await vscode.window.showTextDocument(vscode.Uri.file(file), { preview: false });
    return file;
  }

  /**
   * Opens a finding of the run's secret-scan review (J3.11, issue 322), as
   * `status --graph` gives it now: when the worktree holds its line as
   * scanned, the file Go names, inside the run's worktree, at that line; else
   * Go's note on where only the scanned tree holds it. A place the review
   * doesn't list is refused. Nothing it shows holds the matched value.
   */
  async openFinding(runId: string, place: string): Promise<'file' | 'tree'> {
    const env = await this.read(request('status-graph', { run: runId }));
    if (env.error) {
      throw new CommandFailure(env.error.message);
    }
    const view = env.result as
      | { worktree?: unknown; secret_review?: { findings?: { place?: unknown; line?: unknown; open?: unknown; file?: unknown; open_note?: unknown }[] } }
      | undefined;
    const finding = view?.secret_review?.findings?.find((f) => f.place === place);
    if (!finding) {
      throw new Refusal(`the review of run ${runId} lists no finding ${place}`);
    }
    if (finding.open !== 'file') {
      const note = typeof finding.open_note === 'string' ? finding.open_note : `Only the scanned tree holds ${place}.`;
      void vscode.window.showInformationMessage(note);
      return 'tree';
    }
    const worktree = view?.worktree;
    const file = finding.file;
    if (typeof worktree !== 'string' || !isAbsolute(worktree) || typeof file !== 'string' || !isAbsolute(file)) {
      throw new Refusal(`the review of run ${runId} names no file for ${place}`);
    }
    const rel = relative(worktree, file);
    if (rel === '' || rel.startsWith('..') || isAbsolute(rel)) {
      throw new Refusal(`the finding ${place} is not inside the run's worktree`);
    }
    const line = typeof finding.line === 'number' && finding.line > 0 ? finding.line - 1 : 0;
    const at = new vscode.Range(line, 0, line, 0);
    await vscode.window.showTextDocument(vscode.Uri.file(file), { preview: false, selection: at });
    return 'file';
  }

  /**
   * Opens worktree, the project that holds this project's contracts (#182),
   * in a window of its own: only the one `contracts` names now as their
   * source, and only once the operator agrees. With start, that window shows
   * it first: Start a run prefilled, so nothing is typed again there, or the
   * Contracts screen. It reports whether it opened it.
   */
  async openProject(worktree: string, start?: StartRoute): Promise<boolean> {
    const env = await this.read(request('contracts'));
    if (env.error) {
      throw new CommandFailure(env.error.message);
    }
    const view = env.result as { source?: { id?: unknown; worktree?: unknown } } | undefined;
    const source = view?.source;
    if (typeof source?.worktree !== 'string' || source.worktree !== worktree || !isAbsolute(worktree)) {
      throw new Refusal(`${worktree} is not the project that holds this project's contracts`);
    }
    const id = typeof source.id === 'string' ? source.id : worktree;
    const open = 'Open project';
    const answer = await vscode.window.showInformationMessage(`Open project ${id} at ${worktree} in a new window? Its contracts are changed and approved there.`, { modal: true }, open);
    if (answer !== open) {
      return false;
    }
    if (start) {
      const pending: PendingStart = { worktree, route: start, at: Date.now() };
      await this.context.globalState.update(PENDING_START, pending);
    }
    await vscode.commands.executeCommand('vscode.openFolder', vscode.Uri.file(worktree), { forceNewWindow: true });
    return true;
  }

  /**
   * Shows the screen that openProject left for this window's project,
   * and forgets it: true when it did. One left for another project, or older
   * than PENDING_MS, is not shown, and an old one is forgotten.
   */
  async openPending(): Promise<boolean> {
    const pending = this.context.globalState.get<PendingStart>(PENDING_START);
    if (!pending) {
      return false;
    }
    const folders = (vscode.workspace.workspaceFolders ?? []).map((f) => f.uri.fsPath);
    const stale = typeof pending.at !== 'number' || Date.now() - pending.at > PENDING_MS;
    if (!stale && !folders.includes(pending.worktree)) {
      return false;
    }
    await this.context.globalState.update(PENDING_START, undefined);
    if (stale) {
      return false;
    }
    // Stored by another window: checked again as any route a webview sends.
    const route = parseRoute(pending.route);
    if (!isStartRoute(route)) {
      return false;
    }
    await this.open(route);
    return true;
  }

  /**
   * A message of the sidebar, which the router checked: its navigation opens
   * the panel, its run actions run as the panel's do.
   */
  private async sidebarMessage(msg: WebviewMessage, post: (m: unknown) => Thenable<boolean>): Promise<void> {
    try {
      switch (msg.type) {
        case 'navigate':
          await this.open(msg.route);
          return;
        case 'action': {
          const env = await this.act(msg.request);
          await post({ type: 'result', envelope: env, ...(msg.id === undefined ? {} : { id: msg.id }) });
          if (!env.error) {
            this.afterRunAction(msg.request.spec.id, msg.request.values.run, env);
          }
          return;
        }
        case 'bulk':
          await this.runsAction(msg.action, msg.runs);
          return;
        case 'host':
          await this.hostCommand(msg.command);
          return;
        case 'open-doc':
          await this.openDoc(msg.runId, msg.path);
          return;
        case 'open-contract':
          await this.openContract(msg.path);
          return;
        case 'open-finding':
          await this.openFinding(msg.runId, msg.place);
          return;
        case 'open-project':
          await this.openProject(msg.worktree, msg.start);
          return;
        default:
          await post({ type: 'refused', message: `the sidebar sends no ${msg.type}` });
      }
    } catch (e) {
      const message = (e as Error).message;
      this.log(`sidebar ${msg.type} failed: ${message}`);
      await post({ type: 'failed', message });
    }
  }

  /**
   * After a run action from outside the panel: a deleted run's screen goes
   * Home; a new journey-builder run opens on its screen (J9.1), and a new
   * approve-contracts run, such as a blocked run's Review and approve, on the
   * Contracts screen with its gate (J11.3).
   */
  private afterRunAction(id: string, runId: string | undefined, env: Envelope): void {
    if (id === 'delete') {
      this.panel.runDeleted(runId);
    }
    if (id === 'criteria') {
      // The outcome is kept outside the run folder, which the watch follows:
      // the Run screen reads it again (J3.10, issue 289).
      void this.refreshPanel();
    }
    const screen = startedScreen(env);
    if ((id === 'run' || id === 'rerun') && env.run_id && screen !== 'run') {
      this.panel.show({ screen, runId: env.run_id });
    }
  }

  private async open(route: Route): Promise<void> {
    const found = await this.located;
    if (found.status !== 'ok') {
      await this.showFix(found.message);
      return;
    }
    this.panel.show(route);
  }

  /** Start a run, on the workflow given, or one picked from Home's. */
  private async startRun(workflow: unknown): Promise<void> {
    let name = typeof workflow === 'string' ? workflow : undefined;
    if (name === undefined) {
      const flows = this.sidebar.latest?.workflows ?? [];
      const pick = flows.length
        ? await vscode.window.showQuickPick(
            flows.map((w) => ({ label: w.title ?? w.name, description: w.name, detail: w.summary, name: w.name })),
            { title: 'Start a run' },
          )
        : undefined;
      if (flows.length && !pick) {
        return; // cancelled
      }
      name = pick?.name;
    }
    await this.open(parseRoute(name === undefined ? { screen: 'start' } : { screen: 'start', workflow: name }));
  }

  /** Opens the run given, or one picked from Home's runs. */
  private async openRun(runId: unknown): Promise<void> {
    const ids = typeof runId === 'string' ? [runId] : await this.pickRuns('Open a run', this.sidebar.runs, false);
    if (ids?.[0] !== undefined) {
      await this.open(parseRoute({ screen: 'run', runId: ids[0] }));
    }
  }

  /**
   * Runs the action with this ID on the runs given by ID, or picked from
   * those whose actions in the latest Home allow it. Each run must allow it
   * there: the shim decides nothing. One run is runAction. For several, as
   * the sidebar selects them (J5.9), each run that allows it gets its own
   * command, the others are skipped and counted, abandon and delete ask once
   * for them all, and a run that fails doesn't stop the others.
   */
  private async runsAction(id: string, given: unknown): Promise<BulkOutcome | undefined> {
    const bulk = (BULK_ACTIONS as readonly string[]).includes(id);
    let ids: string[] | undefined;
    if (typeof given === 'string') {
      ids = [given];
    } else if (Array.isArray(given) && given.every((g) => typeof g === 'string')) {
      ids = [...new Set(given as string[])];
    } else {
      const allowing = this.sidebar.runs.filter((r) => r.actions.some((a) => a.id === id));
      if (allowing.length === 0) {
        throw new Refusal(`no run allows ${id} now`);
      }
      ids = await this.pickRuns(`${id[0].toUpperCase()}${id.slice(1)}: choose ${bulk ? 'runs' : 'a run'}`, allowing, bulk);
    }
    if (!ids || ids.length === 0) {
      return undefined; // cancelled
    }
    if (ids.length === 1 || !bulk) {
      await this.runAction(ids[0], id);
      return undefined;
    }
    return this.bulkAction(id as BulkAction, ids);
  }

  /** The action of this ID that the latest Home gives the run, if it allows it. */
  private allowed(runId: string, id: string): { row: RunRow; action: ViewAction } | undefined {
    const row = this.sidebar.runs.find((r) => r.run_id === runId);
    const action = row?.actions.find((a) => a.id === id);
    return row && action ? { row, action } : undefined;
  }

  private async bulkAction(id: BulkAction, ids: string[]): Promise<BulkOutcome> {
    const allowed = ids.flatMap((runId) => this.allowed(runId, id) ?? []);
    const outcome: BulkOutcome = { action: id, done: [], skipped: ids.length - allowed.length, failed: [] };
    if (allowed.length === 0) {
      throw new Refusal(`none of the ${ids.length} selected runs allows ${id}`);
    }
    const ask = ASKS[id];
    const n = outcome.skipped;
    const skipped = n ? ` ${n} selected ${n === 1 ? "run doesn't" : "runs don't"} allow it and ${n === 1 ? 'is' : 'are'} skipped.` : '';
    // One run left to act on is asked about as one run, by its name.
    const one = allowed.length === 1 ? allowed[0].row : undefined;
    const question = one ? ask?.one(`${one.title ?? one.workflow} ${one.run_id}`) : ask?.many(allowed.length);
    if (ask && !(await this.confirm(`${question}${skipped}`, one ? ask.yes : ask.yesMany))) {
      return outcome;
    }
    for (const { row, action } of allowed) {
      try {
        const env = await this.act(match(action.argv, {}));
        if (env.error) {
          outcome.failed.push({ run: row.run_id, message: env.error.message });
        } else {
          outcome.done.push(row.run_id);
          if (id === 'delete') {
            this.panel.runDeleted(row.run_id);
          }
        }
      } catch (e) {
        outcome.failed.push({ run: row.run_id, message: (e as Error).message });
      }
    }
    const summary = `ProdCaptain: ${id} ran on ${outcome.done.length} of ${ids.length} selected runs${outcome.skipped ? `, ${outcome.skipped} skipped` : ''}${outcome.failed.length ? `, ${outcome.failed.length} failed` : ''}.`;
    this.log(`${summary} ${outcome.failed.map((f) => `${f.run}: ${f.message}`).join('; ')}`);
    void (outcome.failed.length ? vscode.window.showErrorMessage(summary) : vscode.window.showInformationMessage(summary));
    return outcome;
  }

  /** Runs the action with this ID that the latest Home gives the run; refused when it allows none. */
  private async runAction(runId: string, id: string): Promise<void> {
    const found = this.allowed(runId, id);
    if (!found) {
      throw new Refusal(`run ${runId} doesn't allow ${id} now`);
    }
    const { row, action } = found;
    const label = `${row.title ?? row.workflow} ${row.run_id}`;
    const ask = ASKS[id];
    if (ask && !(await this.confirm(ask.one(label), ask.yes))) {
      return;
    }
    const params: Record<string, string> = {};
    for (const p of action.params ?? []) {
      const value = await vscode.window.showInputBox({
        title: `${label}: ${p.name}`,
        prompt: p.required ? `${p.name} (required)` : `${p.name} (optional)`,
        value: p.default ?? '',
        validateInput: (v) => (p.required && v === '' ? `${p.name} is required` : undefined),
      });
      if (value === undefined) {
        return; // cancelled
      }
      if (value !== '' || p.required) {
        params[p.name] = value;
      }
    }
    const env = await this.act(match(action.argv, params));
    if (!env.error) {
      this.afterRunAction(id, runId, env);
    }
  }
}

/** Where openProject leaves the Start a run the opened window shows, in globalState. */
const PENDING_START = 'prodcaptain.pendingStart';
/** How long a window has to open before what was left for it is dropped. */
const PENDING_MS = 10 * 60 * 1000;
type PendingStart = { worktree: string; route: StartRoute; at: number };

export function activate(context: vscode.ExtensionContext): Api {
  const shim = new Shim(context);
  shim.activate();
  return shim;
}

export function deactivate(): void {
  // The watch process is stopped by the context's subscriptions.
}

export type { Connection, Screen };
