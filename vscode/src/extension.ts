// The extension's entry point: a shim with no business logic (ADR-007). It
// finds prodcaptain, keeps one `prodcaptain watch --json` running, draws the
// sidebar and the panel from what prodcaptain returns, and runs only the
// commands of its table.
import { realpathSync } from 'node:fs';
import { homedir } from 'node:os';
import * as vscode from 'vscode';
import { match, Refusal, request, Request, toArgv } from './commandTable';
import { homeLacksFields, locate, Located, tooOld } from './binary';
import { coalesce } from './coalesce';
import { PanelManager, startedScreen, VIEW_TYPE } from './panel';
import { parseRoute, Screen, TerminalSpec, terminalSpec } from './router';
import { CommandFailure, Envelope, Runner } from './runner';
import { HomeSnapshot, Sidebar, SidebarItem, ViewAction } from './sidebar';
import { WatchLine, WatchSupervisor } from './watch';

/** A run the shim read again after its terminal closed. */
export interface RunRefresh {
  runId: string;
  envelope?: Envelope;
  error?: string;
}

/** What a sidebar action on several runs did: each run it ran on, skipped or failed. */
export interface BulkOutcome {
  action: string;
  done: string[];
  skipped: number;
  failed: { run: string; message: string }[];
}

/** The verb of each action that asks first, and what the question warns. */
const ASKS: Record<string, { verb: string; one: (label: string) => string; many: (n: number) => string }> = {
  abandon: { verb: 'Abandon', one: (l) => `Close ${l} for good? Abandon can't be undone.`, many: (n) => `Abandon ${n} runs for good? Abandon can't be undone.` },
  delete: {
    verb: 'Delete',
    one: (l) => `Delete the folder of ${l}? This can't be undone. Git and GitHub keep what it delivered.`,
    many: (n) => `Delete ${n} runs' folders? This can't be undone. Git and GitHub keep what they delivered.`,
  },
};

/** What activate returns: the shim's parts, for the integration tests. */
export interface Api {
  /** Settles once the binary has been looked for, at activation or after a fix. */
  ready(): Promise<Located>;
  readonly runner: Runner | undefined;
  readonly watch: WatchSupervisor | undefined;
  readonly panel: PanelManager;
  readonly sidebar: Sidebar;
  /** Runs an action the table accepted, and opens the terminal it asks for. */
  act(r: Request): Promise<Envelope>;
  /** Opens a Go-supplied terminal; refused unless it runs this binary. */
  openTerminal(spec: TerminalSpec, runId?: string): vscode.Terminal;
  readonly onDidRefreshRun: vscode.Event<RunRefresh>;
  readonly onWatchLine: vscode.Event<WatchLine>;
  /** How many reads of `home --json` for the sidebar have started, and finished. */
  readonly homeReadsStarted: number;
  readonly homeReadsFinished: number;
  /** Fires after each read of `home --json` for the sidebar, with its start number. */
  readonly onDidReadHome: vscode.Event<number>;
  /** Asks the operator to confirm, answering whether they chose action; the tests replace it. */
  confirm(message: string, action: string): Promise<boolean>;
}

class Shim implements Api {
  runner: Runner | undefined;
  watch: WatchSupervisor | undefined;
  readonly panel: PanelManager;
  readonly sidebar = new Sidebar();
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
      act: (r) => this.act(r),
      log: (m) => this.log(m),
    });
  }

  ready(): Promise<Located> {
    return this.located;
  }

  /** A modal warning with action as its one choice: true only when the operator picks it. */
  async confirm(message: string, action: string): Promise<boolean> {
    return (await vscode.window.showWarningMessage(message, { modal: true }, action)) === action;
  }

  log(message: string): void {
    this.output.appendLine(message);
  }

  activate(): void {
    const ctx = this.context;
    this.sidebar.view = vscode.window.createTreeView('prodcaptain.sidebar', { treeDataProvider: this.sidebar, canSelectMany: this.sidebar.canSelectMany });
    ctx.subscriptions.push(
      this.output,
      this.sidebar.view,
      this.sidebar,
      this.runRefreshed,
      this.watchLines,
      this.homeRead,
      vscode.window.registerWebviewPanelSerializer(VIEW_TYPE, this.panel),
      vscode.window.onDidCloseTerminal((t) => this.terminalClosed(t)),
      vscode.workspace.onDidChangeConfiguration((e) => {
        if (e.affectsConfiguration('prodcaptain.path')) {
          void this.setUp();
        }
      }),
      this.command('prodcaptain.openHome', () => this.open('home')),
      this.command('prodcaptain.openConfig', () => this.open('config')),
      this.command('prodcaptain.openJourneys', () => this.open('journeys')),
      this.command('prodcaptain.refresh', () => Promise.all([this.refreshHome(), this.refreshPanel()])),
      this.command('prodcaptain.locateBinary', () => this.setUp()),
      this.command('prodcaptain.restartWatch', () => this.watch?.restartNow()),
      this.command('prodcaptain.openRun', (item: SidebarItem) => this.panel.show(parseRoute({ screen: 'run', runId: item?.run_id }))),
      this.command('prodcaptain.startWorkflow', (item: SidebarItem) => this.itemAction(item, 'run')),
      this.command('prodcaptain.stop', (item: SidebarItem, selected?: SidebarItem[]) => this.runsAction(item, selected, 'stop')),
      this.command('prodcaptain.resume', (item: SidebarItem) => this.itemAction(item, 'resume')),
      this.command('prodcaptain.rerun', (item: SidebarItem) => this.itemAction(item, 'rerun')),
      this.command('prodcaptain.abandon', (item: SidebarItem, selected?: SidebarItem[]) => this.runsAction(item, selected, 'abandon')),
      this.command('prodcaptain.delete', (item: SidebarItem, selected?: SidebarItem[]) => this.runsAction(item, selected, 'delete')),
      { dispose: () => this.watch?.dispose() },
    );
    void this.setUp();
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
        this.sidebar.update(undefined, found.message);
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
        void this.refreshPanel();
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
    }
  }

  private requireRunner(): Runner {
    if (!this.runner) {
      throw new CommandFailure('prodcaptain is not set up: run "ProdCaptain: Find the prodcaptain Binary Again"');
    }
    return this.runner;
  }

  /**
   * Reads r. A Home that lacks a field the webview reads is refused, never
   * drawn: its prodcaptain is older than this extension, though its Home failed,
   * and so passed, when it was looked for.
   */
  async read(r: Request): Promise<Envelope> {
    const runner = this.requireRunner();
    const env = await runner.run(r);
    const old = r.spec.id === 'home' ? this.oldHome(runner, env) : undefined;
    if (old) {
      throw new CommandFailure(old);
    }
    return env;
  }

  /**
   * The too-old message when env is a successful Home that lacks a field the
   * webview reads; its fix is shown, once while it is on screen.
   */
  private oldHome(runner: Runner, env: Envelope): string | undefined {
    if (env.error || !homeLacksFields(env.result)) {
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
   * Reads Home for the sidebar. A read that a later setUp overtook, as when
   * prodcaptain.path changed while it ran, is dropped, success or failure: it
   * came from a binary the shim no longer uses.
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
      this.sidebar.update(home, message);
    } else {
      this.log('dropped a Home read from before prodcaptain was looked for again');
    }
    this.homeReadsDone++;
    this.homeRead.fire(n);
  }

  async act(r: Request): Promise<Envelope> {
    const env = await this.requireRunner().run(r);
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

  private async open(screen: Screen): Promise<void> {
    const found = await this.located;
    if (found.status !== 'ok') {
      await this.showFix(found.message);
      return;
    }
    this.panel.show({ screen });
  }

  /**
   * Runs the action with this ID on the runs selected in the sidebar: VS Code
   * gives the item clicked and, when it is one of several selected, all of
   * them. One item is itemAction. For several, each run whose Go-listed
   * actions allow it gets its own command, the others are skipped and
   * counted, and abandon or delete asks once for them all. A run that fails
   * doesn't stop the others.
   */
  private async runsAction(item: SidebarItem | undefined, selected: SidebarItem[] | undefined, id: string): Promise<BulkOutcome | undefined> {
    const targets = item && selected && selected.length > 1 && selected.some((s) => s.id === item.id) ? selected : undefined;
    if (!targets) {
      await this.itemAction(item, id);
      return undefined;
    }
    const allowed = targets.flatMap((t) => {
      const a = t.kind === 'run' ? t.actions?.find((x) => x.id === id) : undefined;
      return a ? [{ item: t, action: a }] : [];
    });
    const outcome: BulkOutcome = { action: id, done: [], skipped: targets.length - allowed.length, failed: [] };
    if (allowed.length === 0) {
      throw new Refusal(`none of the ${targets.length} selected items allows ${id}`);
    }
    const ask = ASKS[id];
    const skipped = outcome.skipped ? ` ${outcome.skipped} selected ${outcome.skipped === 1 ? "item doesn't" : "items don't"} allow it and ${outcome.skipped === 1 ? 'is' : 'are'} skipped.` : '';
    if (ask && !(await this.confirm(`${ask.many(allowed.length)}${skipped}`, ask.verb))) {
      return outcome;
    }
    for (const { item: t, action } of allowed) {
      const run = t.run_id ?? t.label;
      try {
        const env = await this.act(match(action.argv, {}));
        if (env.error) {
          outcome.failed.push({ run, message: env.error.message });
        } else {
          outcome.done.push(run);
          if (id === 'delete') {
            this.panel.runDeleted(t.run_id);
          }
        }
      } catch (e) {
        outcome.failed.push({ run, message: (e as Error).message });
      }
    }
    const summary = `ProdCaptain: ${id} ran on ${outcome.done.length} of ${targets.length} selected runs${outcome.skipped ? `, ${outcome.skipped} skipped` : ''}${outcome.failed.length ? `, ${outcome.failed.length} failed` : ''}.`;
    this.log(`${summary} ${outcome.failed.map((f) => `${f.run}: ${f.message}`).join('; ')}`);
    void (outcome.failed.length ? vscode.window.showErrorMessage(summary) : vscode.window.showInformationMessage(summary));
    return outcome;
  }

  /** Runs the action with this ID that Go gave the item; it has none otherwise. */
  private async itemAction(item: SidebarItem | undefined, id: string): Promise<void> {
    const a: ViewAction | undefined = item?.actions?.find((x) => x.id === id);
    if (!a) {
      throw new Refusal(`this item allows no ${id}`);
    }
    // Abandon closes the run for good, and delete removes its folder, so
    // each asks once more, as the Run screen does.
    const ask = ASKS[id];
    if (ask && !(await this.confirm(ask.one(item?.label ?? 'this run'), ask.verb))) {
      return;
    }
    const params: Record<string, string> = {};
    for (const p of a.params ?? []) {
      const value = await vscode.window.showInputBox({
        title: `${item?.label}: ${p.name}`,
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
    const env = await this.act(match(a.argv, params));
    if (env.error) {
      return;
    }
    if (id === 'delete') {
      this.panel.runDeleted(item?.run_id);
    }
    // A journey-builder run started here opens on its Journey builder screen,
    // as one started from the panel does (J9.1).
    if ((id === 'run' || id === 'rerun') && env.run_id && startedScreen(env) === 'journeys') {
      this.panel.show({ screen: 'journeys', runId: env.run_id });
    }
  }
}

export function activate(context: vscode.ExtensionContext): Api {
  const shim = new Shim(context);
  shim.activate();
  return shim;
}

export function deactivate(): void {
  // The watch process is stopped by the context's subscriptions.
}
