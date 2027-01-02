// The webview draws Home, Start a run, Run, Journeys, Settings and the
// sidebar from the view models Go recorded in testdata/viewmodels, and sends
// only what they give: every message it posts passes the shim's router, and
// every action is a view model's argv or a config set of a key the config
// view names (P22). It draws the display status, the next step and its main
// action Go chose, and enables only the actions Go allows (ADR-017).
import * as assert from 'node:assert/strict';
import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { JSDOM } from 'jsdom';
import { act } from 'react';
import type { Root } from 'react-dom/client';
import { toArgv } from '../../src/commandTable';
import { parseMessage } from '../../src/router';
import { App } from '../../webview/App';
import { Sidebar } from '../../webview/Sidebar';
import { place } from '../../webview/layout';
import { runTime } from '../../webview/Run';
import type { Action, CIReport, CISetup, ConfigView, ContractsView, Envelope, HomeView, JourneyMain, MainAction, NextAction, PanelMessage, Route, RunRow, RunView, SecretFinding, SetupView, SidebarMessage, ViewState, WebviewMessage } from '../../webview/protocol';

// The recorded view models, from out/test/unit.
const viewModels = join(__dirname, '..', '..', '..', '..', 'testdata', 'viewmodels');

function fixture(name: string): Envelope {
  return JSON.parse(readFileSync(join(viewModels, `${name}.json`), 'utf8')) as Envelope;
}

const MARKS: Record<string, string> = { ok: '✓', problem: '✗', warning: '!', skipped: '–' };

/** A mounted webview: what it posted, and what it kept as its state. */
interface Mounted {
  posted: WebviewMessage[];
  states: ViewState[];
  container: HTMLElement;
  root: Root;
}

let dom: JSDOM;
// react-dom is loaded once the DOM is in place: it looks for one when it loads.
let createRoot: typeof import('react-dom/client').createRoot;
const mounted: Mounted[] = [];
const globals = globalThis as unknown as Record<string, unknown>;

/**
 * Mounts the panel, or the sidebar, with a fake VS Code API whose messages
 * must pass the shim's router; kept is the state an earlier load left, as
 * VS Code gives it back to a webview that loads again.
 */
function mount(view: 'panel' | 'sidebar' = 'panel', kept?: ViewState): Mounted {
  const m: Mounted = { posted: [], states: [], container: dom.window.document.createElement('div'), root: undefined as unknown as Root };
  dom.window.document.body.appendChild(m.container);
  const api = {
    postMessage: (msg: WebviewMessage) => {
      parseMessage(msg); // throws a Refusal for anything the router would refuse
      m.posted.push(msg);
    },
    setState: (s: ViewState) => m.states.push(s),
    getState: () => m.states.at(-1) ?? kept,
  };
  m.root = createRoot(m.container);
  act(() => m.root.render(view === 'sidebar' ? <Sidebar api={api} /> : <App api={api} />));
  mounted.push(m);
  return m;
}

/** Shows the recorded run in state, status-<state>.json. */
function showRun(state: string): { m: Mounted; view: RunView } {
  const m = mount();
  const envelope = fixture(`status-${state}`);
  const view = envelope.result as RunView;
  deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope });
  return { m, view };
}

/** Picks a step, as a click on its card does. */
function pick(m: Mounted, id: string): void {
  click(m.container.querySelector(`.react-flow__node[data-id="${id}"]`)!);
}

/** Opens a tab of the Run screen. */
function tab(m: Mounted, label: string): void {
  click(all(m, '[role="tab"]').find((t) => t.textContent === label)!);
}

/** Opens Settings' All projects scope, the user settings (issue 272). */
function allProjects(m: Mounted): void {
  click(m.container.querySelector('#scope-tab-all')!);
}

/** Opens the run's More actions menu. */
function more(m: Mounted, where = '.run-header'): void {
  if (!m.container.querySelector(`${where} .menu`)) {
    click(m.container.querySelector(`${where} button.more`)!);
  }
}

/**
 * The action of every enabled button inside selector that sends a command:
 * all of them but Keep it, which only closes a question, and the buttons
 * that only open a menu or another screen. One that names no action comes
 * out as its text, so no list of actions matches it.
 */
function enabled(m: Mounted, selector: string): string[] {
  return all(m, `${selector} button:not(:disabled):not(.keep):not(.more):not(.open-builder):not(.open-doc)`).map(
    (b) => b.getAttribute('data-action') ?? `no action: ${b.textContent}`,
  );
}

/** Unmounts m, as VS Code does to a hidden webview, which loads again when shown. */
function unmount(m: Mounted): void {
  act(() => m.root.unmount());
  m.container.remove();
  mounted.splice(mounted.indexOf(m), 1);
}

function deliver(msg: PanelMessage | SidebarMessage): void {
  act(() => {
    dom.window.dispatchEvent(new dom.window.MessageEvent('message', { data: msg }));
  });
}

function show(screen: Route['screen'], name: string, extra: Partial<Route> = {}): Mounted {
  const m = mount();
  deliver({ type: 'snapshot', route: { screen, ...extra } as Route, envelope: fixture(name) });
  return m;
}

function click(el: Element, init: MouseEventInit = {}): void {
  act(() => {
    el.dispatchEvent(new dom.window.MouseEvent('click', { bubbles: true, ...init }));
  });
}

/** Types value into a React-controlled input, as a person would. */
function type(input: HTMLInputElement, value: string): void {
  act(() => {
    const setter = Object.getOwnPropertyDescriptor(dom.window.HTMLInputElement.prototype, 'value')!.set!;
    setter.call(input, value);
    input.dispatchEvent(new dom.window.Event('input', { bubbles: true }));
  });
}

/** Types value into a React-controlled text box, as a person would. */
function typeText(box: HTMLTextAreaElement, value: string): void {
  act(() => {
    const setter = Object.getOwnPropertyDescriptor(dom.window.HTMLTextAreaElement.prototype, 'value')!.set!;
    setter.call(box, value);
    box.dispatchEvent(new dom.window.Event('input', { bubbles: true }));
  });
}

/** Chooses value in a React-controlled select. */
function choose(select: HTMLSelectElement, value: string): void {
  act(() => {
    select.value = value;
    select.dispatchEvent(new dom.window.Event('change', { bubbles: true }));
  });
}

function submit(form: Element): void {
  act(() => {
    form.dispatchEvent(new dom.window.Event('submit', { bubbles: true, cancelable: true }));
  });
}

/** The actions the webview posted, without the ids it numbers them with. */
function actions(m: Mounted): Omit<Extract<WebviewMessage, { type: 'action' }>, 'id'>[] {
  return m.posted.flatMap((p) => {
    if (p.type !== 'action') {
      return [];
    }
    const { id: _id, ...rest } = p;
    return [rest];
  });
}

/** The id of the last action the webview posted. */
/** Answers the last action posted, as the shim does once it succeeds. */
function answerLast(m: Mounted, result: unknown = {}): void {
  deliver({ type: 'result', envelope: { v: 1, result }, id: lastActionId(m) });
}

function lastActionId(m: Mounted): number {
  const posted = m.posted.filter((p) => p.type === 'action');
  const last = posted[posted.length - 1];
  assert.ok(last && last.type === 'action', 'an action was posted');
  return last.type === 'action' ? last.id : -1;
}

function all(m: Mounted, selector: string): Element[] {
  return [...m.container.querySelectorAll(selector)];
}

/** The argv the shim spawns for a posted action. */
function spawned(msg: unknown): string[] {
  const parsed = parseMessage(msg);
  assert.equal(parsed.type, 'action');
  return parsed.type === 'action' ? toArgv(parsed.request) : [];
}

/** Sets the panel's width, which useNarrow reads when it mounts. */
function width(px: number): void {
  Object.defineProperty(dom.window, 'innerWidth', { configurable: true, value: px });
}

describe('webview', function () {
  // Each case draws whole screens; a busy machine takes longer than mocha's 2 s.
  this.timeout(20000);

  before(() => {
    dom = new JSDOM('<!DOCTYPE html><body></body>', { pretendToBeVisual: true });
    globals.window = dom.window;
    globals.document = dom.window.document;
    globals.IS_REACT_ACT_ENVIRONMENT = true;
    // React Flow draws in animation frames, and measures its nodes with a
    // ResizeObserver, which jsdom lacks as it has no layout to measure.
    globals.requestAnimationFrame = dom.window.requestAnimationFrame;
    globals.cancelAnimationFrame = dom.window.cancelAnimationFrame;
    globals.ResizeObserver = class {
      observe(): void {}
      unobserve(): void {}
      disconnect(): void {}
    };
    createRoot = (require('react-dom/client') as typeof import('react-dom/client')).createRoot;
  });

  beforeEach(() => width(1200));

  afterEach(() => {
    for (const m of mounted.splice(0)) {
      act(() => m.root.unmount());
      m.container.remove();
    }
  });

  after(() => {
    delete globals.window;
    delete globals.document;
    delete globals.IS_REACT_ACT_ENVIRONMENT;
    delete globals.requestAnimationFrame;
    delete globals.cancelAnimationFrame;
    delete globals.ResizeObserver;
    dom.window.close();
  });

  it('asks for a snapshot when it loads, and keeps the route as its state', () => {
    const m = show('home', 'home');
    assert.deepEqual(m.posted[0], { type: 'ready' });
    assert.deepEqual(m.states, [{ route: { screen: 'home' } }]);
    click(m.container.querySelector('button.start-a-run')!);
    assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: 'start' } });
    assert.deepEqual(actions(m), []);
  });

  describe('Home', () => {
    for (const name of ['home', 'home-problem']) {
      it(`draws Home from ${name}.json: what waits for you, the runs in progress, the workflows, the project and its progress`, () => {
        const view = fixture(name).result as HomeView;
        const m = show('home', name);
        const text = m.container.textContent ?? '';
        assert.ok(text.includes(view.project!.repo!), 'the project');
        assert.ok(text.includes(`${view.progress.runs} runs`), 'the run count');
        // Every run that waits, with Go's sentence and its main action.
        const waiting = all(m, '.waiting [data-run]');
        assert.deepEqual(
          waiting.map((r) => r.getAttribute('data-run')),
          view.runs.waiting.map((r) => r.run_id),
        );
        for (const r of view.runs.waiting) {
          const li = m.container.querySelector(`.waiting [data-run="${r.run_id}"]`)!;
          assert.ok(li.textContent?.includes(r.next_step.headline), `${r.run_id}: its sentence`);
          assert.equal(li.querySelector('.main-action')?.textContent, r.next_step.main?.label, `${r.run_id}: its main action`);
        }
        assert.deepEqual(
          all(m, '.in-progress [data-run]').map((r) => r.getAttribute('data-run')),
          view.runs.in_progress.map((r) => r.run_id),
        );
        // Each run by its workflow's plain name, as the sidebar and its screen name it.
        for (const r of [...view.runs.waiting, ...view.runs.in_progress]) {
          const name = m.container.querySelector(`[data-run="${r.run_id}"] strong`)?.textContent ?? null;
          assert.ok(name === r.title, `${r.run_id}: named "${name}", want "${r.title}"`);
        }
        // Each workflow, by its plain name, with Go's start label.
        for (const w of view.workflows) {
          const card = m.container.querySelector(`.start-something [data-workflow="${w.name}"]`)!;
          assert.equal(card.querySelector('h3')?.textContent, w.title, w.name);
          assert.equal(card.querySelector('button.start')?.textContent, w.start, w.name);
        }
        for (const w of Object.keys(view.progress.by_workflow)) {
          assert.ok(all(m, '.progress td').some((td) => td.textContent === w), `the progress of ${w}`);
        }
        assert.deepEqual(actions(m), []);
      });
    }

    it("runs a waiting run's main action when it is a command, and opens the run where it waits otherwise", () => {
      const view = fixture('home').result as HomeView;
      const m = show('home', 'home');
      for (const r of view.runs.waiting) {
        const before = m.posted.length;
        click(m.container.querySelector(`.waiting [data-run="${r.run_id}"] .main-action`)!);
        const sent = m.posted.slice(before);
        const main = r.next_step.main!;
        const action = r.actions.find((a) => a.id === main.id);
        if (main.argv) {
          // Review and approve n documents: its own command, with its params (J11.3).
          assert.deepEqual(sent.map((p) => p.type === 'action' && [p.argv, p.params]), [[main.argv, main.params]], r.run_id);
          deliver({ type: 'result', envelope: { v: 1, result: {} }, id: lastActionId(m) });
        } else if (action) {
          assert.equal(sent[0].type, 'action', r.run_id);
          assert.deepEqual(sent[0].type === 'action' && sent[0].argv, action.argv, r.run_id);
          deliver({ type: 'result', envelope: { v: 1, result: {} }, id: lastActionId(m) });
        } else {
          const screen = r.workflow === 'journey-builder' ? 'journeys' : 'run';
          assert.deepEqual(sent, [{ type: 'navigate', route: { screen, runId: r.run_id } }], r.run_id);
        }
      }
      // A running run's Stop is beside its Open.
      click(m.container.querySelector('.in-progress [data-run="run-running"] [data-action="stop"]')!);
      assert.deepEqual(spawned(m.posted[m.posted.length - 1]), ['stop', 'run-running', '--json']);
    });

    it('says when nothing waits, and opens Start a run on a workflow', () => {
      const env = fixture('home');
      const view = env.result as HomeView;
      view.runs = { waiting: [], in_progress: [] };
      view.waiting = 0;
      const m = mount();
      deliver({ type: 'snapshot', route: { screen: 'home' }, envelope: env });
      assert.equal(m.container.querySelector('.nothing-waiting')?.textContent, 'Nothing is waiting for you.');
      click(m.container.querySelector('.start-something [data-workflow="review-pr"] button.start')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: 'start', workflow: 'review-pr' } });
    });

    it('says no contract document is mapped, never that they need nothing, and sets them up (#182)', () => {
      const env = fixture('home');
      const view = env.result as HomeView;
      view.contracts = { need: 0, mapped: false, line: 'The profile maps no contract documents.', main: { id: 'setup', label: 'Set up contracts', workflow: 'onboard-project', params: {} } };
      const m = mount();
      deliver({ type: 'snapshot', route: { screen: 'home' }, envelope: env });
      assert.equal(m.container.querySelector('.contracts-unmapped strong')?.textContent, 'No contract documents are mapped');
      assert.equal(m.container.querySelector('.contracts-need') === null, true);
      click(m.container.querySelector('.contracts-unmapped .main-action')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: 'start', workflow: 'onboard-project', values: {} } });
      // Linked to a project that maps none: its setup opens that project.
      unmount(m);
      view.contracts = { need: 0, mapped: false, line: 'Project design maps no contract documents.', main: { id: 'setup', label: 'Set up contracts in design', workflow: 'onboard-project', params: {}, project: 'design', worktree: '/w/design' } };
      const l = mount();
      deliver({ type: 'snapshot', route: { screen: 'home' }, envelope: env });
      click(l.container.querySelector('.contracts-unmapped .main-action')!);
      assert.deepEqual(l.posted[l.posted.length - 1], { type: 'open-project', worktree: '/w/design' });
    });

    it('shows a setup problem card with its fix, and the journeys drift banner', () => {
      const env = fixture('home-no-profile');
      const view = env.result as HomeView;
      const m = mount();
      deliver({ type: 'snapshot', route: { screen: 'home' }, envelope: env });
      const card = m.container.querySelector('.setup-problem')!;
      assert.equal(card.querySelector('h3')?.textContent, 'ProdCaptain has no project for this folder');
      assert.equal(card.querySelector('.problem-fix code')?.textContent, view.setup!.fix);
      assert.equal(card.textContent?.split(view.setup!.message).length, 2, 'the card says what is wrong once');
      assert.equal(card.querySelector('button.fix-action') === null, true, 'a fix that is text has no button');
      const drifted = fixture('home-problem');
      (drifted.result as HomeView).journey_drift = { headline: 'The journeys changed since their approval.', line: 'Cited by issue #62.', cited_by: [62] };
      deliver({ type: 'snapshot', route: { screen: 'home' }, envelope: drifted });
      assert.ok(m.container.querySelector('.drift')?.textContent?.includes('Cited by issue #62.'));
      click(m.container.querySelector('.drift button.open-journeys')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: 'journeys' } });
    });

    it("closes the newer-release warning with Go's dismiss action, and hides it once Go says it is dismissed", () => {
      const env = fixture('home-problem');
      const view = env.result as HomeView;
      const summary = 'a newer release than the pin: claude 2.2.0 (pinned 2.1.332)';
      const argv = ['dismiss', 'newer-release', '0123456789abcdef'];
      view.newer_release = { ...view.newer_release, status: 'warning', summary, problems: [{ message: summary, fix: 'wait for a ProdCaptain release that pins it' }] };
      view.newer_release_dismiss = { id: 'dismiss', argv };
      const m = mount();
      deliver({ type: 'snapshot', route: { screen: 'home' }, envelope: env });
      click(m.container.querySelector('.newer-release button.dismiss')!);
      const sent = actions(m);
      assert.deepEqual(sent, [{ type: 'action', argv }]);
      assert.deepEqual(spawned(sent[0]), [...argv, '--json']);
      delete view.newer_release_dismiss;
      view.newer_release_dismissed = true;
      deliver({ type: 'snapshot', route: { screen: 'home' }, envelope: env });
      assert.equal(m.container.querySelector('.newer-release') === null, true, 'a dismissed warning is hidden');
      view.newer_release_dismissed = false;
      deliver({ type: 'snapshot', route: { screen: 'home' }, envelope: env });
      assert.equal(m.container.querySelector('.newer-release button.dismiss') === null, true, 'no Dismiss without Go\'s action');
    });

    it("offers Go's import of the earlier profile as a worded button, and runs exactly its argv", () => {
      const env = fixture('home-problem');
      const view = env.result as HomeView;
      const argv = ['profile', 'import', '/Users/me/.factory/projects/demo.json'];
      view.project = null;
      view.setup = { message: 'no profile names the checkout /w', fix: `prodcaptain ${argv.join(' ')}`, action: argv, label: 'Import the earlier profile' };
      const m = mount();
      deliver({ type: 'snapshot', route: { screen: 'home' }, envelope: env });
      const button = m.container.querySelector('.setup-problem button.fix-action')!;
      assert.equal(button.textContent, 'Import the earlier profile');
      click(button);
      const sent = actions(m);
      assert.deepEqual(sent, [{ type: 'action', argv }]);
      assert.deepEqual(spawned(sent[0]), [...argv, '--json']);
    });

    it('offers only the two setup cards, New project and Onboard existing project, in a folder no profile names (J1.1)', () => {
      const view = fixture('home-no-profile').result as HomeView;
      const m = show('home', 'home-no-profile');
      assert.deepEqual(
        all(m, '.set-up [data-workflow]').map((c) => `${c.getAttribute('data-workflow')}: ${c.querySelector('h3')?.textContent}`),
        ['project-inception: New project', 'onboard-project: Onboard existing project'],
      );
      // Nothing else to start, and no part of a project's Home.
      for (const part of ['.waiting', '.in-progress', '.start-something', '.progress', '.design-backlog', '.docs-progress', '.drift']) {
        assert.ok(m.container.querySelector(part) === null, `no ${part} without a project`);
      }
      assert.equal(all(m, '[data-workflow]').length, 2, 'no other workflow card');
      for (const w of view.workflows) {
        assert.equal(m.container.querySelector(`.set-up [data-workflow="${w.name}"] button.start`)?.textContent, w.start, w.name);
      }
      click(m.container.querySelector('.set-up [data-workflow="onboard-project"] button.start')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: 'start', workflow: 'onboard-project' } });
      assert.deepEqual(actions(m), []);
    });

    it('lists a setup run that stopped before its profile was written, above the setup cards, with its actions (J8.1, J5.7)', () => {
      const view = fixture('home-setup-run').result as HomeView;
      const m = show('home', 'home-setup-run');
      const row = view.runs.in_progress[0];
      assert.equal(view.project === null || view.project === undefined, true, 'no profile names the folder');
      assert.deepEqual(all(m, '.in-progress [data-run]').map((r) => r.getAttribute('data-run')), [row.run_id]);
      assert.deepEqual(all(m, '.set-up [data-workflow]').map((c) => c.getAttribute('data-workflow')), ['project-inception', 'onboard-project']);
      assert.equal(m.container.querySelector('.start-something') === null, true, 'still no part of a project Home');
      click(m.container.querySelector(`.in-progress [data-run="${row.run_id}"] [data-action="rerun"]`)!);
      assert.deepEqual(spawned(m.posted[m.posted.length - 1]), ['rerun', row.run_id, '--json']);
    });

    it('draws the newer-release warning on Home with no profile, beside the setup cards (SEC-2)', () => {
      const env = fixture('home-no-profile');
      const view = env.result as HomeView;
      const summary = 'a newer release than the pin: claude 2.2.0 (pinned 2.1.332)';
      view.newer_release = { ...view.newer_release, status: 'warning', summary, problems: [{ message: summary, fix: 'wait for a ProdCaptain release that pins it' }] };
      const m = mount();
      deliver({ type: 'snapshot', route: { screen: 'home' }, envelope: env });
      assert.equal(m.container.querySelector('.newer-release')?.textContent?.includes(summary), true, 'the newer-release warning is drawn');
      assert.equal(all(m, '.set-up [data-workflow]').length, 2, 'beside the two setup cards');
    });

    it("draws Home's Design and Backlog part, with its workflows opening Start a run", () => {
      const view = fixture('home').result as HomeView;
      const m = show('home', 'home');
      const part = m.container.querySelector('.design-backlog')!;
      const runs = view.design_backlog.design.runs;
      assert.ok(part.querySelector('[data-stage="design"]')?.textContent?.startsWith(`${runs} ${runs === 1 ? 'run' : 'runs'}`), 'the design runs');
      assert.ok(part.querySelector('[data-stage="backlog"]')?.textContent?.startsWith('0 runs'), 'the backlog runs');
      assert.equal(part.querySelector('[data-stage="issues"]')?.previousElementSibling?.textContent, 'Plan items, by publication status');
      assert.deepEqual(all(m, '.design-backlog [data-workflow]').map((c) => c.getAttribute('data-workflow')), view.design_backlog.cards);
      click(part.querySelector('[data-workflow="feature-intake"]')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: 'start', workflow: 'feature-intake' } });
    });

    it("draws Home's Docs part: the open documentation issues, the last doc triage, and Doc triage opening Start a run (J6)", () => {
      const env = fixture('home');
      const view = env.result as HomeView;
      assert.equal(view.docs?.last_triage, 'never', 'the recorded project has no completed doc triage');
      assert.ok(view.workflows.some((w) => w.name === 'doc-triage'), 'doc-triage ships');
      view.docs = { label: 'docs', open_issues: 3, last_triage: '2026-12-20', last_triage_run: 'run-1', cards: ['doc-triage'] };
      const m = mount();
      deliver({ type: 'snapshot', route: { screen: 'home' }, envelope: env });
      const part = m.container.querySelector('.docs-progress')!;
      assert.equal(part.querySelector('[data-docs="issues"]')?.previousElementSibling?.textContent, 'Open issues labelled docs');
      assert.equal(part.querySelector('[data-docs="issues"]')?.textContent, '3');
      assert.equal(part.querySelector('[data-docs="last-triage"]')?.textContent, '2026-12-20');
      click(part.querySelector('[data-workflow="doc-triage"]')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: 'start', workflow: 'doc-triage' } });

      // Issues that couldn't be counted say why, and no triage yet says never.
      const unknown = { open_issues: null, problem: 'the profile names no docs label (github.docs_label)', last_triage: 'never', cards: ['doc-triage'] };
      deliver({ type: 'snapshot', route: { screen: 'home' }, envelope: { ...env, result: { ...view, docs: unknown } } });
      assert.equal(m.container.querySelector('.docs-progress [data-docs="issues"]')?.textContent, 'unknown: the profile names no docs label (github.docs_label)');
      assert.equal(m.container.querySelector('.docs-progress [data-docs="last-triage"]')?.textContent, 'never');
    });
  });

  describe('Start a run', () => {
    it("lists the workflows, opens on the one named, and draws its Ready to start list in Go's words", () => {
      const view = fixture('home-problem').result as HomeView;
      const m = show('start', 'home-problem', { workflow: 'develop-issue' });
      assert.deepEqual(
        all(m, '.workflow-list [data-workflow]').map((b) => b.getAttribute('data-workflow')),
        view.workflows.map((w) => w.name),
      );
      for (const w of view.workflows) {
        click(m.container.querySelector(`.workflow-list [data-workflow="${w.name}"]`)!);
        const form = m.container.querySelector(`.workflow-form[data-workflow="${w.name}"]`)!;
        assert.equal(form.querySelector('h2')?.textContent, w.title);
        for (const r of w.readiness) {
          const li = form.querySelector(`[data-check="${r.id}"]`)!;
          assert.equal(li.querySelector('.mark')?.textContent, MARKS[r.status], `${w.name}: ${r.id}`);
          assert.ok(li.textContent?.includes(r.label), `${w.name}: ${r.id} reads ${r.label}`);
        }
        // The start button: enabled only when Go says ready and lists run,
        // else it names the first fix.
        const start = form.querySelector('.start-run-button') as HTMLButtonElement;
        assert.equal(start.textContent, w.start, w.name);
        assert.equal(start.disabled, !(w.ready && w.actions.some((a) => a.id === 'run')), `${w.name}: Start enabled`);
        if (!w.ready) {
          assert.equal(m.container.querySelector(`.workflow-list [data-workflow="${w.name}"] .not-ready`)?.textContent, w.not_ready);
        }
      }
      assert.deepEqual(actions(m), []);
    });

    it("starts a workflow with Go's run action and the values given, and says what to type in a number field", () => {
      const m = show('start', 'home', { workflow: 'develop-issue' });
      const form = m.container.querySelector('.workflow-form[data-workflow="develop-issue"] form')!;
      const issue = form.querySelector('input[name="issue"]') as HTMLInputElement;
      submit(form);
      assert.equal(form.querySelector('.field-error')?.textContent, 'Type an issue number, like 62.', 'a required value left empty');
      type(issue, 'forty-seven');
      submit(form);
      assert.equal(form.querySelector('.field-error')?.textContent, 'Type an issue number, like 62.', 'not a number');
      assert.equal(issue.getAttribute('aria-invalid'), 'true');
      assert.deepEqual(actions(m), [], 'nothing is sent');
      type(issue, '47');
      assert.ok(form.querySelector('.field-error') === null, 'the error goes once the value changes');
      submit(form);
      const sent = actions(m);
      assert.deepEqual(sent, [{ type: 'action', argv: ['run', 'develop-issue'], params: { issue: '47' } }]);
      assert.deepEqual(spawned(sent[0]), ['run', 'develop-issue', 'issue=47', '--json']);
    });

    it("runs each prerequisite's fix action as exactly its listed CLI command, and nothing for a fix that is text", () => {
      // The readiness read, with the claude account signed out: its fix is
      // `prodcaptain account login claude 1`.
      const env = fixture('home-readiness');
      const view = env.result as HomeView;
      const w = view.workflows[0];
      const signIn = w.readiness.find((r) => r.id === 'accounts.signin')!;
      assert.equal(signIn.status, 'problem');
      const m = mount();
      deliver({ type: 'snapshot', route: { screen: 'start', workflow: w.name }, envelope: env });
      for (const li of all(m, '.ready-list [data-check]')) {
        const r = w.readiness.find((x) => x.id === li.getAttribute('data-check'))!;
        const buttons = [...li.querySelectorAll('button')];
        assert.equal(buttons.length, r.problems.filter((p) => p.action).length, `${r.id}: a button only for a fix that is a command`);
      }
      assert.ok(m.container.querySelector('[data-check="gh.auth"]')?.textContent?.includes('GitHub is connected'));
      click(m.container.querySelector('[data-check="accounts.signin"] button.fix-action')!);
      const sent = actions(m);
      assert.deepEqual(sent, [{ type: 'action', argv: ['account', 'login', 'claude', '1'] }]);
      assert.equal(['prodcaptain', ...spawned(sent[0]).filter((a) => a !== '--json')].join(' '), signIn.problems[0].fix);
    });

    it('shows every problem of a prerequisite, each with its fix', () => {
      const env = fixture('home-problem');
      const view = env.result as HomeView;
      const w = view.workflows.find((x) => x.readiness.some((r) => r.status === 'problem'))!;
      const item = w.readiness.find((r) => r.status === 'problem')!;
      item.problems = [...item.problems, { message: 'a second problem', fix: 'the second fix' }];
      const m = mount();
      deliver({ type: 'snapshot', route: { screen: 'start', workflow: w.name }, envelope: env });
      const shown = all(m, `[data-check="${item.id}"] .ready-problem`).map((p) => p.textContent);
      assert.deepEqual(
        shown,
        item.problems.map((p) => `${p.message}. Fix: ${p.fix}`),
      );
    });

    it("launches a workflow on an issue picked from GitHub's open ones, once", () => {
      const m = show('start', 'home', { workflow: 'develop-issue' });
      const card = m.container.querySelector('.workflow-form[data-workflow="develop-issue"]')!;
      const picker = () => card.querySelector('.picker')!;
      click(picker().querySelector('button.pick')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'pick', kind: 'issues' });
      // A list that can't be read says why, and can be asked for again.
      deliver({ type: 'picked', kind: 'issues', envelope: { v: 1, error: { kind: 'github_error', message: 'gh could not read', next: 'gh auth login' } } });
      assert.equal(picker().querySelector('[role="alert"]')?.textContent, 'gh could not read Next: gh auth login');
      click(picker().querySelector('button.pick')!);
      deliver({ type: 'picked', kind: 'issues', envelope: fixture('pick-issues') });
      choose(picker().querySelector('select')!, '9');
      submit(card.querySelector('form')!);
      submit(card.querySelector('form')!); // a second click before the outcome
      assert.deepEqual(actions(m), [{ type: 'action', argv: ['run', 'develop-issue'], params: { issue: '9' } }]);
    });

    it('launches a skill from the choices Go gives (J10.1), and Feature intake with its paths, automatic first (J2.1)', () => {
      const m = show('start', 'home', { workflow: 'run-skill' });
      const form = m.container.querySelector('.workflow-form[data-workflow="run-skill"] form')!;
      choose(form.querySelector('select[name="skill"]') as HTMLSelectElement, 'code-review');
      assert.equal((form.querySelector('select[name="class"]') as HTMLSelectElement).value, 'edit', "the workflow's default");
      choose(form.querySelector('select[name="class"]') as HTMLSelectElement, 'read-only');
      submit(form);
      assert.deepEqual(actions(m), [{ type: 'action', argv: ['run', 'run-skill'], params: { skill: 'code-review', class: 'read-only', schema: 'handoff' } }]);
      click(m.container.querySelector('.workflow-list [data-workflow="feature-intake"]')!);
      const intake = m.container.querySelector('.workflow-form[data-workflow="feature-intake"]')!;
      assert.ok(intake.querySelector('textarea[name="goal"]'), 'a goal');
      assert.equal(intake.querySelector('input[name="issue"]')?.closest('.param')?.querySelector('button.pick')?.textContent, 'List open issues');
      const path = intake.querySelector('select[name="path"]') as HTMLSelectElement;
      assert.deepEqual(Array.from(path.options).map((o) => o.textContent), ['auto', 'architecture', 'standard_design', 'direct', 'stop']);
      assert.equal(path.value, 'auto');
    });

    it("gives a long value a large box that keeps its lines and says what to give, and short values one line (#189)", () => {
      const view = fixture('home').result as HomeView;
      const params = view.workflows.find((w) => w.name === 'feature-intake')!.actions.find((a) => a.id === 'run')!.params!;
      const m = show('start', 'home', { workflow: 'feature-intake' });
      const form = m.container.querySelector('.workflow-form[data-workflow="feature-intake"] form')!;
      const goal = form.querySelector('textarea[name="goal"]') as HTMLTextAreaElement;
      assert.equal(goal !== null, true, 'the goal is a box of several lines, where Enter adds a line');
      assert.equal(goal.getAttribute('rows'), '10', 'about 10 lines at first');
      assert.equal(form.querySelector('label[for="param-goal"]')?.getAttribute('for'), goal.id, 'the box has its label');
      assert.equal(form.querySelector(`#${goal.getAttribute('aria-describedby')}`)?.textContent, params.find((p) => p.name === 'goal')!.help, "Go's help, read with the box");
      assert.equal(goal.closest('.param')?.querySelector('button.choose-file')?.textContent, 'Choose a file…');
      assert.equal(goal.closest('.param')?.querySelector('button.choose-file')?.getAttribute('type'), 'button', 'the file button never starts the run');
      assert.equal(form.querySelector('input[name="issue"]') !== null, true, 'an issue number stays on one line');
      const describedBy = (form.querySelector('input[name="issue"]') as HTMLInputElement).getAttribute('aria-describedby') ?? '';
      assert.equal(dom.window.document.getElementById(describedBy)?.textContent, params.find((p) => p.name === 'issue')!.help, "Go's help, read with the issue field");
      const text = "# Export\n\nLet operators export a run's summary.\n\n## Scope\n- Markdown\n- JSON\n";
      typeText(goal, text);
      submit(form);
      const sent = actions(m);
      assert.deepEqual(sent, [{ type: 'action', argv: ['run', 'feature-intake'], params: { goal: text, path: 'auto' } }]);
      assert.deepEqual(spawned(sent[0]), ['run', 'feature-intake', `goal=${text}`, 'path=auto', '--json'], 'the goal is one argument, its line breaks kept');

      click(m.container.querySelector('.workflow-list [data-workflow="run-skill"]')!);
      const skill = m.container.querySelector('.workflow-form[data-workflow="run-skill"] form')!;
      assert.equal(skill.querySelector('textarea[name="args"]') !== null, true, "run-skill's args is long text");
      assert.deepEqual(
        all(m, '.workflow-form[data-workflow="run-skill"] input').map((i) => i.getAttribute('name')),
        ['inputs', 'schema', 'answer'],
        'short values stay on one line',
      );
    });

    it('loads a chosen file into the box, asks before replacing typed text, and keeps the text when a file is refused (#189)', () => {
      const m = show('start', 'home', { workflow: 'feature-intake' });
      const card = m.container.querySelector('.workflow-form[data-workflow="feature-intake"]')!;
      const goal = () => (card.querySelector('textarea[name="goal"]') as HTMLTextAreaElement).value;
      const button = () => card.querySelector('button.choose-file') as HTMLButtonElement;
      const alert = () => card.querySelector('.long-text .field-error')?.textContent ?? '';
      const chooseFile = () => {
        click(button());
        assert.deepEqual(m.posted.at(-1), { type: 'choose-file', param: 'goal' });
        assert.equal(button().disabled, true, 'one file at a time');
        assert.equal(button().textContent, 'Reading…');
      };
      const overview = '# Export\n\n- Markdown\n- JSON\n';
      const status = () => all(m, '.workflow-form[data-workflow="feature-intake"] .long-text [role="status"]');
      const focused = () => dom.window.document.activeElement === card.querySelector('textarea[name="goal"]');
      // The live region is on the page, empty, before anything loads, so a screen reader announces the load.
      assert.equal(status().length, 1);
      assert.equal(status()[0].textContent, '');
      chooseFile();
      deliver({ type: 'file-chosen', param: 'goal', envelope: { v: 1, result: { name: 'overview.md', text: overview } } });
      assert.equal(goal(), overview, 'an empty box takes the text at once');
      assert.equal(status().length, 1, 'the same region');
      assert.equal(status()[0].textContent?.includes('overview.md'), true, 'it says which file');
      assert.equal(button().disabled, false);

      typeText(card.querySelector('textarea[name="goal"]') as HTMLTextAreaElement, 'edited');
      chooseFile();
      deliver({ type: 'file-chosen', param: 'goal', envelope: { v: 1, result: { name: 'other.md', text: 'other\n' } } });
      assert.equal(goal(), 'edited', 'typed text stays until the operator agrees');
      assert.equal(card.querySelector('.replace-offer [role="alert"]')?.textContent, 'Replace the text in the box with the text of other.md?');
      // The group's label, resolved as assistive technology resolves it: the question, not the status region.
      const labelledBy = card.querySelector('.replace-offer')?.getAttribute('aria-labelledby') ?? '';
      assert.equal(dom.window.document.getElementById(labelledBy)?.textContent, 'Replace the text in the box with the text of other.md?', 'the question names the group');
      click(card.querySelector('.replace-offer button.keep')!);
      assert.equal(goal(), 'edited');
      assert.equal(focused(), true, 'Keep my text leaves focus on the box');
      assert.equal(card.querySelector('.replace-offer') === null, true, 'the question goes');
      chooseFile();
      deliver({ type: 'file-chosen', param: 'goal', envelope: { v: 1, result: { name: 'other.md', text: 'other\n' } } });
      click(card.querySelector('.replace-offer button.replace')!);
      assert.equal(goal(), 'other\n');
      assert.equal(focused(), true, 'Replace it leaves focus on the box');

      chooseFile();
      deliver({
        type: 'file-chosen',
        param: 'goal',
        envelope: { v: 1, error: { kind: 'invalid_input', message: 'the file brief.pdf is not text', next: 'choose a Markdown or plain text file' } },
      });
      assert.equal(alert(), 'the file brief.pdf is not text Next: choose a Markdown or plain text file');
      assert.equal(goal(), 'other\n', 'a refused file leaves the text');
      chooseFile();
      deliver({ type: 'file-failed', param: 'goal', message: 'prodcaptain is not set up' });
      assert.equal(alert(), 'prodcaptain is not set up');
      chooseFile();
      deliver({ type: 'file-chosen', param: 'goal' });
      assert.equal(goal(), 'other\n', 'no file chosen changes nothing');
      assert.equal(alert(), '');
      assert.equal(button().disabled, false);

      submit(card.querySelector('form')!);
      assert.deepEqual(actions(m), [{ type: 'action', argv: ['run', 'feature-intake'], params: { goal: 'other\n', path: 'auto' } }]);
    });

    it('keeps the values typed when the panel shows another screen or loads again, until the run starts (#189)', () => {
      const home = fixture('home');
      const start = (_m: Mounted, values?: Record<string, string>) =>
        deliver({ type: 'snapshot', route: { screen: 'start', workflow: 'feature-intake', ...(values ? { values } : {}) }, envelope: home });
      const goal = (m: Mounted) => (m.container.querySelector('.workflow-form[data-workflow="feature-intake"] textarea[name="goal"]') as HTMLTextAreaElement).value;
      let m = mount();
      start(m);
      typeText(m.container.querySelector('textarea[name="goal"]') as HTMLTextAreaElement, 'A goal\n\n- with a list');
      deliver({ type: 'snapshot', route: { screen: 'home' }, envelope: home });
      start(m);
      assert.equal(goal(m), 'A goal\n\n- with a list', 'back from Home');

      // VS Code reloads a hidden panel: the text comes back from its state.
      const kept = m.states.at(-1);
      unmount(m);
      m = mount('panel', kept);
      start(m);
      assert.equal(goal(m), 'A goal\n\n- with a list', 'after the panel loads again');
      // A hand-off with no values prefills nothing, and leaves the draft in place.
      deliver({ type: 'snapshot', route: { screen: 'home' }, envelope: home });
      start(m, {});
      assert.equal(goal(m), 'A goal\n\n- with a list', 'after a hand-off with no values');
      submit(m.container.querySelector('.workflow-form[data-workflow="feature-intake"] form')!);
      assert.equal(actions(m).at(-1)?.params?.goal, 'A goal\n\n- with a list', 'Start sends the draft');
      // A hand-off prefills the form in place of what was typed, and the
      // prefill is then what comes back after another screen.
      start(m, { goal: 'Handed on' });
      assert.equal(goal(m), 'Handed on');
      deliver({ type: 'snapshot', route: { screen: 'home' }, envelope: home });
      start(m);
      assert.equal(goal(m), 'Handed on', 'the hand-off, back from Home');
      // What is typed over a hand-off stays: the hand-off fills the form once.
      start(m, { goal: 'Handed on' });
      typeText(m.container.querySelector('textarea[name="goal"]') as HTMLTextAreaElement, 'Handed on, edited');
      const handedOn = m.states.at(-1);
      unmount(m);
      m = mount('panel', handedOn);
      start(m, { goal: 'Handed on' });
      assert.equal(goal(m), 'Handed on, edited', 'the edit, after the panel loads again on the hand-off route');
      click(m.container.querySelector('.workflow-list [data-workflow="run-skill"]')!);
      click(m.container.querySelector('.workflow-list [data-workflow="feature-intake"]')!);
      assert.equal(goal(m), 'Handed on, edited', 'the edit, after another workflow and back');
      submit(m.container.querySelector('.workflow-form[data-workflow="feature-intake"] form')!);
      assert.equal(actions(m).at(-1)?.params?.goal, 'Handed on, edited', 'Start sends the edit');
      deliver({ type: 'result', envelope: { v: 1, run_id: 'r9', result: { workflow: 'feature-intake' } }, id: lastActionId(m) });
      deliver({ type: 'snapshot', route: { screen: 'home' }, envelope: home });
      start(m);
      assert.equal(goal(m), '', 'a run that started drops its values');
      // A run that started also drops its hand-off: the same hand-off, followed again, prefills.
      start(m, { goal: 'Handed on' });
      assert.equal(goal(m), 'Handed on', 'the same hand-off, after its run started');
      submit(m.container.querySelector('.workflow-form[data-workflow="feature-intake"] form')!);
      assert.equal(actions(m).at(-1)?.params?.goal, 'Handed on', 'Start sends the hand-off again');
    });

    it('drops a started run\'s values when its outcome comes after the panel loads again (#189)', () => {
      const home = fixture('home');
      const start = (values?: Record<string, string>) =>
        deliver({ type: 'snapshot', route: { screen: 'start', workflow: 'feature-intake', ...(values ? { values } : {}) }, envelope: home });
      const goal = (m: Mounted) => (m.container.querySelector('.workflow-form[data-workflow="feature-intake"] textarea[name="goal"]') as HTMLTextAreaElement).value;
      let m = mount();
      start({ goal: 'Handed on' });
      typeText(m.container.querySelector('textarea[name="goal"]') as HTMLTextAreaElement, 'Handed on, edited');
      submit(m.container.querySelector('.workflow-form[data-workflow="feature-intake"] form')!);
      const id = lastActionId(m);
      // VS Code hides the panel before the run returns: the webview loads
      // again from its kept state, and the shim posts the outcome once it is ready.
      const kept = m.states.at(-1);
      unmount(m);
      m = mount('panel', kept);
      start({ goal: 'Handed on' });
      deliver({ type: 'result', envelope: { v: 1, run_id: 'r9', result: { workflow: 'feature-intake' } }, id });
      deliver({ type: 'snapshot', route: { screen: 'home' }, envelope: home });
      start();
      assert.equal(goal(m), '', 'the started run\'s values are dropped');
      start({ goal: 'Handed on' });
      assert.equal(goal(m), 'Handed on', 'the same hand-off prefills again');
      // A start that fails keeps what was typed, after a reload as well.
      typeText(m.container.querySelector('textarea[name="goal"]') as HTMLTextAreaElement, 'Kept');
      submit(m.container.querySelector('.workflow-form[data-workflow="feature-intake"] form')!);
      const failed = lastActionId(m);
      const again = m.states.at(-1);
      unmount(m);
      m = mount('panel', again);
      deliver({ type: 'failed', message: 'prodcaptain stopped', id: failed });
      deliver({ type: 'snapshot', route: { screen: 'home' }, envelope: home });
      start();
      assert.equal(goal(m), 'Kept', 'a failed start keeps its values');
      assert.equal(m.states.at(-1)?.starts, undefined, 'no start is left waiting');
    });

    it('asks which folder a setup workflow sets up in a multi-root workspace, and runs it in the one chosen', () => {
      const env = fixture('home-no-profile');
      const view = env.result as HomeView;
      assert.deepEqual(
        view.workflows.map((w) => w.name),
        ['project-inception', 'onboard-project'],
      );
      // Onboard existing project ships (J1b.1): its run goes to the folder chosen.
      let m = mount();
      const folders = ['/work/app', '/work/site'];
      deliver({ type: 'snapshot', route: { screen: 'start', workflow: 'onboard-project' }, envelope: env, folders });
      let form = m.container.querySelector('.workflow-form[data-workflow="onboard-project"]')!;
      assert.deepEqual(
        Array.from((form.querySelector('select[name="folder"]') as HTMLSelectElement).options).map((o) => o.value),
        folders,
      );
      assert.equal((form.querySelector('.start-run-button') as HTMLButtonElement).disabled, false);
      assert.equal(form.querySelector('.start-run-button')?.textContent, 'Start');
      choose(form.querySelector('select[name="folder"]') as HTMLSelectElement, '/work/site');
      submit(form.querySelector('form')!);
      const sent = actions(m);
      assert.deepEqual(sent, [{ type: 'action', argv: ['run', 'onboard-project'], params: {}, folder: '/work/site' }]);
      assert.deepEqual(spawned(sent[0]), ['run', 'onboard-project', '--json']);

      // One folder: no field, and the run goes where every command does.
      unmount(m);
      m = mount();
      deliver({ type: 'snapshot', route: { screen: 'start', workflow: 'onboard-project' }, envelope: env });
      form = m.container.querySelector('.workflow-form[data-workflow="onboard-project"]')!;
      assert.ok(form.querySelector('select[name="folder"]') === null, 'no folder field in a one-folder workspace');
      submit(form.querySelector('form')!);
      assert.deepEqual(actions(m), [{ type: 'action', argv: ['run', 'onboard-project'], params: {} }]);
    });
  });

  describe('Settings', () => {
    it('draws Settings from config.json: the connection, accounts with their sign-in, role defaults, models and budgets', () => {
      const view = fixture('config').result as ConfigView;
      const m = mount();
      deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: fixture('config'), connection: { binary: '/usr/local/bin/prodcaptain', version: '1.2.3', live: 'stopped' } });
      allProjects(m);
      const connection = m.container.querySelector('.connection')!;
      assert.ok(connection.textContent?.includes('/usr/local/bin/prodcaptain') && connection.textContent.includes('1.2.3'));
      assert.ok(connection.querySelector('.live-stopped'));
      click(connection.querySelector('button.restart-watch')!);
      click(connection.querySelector('button.locate-binary')!);
      assert.deepEqual(m.posted.slice(-2), [
        { type: 'host', command: 'restart-watch' },
        { type: 'host', command: 'locate-binary' },
      ]);
      for (const a of view.accounts) {
        const row = m.container.querySelector(`[data-account="${a.provider} ${a.n}"]`);
        assert.ok(row?.textContent?.includes(a.billing), `${a.provider} ${a.n}`);
        assert.equal(row?.querySelectorAll('button').length, a.actions.length, `${a.provider} ${a.n}: one button per action`);
      }
      for (const key of view.keys) {
        assert.ok(m.container.querySelector(`[data-key="${key}"]`), `an editor for ${key}`);
      }
      const value = (key: string) => (m.container.querySelector(`[data-key="${key}"] input`) as HTMLInputElement).value;
      assert.equal(value('roles.reviewer.model'), view.roles!.reviewer.model);
      assert.equal(value('roles.reviewer.effort'), '');
      assert.equal(value('budgets.remediation'), String(view.budgets!.remediation));
      assert.equal(value('models.codex.gpt-6.2-sol.efforts'), 'low,medium,high');
      assert.equal(value('models.codex.gpt-6.2-sol.label'), 'GPT-6.2 Sol');
      assert.deepEqual(actions(m), []);
    });

    it("signs in with the account's login action, which the shim runs as account login", () => {
      const view = fixture('config').result as ConfigView;
      const m = show('settings', 'config');
      allProjects(m);
      for (const a of view.accounts) {
        const before = actions(m).length;
        click(m.container.querySelector(`[data-account="${a.provider} ${a.n}"] button.action-login`)!);
        const sent = actions(m).slice(before);
        assert.deepEqual(sent, [{ type: 'action', argv: a.actions[0].argv }]);
        assert.deepEqual(spawned(sent[0]), ['account', 'login', a.provider, String(a.n), '--json']);
      }
    });

    it('saves a changed setting with config set, its value after --', () => {
      const m = show('settings', 'config');
      allProjects(m);
      const save = (key: string, v: string) => {
        const form = m.container.querySelector(`[data-key="${key}"]`)!;
        assert.equal((form.querySelector('button') as HTMLButtonElement).disabled, true, `${key}: Save waits for a change`);
        type(form.querySelector('input') as HTMLInputElement, v);
        submit(form);
      };
      save('roles.reviewer.model', '');
      save('roles.implementer.label', '--json');
      save('budgets.research', '4');
      save('models.codex.gpt-6.2-sol.family', 'gpt');
      click(m.container.querySelector('[data-model="gpt-6.2-sol"] button.remove-model')!);
      assert.deepEqual(actions(m).map(spawned), [
        ['config', 'set', 'roles.reviewer.model', '--json', '--', ''],
        ['config', 'set', 'roles.implementer.label', '--json', '--', '--json'],
        ['config', 'set', 'budgets.research', '--json', '--', '4'],
        ['config', 'set', 'models.codex.gpt-6.2-sol.family', '--json', '--', 'gpt'],
        ['config', 'set', 'models.codex.gpt-6.2-sol', '--json', '--', ''],
      ]);
    });

    it("shows the snapshot's value once its own save succeeds, also an unchanged one, and keeps a refused save's draft", () => {
      const config = fixture('config');
      const m = show('settings', 'config');
      allProjects(m);
      const input = (key: string) => m.container.querySelector(`[data-key="${key}"] input`) as HTMLInputElement;
      const saveButton = (key: string) => m.container.querySelector(`[data-key="${key}"] button`) as HTMLButtonElement;
      const save = (key: string, v: string): number => {
        type(input(key), v);
        submit(m.container.querySelector(`[data-key="${key}"]`)!);
        return lastActionId(m);
      };
      assert.equal(input('budgets.research').value, '3');
      type(input('roles.reviewer.effort'), 'high');
      const refused = save('budgets.check_repair', '99');
      const cleared = save('budgets.research', '');
      assert.notEqual(refused, cleared, 'each action has its own id');
      deliver({ type: 'result', envelope: { v: 1, result: {} }, id: cleared + 100 });
      deliver({ type: 'result', envelope: { v: 1, result: {} } });
      deliver({ type: 'result', envelope: { v: 1, error: { kind: 'invalid_input', message: 'budgets.check_repair is over its ceiling of 5' } }, id: refused });
      deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: config });
      assert.equal(input('budgets.research').value, '', 'still waiting for its own outcome');
      deliver({ type: 'result', envelope: { v: 1, result: { key: 'budgets.research', value: 3 } }, id: cleared });
      deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: config });
      assert.equal(input('budgets.research').value, '3', 'the snapshot value, after its save succeeded');
      assert.equal(saveButton('budgets.research').disabled, true, 'nothing left to save');
      assert.equal(input('budgets.check_repair').value, '99', 'the refused save keeps its draft');
      assert.equal(saveButton('budgets.check_repair').disabled, false);
      assert.equal(input('roles.reviewer.effort').value, 'high', 'the other editor keeps its unsaved edit');
      const again = save('budgets.research', '4');
      deliver({ type: 'refused', message: 'not a command of the table', id: again });
      deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: config });
      assert.equal(input('budgets.research').value, '4', 'a refused save keeps its draft');
    });

    it('settles no save with the outcome of an action an earlier load of the webview sent', () => {
      const config = fixture('config');
      const input = (m: Mounted, key: string) => m.container.querySelector(`[data-key="${key}"] input`) as HTMLInputElement;
      const earlier = (): number => {
        const m = show('settings', 'config');
        allProjects(m);
        click(m.container.querySelector('[data-account="claude 1"] button.action-login')!);
        const id = lastActionId(m);
        unmount(m);
        return id;
      };
      const saveResearch = (m: Mounted): number => {
        type(input(m, 'budgets.research'), '');
        submit(m.container.querySelector('[data-key="budgets.research"]')!);
        return lastActionId(m);
      };
      let old = earlier();
      let m = show('settings', 'config');
      allProjects(m);
      let mine = saveResearch(m);
      assert.notEqual(mine, old, 'a new load gives its actions new ids');
      deliver({ type: 'result', envelope: { v: 1, error: { kind: 'account_refused', message: 'sign-in failed' } }, id: old });
      deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: config });
      deliver({ type: 'result', envelope: { v: 1, result: { key: 'budgets.research', value: 3 } }, id: mine });
      deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: config });
      assert.equal(input(m, 'budgets.research').value, '3', "its own success shows the snapshot's value");
      unmount(m);
      old = earlier();
      m = show('settings', 'config');
      allProjects(m);
      deliver({ type: 'result', envelope: { v: 1, result: {} }, id: old });
      mine = saveResearch(m);
      assert.notEqual(mine, old, 'a new load gives its actions new ids');
      deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: config });
      assert.equal(input(m, 'budgets.research').value, '', 'still waiting for its own outcome');
      deliver({ type: 'refused', message: 'not a command of the table', id: mine });
      deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: config });
      assert.equal(input(m, 'budgets.research').value, '', 'its own refusal keeps the draft');
    });

    // Issue 272: a project's own roles and budgets, and where each value of its next run comes from.
    describe('This project', () => {
      const scoped = (m: Mounted, key: string) => m.container.querySelector(`[data-scope="project"] [data-key="${key}"]`);

      it('opens on This project, with each value the next run pins and its source, and the project values to change or remove', () => {
        const view = fixture('config').result as ConfigView;
        const project = view.project!;
        const m = show('settings', 'config');
        const tabs = all(m, '.scope-tabs [role="tab"]');
        assert.deepEqual(
          tabs.map((t) => [t.textContent, t.getAttribute('aria-selected'), t.getAttribute('tabindex')]),
          [
            [`This project: ${project.id}`, 'true', '0'],
            ['All projects', 'false', '-1'],
          ],
        );
        const panel = m.container.querySelector('[role="tabpanel"]')!;
        assert.equal(panel.getAttribute('aria-labelledby'), 'scope-tab-project', 'the panel is named by its scope');
        assert.equal(panel.textContent?.includes(project.path), true, "the profile's path");
        for (const key of view.keys) {
          const v = project.values[key];
          const form = scoped(m, key);
          assert.equal(form !== null, true, `an editor for ${key}`);
          if (key === 'ci.mode') {
            continue; // a choice of modes, which its own test reads
          }
          const own = (form!.querySelector('input') as HTMLInputElement).value;
          assert.equal(own, v.source === 'project' ? String(v.value) : '', `${key}: the project's own value`);
          const note = form!.querySelector('.setting-note')!;
          assert.equal(note.getAttribute('data-source'), v.source, `${key}: where it comes from`);
          const words = v.value === null ? "Next run: the CLI's own default." : `Next run: ${v.value}, from ${{ project: 'this project', settings: 'your settings for all projects', default: 'the default' }[v.source]}.`;
          assert.equal(note.textContent, words, key);
          assert.equal(form!.querySelector('button.remove-project-value') !== null, v.source === 'project', `${key}: Remove only for the project's own value`);
        }
        // The fixture's mix: the project's own, the settings' and the default.
        assert.deepEqual(
          ['roles.implementer.effort', 'budgets.remediation', 'roles.reviewer.model', 'roles.reviewer.cli'].map((k) => project.values[k].source),
          ['project', 'project', 'settings', 'default'],
        );
        assert.equal(scoped(m, 'roles.reviewer.cli')!.querySelector('input')!.getAttribute('aria-label'), 'reviewer cli, this project');
        assert.equal(m.container.querySelector('.accounts') === null, true, 'the accounts are all projects\'');
        assert.deepEqual(actions(m), []);
      });

      it('saves a value for this project with profile set, and removes one with an empty value', () => {
        const m = show('settings', 'config');
        const form = scoped(m, 'roles.reviewer.cli')!;
        assert.equal((form.querySelector('button[type="submit"]') as HTMLButtonElement).disabled, true, 'Save waits for a change');
        type(form.querySelector('input') as HTMLInputElement, 'claude');
        submit(form);
        click(scoped(m, 'budgets.remediation')!.querySelector('button.remove-project-value')!);
        type(scoped(m, 'roles.implementer.label')!.querySelector('input') as HTMLInputElement, '--json');
        submit(scoped(m, 'roles.implementer.label')!);
        assert.deepEqual(actions(m).map(spawned), [
          ['profile', 'set', 'roles.reviewer.cli', '--profile=sample', '--json', '--', 'claude'],
          ['profile', 'set', 'budgets.remediation', '--profile=sample', '--json', '--', ''],
          ['profile', 'set', 'roles.implementer.label', '--profile=sample', '--json', '--', '--json'],
        ]);
      });

      // Issue 325: where CI runs, for all projects and for this one, which inherits it or chooses either mode.
      it('chooses where CI runs for all projects and for this project, and shows the mode the next run uses and its source', () => {
        const config = fixture('config');
        const m = show('settings', 'config');
        const select = (scope: string) => m.container.querySelector(`[data-scope="${scope}"] [data-key="ci.mode"] select`) as HTMLSelectElement;
        const options = (s: HTMLSelectElement) => Array.from(s.options).map((o) => [o.value, o.textContent]);
        assert.deepEqual(options(select('project')), [
          ['', 'Same as all projects'],
          ['hosted', 'GitHub-hosted CI'],
          ['local', 'Local CI'],
        ]);
        assert.equal(select('project').value, '', 'the project inherits the mode');
        assert.equal(scoped(m, 'ci.mode')!.querySelector('.setting-note')!.textContent, 'Next run: GitHub-hosted CI, from the default.');
        assert.equal(select('project').getAttribute('aria-label'), 'Where CI runs, this project');
        // Local CI asks first, with Go's notice (issue 81); Keep it sends nothing and leaves the choice as it was.
        choose(select('project'), 'local');
        assert.equal(m.container.querySelector('.dialog h2')?.textContent, 'Turn Local CI on?');
        assert.equal(m.container.querySelector('.dialog p')?.textContent, (config.result as ConfigView).local_ci_notice);
        click(m.container.querySelector('.dialog .keep')!);
        assert.equal(m.container.querySelector('.dialog') === null, true, 'Keep it closes the question');
        assert.equal(select('project').value, '', 'the choice is as it was');
        assert.equal(actions(m).length, 0, 'nothing sent');
        choose(select('project'), 'local');
        click(m.container.querySelector('.dialog .confirm-ci-local')!);
        // CI changes go one at a time: each waits for the last to answer.
        assert.equal(select('project').disabled, true, 'no other change while one waits');
        assert.equal(m.container.querySelector('[data-scope="project"] .ci-busy') !== null, true, 'it says why');
        answerLast(m);
        // Answered, it still waits for Settings to read again: the next choice is judged against the settings this one left.
        assert.equal(select('project').disabled, true, 'no other change before Settings reads again');
        const reread = () => deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: config });
        reread();
        assert.equal(select('project').disabled, false);
        choose(select('project'), 'hosted');
        answerLast(m);
        reread();
        choose(select('project'), '');
        answerLast(m);
        reread();

        // The project overrides the settings' mode: its own value shows, and All projects says so.
        const local = structuredClone(config);
        (local.result as ConfigView).project!.values['ci.mode'] = { value: 'local', source: 'project' };
        deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: local });
        assert.equal(select('project').value, 'local');
        assert.equal(scoped(m, 'ci.mode')!.querySelector('.setting-note')!.textContent, 'Next run: Local CI, from this project.');
        allProjects(m);
        assert.deepEqual(options(select('all')), [
          ['hosted', 'GitHub-hosted CI'],
          ['local', 'Local CI'],
        ]);
        assert.equal(select('all').value, 'hosted', "the settings' mode");
        assert.equal(m.container.querySelector('[data-scope="all"] [data-key="ci.mode"] .overridden')?.textContent, 'This project, sample, overrides it: its runs use local. Go to it');
        choose(select('all'), 'local');
        click(m.container.querySelector('.dialog .confirm-ci-local')!);
        assert.deepEqual(actions(m).map(spawned), [
          ['profile', 'set', 'ci.mode', '--profile=sample', '--json', '--', 'local'],
          ['profile', 'set', 'ci.mode', '--profile=sample', '--json', '--', 'hosted'],
          ['profile', 'set', 'ci.mode', '--profile=sample', '--json', '--', ''],
          ['config', 'set', 'ci.mode', '--json', '--', 'local'],
        ]);
      });

      // Issue 81: Local CI shows as ready or not ready, never simply on, each step with its fix.
      it('shows each project on Local CI as not ready until its setup is done, with a button for each step ProdCaptain can do, confirmed first', () => {
        const config = structuredClone(fixture('config'));
        const view = config.result as ConfigView;
        view.ci = { mode: 'local' };
        view.project!.values['ci.mode'] = { value: 'local', source: 'settings' };
        view.local_ci = [
          {
            project: 'sample',
            repo: 'o/sample',
            mode: 'local',
            ready: false,
            steps: [
              {
                id: 'variable',
                status: 'missing',
                message: 'the Actions variable PRODCAPTAIN_CI of o/sample is not local',
                fix: 'set it',
                action: ['ci', 'variable', 'local', '--profile=sample', '--confirm=o/sample'],
                label: 'Set the variable',
                confirm: { title: 'Set PRODCAPTAIN_CI on o/sample?', body: 'This changes o/sample on GitHub.', yes: 'Yes, set it on o/sample' },
              },
              { id: 'gate', status: 'missing', message: 'no workflow reads the local result', fix: 'add the gate', pull_request: true, text: '  result:\n    name: CI result\n' },
              { id: 'required_check', status: 'done', message: 'a ruleset requires a status check' },
              {
                id: 'hosted_ci',
                status: 'warning',
                message: "the project doesn't allow hosted_ci",
                fix: 'allow it',
                action: ['setup', '--allow=hosted_ci', '--profile=sample'],
                label: 'Allow hosted_ci',
              },
            ],
          },
          { project: 'other', repo: 'o/other', mode: 'local', ready: true, steps: [{ id: 'variable', status: 'done', message: 'the variable is local' }] },
        ];
        const m = mount();
        deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: config });
        const card = (scope: string, project: string) => m.container.querySelector(`[data-scope="${scope}"] .ci-setup[data-project="${project}"]`);
        assert.equal(card('project', 'sample')?.querySelector('h3')?.textContent, 'sample: Local CI is not ready');
        assert.equal(card('project', 'other') === null, true, 'This project shows only its own');
        const steps = Array.from(card('project', 'sample')!.querySelectorAll('.ci-step')).map((li) => [li.getAttribute('data-step'), li.querySelector('.ci-step-status')?.textContent]);
        assert.deepEqual(steps, [
          ['variable', 'Missing'],
          ['gate', 'Missing'],
          ['required_check', 'Done'],
          ['hosted_ci', 'To do'],
        ]);
        const gate = card('project', 'sample')!.querySelector('[data-step="gate"]')!;
        assert.equal(gate.querySelector('pre.ci-step-text')?.textContent, '  result:\n    name: CI result\n', 'the text a pull request adds');
        assert.equal(gate.textContent?.includes('This step needs a pull request'), true);
        assert.equal(gate.querySelector('button') === null, true, 'a pull request is not a button');

        // A change on GitHub asks first, naming the repository and the change; Keep it sends nothing.
        click(card('project', 'sample')!.querySelector('[data-step="variable"] button')!);
        assert.equal(m.container.querySelector('.dialog h2')?.textContent, 'Set PRODCAPTAIN_CI on o/sample?');
        assert.equal(m.container.querySelector('.dialog p')?.textContent, 'This changes o/sample on GitHub.');
        click(m.container.querySelector('.dialog .keep')!);
        assert.equal(actions(m).length, 0);
        click(card('project', 'sample')!.querySelector('[data-step="variable"] button')!);
        click(m.container.querySelector('.dialog .confirm-ci-variable')!);
        // While it waits, no other CI change can be sent, from this card or any other control: each would read what this one changes.
        const buttons = () => Array.from(m.container.querySelectorAll('.ci-step-action')).map((b) => (b as HTMLButtonElement).disabled);
        assert.deepEqual(buttons(), [true, true], 'every step button waits');
        click(card('project', 'sample')!.querySelector('[data-step="hosted_ci"] button')!);
        assert.equal(actions(m).length, 1, 'a click on a waiting button sends nothing');
        // The variable action's answer shows on the card; then hosted_ci can be allowed, with no question, as it changes nothing on GitHub.
        const answer = structuredClone(view.local_ci[0]);
        answer.steps[0] = { id: 'variable', status: 'done', message: 'the Actions variable PRODCAPTAIN_CI of o/sample is local' };
        answerLast(m, answer);
        // Settings reads again, once the action has finished: the variable is set.
        const set = structuredClone(config);
        (set.result as ConfigView).local_ci![0] = answer;
        deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: set });
        const variableStatus = () => card('project', 'sample')?.querySelector('[data-step="variable"] .ci-step-status')?.textContent;
        assert.equal(variableStatus(), 'Done');
        assert.equal(card('project', 'sample')?.querySelector('[data-step="variable"] button') === null, true, 'no button once the variable is set');
        click(card('project', 'sample')!.querySelector('[data-step="hosted_ci"] button')!);
        assert.equal(m.container.querySelector('.dialog') === null, true);
        assert.deepEqual(actions(m).map(spawned), [
          ['ci', 'variable', 'local', '--profile=sample', '--confirm=o/sample', '--json'],
          ['setup', '--allow=hosted_ci', '--profile=sample', '--json'],
        ]);
        answerLast(m, { allowed: 'hosted_ci' });
        deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: set });
        assert.equal(variableStatus(), 'Done');

        // All projects lists every project on Local CI, each card with what its actions answered.
        allProjects(m);
        assert.equal(card('all', 'sample')?.querySelector('h3')?.textContent, 'sample: Local CI is not ready');
        assert.equal(card('all', 'other')?.querySelector('h3')?.textContent, 'other: Local CI is ready');
        assert.equal(card('all', 'sample')?.querySelector('[data-step="variable"] .ci-step-status')?.textContent, 'Done', 'the answer holds in the other scope');
        // A later read of the project's setup takes the answer's place.
        const later = structuredClone(config);
        (later.result as ConfigView).local_ci![0].steps[0].message = 'the Actions variable PRODCAPTAIN_CI of o/sample is not local, read again';
        deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: later });
        assert.equal(card('all', 'sample')?.querySelector('[data-step="variable"] .ci-step-message')?.textContent, 'the Actions variable PRODCAPTAIN_CI of o/sample is not local, read again');
      });

      it("keeps a project's variable still set to local in sight after its card's Use GitHub-hosted CI, once Settings reads again", () => {
        const config = structuredClone(fixture('config'));
        const view = config.result as ConfigView;
        view.ci = { mode: 'local' };
        view.project!.values['ci.mode'] = { value: 'local', source: 'settings' };
        view.local_ci = [
          {
            project: 'sample',
            repo: 'o/sample',
            mode: 'local',
            ready: false,
            steps: [
              {
                id: 'workflow',
                status: 'missing',
                message: 'no workflow on origin/main runs on pull requests',
                fix: 'choose GitHub-hosted CI',
                action: ['profile', 'set', 'ci.mode', '--profile=sample', '--', 'hosted'],
                label: 'Use GitHub-hosted CI',
              },
            ],
          },
        ];
        const m = mount();
        deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: config });
        click(m.container.querySelector('[data-scope="project"] .ci-setup[data-project="sample"] [data-step="workflow"] button')!);
        assert.deepEqual(actions(m).map(spawned), [['profile', 'set', 'ci.mode', '--profile=sample', '--json', '--', 'hosted']]);
        const id = (m.posted.filter((p) => p.type === 'action').pop() as Extract<WebviewMessage, { type: 'action' }>).id;
        const still: CISetup = {
          project: 'sample',
          repo: 'o/sample',
          mode: 'hosted',
          ready: false,
          steps: [
            {
              id: 'variable',
              status: 'warning',
              message: 'the Actions variable PRODCAPTAIN_CI of o/sample is still local',
              fix: 'delete it',
              action: ['ci', 'variable', 'hosted', '--profile=sample', '--confirm=o/sample'],
              label: 'Delete the variable',
              confirm: { title: 'Delete PRODCAPTAIN_CI from o/sample?', body: 'This changes o/sample on GitHub.', yes: 'Yes, delete it from o/sample' },
            },
          ],
        };
        deliver({ type: 'result', envelope: { v: 1, result: { key: 'ci.mode', value: 'hosted', ci: { mode: 'hosted', projects: [still] } } }, id });
        // Settings reads again: the project is on GitHub-hosted CI, so local_ci no longer lists it.
        const after = structuredClone(config);
        (after.result as ConfigView).local_ci = [];
        (after.result as ConfigView).project!.values['ci.mode'] = { value: 'hosted', source: 'project' };
        deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: after });
        const hosted = (scope: string) => m.container.querySelector(`[data-scope="${scope}"] .ci-setup[data-project="sample"]`);
        assert.equal(hosted('project')?.querySelector('h3')?.textContent, 'sample: GitHub-hosted CI, and the repository is still set up for Local CI');
        assert.equal(hosted('project')?.querySelector('[data-step="variable"] button')?.textContent, 'Delete the variable');
        allProjects(m);
        assert.equal(hosted('all')?.querySelector('[data-step="variable"] button')?.textContent, 'Delete the variable');
      });

      it('says at once what a change of the mode applies to, and a repository still set up for Local CI after going back to GitHub-hosted CI', () => {
        const config = structuredClone(fixture('config'));
        (config.result as ConfigView).ci = { mode: 'local' };
        const m = mount();
        deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: config });
        allProjects(m);
        choose(m.container.querySelector('[data-scope="all"] [data-key="ci.mode"] select') as HTMLSelectElement, 'hosted');
        assert.equal(m.container.querySelector('.dialog') === null, true, 'GitHub-hosted CI asks nothing');
        const sent = m.posted.filter((p) => p.type === 'action').pop() as Extract<WebviewMessage, { type: 'action' }>;
        const report: CIReport = {
          mode: 'hosted',
          projects: [
            { project: 'sample', repo: 'o/sample', mode: 'hosted', ready: true, steps: [] },
            {
              project: 'other',
              repo: 'o/other',
              mode: 'hosted',
              ready: false,
              steps: [
                {
                  id: 'variable',
                  status: 'warning',
                  message: 'the Actions variable PRODCAPTAIN_CI of o/other is still local',
                  fix: 'delete it',
                  action: ['ci', 'variable', 'hosted', '--profile=other', '--confirm=o/other'],
                  label: 'Delete the variable',
                  confirm: { title: 'Delete PRODCAPTAIN_CI from o/other?', body: 'This changes o/other on GitHub.', yes: 'Yes, delete it from o/other' },
                },
              ],
            },
          ],
        };
        deliver({ type: 'result', envelope: { v: 1, result: { key: 'ci.mode', value: 'hosted', ci: report } }, id: sent.id });
        // Settings reads again: no project is on Local CI now.
        const hosted = structuredClone(config);
        (hosted.result as ConfigView).ci = { mode: 'hosted' };
        (hosted.result as ConfigView).local_ci = [];
        const reread = () => deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: hosted });
        reread();
        assert.equal(
          m.container.querySelector('[data-scope="all"] .ci-report p')?.textContent,
          'When you chose GitHub-hosted CI, it applied to sample, other: each project that set no mode of its own.',
        );
        assert.equal(m.container.querySelector('[data-scope="all"] .ci-report .ci-setup[data-project="sample"]') === null, true, 'a project with nothing to do is only named');
        const other = m.container.querySelector('[data-scope="all"] .ci-report .ci-setup[data-project="other"]')!;
        assert.equal(other.querySelector('h3')?.textContent, 'other: GitHub-hosted CI, and the repository is still set up for Local CI');
        assert.equal(other.querySelector('.ci-step-fix')?.textContent, ' Fix: delete it');
        click(other.querySelector('[data-step="variable"] button')!);
        assert.equal(m.container.querySelector('.dialog h2')?.textContent, 'Delete PRODCAPTAIN_CI from o/other?');
        click(m.container.querySelector('.dialog .confirm-ci-variable')!);
        assert.deepEqual(actions(m).map(spawned), [
          ['config', 'set', 'ci.mode', '--json', '--', 'hosted'],
          ['ci', 'variable', 'hosted', '--profile=other', '--confirm=o/other', '--json'],
        ]);

        // A deletion that fails changes nothing shown; one that succeeds shows the setup it answered, with nothing left to do.
        const card = () => m.container.querySelector('[data-scope="all"] .ci-setup[data-project="other"]');
        const last = () => (m.posted.filter((p) => p.type === 'action').pop() as Extract<WebviewMessage, { type: 'action' }>).id;
        const deleting = last();
        // While the deletion waits, the mode can't change: a report read before the deletion would outrank its answer.
        assert.equal((m.container.querySelector('[data-scope="all"] [data-key="ci.mode"] select') as HTMLSelectElement).disabled, true, 'the mode waits for the deletion');
        deliver({ type: 'result', envelope: { v: 1, error: { kind: 'invalid_input', message: 'HTTP 403' } }, id: deleting });
        reread();
        assert.equal(card()?.querySelector('[data-step="variable"] button')?.textContent, 'Delete the variable');
        click(card()!.querySelector('[data-step="variable"] button')!);
        click(m.container.querySelector('.dialog .confirm-ci-variable')!);
        const deleted = last();
        deliver({ type: 'result', envelope: { v: 1, result: { project: 'other', repo: 'o/other', mode: 'hosted', ready: true, steps: [] } }, id: deleted });
        reread();
        assert.equal(card()?.querySelector('h3')?.textContent, 'other: GitHub-hosted CI');
        assert.equal(card()?.querySelector('.ci-step') === null, true, 'no warning and no button once the variable is deleted');
      });

      it("offers a card's Use GitHub-hosted CI only on This project, and keeps its answer in sight after choosing Local CI for all projects", () => {
        const config = structuredClone(fixture('config'));
        const view = config.result as ConfigView;
        view.ci = { mode: 'hosted' };
        view.local_ci = [];
        const m = mount();
        deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: config });
        allProjects(m);
        choose(m.container.querySelector('[data-scope="all"] [data-key="ci.mode"] select') as HTMLSelectElement, 'local');
        click(m.container.querySelector('.dialog .confirm-ci-local')!);
        const last = () => (m.posted.filter((p) => p.type === 'action').pop() as Extract<WebviewMessage, { type: 'action' }>).id;
        const local: CISetup = {
          project: 'sample',
          repo: 'o/sample',
          mode: 'local',
          ready: false,
          steps: [
            {
              id: 'workflow',
              status: 'missing',
              message: 'no workflow on origin/main runs on pull requests',
              fix: 'choose GitHub-hosted CI with prodcaptain profile set ci.mode hosted --profile=sample',
              action: ['profile', 'set', 'ci.mode', '--profile=sample', '--', 'hosted'],
              label: 'Use GitHub-hosted CI',
            },
          ],
        };
        deliver({ type: 'result', envelope: { v: 1, result: { key: 'ci.mode', value: 'local', ci: { mode: 'local', projects: [local] } } }, id: last() });
        const onLocal = structuredClone(config);
        (onLocal.result as ConfigView).ci = { mode: 'local' };
        (onLocal.result as ConfigView).local_ci = [local];
        deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: onLocal });
        // profile set is offered only on This project: All projects' card names the command, with no button.
        const workflow = (scope: string) => m.container.querySelector(`[data-scope="${scope}"] .ci-setup[data-project="sample"] [data-step="workflow"]`);
        assert.equal(workflow('all')?.querySelector('.ci-step-fix')?.textContent, ' Fix: choose GitHub-hosted CI with prodcaptain profile set ci.mode hosted --profile=sample');
        assert.equal(workflow('all')?.querySelector('button') === null, true, 'no Use GitHub-hosted CI under All projects');
        click(m.container.querySelector('#scope-tab-project')!);
        click(workflow('project')!.querySelector('button')!);
        const still: CISetup = {
          project: 'sample',
          repo: 'o/sample',
          mode: 'hosted',
          ready: false,
          steps: [
            {
              id: 'variable',
              status: 'warning',
              message: 'the Actions variable PRODCAPTAIN_CI of o/sample is still local',
              fix: 'delete it',
              action: ['ci', 'variable', 'hosted', '--profile=sample', '--confirm=o/sample'],
              label: 'Delete the variable',
              confirm: { title: 'Delete PRODCAPTAIN_CI from o/sample?', body: 'This changes o/sample on GitHub.', yes: 'Yes, delete it from o/sample' },
            },
          ],
        };
        deliver({ type: 'result', envelope: { v: 1, result: { key: 'ci.mode', value: 'hosted', ci: { mode: 'hosted', projects: [still] } } }, id: last() });
        // Settings reads again: sample sets GitHub-hosted CI of its own, so local_ci no longer lists it.
        const after = structuredClone(onLocal);
        (after.result as ConfigView).local_ci = [];
        deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: after });
        allProjects(m);
        const cards = m.container.querySelectorAll('[data-scope="all"] .ci-setup[data-project="sample"]');
        assert.equal(cards.length, 1, 'one card for the project');
        assert.equal(cards[0].querySelector('[data-step="variable"] button')?.textContent, 'Delete the variable');
      });

      it('keeps what a change of the mode answered once the operator switches scope, and shows the newest answer of each project', () => {
        const config = structuredClone(fixture('config'));
        const view = config.result as ConfigView;
        view.ci = { mode: 'local' };
        const sample: CISetup = { project: 'sample', repo: 'o/sample', mode: 'local', ready: false, steps: [] };
        sample.steps = [{ id: 'variable', status: 'missing', message: 'the Actions variable PRODCAPTAIN_CI of o/sample is not local', fix: 'set it', action: ['ci', 'variable', 'local', '--profile=sample', '--confirm=o/sample'], label: 'Set the variable', confirm: { title: 'Set it?', body: 'This changes o/sample on GitHub.', yes: 'Yes, set it' } }];
        view.local_ci = [sample];
        const m = mount();
        deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: config });
        const last = () => (m.posted.filter((p) => p.type === 'action').pop() as Extract<WebviewMessage, { type: 'action' }>).id;
        // A card's answer first: the variable is set, and the card says so.
        click(m.container.querySelector('[data-scope="project"] .ci-setup[data-project="sample"] [data-step="variable"] button')!);
        click(m.container.querySelector('.dialog .confirm-ci-variable')!);
        const set = structuredClone(sample);
        set.steps = [{ id: 'variable', status: 'done', message: 'the Actions variable PRODCAPTAIN_CI of o/sample is local' }];
        deliver({ type: 'result', envelope: { v: 1, result: set }, id: last() });
        const setRead = structuredClone(config);
        (setRead.result as ConfigView).local_ci = [set];
        deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: setRead });
        // Then GitHub-hosted CI for all projects, and This project shown before it answers.
        allProjects(m);
        choose(m.container.querySelector('[data-scope="all"] [data-key="ci.mode"] select') as HTMLSelectElement, 'hosted');
        const choosing = last();
        click(m.container.querySelector('#scope-tab-project')!);
        const still: CISetup = {
          project: 'sample',
          repo: 'o/sample',
          mode: 'hosted',
          ready: false,
          steps: [
            {
              id: 'variable',
              status: 'warning',
              message: 'the Actions variable PRODCAPTAIN_CI of o/sample is still local',
              fix: 'delete it',
              action: ['ci', 'variable', 'hosted', '--profile=sample', '--confirm=o/sample'],
              label: 'Delete the variable',
              confirm: { title: 'Delete PRODCAPTAIN_CI from o/sample?', body: 'This changes o/sample on GitHub.', yes: 'Yes, delete it from o/sample' },
            },
          ],
        };
        deliver({ type: 'result', envelope: { v: 1, result: { key: 'ci.mode', value: 'hosted', ci: { mode: 'hosted', projects: [still] } } }, id: choosing });
        const after = structuredClone(config);
        (after.result as ConfigView).ci = { mode: 'hosted' };
        (after.result as ConfigView).local_ci = [];
        deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: after });
        const button = (scope: string) => m.container.querySelector(`[data-scope="${scope}"] .ci-setup[data-project="sample"] [data-step="variable"] button`)?.textContent;
        assert.equal(button('project'), 'Delete the variable', "This project shows the newer report, not the card's earlier answer");
        allProjects(m);
        assert.equal(m.container.querySelector('[data-scope="all"] .ci-report p')?.textContent, 'When you chose GitHub-hosted CI, it applied to sample: each project that set no mode of its own.');
        assert.equal(button('all'), 'Delete the variable', 'All projects still shows the warning it answered while This project showed');
      });

      it('keeps the CI actions and what they answered through a failed read of Settings', () => {
        const config = structuredClone(fixture('config'));
        const view = config.result as ConfigView;
        view.ci = { mode: 'local' };
        const sample: CISetup = {
          project: 'sample',
          repo: 'o/sample',
          mode: 'local',
          ready: false,
          steps: [
            {
              id: 'variable',
              status: 'missing',
              message: 'the Actions variable PRODCAPTAIN_CI of o/sample is not local',
              fix: 'set it',
              action: ['ci', 'variable', 'local', '--profile=sample', '--confirm=o/sample'],
              label: 'Set the variable',
              confirm: { title: 'Set it?', body: 'This changes o/sample on GitHub.', yes: 'Yes, set it' },
            },
          ],
        };
        view.local_ci = [sample];
        const m = mount();
        const settings = (envelope: Envelope) => deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope });
        const failed = () => deliver({ type: 'snapshot-failed', route: { screen: 'settings' }, message: 'prodcaptain config get: timed out' });
        settings(config);
        const card = () => m.container.querySelector('[data-scope="project"] .ci-setup[data-project="sample"]');
        // Set the variable, then a read fails and the next one, which started before the action finished, comes back: Settings is drawn again.
        click(card()!.querySelector('[data-step="variable"] button')!);
        click(m.container.querySelector('.dialog .confirm-ci-variable')!);
        const setting = lastActionId(m);
        failed();
        // The panel still runs it, and says so.
        deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: config, pending: [setting] });
        assert.equal((card()!.querySelector('[data-step="variable"] button') as HTMLButtonElement).disabled, true, 'the action still waits, drawn again');
        const done = structuredClone(sample);
        done.steps = [{ id: 'variable', status: 'done', message: 'the Actions variable PRODCAPTAIN_CI of o/sample is local' }];
        deliver({ type: 'result', envelope: { v: 1, result: done }, id: setting });
        assert.equal(card()?.querySelector('[data-step="variable"] .ci-step-status')?.textContent, 'Done', 'its answer shows on the card drawn again');

        // GitHub-hosted CI for all projects answers with the variable still local; a read fails, and the next one lists no project on Local CI.
        const reread = structuredClone(config);
        (reread.result as ConfigView).local_ci = [done];
        settings(reread);
        allProjects(m);
        choose(m.container.querySelector('[data-scope="all"] [data-key="ci.mode"] select') as HTMLSelectElement, 'hosted');
        const still: CISetup = {
          project: 'sample',
          repo: 'o/sample',
          mode: 'hosted',
          ready: false,
          steps: [
            {
              id: 'variable',
              status: 'warning',
              message: 'the Actions variable PRODCAPTAIN_CI of o/sample is still local',
              fix: 'delete it',
              action: ['ci', 'variable', 'hosted', '--profile=sample', '--confirm=o/sample'],
              label: 'Delete the variable',
              confirm: { title: 'Delete PRODCAPTAIN_CI from o/sample?', body: 'This changes o/sample on GitHub.', yes: 'Yes, delete it from o/sample' },
            },
          ],
        };
        answerLast(m, { key: 'ci.mode', value: 'hosted', ci: { mode: 'hosted', projects: [still] } });
        failed();
        const hosted = structuredClone(config);
        (hosted.result as ConfigView).ci = { mode: 'hosted' };
        (hosted.result as ConfigView).local_ci = [];
        settings(hosted);
        allProjects(m);
        assert.equal(
          m.container.querySelector('[data-scope="all"] .ci-setup[data-project="sample"] [data-step="variable"] button')?.textContent,
          'Delete the variable',
          'the warning and its fix outlast the failed read',
        );
      });

      it('keeps the CI actions and what they answered through a reload of the hidden panel', () => {
        const config = structuredClone(fixture('config'));
        const view = config.result as ConfigView;
        view.ci = { mode: 'local' };
        const sample: CISetup = {
          project: 'sample',
          repo: 'o/sample',
          mode: 'local',
          ready: false,
          steps: [
            {
              id: 'variable',
              status: 'missing',
              message: 'the Actions variable PRODCAPTAIN_CI of o/sample is not local',
              fix: 'set it',
              action: ['ci', 'variable', 'local', '--profile=sample', '--confirm=o/sample'],
              label: 'Set the variable',
              confirm: { title: 'Set it?', body: 'This changes o/sample on GitHub.', yes: 'Yes, set it' },
            },
          ],
        };
        view.local_ci = [sample];
        const settings = (envelope: Envelope, pending?: number[]) => deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope, ...(pending ? { pending } : {}) });
        const button = (m: Mounted, scope = 'project') => m.container.querySelector(`[data-scope="${scope}"] .ci-setup[data-project="sample"] [data-step="variable"] button`) as HTMLButtonElement | null;
        // Set the variable, and the panel is hidden before it answers: VS Code drops the webview, which loads again when shown.
        let m = mount();
        settings(config);
        click(button(m)!);
        click(m.container.querySelector('.dialog .confirm-ci-variable')!);
        const setting = lastActionId(m);
        let kept = m.states.at(-1);
        unmount(m);
        m = mount('panel', kept);
        settings(config, [setting]);
        assert.equal(button(m)?.disabled, true, 'the action still waits after the reload');
        const done = structuredClone(sample);
        done.steps = [{ id: 'variable', status: 'done', message: 'the Actions variable PRODCAPTAIN_CI of o/sample is local' }];
        deliver({ type: 'result', envelope: { v: 1, result: done }, id: setting });
        assert.equal(
          m.container.querySelector('[data-scope="project"] .ci-setup[data-project="sample"] [data-step="variable"] .ci-step-status')?.textContent,
          'Done',
          'its answer shows after the reload',
        );
        const reread = structuredClone(config);
        (reread.result as ConfigView).local_ci = [done];
        settings(reread);

        // GitHub-hosted CI for all projects answers with the variable still local; the panel is hidden and shown again.
        allProjects(m);
        choose(m.container.querySelector('[data-scope="all"] [data-key="ci.mode"] select') as HTMLSelectElement, 'hosted');
        const still: CISetup = {
          project: 'sample',
          repo: 'o/sample',
          mode: 'hosted',
          ready: false,
          steps: [
            {
              id: 'variable',
              status: 'warning',
              message: 'the Actions variable PRODCAPTAIN_CI of o/sample is still local',
              fix: 'delete it',
              action: ['ci', 'variable', 'hosted', '--profile=sample', '--confirm=o/sample'],
              label: 'Delete the variable',
              confirm: { title: 'Delete PRODCAPTAIN_CI from o/sample?', body: 'This changes o/sample on GitHub.', yes: 'Yes, delete it from o/sample' },
            },
          ],
        };
        answerLast(m, { key: 'ci.mode', value: 'hosted', ci: { mode: 'hosted', projects: [still] } });
        kept = m.states.at(-1);
        unmount(m);
        m = mount('panel', kept);
        const hosted = structuredClone(config);
        (hosted.result as ConfigView).ci = { mode: 'hosted' };
        (hosted.result as ConfigView).local_ci = [];
        settings(hosted);
        allProjects(m);
        assert.equal(button(m, 'all')?.textContent, 'Delete the variable', 'the warning and its fix outlast the reload');
        assert.equal(button(m, 'all')?.disabled, false, 'answered and read again, nothing waits');

        // An action whose answer the panel no longer runs or holds, as after a reload of the window, holds nothing back.
        click(button(m, 'all')!);
        click(m.container.querySelector('.dialog .confirm-ci-variable')!);
        kept = m.states.at(-1);
        unmount(m);
        m = mount('panel', kept);
        settings(hosted);
        allProjects(m);
        assert.equal(button(m, 'all')?.disabled, false, 'a lost answer leaves the controls free');

        // A read posted before a click, arriving after it, doesn't name the new action: it still waits (#81).
        click(button(m, 'all')!);
        click(m.container.querySelector('.dialog .confirm-ci-variable')!);
        const deleting = lastActionId(m);
        settings(hosted);
        allProjects(m);
        assert.equal(button(m, 'all')?.disabled, true, 'an older read frees no action this load sent');
        deliver({ type: 'result', envelope: { v: 1, result: { ...still, mode: 'hosted', ready: true, steps: [] } }, id: deleting });
        assert.equal(
          m.posted.some((p) => p.type === 'received' && p.id === deleting),
          true,
          'the webview says it received the outcome, once kept',
        );
      });

      it('says under All projects which settings the project overrides, with its value, and goes to it', () => {
        const view = fixture('config').result as ConfigView;
        const m = show('settings', 'config');
        allProjects(m);
        assert.equal(m.container.querySelector('[role="tabpanel"]')!.getAttribute('aria-labelledby'), 'scope-tab-all');
        const overridden = view.keys.filter((k) => m.container.querySelector(`[data-scope="all"] [data-key="${k}"] .overridden`) !== null);
        assert.deepEqual(overridden, ['roles.implementer.effort', 'budgets.remediation']);
        const note = m.container.querySelector('[data-key="budgets.remediation"] .overridden')!;
        assert.equal(note.textContent, `This project, sample, overrides it: its runs use ${view.project!.values['budgets.remediation'].value}. Go to it`);
        assert.equal((m.container.querySelector('[data-key="budgets.remediation"] input') as HTMLInputElement).value, String(view.budgets!.remediation), 'the setting itself');
        assert.equal(m.container.querySelector('[data-key="roles.reviewer.cli"] input')!.getAttribute('aria-label'), 'reviewer cli, all projects');
        click(note.querySelector('button.go-to-project')!);
        assert.equal(m.container.querySelector('#scope-tab-project')!.getAttribute('aria-selected'), 'true');
        const input = scoped(m, 'budgets.remediation')!.querySelector('input')!;
        assert.equal(dom.window.document.activeElement === input, true, "the project's value takes the focus");
        assert.deepEqual(actions(m), []);
      });

      it('moves between the scopes with the arrow keys, Home and End', () => {
        const m = show('settings', 'config');
        const key = (k: string) =>
          act(() => {
            (dom.window.document.activeElement ?? m.container).dispatchEvent(new dom.window.KeyboardEvent('keydown', { key: k, bubbles: true }));
          });
        const selected = () => m.container.querySelector('.scope-tabs [aria-selected="true"]')!.id;
        (m.container.querySelector('#scope-tab-project') as HTMLButtonElement).focus();
        const steps: [string, string][] = [
          ['ArrowRight', 'scope-tab-all'],
          ['ArrowRight', 'scope-tab-project'],
          ['ArrowLeft', 'scope-tab-all'],
          ['Home', 'scope-tab-project'],
          ['End', 'scope-tab-all'],
        ];
        for (const [k, want] of steps) {
          key(k);
          assert.equal(selected(), want, k);
          assert.equal(dom.window.document.activeElement?.id, want, `${k} moves the focus`);
        }
        assert.equal(m.container.querySelector('[data-scope="all"] .accounts') !== null, true);
      });

      it("shows only All projects, and why, when the open folder has no project", () => {
        const env = fixture('config');
        const view = env.result as ConfigView;
        delete view.project;
        view.no_project = 'No profile names the open folder, /fixture/new, so only your settings for all projects show here.';
        const m = mount();
        deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: env });
        assert.equal(m.container.querySelector('[role="tablist"]') === null, true, 'no scope to pick');
        assert.equal(m.container.querySelector('.no-project h2')?.textContent, 'All projects');
        assert.equal(m.container.querySelector('.no-project [role="status"]')?.textContent, view.no_project);
        assert.equal(m.container.querySelector('[data-scope="all"]')?.getAttribute('aria-labelledby'), 'scope-all-title');
        assert.equal(m.container.querySelector('.overridden') === null, true);
        assert.equal(m.container.querySelector('[data-scope="all"] [data-key="budgets.remediation"] input') !== null, true);
      });

      it("says when the project lists its own models, and when its values refuse a run", () => {
        const env = fixture('config');
        const project = (env.result as ConfigView).project!;
        project.model_lists = ['codex'];
        project.problem = 'A run of sample is refused with these values: roles.reviewer.effort: gpt-y supports medium, not xhigh';
        const m = mount();
        deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: env });
        assert.equal(m.container.querySelector('.project-scope .model-lists')?.textContent, 'This project lists its own codex models, which replace yours for its runs. Change them in its profile.');
        assert.equal(m.container.querySelector('.project-scope .refused')?.textContent, project.problem);
        allProjects(m);
        assert.equal(m.container.querySelector('.models .model-lists')?.textContent?.startsWith('This project, sample, lists its own codex models'), true);
      });
    });
  });

  it("shows a command's error instead of its screen, and an action's error as a notice", () => {
    const m = mount();
    const failed = fixture('doctor-problem');
    deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: failed });
    assert.ok(m.container.querySelector('.error')?.textContent?.includes(failed.error!.message));
    deliver({ type: 'result', envelope: { v: 1, error: { kind: 'invalid_input', message: 'budgets.research takes a whole number', next: 'try 4' } } });
    assert.equal(m.container.querySelector('.notice')?.textContent, 'budgets.research takes a whole number Next: try 4');
    deliver({ type: 'refused', message: 'not a command of the table' });
    assert.equal(m.container.querySelector('.notice')?.textContent, 'not a command of the table');
    deliver({ type: 'result', envelope: { v: 1, result: {} } });
    assert.equal(m.container.querySelector('.notice')?.textContent, undefined);
  });

  it('draws no action of an earlier snapshot once a later read fails', () => {
    const m = show('home', 'home');
    assert.ok(all(m, '.main-action').length > 0, 'the snapshot has actions');
    deliver({ type: 'snapshot-failed', route: { screen: 'settings' }, message: 'prodcaptain printed no JSON envelope' });
    // Only the way back is left; the route that failed shows why.
    assert.deepEqual(all(m, 'button').map((b) => b.textContent), ['Go to Home']);
    assert.equal(all(m, 'input').length, 0);
    assert.equal(m.container.querySelector('.error h1')?.textContent, 'Settings');
    assert.equal(m.container.querySelector('.error [role="alert"]')?.textContent, 'prodcaptain printed no JSON envelope');
    assert.deepEqual(m.states[m.states.length - 1], { route: { screen: 'settings' } });
    deliver({ type: 'snapshot', route: { screen: 'home' }, envelope: fixture('home') });
    assert.ok(all(m, '.main-action').length > 0);
  });

  // Every recorded `status --graph`, one per status J5.1 names.
  const runStates = readdirSync(viewModels).flatMap((f) => /^status-(.+)\.json$/.exec(f)?.[1] ?? []);

  describe('Run', () => {
    it('has a recorded run for every status', () => {
      const statuses = new Set(runStates.map((s) => (fixture(`status-${s}`).result as RunView).status));
      for (const s of ['running', 'approval', 'form', 'terminal', 'blocked', 'quota', 'stopped', 'interrupted', 'failed', 'completed', 'abandoned']) {
        assert.ok(statuses.has(s), `no recorded ${s} run`);
      }
    });

    describe('header (issue 320)', () => {
      /** Shows status-<state>.json as change leaves its view. */
      function showChanged(state: string, change: (v: RunView) => void): { m: Mounted; view: RunView } {
        const m = mount();
        const envelope = fixture(`status-${state}`);
        const view = envelope.result as RunView;
        change(view);
        deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope });
        return { m, view };
      }
      const text = (m: Mounted, selector: string) => m.container.querySelector(`.run-header ${selector}`)?.textContent ?? null;

      it('names the issue by number and title, with the workflow, the status and the run ID', () => {
        // A milestone child: its title is the milestone run's until its own snapshot is saved.
        const { m, view } = showRun('milestone-child');
        assert.deepEqual(view.issue, { number: 4, title: 'Issue 4' });
        assert.equal(text(m, 'h1'), '#4 Issue 4');
        assert.equal(text(m, '.run-context'), view.title);
        assert.equal(m.container.querySelector('.run-header .pill')?.getAttribute('data-status'), view.display_status);
        assert.equal(text(m, '.run-id'), view.run_id);
      });

      it('shows the issue number alone when the run blocked before its title was fetched', () => {
        const { m, view } = showRun('blocked');
        assert.deepEqual(view.issue, { number: 7 });
        assert.equal(text(m, 'h1'), '#7');
        assert.equal(text(m, '.run-context'), view.title);
        assert.equal(text(m, '.run-id'), view.run_id);
      });

      it('shows a run without a single issue by its workflow, and a milestone run with its milestone', () => {
        const { m, view } = showRun('milestone');
        assert.equal(view.issue, undefined);
        assert.equal(text(m, 'h1'), view.title);
        assert.equal(text(m, '.run-context'), 'Milestone v0.2');
        const journeys = showRun('journeys-1');
        assert.equal(text(journeys.m, 'h1'), journeys.view.title);
        assert.equal(text(journeys.m, '.run-context'), null);
        assert.match(text(journeys.m, 'time') ?? '', /^Created /, 'the same readable time');
      });

      it('shows when the run first started, else when it was created, else no time', () => {
        const started = '2026-12-29T08:26:00Z';
        // A resumed run's view still names its first start (Go reads the first run_start).
        const s = showChanged('running', (v) => {
          v.started_at = started;
          v.created_at = '2026-12-29T08:25:59Z';
        });
        const at = s.m.container.querySelector('.run-header time');
        assert.equal(at?.getAttribute('datetime'), started);
        assert.equal(at?.textContent, runTime({ started_at: started, created_at: '' })?.text);
        assert.match(at?.textContent ?? '', /^Started .+ at /);
        assert.ok(!(text(s.m, '.subtitle') ?? '').includes(started), 'no raw UTC time in the subtitle');

        const c = showChanged('running', (v) => {
          delete v.started_at;
          v.created_at = started;
        });
        assert.match(text(c.m, 'time') ?? '', /^Created .+ at /);

        const none = showChanged('running', (v) => {
          delete v.started_at;
          v.created_at = '0001-01-01T00:00:00Z';
        });
        assert.equal(none.m.container.querySelector('.run-header time') === null, true, 'no time');
        assert.equal(text(none.m, '.subtitle'), `${none.view.title} · ${none.view.run_id}`);
      });

      it('writes the time in the locale and time zone given', () => {
        const started = '2026-12-29T08:26:00Z';
        assert.deepEqual(runTime({ started_at: started, created_at: '2026-12-29T08:00:00Z' }, 'en-GB', 'UTC'), { text: 'Started 29 Dec 2026 at 08:26', at: started });
        assert.equal(runTime({ started_at: started, created_at: '' }, 'en-GB', 'Europe/Rome')?.text, 'Started 29 Dec 2026 at 09:26');
        assert.equal(runTime({ created_at: started }, 'en-GB', 'UTC')?.text, 'Created 29 Dec 2026 at 08:26');
        assert.equal(runTime({ started_at: 'not a time', created_at: '0001-01-01T00:00:00Z' }), undefined);
      });
    });

    for (const state of runStates) {
      it(`draws status-${state}.json's display status, next step and main action, as Go chose them`, () => {
        const { m, view } = showRun(state);
        assert.equal(m.container.querySelector('.run-header .pill')?.getAttribute('data-status'), view.display_status);
        const bar = m.container.querySelector('.next-step')!;
        assert.ok(bar.classList.contains(`tone-${view.next_step.tone}`), `${state}: tone ${view.next_step.tone}`);
        assert.equal(bar.querySelector('.next-step-headline')?.textContent, view.next_step.headline);
        assert.equal(bar.querySelector('.next-step-line')?.textContent, view.next_step.line);
        const main = bar.querySelector('.main-action');
        assert.equal(main?.getAttribute('data-main') ?? undefined, view.next_step.main?.id, `${state}: the main action`);
        assert.equal(main?.textContent ?? undefined, view.next_step.main?.label);
        // One blue button in the bar at most.
        assert.ok(all(m, '.next-step .primary').length <= 1);
        assert.deepEqual(actions(m), []);
      });

      it(`enables exactly the actions status-${state}.json allows, and says when each other one becomes available`, () => {
        const { m, view } = showRun(state);
        const ids = (actions: Action[]) => actions.map((a) => a.id).sort();
        // Approve and answer are the parked step's own: This step shows what
        // they act on, the gate's documents or the question. Resume with its
        // values also opens resuming on another role, model or account.
        const runIds = ids(view.allowed.filter((a) => !['approve', 'answer'].includes(a.id)));
        if (view.allowed.some((a) => a.id === 'resume' && a.params)) {
          runIds.push('resume-with');
        }
        const check = (node: RunView['graph']['nodes'][number] | undefined) => {
          more(m);
          assert.deepEqual(enabled(m, '.run-header').sort(), runIds.sort(), `${node?.id}: the run's controls`);
          // A step's own actions, such as re-running the run from it, are on This step.
          assert.deepEqual(enabled(m, '.this-step .step-actions').sort(), ids(node?.actions ?? []), `${node?.id}: the step's actions`);
          // A step that can't be re-run from now is disabled with Go's reason.
          const rerunWhy = node?.unavailable?.resume_from;
          if (rerunWhy) {
            const b = m.container.querySelector('.this-step .step-actions [data-action="resume_from"]') as HTMLButtonElement | null;
            assert.equal(!!b?.disabled, true, `${state} ${node?.id}: re-run from here disabled`);
            assert.equal(b?.getAttribute('title'), rerunWhy, `${state} ${node?.id}: why it can't be re-run from here`);
          }
          // Stop and Abandon are in the header while the run allows them.
          for (const id of ['stop', 'abandon']) {
            assert.equal(
              !!m.container.querySelector(`.run-header .run-controls > [data-action="${id}"]`),
              view.allowed.some((a) => a.id === id),
              `${state}: ${id} in the header`,
            );
          }
          // Each run control Go doesn't allow is disabled with its reason.
          for (const [id, why] of Object.entries(view.unavailable)) {
            const b = m.container.querySelector(`.run-header [data-action="${id}"]`);
            assert.ok(b && (b as HTMLButtonElement).disabled, `${state}: ${id} disabled`);
            assert.equal(b?.getAttribute('title'), why, `${state}: why ${id} waits`);
          }
        };
        check(view.graph.nodes.find((n) => n.id === (view.park?.step ?? view.step)));
        for (const node of view.graph.nodes) {
          pick(m, node.id);
          check(node);
        }
        assert.deepEqual(actions(m), []);
      });
    }

    it('runs each allowed action as exactly its argv, one at a time; Abandon and Delete ask first', () => {
      for (const state of ['running', 'stopped', 'completed', 'abandoned']) {
        const { m, view } = showRun(state);
        const node = view.graph.nodes.find((n) => n.actions.length > 0);
        if (node) {
          pick(m, node.id);
        }
        const button = (id: string) => m.container.querySelector(`.run-header [data-action="${id}"], .this-step [data-action="${id}"]`)!;
        for (const a of [...view.allowed, ...(node?.actions ?? [])]) {
          more(m);
          const before = actions(m).length;
          click(button(a.id));
          if (a.id === 'abandon' || a.id === 'delete') {
            // Abandon and delete ask first: nothing is sent until it is confirmed.
            assert.equal(actions(m).length, before);
            assert.ok(m.container.querySelector('[role="dialog"]')?.textContent?.includes("can't"), `${state} ${a.id}: says what can't be undone`);
            click(m.container.querySelector('[role="dialog"] button.keep')!);
            assert.equal(actions(m).length, before);
            more(m);
            click(button(a.id));
            click(m.container.querySelector(`[role="dialog"] button.confirm-${a.id}`)!);
          }
          assert.deepEqual(actions(m).slice(before), [{ type: 'action', argv: a.argv }], `${state} ${a.id}`);
          // Until its outcome comes, no other action can be sent.
          more(m);
          assert.deepEqual(enabled(m, '.run-header'), [], `${state} ${a.id}: waiting`);
          assert.deepEqual(enabled(m, '.this-step .step-actions'), [], `${state} ${a.id}: waiting`);
          deliver({ type: 'result', envelope: { v: 1, result: {} }, id: lastActionId(m) });
        }
      }
    });

    // J5.10 (issue 319): Recover the worktree runs at once; removing the stale
    // registration that holds the run's branch asks first, from the bar and
    // from More actions, and the lists open the run's screen for it.
    it('recovers the worktree, and asks before it removes a stale registration', () => {
      const m = mount();
      const envelope = fixture('status-blocked');
      const view = structuredClone(envelope.result as RunView);
      const recover = { id: 'recover', argv: ['recover', view.run_id] };
      view.allowed = [recover, ...view.allowed.filter((a) => a.id !== 'recover')];
      view.next_step = { headline: "This run is blocked: its worktree isn't clean", line: 'The checkout has changes.', tone: 'attention', main: { id: 'recover', label: 'Recover the worktree', short: 'Recover' } };
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: { ...envelope, result: view } });
      click(m.container.querySelector('.next-step [data-main="recover"]')!);
      assert.deepEqual(actions(m), [{ type: 'action', argv: recover.argv }], 'Recover the worktree runs at once');
      deliver({ type: 'result', envelope: { v: 1, result: {} }, id: lastActionId(m) });

      const stale = structuredClone(view);
      const remove = { id: 'remove_stale', argv: ['recover', view.run_id, '--remove-stale'] };
      stale.allowed = [remove, ...view.allowed.filter((a) => a.id !== 'recover')];
      stale.next_step = { headline: 'This run is blocked: a stale registration holds its branch', line: 'Removing it removes that registration only.', tone: 'attention', main: { id: 'remove_stale', label: 'Remove the stale registration', short: 'Remove' } };
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: { ...envelope, result: stale } });
      click(m.container.querySelector('.next-step [data-main="remove_stale"]')!);
      assert.equal(actions(m).length, 1, 'nothing is sent before the confirmation');
      const dialog = m.container.querySelector('[role="dialog"]')!;
      assert.equal(dialog.querySelector('h2')?.textContent, 'Remove the stale registration?');
      click(dialog.querySelector('button.keep')!);
      assert.equal(actions(m).length, 1, 'Keep it sends nothing');
      more(m);
      click(m.container.querySelector('.run-header [data-action="remove_stale"]')!);
      click(m.container.querySelector('[role="dialog"] button.confirm-remove_stale')!);
      assert.deepEqual(actions(m).slice(1), [{ type: 'action', argv: remove.argv }], 'confirmed, it removes that registration only');
    });

    // J3.11 (issue 322): a run parked on secret-scan findings shows them in a
    // red panel, by place and state; each finding's Positive threat and False
    // positive send exactly the command Go gives, Open file asks the shim to
    // open it, and Rescan and resume is the bar's main action.
    it('reviews secret-scan findings in a red panel', () => {
      const m = mount();
      const envelope = fixture('status-blocked');
      const view = structuredClone(envelope.result as RunView);
      const decide = (decision: string, place: string) => ['secret-scan', 'review', view.run_id, decision, '--', place];
      const finding = (place: string, state: SecretFinding['state'], open: SecretFinding['open'], decision?: SecretFinding['decision']): SecretFinding => ({
        path: place.split(':')[0],
        line: Number(place.split(':')[1]),
        place,
        state,
        decision,
        status: state,
        open,
        open_note: open === 'tree' ? `only the scanned tree holds ${place}` : undefined,
        actions: [
          { id: 'threat', argv: decide('threat', place) },
          { id: 'false_positive', argv: decide('false-positive', place) },
        ],
      });
      view.secret_review = {
        title: 'Review secret-scan findings',
        line: 'The secret scan found 2 possible secrets.',
        tree: 't1',
        base: 'main',
        footer: 'Only each finding’s path and line show here.',
        findings: [finding('a.yaml:1', 'undecided', 'file'), finding('b.yaml:2', 'pending', 'tree', 'false-positive')],
      };
      const resume = view.allowed.find((a) => a.id === 'resume')!;
      view.next_step = { headline: 'This run is blocked: the secret scan found 2 possible secrets', line: 'Decide each finding below.', tone: 'problem', main: { id: 'resume', label: 'Rescan and resume', short: 'Rescan' } };
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: { ...envelope, result: view } });

      const panel = m.container.querySelector('section.secret-review')!;
      assert.equal(panel !== null, true, 'the review shows');
      assert.deepEqual(
        all(m, '.secret-findings > li').map((li) => `${li.getAttribute('data-place')} ${li.getAttribute('data-state')}`),
        ['a.yaml:1 undecided', 'b.yaml:2 pending'],
      );
      const b = panel.querySelector('[data-place="b.yaml:2"]')!;
      assert.equal(b.querySelector('[data-action="false_positive"]')?.getAttribute('aria-pressed'), 'true', "the finding's decision shows pressed");
      assert.equal(b.querySelector('.finding-note')?.textContent, 'only the scanned tree holds b.yaml:2');

      click(panel.querySelector('[data-place="a.yaml:1"] [data-action="threat"]')!);
      deliver({ type: 'result', envelope: { v: 1, result: {} }, id: lastActionId(m) });
      click(b.querySelector('[data-action="false_positive"]')!);
      deliver({ type: 'result', envelope: { v: 1, result: {} }, id: lastActionId(m) });
      click(m.container.querySelector('.next-step [data-main="resume"]')!);
      assert.deepEqual(actions(m), [
        { type: 'action', argv: decide('threat', 'a.yaml:1') },
        { type: 'action', argv: decide('false-positive', 'b.yaml:2') },
        { type: 'action', argv: resume.argv },
      ]);
      assert.equal(m.container.querySelector('.next-step [data-main="resume"]')?.textContent?.includes('Rescan and resume'), true);

      click(panel.querySelector('[data-place="a.yaml:1"] button.open-finding')!);
      assert.deepEqual(m.posted.at(-1), { type: 'open-finding', runId: view.run_id, place: 'a.yaml:1' });
    });

    it('closes More actions on Escape and on a click outside it', () => {
      const { m } = showRun('stopped');
      more(m);
      act(() => {
        dom.window.document.dispatchEvent(new dom.window.KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
      });
      assert.ok(m.container.querySelector('.run-header .menu') === null, 'Escape');
      more(m);
      act(() => {
        m.container.querySelector('.next-step')!.dispatchEvent(new dom.window.MouseEvent('mousedown', { bubbles: true }));
      });
      assert.ok(m.container.querySelector('.run-header .menu') === null, 'a click outside');
      more(m);
      act(() => {
        m.container.querySelector('.run-header .menu')!.dispatchEvent(new dom.window.MouseEvent('mousedown', { bubbles: true }));
      });
      assert.ok(m.container.querySelector('.run-header .menu'), 'a click inside keeps it open');
    });

    it('deletes only a closed run, once its own question is answered', () => {
      for (const state of runStates) {
        const { m, view } = showRun(state);
        more(m);
        const closed = view.status === 'completed' || view.status === 'abandoned';
        assert.equal(enabled(m, '.run-header').includes('delete'), closed, `${state}: Delete enabled`);
      }
      const { m, view } = showRun('abandoned');
      more(m);
      click(m.container.querySelector('.run-header [data-action="delete"]')!);
      const dialog = m.container.querySelector('[role="dialog"]')!;
      assert.equal(dialog.querySelector('h2')?.textContent, "Delete this run's folder?");
      assert.deepEqual([...dialog.querySelectorAll('button')].map((b) => b.textContent), ['Keep it', 'Yes, delete it']);
      assert.deepEqual(actions(m), []);
      click(dialog.querySelector('button.confirm-delete')!);
      assert.deepEqual(actions(m), [{ type: 'action', argv: ['delete', view.run_id] }]);
    });

    for (const state of runStates) {
      it(`draws every step of status-${state}.json as a card: its number, name, who runs it and its status`, () => {
        const { m, view } = showRun(state);
        const drawn = all(m, '.step');
        assert.deepEqual(drawn.map((d) => d.getAttribute('data-step')).sort(), view.graph.nodes.map((n) => n.id).sort());
        for (const n of view.graph.nodes) {
          const el = drawn.find((d) => d.getAttribute('data-step') === n.id)!;
          assert.equal(el.querySelector('.step-status')?.textContent, n.card.status, n.id);
          assert.ok(el.classList.contains(`tone-${n.card.tone}`), `${n.id}: tone ${n.card.tone}`);
          if (n.card.who) {
            assert.equal(el.querySelector('.step-who')?.textContent, n.card.who, n.id);
          }
          assert.equal(el.querySelector('.step-number')?.textContent ?? undefined, n.number?.toString(), n.id);
        }
      });
    }

    it('opens on the step the run is at, shows what it ran on and how it ended, and goes back to it', () => {
      const failed = showRun('failed');
      const fact = (name: string) => failed.m.container.querySelector(`.this-step [data-fact="${name}"] dd`)?.textContent;
      assert.equal(failed.m.container.querySelector('.this-step')?.getAttribute('data-node'), failed.view.step);
      pick(failed.m, 'implement');
      const facts = () => ['Role', 'CLI', 'Model', 'Account', 'Last run', 'Tokens'].map(fact);
      const want = ['implementer', 'claude', 'opus', '1', 'success in 1 min 1 s', '1200 in, 300 out'];
      assert.deepEqual(facts(), want);
      deliver({ type: 'snapshot', route: { screen: 'run', runId: failed.view.run_id }, envelope: fixture('status-failed') });
      assert.deepEqual(facts(), want, 'a snapshot keeps the pick');
      click(failed.m.container.querySelector('button.go-current')!);
      assert.equal(failed.m.container.querySelector('.this-step')?.getAttribute('data-node'), failed.view.step);
      // The interrupted run is in its check loop's first pass, with its repair.
      const { m } = showRun('interrupted');
      pick(m, 'checks');
      assert.equal(m.container.querySelector('.this-step [data-fact="Pass"] dd')?.textContent, 'pass 1 of 6');
      assert.match(m.container.querySelector('.this-step [data-fact="Repairs"] dd')?.textContent ?? '', /^1 of 2 \(/);
    });

    it('places every step inside its container, apart from the others in it', () => {
      const { nodes } = (fixture('status-interrupted').result as RunView).graph;
      const boxes = place((fixture('status-interrupted').result as RunView).graph);
      for (const n of nodes) {
        const b = boxes.get(n.id)!;
        const parent = n.parent ? boxes.get(n.parent)! : undefined;
        assert.ok(b.x >= 0 && b.y >= 0, `${n.id} starts inside its container`);
        assert.ok(!parent || (b.x + b.width <= parent.width && b.y + b.height <= parent.height), `${n.id} ends inside its container`);
        for (const o of nodes) {
          const c = boxes.get(o.id)!;
          const apart = b.x + b.width <= c.x || c.x + c.width <= b.x || b.y + b.height <= c.y || c.y + c.height <= b.y;
          assert.ok(o.id === n.id || o.parent !== n.parent || apart, `${n.id} and ${o.id} overlap`);
        }
      }
    });

    it("shows the run's parameters and captured values, and the skill's output, on their tabs", () => {
      const { m, view } = showRun('failed');
      tab(m, 'Variables');
      const value = (name: string) => m.container.querySelector(`[data-variable="${name}"] pre`)?.textContent;
      assert.equal(value('issue'), view.params!.issue);
      assert.deepEqual(JSON.parse(value('opened')!), { number: '8' });
      assert.equal(value('scope'), "the review's");
      tab(m, 'Output');
      assert.ok(m.container.querySelector('.run-output') === null, 'no output yet');
      assert.ok(m.container.querySelector('.run-output-empty'));
      const done = fixture('status-completed');
      (done.result as RunView).summary = { handoff: { summary: 'Read the code.', operator_actions: ['read it'] } };
      // Go says it has output, as for any run with a summary (issue 190).
      (done.result as RunView).has_output = true;
      // Another run's screen opens on This step.
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: done });
      tab(m, 'Output');
      assert.match(m.container.querySelector('.run-output')?.textContent ?? '', /Read the code\..*read it/);
      (done.result as RunView).summary = { pr: { number: 8, url: 'https://github.com/example/sample/pull/8' } };
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: done });
      assert.equal(m.container.querySelector('.run-output .run-pr a')?.getAttribute('href'), 'https://github.com/example/sample/pull/8');
    });

    it("shows each check's skipped tests, never an unknown as none, and the criteria not confirmed, on the Output tab (J3.5, J3.10)", () => {
      const { m, view } = showRun('failed');
      const done = fixture('status-completed');
      const run = done.result as RunView;
      run.summary = { handoff: { summary: 'Read the code.' } };
      run.has_output = true;
      run.check_tree = 'b'.repeat(40);
      run.checks = [
        { id: 'named', status: 'PASS', skipped: { known: true, tests: ['TestDevicesLive (prodcaptain/internal/device)', 'TestOther (x)'] } },
        { id: 'none', status: 'PASS', skipped: { known: true, tests: [] } },
        { id: 'unknown', status: 'PASS', skipped: { known: false, tests: [], reason: 'the check names no format of its output to read them from' } },
      ];
      run.criteria = [
        { n: 1, criterion: 'The app launches on a real Mac', outcome: null, note: '' },
        { n: 2, criterion: 'Android shows the screen', outcome: 'not-met', note: 'blank screen' },
        { n: 3, criterion: "The DB test passes.: needs `printf 'a  b' | db-test`, which the implementer can't execute: No check runs it.", outcome: null, note: '' },
      ];
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: done });
      tab(m, 'Output');
      // Issue 68 (R1-6): a criterion's line keeps the spaces of the command it
      // names. jsdom lays nothing out: the stylesheet's rule keeps them on screen.
      assert.equal(m.container.querySelector('[data-criterion="3"] .criterion-text')?.textContent?.includes("`printf 'a  b' | db-test`"), true, 'the line holds the command');
      const listed = /(^|\n)\.run-criteria \.criterion-text\s*\{([^}]*)\}/.exec(readFileSync(join(__dirname, '..', '..', '..', 'webview', 'styles.css'), 'utf8'));
      assert.equal(listed !== null, true, 'styles.css has a rule for .run-criteria .criterion-text');
      assert.match(listed![2], /white-space:\s*pre-wrap;/);
      const text = (selector: string) => m.container.querySelector(selector)?.textContent ?? '';
      assert.equal(text('[data-check="named"]'), 'named PASS 2 tests skipped: TestDevicesLive (prodcaptain/internal/device), TestOther (x)');
      assert.equal(text('[data-check="none"]'), 'none PASS no test skipped');
      assert.equal(text('[data-check="unknown"]'), 'unknown PASS skipped tests unknown: the check names no format of its output to read them from');
      assert.equal(text('[data-check="unknown"]').includes('no test skipped'), false);
      assert.equal(text('[data-criterion="1"] .criterion-text'), '1. The app launches on a real Mac: not confirmed');
      assert.equal(text('[data-criterion="2"]'), '2. Android shows the screen: not-met (blank screen)');
      assert.equal(text('.run-output').includes(`prodcaptain criteria ${run.run_id} <n> confirmed|not-met`), true);
      // Issue 289 (J3.10): each criterion with no outcome is recorded here,
      // with its note; one with an outcome offers nothing.
      assert.ok(m.container.querySelector('[data-criterion="2"] .record-outcome') === null, 'no record on a criterion with an outcome');
      type(m.container.querySelector<HTMLInputElement>('[data-record="1"] input')!, ' seen on a Mac ');
      click(m.container.querySelector('[data-record="1"] [data-outcome="confirmed"]')!);
      assert.deepEqual(spawned(m.posted[m.posted.length - 1]), ['criteria', run.run_id, '1', 'confirmed', '--note=seen on a Mac', '--json']);
      type(m.container.querySelector<HTMLInputElement>('[data-record="1"] input')!, '');
      click(m.container.querySelector('[data-record="1"] [data-outcome="not-met"]')!);
      assert.deepEqual(spawned(m.posted[m.posted.length - 1]), ['criteria', run.run_id, '1', 'not-met', '--json']);
    });

    // Issue 68: while a delivery runs, and after, the Run screen warns of each
    // acceptance criterion the run found, before its implementation, to need
    // a command the implementer can't execute, with the command and the
    // reason, and of criteria it couldn't check; a run that found none shows
    // no warning.
    it("warns of each criterion that needs a command the implementer can't execute (issue 68)", () => {
      const m = mount();
      const envelope = fixture('status-running');
      const view = structuredClone(envelope.result as RunView);
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: { ...envelope, result: view } });
      assert.ok(m.container.querySelector('section.criteria-commands') === null, 'no warning before the run checked');

      view.criteria_commands = { checked: true, criteria: [] };
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: { ...envelope, result: view } });
      assert.ok(m.container.querySelector('section.criteria-commands') === null, 'no warning when none was found');

      // Two spaces in a quoted argument, which the screen keeps.
      const command = "printf 'a  b' > /tmp/o.yml && docker compose -f /tmp/o.yml run --rm app";
      view.criteria_commands = {
        checked: true,
        criteria: [{ criterion: 'The scraper test passes against the local database.', command, reason: 'No check or task runs it.' }],
        warning: 'left out, as not word for word in the issue: "The scraper runs nightly."',
      };
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: { ...envelope, result: view } });
      const panel = m.container.querySelector('section.criteria-commands')!;
      assert.ok(panel !== null, 'the warning shows');
      assert.equal(panel.querySelector('h3')?.textContent, "1 acceptance criterion needs a command the implementer can't execute");
      assert.equal(panel.querySelector('p.quiet')?.textContent, 'The run goes on without waiting for you, and reports it as not confirmed.');
      assert.equal(panel.querySelector('[data-unrunnable="1"]')?.textContent, `The scraper test passes against the local database. needs ${command}: No check or task runs it.`);
      assert.equal(panel.querySelector('[data-unrunnable="1"] code')?.textContent, command);
      // jsdom lays nothing out: the stylesheet's rule is what keeps the command's spaces on screen.
      const styles = readFileSync(join(__dirname, '..', '..', '..', 'webview', 'styles.css'), 'utf8');
      const code = /(^|\n)\.criteria-commands code\s*\{([^}]*)\}/.exec(styles);
      assert.equal(code !== null, true, 'styles.css has a rule for .criteria-commands code');
      assert.match(code![2], /white-space:\s*pre-wrap;/);
      assert.equal(panel.querySelector('.criteria-commands-warning')?.textContent, 'left out, as not word for word in the issue: "The scraper runs nightly."');


      view.criteria_commands = { checked: false, criteria: [], warning: 'the acceptance criteria were not checked for a command the implementer can\'t execute' };
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: { ...envelope, result: view } });
      assert.ok(m.container.querySelector('section.criteria-commands h3') === null, 'no criterion heading when none was found');
      assert.equal(
        m.container.querySelector('section.criteria-commands .criteria-commands-warning')?.textContent,
        "the acceptance criteria were not checked for a command the implementer can't execute",
      );
    });

    it("goes to the documents or the question with the main action, and the completed run's output", () => {
      for (const [state, panel] of [
        ['approval', '.gate-panel'],
        ['form', '.form-panel'],
      ]) {
        const { m, view } = showRun(state);
        // It opens there: the parked step's part shows at once.
        assert.ok(m.container.querySelector(`.this-step ${panel}`), `${state}: the parked step's part`);
        const other = view.graph.nodes.find((n) => n.id !== view.park!.step && !view.graph.nodes.some((c) => c.parent === n.id))!;
        pick(m, other.id);
        tab(m, 'Variables');
        assert.ok(m.container.querySelector(panel) === null, `${state}: elsewhere`);
        click(m.container.querySelector('.next-step .main-action')!);
        assert.ok(m.container.querySelector(`.this-step ${panel}`), `${state}: the main action goes back to it`);
        assert.deepEqual(actions(m), [], `${state}: nothing sent`);
      }
      const { m } = showRun('published');
      click(m.container.querySelector('.next-step .main-action')!);
      assert.equal(m.container.querySelector('[role="tab"][aria-selected="true"]')?.textContent, 'Output');
    });

    it('shows what a completed publication did: each issue with its link, the Project, what was set up, and what is yours (issue 190)', () => {
      const { m, view } = showRun('published');
      const p = view.publication!;
      assert.equal(m.container.querySelector('.next-step-headline')?.textContent, 'Done. 3 issues are published');
      assert.match(m.container.querySelector('.next-step-line')?.textContent ?? '', /Yours to do: #9 Verify release readiness for p\./);
      tab(m, 'Output');
      const rows = all(m, '.published-issues [data-item]');
      assert.deepEqual(
        rows.map((r) => [r.getAttribute('data-item'), r.querySelector('a')?.getAttribute('href'), r.querySelector('a')?.textContent, r.getAttribute('data-status')]),
        p.issues.map((i) => [i.item_id, i.url, `#${i.number}`, i.status]),
      );
      assert.match(rows[0].textContent ?? '', /Build the API.*Created/);
      assert.equal(m.container.querySelector('.publication-counts')?.textContent, '3 issues on GitHub: 2 created, 1 reused.');
      const project = m.container.querySelector('.publication-project')!;
      assert.equal(project.querySelector('a')?.getAttribute('href'), 'https://github.com/users/example/projects/3');
      assert.match(project.textContent ?? '', /Project 3 of example, with the Status Backlog\./);
      assert.deepEqual(
        all(m, '.publication-setup [data-where]').map((li) => li.textContent),
        ['example/sample Labels: release, feature.', 'example/sample-design Labels: docs. Milestones: Phase 1.', 'Project 3 of example Status options: Backlog.'],
      );
      assert.deepEqual(all(m, '.published-yours [data-item]').map((li) => li.getAttribute('data-item')), ['release-p']);
      assert.ok(m.container.querySelector('.missing-issues') === null, 'nothing is missing');
      assert.ok(m.container.querySelector('.run-output-empty') === null);
    });

    it('lists the issues a stopped publication still misses, and the documents an approval approved (issue 190)', () => {
      const m = mount();
      const envelope = fixture('status-published');
      const view = structuredClone(envelope.result as RunView);
      view.status = 'stopped';
      view.display_status = 'stopped';
      const release = view.publication!.issues.find((i) => i.item_id === 'release-p')!;
      Object.assign(release, { status: 'pending', url: undefined, number: undefined });
      view.publication!.reused = 0;
      view.publication!.pending = 1;
      view.approved = [{ path: 'docs/adr/ADR-001.md', role: 'adr_dir', changed: true }];
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: { ...envelope, result: view } });
      tab(m, 'Output');
      assert.deepEqual(all(m, '.published-issues [data-item]').map((li) => li.getAttribute('data-item')), ['api', 'design-review']);
      assert.deepEqual(all(m, '.missing-issues [data-item]').map((li) => li.getAttribute('data-item')), ['release-p']);
      assert.match(m.container.querySelector('.missing-issues')?.previousElementSibling?.textContent ?? '', /1 issue is not on GitHub\. Resume the run/);
      assert.match(m.container.querySelector('.missing-issues [data-item]')?.textContent ?? '', /release-p Verify release readiness for p Not published/);
      assert.deepEqual(all(m, '.approved-docs [data-path]').map((li) => li.textContent), ['docs/adr/ADR-001.md adr_dir Changed']);
      // Plan a new feature's direct path publishes one issue and places none (J2.4).
      // It runs no setup step either, so it says nothing about what was missing (review R3-1).
      Object.assign(view.publication!, { kind: 'feature-brief', project: undefined, placed: undefined, set_up: false, setup: [] });
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: { ...envelope, result: view } });
      assert.equal(m.container.querySelector('.publication-project')?.textContent, "None: this path doesn't place its issue in a Project.");
      assert.ok(m.container.querySelector('.publication-setup') === null, 'no setup on the direct path');
      assert.ok(!all(m, '.publication h3').some((h) => h.textContent === 'Set up on GitHub'), 'no Set up on GitHub heading on the direct path');
    });

    it('shows only what a run set up on GitHub when it drafted no issue, as onboarding (issue 190, review R1-1)', () => {
      const m = mount();
      const envelope = fixture('status-published');
      const view = structuredClone(envelope.result as RunView);
      view.workflow = 'onboard-project';
      view.publication = {
        drafted: false,
        set_up: true,
        issues: [],
        created: 0,
        reused: 0,
        failed: 0,
        pending: 0,
        setup: [{ where: 'example/sample', labels: ['release'], milestones: [], status_options: [] }],
        warnings: [],
      };
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: { ...envelope, result: view } });
      tab(m, 'Output');
      const section = m.container.querySelector('.publication')!;
      assert.equal(section.getAttribute('aria-label'), 'Set up on GitHub');
      assert.deepEqual(all(m, '.publication h3').map((h) => h.textContent), ['Set up on GitHub']);
      assert.deepEqual(all(m, '.publication-setup [data-where]').map((li) => li.textContent), ['example/sample Labels: release.']);
      assert.ok(m.container.querySelector('.publication-project') === null, 'no Project wording');
      assert.doesNotMatch(section.textContent ?? '', /issue/i);
    });

    it('says "no output yet" only while the run can still produce some (issue 190)', () => {
      for (const [state, text] of [
        ['running', 'The run has no output yet.'],
        ['failed', 'The run has no output yet.'],
        ['completed', 'This run produced no output.'],
        ['abandoned', 'This run produced no output.'],
      ]) {
        const { m, view } = showRun(state);
        assert.equal(view.has_output, false, state);
        tab(m, 'Output');
        assert.equal(m.container.querySelector('.run-output-empty')?.textContent, text, state);
        if (state === 'completed') {
          assert.ok(m.container.querySelector('.next-step .main-action') === null, 'a completed run with no output offers no Open output');
        }
      }
    });

    it('Go to current step opens This step on that step from any tab, and only while the run can go on (issue 190)', () => {
      for (const state of ['running', 'failed', 'stopped']) {
        const { m, view } = showRun(state);
        for (const from of ['Output', 'Variables', 'This step']) {
          pick(m, view.graph.nodes.find((n) => n.id !== view.step && !view.graph.nodes.some((c) => c.parent === n.id))!.id);
          tab(m, from);
          click(m.container.querySelector('button.go-current')!);
          assert.equal(m.container.querySelector('[role="tab"][aria-selected="true"]')?.textContent, 'This step', `${state} from ${from}`);
          assert.equal(m.container.querySelector('.this-step')?.getAttribute('data-node'), view.park?.step ?? view.step, `${state} from ${from}`);
        }
      }
      for (const state of ['completed', 'abandoned', 'published']) {
        const { m } = showRun(state);
        assert.ok(m.container.querySelector('button.go-current') === null, `${state}: no current step to go to`);
      }
    });

    it("opens Start a run prefilled from a completed onboarding's hand-off, and lists every next action in its output (J1b.8)", () => {
      const m = mount();
      const envelope = fixture('status-completed');
      const view = structuredClone(envelope.result as RunView);
      const next: NextAction[] = [
        { id: 'handoff', label: 'Develop issue #9', workflow: 'develop-issue', values: { issue: '9' }, why: 'The issue you chose.' },
        { id: 'doc-triage', label: 'Doc triage', workflow: 'doc-triage', values: {}, why: '1 stale document.' },
      ];
      view.has_output = true;
      view.next_actions = next;
      view.next_step = { headline: 'Done. Next: Develop issue #9', line: 'The issue you chose.', tone: 'done', main: { id: 'start', label: 'Develop issue #9', short: 'Start', workflow: 'develop-issue', values: { issue: '9' } } };
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: { ...envelope, result: view } });
      click(m.container.querySelector('.next-step .main-action')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: 'start', workflow: 'develop-issue', values: { issue: '9' } } });
      tab(m, 'Output');
      assert.deepEqual(
        all(m, '.next-actions [data-next]').map((li) => li.getAttribute('data-next')),
        next.map((a) => a.id),
      );
      click(m.container.querySelector('.next-actions [data-next="doc-triage"] button')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: 'start', workflow: 'doc-triage', values: {} } });
      assert.deepEqual(actions(m), [], 'nothing runs until the operator starts it');

      // Start a run fills the form with the hand-off's values, and starts nothing on its own.
      const start = show('start', 'home', { workflow: 'feature-intake', values: { goal: "Approve Bob's set" } });
      const goal = start.container.querySelector('.workflow-form[data-workflow="feature-intake"] [name="goal"]') as HTMLInputElement | null;
      assert.equal(goal?.value, "Approve Bob's set");
      assert.deepEqual(actions(start), []);
      // Doc triage, which ships, opens its form (J6.1); a hand-off to a
      // workflow this build doesn't ship says so.
      const triage = show('start', 'home', { workflow: 'doc-triage', values: {} });
      assert.equal(triage.container.querySelector('.workflow-form[data-workflow="doc-triage"]') !== null, true, 'Doc triage opens its form');
      assert.equal(triage.container.querySelector('.setup-problem') === null, true, 'with no setup problem');
      const missing = show('start', 'home', { workflow: 'release-notes', values: {} });
      assert.equal(missing.container.querySelector('.setup-problem')?.textContent?.includes('ships no release-notes workflow'), true);
    });

    it("saves a completed onboarding's uncommitted contracts with one confirmation, then leads to their pull request (issue 191)", () => {
      const m = mount();
      const envelope = fixture('status-completed');
      const view = structuredClone(envelope.result as RunView);
      const save = { argv: ['run', 'save-contracts'], params: { run: view.run_id } };
      view.has_output = true;
      view.next_actions = [
        { id: 'save', label: 'Save the contracts', workflow: 'save-contracts', values: { run: view.run_id }, why: 'Onboarding wrote 2 files, left uncommitted: docs/brief.md, docs/journeys.md.' },
        { id: 'handoff', label: 'Develop issue #9', workflow: 'develop-issue', values: { issue: '9' }, why: 'The issue you chose. It waits for the contracts to be saved: Save the contracts first.' },
      ];
      view.next_step = { headline: 'Done. Next: Save the contracts', line: 'Onboarding wrote 2 files.', tone: 'done', main: { id: 'save_contracts', label: 'Save the contracts', short: 'Save', ...save } };
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: { ...envelope, result: view } });
      click(m.container.querySelector('.next-step .main-action')!);
      assert.deepEqual(actions(m), [{ type: 'action', ...save }], 'the main button starts the save');
      tab(m, 'Output');
      assert.equal(m.container.querySelector('.next-actions [data-next="save"] .quiet')?.textContent?.includes('docs/brief.md, docs/journeys.md'), true, 'the files are listed');
      click(m.container.querySelector('.next-actions [data-next="save"] button')!);
      assert.deepEqual(actions(m), [{ type: 'action', ...save }, { type: 'action', ...save }], 'so does its button in the output');

      // Saved: the next action is the pull request, with no run to start.
      const url = 'https://github.com/o/r/pull/12';
      const merge = structuredClone(view);
      merge.next_actions = [{ id: 'save', label: "Merge the contracts' pull request", workflow: '', values: {}, why: 'Merge it.', url }, view.next_actions[1]];
      merge.next_step = { headline: "Done. Next: Merge the contracts' pull request", line: 'Merge it.', tone: 'done', main: { id: 'pull_request', label: "Merge the contracts' pull request", short: 'Pull request', url } };
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: { ...envelope, result: merge } });
      assert.equal(m.container.querySelector('.next-actions [data-next="save"] a')?.getAttribute('href'), url);
      // It links to a pull request that exists: it views it (issue 203).
      assert.equal(m.container.querySelector('.next-actions [data-next="save"] a')?.textContent, 'View pull request');
      assert.equal(m.container.querySelector('.next-actions [data-next="save"] button') === null, true, 'no run to start');
    });

    it("shows a milestone run's report and issues, and Approve and merge starts approve-contracts with the pull request (J3b)", () => {
      const m = mount();
      const envelope = fixture('status-completed');
      const view = structuredClone(envelope.result as RunView);
      view.workflow = 'deliver-milestone';
      view.has_output = true;
      view.milestone = {
        milestone: { number: 6, title: 'M6', url: '' },
        warnings: ['the Mac is on battery'],
        report: { at: '2026-12-25T00:00:00Z', issues: [{ issue: 3, title: 'Edit the journeys', result: 'contract_approval', why: 'it edits J3' }] },
        issues: [
          { issue: 3, title: 'Edit the journeys', state: 'waiting_approval', pr: { number: 7, url: 'https://github.com/o/r/pull/7' }, reason: 'it changes docs/journeys.md', next: 'Approve and merge' },
          { issue: 4, title: 'Fix the parser', state: 'set_aside', child: 'run-c4', reason: 'the child failed', patch: 'runs/run-c4/uncommitted.patch', next: 'fix it' },
        ],
      };
      view.next_actions = [{ id: 'approve_merge_7', label: 'Approve and merge', workflow: 'approve-contracts', values: { pr: '7' }, why: '#3 Edit the journeys: it changes docs/journeys.md', url: 'https://github.com/o/r/pull/7' }];
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: { ...envelope, result: view } });
      tab(m, 'Output');
      const text = (sel: string) => m.container.querySelector(sel)?.textContent ?? '';
      assert.equal(text('.milestone-warnings').includes('the Mac is on battery'), true, 'the warning shows');
      assert.equal(text('.milestone-report [data-issue="3"]').includes('Will need a contract approval'), true, 'the report says it in plain words');
      assert.equal(text('.milestone-issues [data-issue="3"]').includes('Waits for approval'), true);
      assert.equal(text('.milestone-issues [data-issue="4"]').includes('runs/run-c4/uncommitted.patch'), true, 'the saved changes show');
      click(m.container.querySelector('.milestone-issues [data-issue="4"] button')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: 'run', runId: 'run-c4' } });
      assert.equal(text('.next-actions [data-next="approve_merge_7"] button.approve-merge'), 'Approve and merge');
      click(m.container.querySelector('.next-actions [data-next="approve_merge_7"] button.approve-merge')!);
      assert.deepEqual(actions(m), [{ type: 'action', argv: ['run', 'approve-contracts'], params: { pr: '7' } }], 'it starts the review of #7');
    });

    it("shows a milestone run's round: its state, issues, documents with their parts to be filled in later, pull request, and the issues it merged changes for that weren't delivered (J3b.8, issue 276)", () => {
      const m = mount();
      const envelope = fixture('status-completed');
      const view = structuredClone(envelope.result as RunView);
      view.workflow = 'deliver-milestone';
      view.has_output = true;
      view.milestone = {
        milestone: { number: 8, title: 'M8', url: '' },
        warnings: [],
        issues: [{ issue: 258, title: 'Prove the cache', state: 'set_aside', child: 'run-c258', reason: 'the child failed', next: 'fix it' }],
        round: {
          needed: true,
          issues: [
            { issue: 258, title: 'Prove the cache', result: 'contract_approval', why: 'it needs ADR-023' },
            { issue: 259, title: 'Use the cache', result: 'unclear', why: 'no criteria' },
          ],
          approved: true,
          docs: [
            { path: 'docs/journeys.md', later: [] },
            { path: 'docs/adr/ADR-023-cache.md', later: ['results'] },
          ],
          pr: { number: 300, url: 'https://github.com/o/r/pull/300' },
          merged: true,
          undelivered: [{ issue: 258, title: 'Prove the cache', result: 'contract_approval', why: 'it needs ADR-023' }],
        },
      };
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: { ...envelope, result: view } });
      tab(m, 'Output');
      const text = (sel: string) => m.container.querySelector(sel)?.textContent ?? '';
      assert.equal(text('.milestone-round-state .pill'), 'Approved and merged');
      assert.equal(m.container.querySelector('.milestone-round-state a')?.getAttribute('href'), 'https://github.com/o/r/pull/300', 'its pull request');
      assert.deepEqual(
        all(m, '.milestone-round [data-issue]').map((li) => [li.getAttribute('data-issue'), li.querySelector('.pill')?.textContent]),
        [
          ['258', 'Will need a contract approval'],
          ['259', 'Unclear'],
        ],
        'each issue of the round, with what the report says of it',
      );
      assert.equal(text('.milestone-round-docs [data-path="docs/adr/ADR-023-cache.md"]').includes('To be filled in later: results'), true, 'the marked part shows');
      assert.equal(text('.milestone-round-docs [data-path="docs/journeys.md"]').includes('filled in later'), false, 'a document with none says nothing of it');
      assert.equal(text('.milestone-round-undelivered').includes('#258, which was not delivered'), true, 'the undelivered issue is named');
    });

    it("shows the round's lists and each contract edit merged without a separate approval (J3b.8, issue 288)", () => {
      const m = mount();
      const envelope = fixture('status-completed');
      const view = structuredClone(envelope.result as RunView);
      view.workflow = 'deliver-milestone';
      view.has_output = true;
      view.milestone = {
        milestone: { number: 9, title: 'M9', url: '' },
        warnings: [],
        issues: [
          { issue: 248, title: 'Describe the cache', state: 'merged', pr: { number: 280, url: 'https://github.com/o/r/pull/280' }, described: ['docs/architecture.md'] },
          { issue: 249, title: 'Fill in the proof', state: 'merged', pr: { number: 281, url: 'https://github.com/o/r/pull/281' }, filled: ['docs/adr/ADR-024-runtime.md'] },
          { issue: 250, title: 'Still open', state: 'ready', pr: { number: 282, url: 'https://github.com/o/r/pull/282' }, described: ['docs/architecture.md'] },
        ],
        round: {
          needed: true,
          issues: [
            { issue: 248, title: 'Describe the cache', result: 'ready', why: 'clear' },
            { issue: 258, title: 'Run on Lima', result: 'contract_approval', why: 'it needs Lima' },
          ],
          no_change: [248],
          by_hand: [
            { issue: 258, kind: 'install', what: 'Install Lima 1.0.', answer: 'done' },
            { issue: 258, kind: 'proof', what: "Run ADR-024's proof on a real Mac.", answer: 'not_yet' },
          ],
          approved: true,
          docs: [{ path: 'docs/architecture.md', later: [] }],
          pr: { number: 300, url: 'https://github.com/o/r/pull/300' },
          merged: true,
          undelivered: [],
        },
      };
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: { ...envelope, result: view } });
      tab(m, 'Output');
      const text = (sel: string) => m.container.querySelector(sel)?.textContent ?? '';
      assert.equal(text('.milestone-round [data-issue="248"] .no-change'), 'Needs no contract change', 'an issue that needs none says so');
      assert.equal(m.container.querySelector('.milestone-round [data-issue="258"] .no-change') === null, true, 'one that needs a change says nothing of it');
      assert.deepEqual(
        all(m, '.milestone-round-by-hand [data-issue]').map((li) => [li.getAttribute('data-issue'), li.getAttribute('data-answer'), li.textContent?.includes('Not done yet') ?? false]),
        [
          ['258', 'done', false],
          ['258', 'not_yet', true],
        ],
        'each install or proof by hand, with its answer',
      );
      assert.equal(text('.milestone-issues [data-issue="248"] .merged-edit[data-path="docs/architecture.md"]').includes('only adds lines that describe the issue, under ADR-027'), true, 'a described edit is listed');
      assert.equal(text('.milestone-issues [data-issue="249"] .merged-edit[data-path="docs/adr/ADR-024-runtime.md"]').includes('only fills in what the round marked'), true, 'a fill is listed');
      assert.equal(m.container.querySelector('.milestone-issues [data-issue="250"] .merged-edit') === null, true, 'nothing is listed for a pull request not merged');
    });

    it("shows a milestone run's release-candidate branch and its promotion, and Promote RC to main starts it (J3b.10, J3b.11, issue 324)", () => {
      const m = mount();
      const envelope = fixture('status-completed');
      const view = structuredClone(envelope.result as RunView);
      view.workflow = 'deliver-milestone';
      view.has_output = true;
      const rc = { branch: 'RC/stage-10', base: 'main', compare: 'https://github.com/o/r/compare/main...RC/stage-10' };
      view.milestone = {
        milestone: { number: 10, title: 'Stage 10', url: '' },
        warnings: [],
        issues: [{ issue: 324, title: 'Stage milestones', state: 'merged', pr: { number: 340, url: 'https://github.com/o/r/pull/340' } }],
        rc,
      };
      view.next_actions = [{ id: 'promote_rc', label: 'Promote RC to main', workflow: 'promote-milestone', values: { run: view.run_id }, why: 'opens the pull request' }];
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: { ...envelope, result: view } });
      tab(m, 'Output');
      const text = (sel: string) => m.container.querySelector(sel)?.textContent ?? '';
      assert.equal(text('.milestone-rc code'), 'RC/stage-10', 'the branch shows');
      assert.equal(m.container.querySelector('.milestone-rc a')?.getAttribute('href'), rc.compare, 'its compare link');
      assert.equal(text('.milestone-rc .pill'), 'Not promoted to main yet');
      click(m.container.querySelector('.next-actions [data-next="promote_rc"] button.promote-rc')!);
      assert.deepEqual(actions(m), [{ type: 'action', argv: ['run', 'promote-milestone'], params: { run: view.run_id } }], 'it starts the promotion of this run');

      // Merged at other revisions than the ones the run showed: it waits for the operator's check.
      const moved = structuredClone(view);
      moved.milestone!.promotion = { run: 'run-p1', pr: { number: 350, url: 'https://github.com/o/r/pull/350' }, state: 'open', moved: 'c'.repeat(40) };
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: { ...envelope, result: moved } });
      assert.equal(text('.milestone-rc .pill'), 'Merged at other revisions: check, then resume');

      // Once merged: the issues it closed, left open and left out.
      const promoted = structuredClone(view);
      promoted.next_actions = [];
      promoted.milestone!.promotion = {
        run: 'run-p1',
        pr: { number: 350, url: 'https://github.com/o/r/pull/350' },
        state: 'merged',
        closed: [324],
        left_open: [{ issue: 325, title: '', reason: 'criteria not confirmed' }],
        left_out: [{ issue: 326, title: 'Findings', reason: 'set aside' }],
      };
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: { ...envelope, result: promoted } });
      assert.equal(text('.milestone-rc .pill'), 'Promoted to main');
      assert.equal(m.container.querySelectorAll('.milestone-rc a')[1]?.getAttribute('href'), 'https://github.com/o/r/pull/350', 'its pull request');
      assert.equal(text('.milestone-rc-closed'), 'Closed: #324');
      assert.deepEqual(
        all(m, '.milestone-rc-left').map((p) => [p.getAttribute('data-issue'), p.getAttribute('data-kind')]),
        [
          ['325', 'open'],
          ['326', 'out'],
        ],
        'each issue left open or out, with why',
      );
    });

    it('says why a milestone run has no round (J3b.8)', () => {
      const m = mount();
      const envelope = fixture('status-completed');
      const view = structuredClone(envelope.result as RunView);
      view.workflow = 'deliver-milestone';
      view.has_output = true;
      view.milestone = {
        milestone: { number: 8, title: 'M8', url: '' },
        warnings: [],
        issues: [],
        round: { needed: false, why: 'no open issue of the milestone is one the run may deliver', issues: [], approved: false, docs: [], merged: false, undelivered: [] },
      };
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: { ...envelope, result: view } });
      tab(m, 'Output');
      assert.equal(m.container.querySelector('.milestone-round-none')?.textContent, 'None: no open issue of the milestone is one the run may deliver');
      assert.equal(m.container.querySelector('.milestone-round-state') === null, true, 'no state, as there is no round');
    });

    it('shows what a completed milestone run delivered: its counts, each issue with its pull request and result, and each issue that waits (issue 203)', () => {
      const m = mount();
      const envelope = fixture('status-milestone');
      const view = envelope.result as RunView;
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope });
      const text = (sel: string) => m.container.querySelector(sel)?.textContent ?? '';
      assert.equal(text('.next-step-headline'), 'Done. 3 issues delivered, 3 merged', "Go's counts head the bar");
      tab(m, 'Output');
      assert.deepEqual(
        all(m, '.milestone-issues [data-issue]').map((li) => [li.getAttribute('data-issue'), li.getAttribute('data-state'), li.querySelector('a')?.textContent, li.querySelector('a')?.getAttribute('href')]),
        [
          ['4', 'merged', 'Pull request #8', 'https://github.com/example/sample/pull/8'],
          ['6', 'merged', 'Pull request #9', 'https://github.com/example/sample/pull/9'],
          ['7', 'merged', 'Pull request #10', 'https://github.com/example/sample/pull/10'],
        ],
      );
      assert.equal(text('.milestone-issues [data-issue="4"] .pill'), 'Merged');
      assert.deepEqual(all(m, '.milestone-waiting [data-issue]').map((li) => li.getAttribute('data-issue')), ['11'], 'only the issue the run never picked waits');
      assert.equal(text('.milestone-waiting [data-issue="11"]').includes('label release'), true, 'with why');
    });

    it("lists a completed onboarding's contracts, and opens their setup where they are (#182)", () => {
      const m = mount();
      const envelope = fixture('status-completed');
      const view = structuredClone(envelope.result as RunView);
      view.has_output = true;
      view.contracts = [
        { role: 'brief', path: 'docs/brief.md', state: 'not_approved', drafted: true, project: 'design' },
        { role: 'architecture', path: 'docs/architecture.md', state: 'approved', project: 'design' },
        { role: 'user_journey', path: 'docs/journeys.md', state: 'unknown', missing: true, project: 'design' },
      ];
      view.next_actions = [
        { id: 'contracts', label: 'Set up contracts in design', workflow: 'onboard-project', values: {}, why: '1 contract document is missing.', project: 'design', worktree: '/w/design' },
        { id: 'review', label: 'Review and approve the contracts', workflow: 'approve-contracts', values: { documents: 'docs/brief.md' }, why: '1 needs approval.' },
      ];
      view.next_step = { headline: 'Done. Next: Set up contracts in design', line: '1 contract document is missing.', tone: 'done', main: { id: 'start', label: 'Set up contracts in design', short: 'Start', workflow: 'onboard-project', values: {}, project: 'design', worktree: '/w/design' } };
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: { ...envelope, result: view } });
      click(m.container.querySelector('.next-step .main-action')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'open-project', worktree: '/w/design' });
      tab(m, 'Output');
      assert.deepEqual(
        all(m, '.run-contracts [data-path]').map((li) => `${li.getAttribute('data-path')} ${li.getAttribute('data-state')} ${li.querySelector('.pill')?.textContent}`),
        ['docs/brief.md not_approved Drafted, not approved', 'docs/architecture.md approved Approved', 'docs/journeys.md missing Missing'],
      );
      click(m.container.querySelector('.next-actions [data-next="contracts"] button')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'open-project', worktree: '/w/design' });
      click(m.container.querySelector('.next-actions [data-next="review"] button')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: 'contracts' } });
      assert.deepEqual(actions(m), [], 'nothing runs until the operator starts it');
    });

    it('opens the project that holds the contracts on Start a run with the goal, for a design planned there (issue 182)', () => {
      const m = mount();
      const envelope = fixture('status-blocked');
      const view = structuredClone(envelope.result as RunView);
      const goal = "Let operators export the summary, as JSON";
      const start = { screen: 'start', workflow: 'feature-intake', values: { goal } };
      view.next_step = { ...view.next_step, main: { id: 'start', label: 'Plan it in design', short: 'Start', workflow: 'feature-intake', values: { goal }, project: 'design', worktree: '/w/design' } };
      view.has_output = true;
      view.next_actions = [
        { id: 'contracts', label: 'Plan it in design', workflow: 'feature-intake', values: { goal }, why: 'The contracts of demo are in design.', project: 'design', worktree: '/w/design' },
        { id: 'setup', label: 'Set up contracts in design', workflow: 'onboard-project', values: {}, why: 'They are missing.', project: 'design', worktree: '/w/design' },
      ];
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: { ...envelope, result: view } });
      click(m.container.querySelector('.next-step .main-action')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'open-project', worktree: '/w/design', start });
      tab(m, 'Output');
      click(m.container.querySelector('.next-actions [data-next="contracts"] button')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'open-project', worktree: '/w/design', start });
      // Only Feature intake's goal is carried: another workflow opens the project alone.
      click(m.container.querySelector('.next-actions [data-next="setup"] button')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'open-project', worktree: '/w/design' });
      assert.deepEqual(actions(m), [], 'nothing runs until the operator starts it');

      // A review of documents there, for this run, opens that project's Contracts screen (R4-1).
      const blocked = structuredClone(view);
      blocked.next_step = { ...view.next_step, main: { id: 'start', label: 'Review and approve 1 document in design', short: 'Approve', workflow: 'approve-contracts', values: { for: view.run_id }, project: 'design', worktree: '/w/design' } };
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: { ...envelope, result: blocked } });
      click(m.container.querySelector('.next-step .main-action')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'open-project', worktree: '/w/design', start: { screen: 'contracts', for: view.run_id } });
      assert.deepEqual(actions(m), [], 'no approve-contracts run of this project');
    });

    it('lists the gate\'s documents, opens each in the editor, and approves exactly the version shown, with no Reject', () => {
      const { m, view } = showRun('approval');
      const panel = m.container.querySelector('.this-step .gate-panel')!;
      assert.equal(panel.querySelector('h3')?.textContent, 'Approve the contracts');
      // Changed and new documents are the contract; unchanged ones are for reference.
      const docs = (kind: string) =>
        [...panel.querySelectorAll(`h4`)]
          .find((h) => h.textContent === kind)
          ?.nextElementSibling?.querySelectorAll('[data-doc]');
      assert.deepEqual([...(docs('Contract documents') ?? [])].map((d) => `${d.getAttribute('data-doc')} ${d.getAttribute('data-change')}`), [
        'docs/architecture.md changed',
        'docs/adr/ADR-001-new.md new',
      ]);
      assert.deepEqual([...(docs('For reference') ?? [])].map((d) => d.getAttribute('data-doc')), ['docs/journeys.md']);
      // #192: the journeys document has its open questions and what no journey covers beside it.
      const journeysRow = panel.querySelector('[data-doc="docs/journeys.md"]')!;
      assert.deepEqual([...journeysRow.querySelectorAll('.doc-not-covered li')].map((l) => l.textContent), ['billing']);
      assert.deepEqual([...journeysRow.querySelectorAll('.doc-open-questions li')].map((l) => l.textContent), ['Who reviews the docs?']);
      // The lists' titles are h4, which the stylesheet sets to the label token: no text under 12px (ADR-017).
      assert.deepEqual([...journeysRow.querySelectorAll('.doc-pending h4')].map((h) => h.textContent), ['Not covered by any journey', 'Open questions']);
      assert.ok(panel.querySelector('[data-doc="docs/architecture.md"] .doc-pending') === null, 'another document lists none');
      for (const d of view.gate!.documents) {
        const open = panel.querySelector(`[data-doc="${d.path}"] button.open-doc`)!;
        assert.equal(open.textContent, d.open === 'diff' ? 'Open diff' : 'Open');
        click(open);
        assert.deepEqual(m.posted[m.posted.length - 1], { type: 'open-doc', runId: view.run_id, path: d.path });
      }
      assert.match(panel.querySelector('.gate-diff')?.textContent ?? '', /\+v2/);
      assert.equal(panel.querySelector('.gate-footer')?.textContent, view.gate!.footer);
      const labels = all(m, 'button').map((b) => b.textContent ?? '');
      assert.ok(!labels.some((l) => /reject/i.test(l)), `the screen offers ${labels}`);
      click(panel.querySelector('[data-action="approve"]')!);
      assert.equal(panel.querySelector('[data-action="approve"]')?.textContent, 'Approve this version');
      const sent = actions(m);
      assert.deepEqual(sent, [{ type: 'action', argv: view.gate!.approve!.argv }]);
      assert.deepEqual(spawned(sent[0]), ['approve', 'run-approval', `--sha256=${'a'.repeat(64)}`, '--json']);
    });

    it("opens a changed gate document whose base Go can't read as a file, saying why", () => {
      const envelope = fixture('status-approval');
      const view = envelope.result as RunView;
      const note = "Its version before this run can't be read, so this opens the current text, not a diff.";
      view.gate!.documents = view.gate!.documents.map((d) => (d.change === 'changed' ? { ...d, open: 'file', base: undefined, note } : d));
      const m = mount();
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope });
      const row = m.container.querySelector('[data-doc="docs/architecture.md"]')!;
      assert.equal(row.getAttribute('data-change'), 'changed');
      assert.equal(row.querySelector('.doc-note')?.textContent, note);
      assert.equal(row.querySelector('button.open-doc')?.textContent, 'Open');
    });

    it("names a pull request's gate, the commits added since the head readiness approved, and the documents it deletes, and opens nothing it can't read (J3b.7)", () => {
      const envelope = fixture('status-approval');
      const view = envelope.result as RunView;
      const note = "Its text as the merge would leave it can't be read, or is too long to show: read it in the version you approve, below.";
      view.gate!.documents = view.gate!.documents.map((d) => (d.path === 'docs/journeys.md' ? { ...d, file: '', open: 'none', note } : d));
      view.gate!.pr = {
        number: 7,
        url: 'https://github.com/o/r/pull/7',
        head: 'b'.repeat(40),
        ready_head: 'a'.repeat(40),
        since: ['bbbbbbb Edit the journeys again'],
        deleted: ['docs/old.md'],
      };
      const m = mount();
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope });
      const pr = m.container.querySelector('.gate-panel .gate-pr')!;
      assert.equal(pr.querySelector('a')?.getAttribute('href'), 'https://github.com/o/r/pull/7');
      assert.match(pr.textContent ?? '', new RegExp(`Pull request #7, at head ${'b'.repeat(40)}`));
      assert.match(pr.querySelector('.gate-pr-since')?.textContent ?? '', new RegExp(`isn't the one its readiness approved, ${'a'.repeat(40)}`));
      assert.deepEqual([...pr.querySelectorAll('.gate-pr-since li')].map((l) => l.textContent), ['bbbbbbb Edit the journeys again']);
      assert.deepEqual([...pr.querySelectorAll('.gate-deleted [data-doc]')].map((d) => `${d.getAttribute('data-doc')} ${d.getAttribute('data-change')}`), ['docs/old.md deleted']);
      const row = m.container.querySelector('.gate-docs [data-doc="docs/journeys.md"]')!;
      assert.equal(row.querySelector('.doc-note')?.textContent, note);
      assert.equal(row.querySelector('button.open-doc') === null, true, 'a document whose text it can\'t read has no Open');
      // The head readiness approved: nothing about commits added since.
      view.gate!.pr = { ...view.gate!.pr, ready_head: 'b'.repeat(40), since: undefined };
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope });
      assert.equal(m.container.querySelector('.gate-pr-since') === null, true, 'no line about another head');
    });

    it('shows, above the documents, what the changes mean for you, each change leading with its issue, and the new one after a redraft (J3b.8, issue 321)', () => {
      const envelope = fixture('status-approval');
      const view = envelope.result as RunView;
      const m = mount();
      // A run that saved no explanation: the documents as before.
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope });
      assert.equal(m.container.querySelector('.gate-explanation') === null, true, 'no explanation without one');
      assert.equal(m.container.querySelectorAll('.gate-panel .gate-docs [data-doc]').length, view.gate!.documents.length);

      // Two issues on one journey, a new step and a changed one, and a change to the contract alone.
      view.gate!.explanation_line = 'What changes for you, issue by issue. The documents below say it exactly, and you approve them.';
      view.gate!.explanation = [
        {
          issue: 289, title: 'See which runs need the operator', url: 'https://github.com/o/r/issues/289', journey: 'J5 — See and steer runs',
          step: 'J5.7 — See which runs need the operator', change: 'changed', today: 'Waiting for you lists runs that need the operator to act.',
          today_source: 'verified', after: 'A completed run with unconfirmed criteria also appears there, with Record outcomes as its action.',
          why: 'The operator finds the checks that still need a decision after delivery finishes.',
        },
        {
          issue: 288, title: 'Restart a VM', url: 'https://github.com/o/r/issues/288', journey: 'J5 — See and steer runs',
          step: 'J5.11 (new), after J5.10 — Restart the VM', change: 'added', today: 'There is no such step.',
          today_source: 'contract', after: 'Restart the VM on the run, and the run goes on.', why: 'The issue asks for a way back from a stopped VM.',
        },
        {
          issue: 290, journey: 'J5 — See and steer runs', step: '', change: 'contract_only', today: 'Nothing says who stops the VM.',
          today_source: 'not_established', after: 'Only the run that owns the VM stops it.', why: "Two runs can't stop each other's VM.",
        },
      ];
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope });
      const panel = m.container.querySelector('.gate-panel')!;
      const explanation = panel.querySelector('.gate-explanation')!;
      assert.equal(explanation === null, false, 'the explanation shows');
      const firstDocs = panel.querySelector('.gate-docs')!;
      // 4 is DOCUMENT_POSITION_FOLLOWING: the documents come after the explanation.
      assert.equal((explanation.compareDocumentPosition(firstDocs) & 4) === 4, true, 'the explanation is above the documents');
      assert.equal(explanation.querySelector('.explained-line')?.textContent, view.gate!.explanation_line);
      const entries = [...explanation.querySelectorAll('.explained')];
      assert.deepEqual(entries.map((e) => `${e.getAttribute('data-issue')} ${e.getAttribute('data-change')}`), ['289 changed', '288 added', '290 contract_only']);
      assert.deepEqual(entries.map((e) => e.querySelector('h4')?.textContent), ['#289 · See which runs need the operator', '#288 · Restart a VM', '#290']);
      assert.deepEqual(entries.map((e) => e.querySelector('h4 a')?.getAttribute('href') ?? 'no link'), ['https://github.com/o/r/issues/289', 'https://github.com/o/r/issues/288', 'no link']);
      assert.deepEqual(entries.map((e) => e.querySelector('.explained-where')?.textContent), [
        'J5 — See and steer runs · J5.7 — See which runs need the operator · Changed step',
        'J5 — See and steer runs · J5.11 (new), after J5.10 — Restart the VM · New step',
        'J5 — See and steer runs · Contract only: no direct change for you',
      ]);
      assert.deepEqual([...entries[0].querySelectorAll('dt')].map((d) => d.textContent), ['Today', 'After delivery', 'Why']);
      assert.equal(entries[0].querySelector('.explained-today')?.textContent, 'Waiting for you lists runs that need the operator to act.');
      assert.equal(entries[0].querySelector('.explained-after')?.textContent, 'A completed run with unconfirmed criteria also appears there, with Record outcomes as its action.');
      assert.equal(entries[0].querySelector('.explained-why')?.textContent, 'The operator finds the checks that still need a decision after delivery finishes.');
      assert.deepEqual(entries.map((e) => e.querySelector('.explained-source')?.textContent ?? 'checked'), [
        'checked',
        "From the current contract: what is built wasn't checked.",
        "What happens today couldn't be established.",
      ]);
      // The documents, their diff and Approve stay as they were.
      assert.equal(panel.querySelectorAll('.gate-docs [data-doc]').length, view.gate!.documents.length);
      assert.equal(panel.querySelector('[data-action="approve"]') === null, false, 'Approve is still there');

      // A redraft, or the review reopened: the explanation of the revision on screen.
      view.gate!.explanation = [{ ...view.gate!.explanation![0], after: 'It also appears there once its criteria are recorded.' }];
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope });
      const after = [...m.container.querySelectorAll('.gate-explanation .explained-after')].map((d) => d.textContent);
      assert.deepEqual(after, ['It also appears there once its criteria are recorded.']);
    });

    it('answers a question with the option picked, or goes back or skips it', () => {
      const { m } = showRun('form');
      const panel = () => m.container.querySelector('.this-step .form-panel')!;
      assert.equal(panel().querySelector('.form-question')?.textContent, 'Who uses it?');
      assert.deepEqual(all(m, '.form-open li').map((l) => l.textContent), ['billing?']);
      const button = (reply: string) => panel().querySelector(`[data-reply="${reply}"]`) as HTMLButtonElement;
      assert.ok(button('answer').disabled, 'Answer waits for an answer');
      click(panel().querySelector('input[value="operators"]')!);
      click(button('answer'));
      const sent = actions(m);
      assert.deepEqual(sent, [{ type: 'action', argv: ['answer', 'run-form'], params: { answer: '{"action":"answer","text":"operators"}' } }]);
      assert.deepEqual(spawned(sent[0]), ['answer', 'run-form', '--json', '--', '{"action":"answer","text":"operators"}']);
      deliver({ type: 'result', envelope: { v: 1, result: {} }, id: lastActionId(m) });
      for (const reply of ['back', 'skip']) {
        click(button(reply));
        const last = actions(m).pop()!;
        assert.deepEqual(spawned(last), ['answer', 'run-form', '--json', '--', `{"action":"${reply}"}`]);
        deliver({ type: 'result', envelope: { v: 1, result: {} }, id: lastActionId(m) });
      }
    });

    // ADR-019: an interactive step's questions show in the box, each with its
    // options, their descriptions and a free answer; a table in a question
    // stays a table, in a region that scrolls on its own; an earlier answer
    // can be changed; and the proposal to finish is accepted or sent back with
    // a change. Asserts compare booleans and strings, never elements.
    it("answers an interactive step's questions in the box, and accepts or changes its proposal to finish", () => {
      const { m } = showRun('step-question');
      const panel = () => m.container.querySelector('.this-step .ask-panel[data-ask="questions"]')!;
      assert.ok(m.container.querySelector('.this-step .form-panel') === null, 'the box, not the form.ask panel');
      assert.deepEqual(all(m, '.ask-question legend').map((l) => l.textContent), ['Journeys', 'Parts']);
      const table = panel().querySelector('.ask-table');
      assert.equal(table?.getAttribute('role'), 'region');
      assert.equal(table?.getAttribute('tabindex'), '0');
      // The question's only table, after a paragraph, is its table 1.
      assert.equal(table?.getAttribute('aria-label'), 'Journeys: table 1');
      assert.deepEqual(all(m, '.ask-table th').map((c) => c.textContent), ['Journey', 'Status']);
      const both = panel().querySelector('input[value="Both"]') as HTMLInputElement;
      const describedBy = both.getAttribute('aria-describedby') ?? '';
      assert.equal(m.container.querySelector(`[id="${describedBy}"]`)?.textContent, 'Keep J1 and J2');
      const button = (reply: string) => panel().querySelector(`[data-reply="${reply}"]`) as HTMLButtonElement;
      assert.equal(button('answer').disabled, true, 'Answer waits for every question');
      click(both);
      assert.equal(button('answer').disabled, true, 'one question still has no answer');
      const parts = panel().querySelector('fieldset[data-question="Which parts change?"]')!;
      assert.equal((parts.querySelector('input[value="API"]') as HTMLInputElement).type, 'checkbox');
      click(parts.querySelector('input[value="API"]')!);
      typeText(parts.querySelector('textarea') as HTMLTextAreaElement, 'the docs');
      // Go back: change the answer given to an earlier question.
      click(panel().querySelector('[data-change="Who uses it?"]')!);
      typeText(panel().querySelector('[data-earlier="Who uses it?"] textarea') as HTMLTextAreaElement, 'Auditors');
      assert.equal(button('answer').disabled, false);
      click(button('answer'));
      const sent = actions(m);
      assert.equal(sent.length, 1);
      assert.deepEqual(JSON.parse(sent[0].params!.answer), {
        action: 'answer',
        answers: { 'Which journeys stay?\n\n| Journey | Status |\n|---|---|\n| J1 | built |\n| J2 | planned |': 'Both', 'Which parts change?': 'API, the docs' },
        revised: { 'Who uses it?': 'Auditors' },
      });
      assert.deepEqual(spawned(sent[0]).slice(0, 4), ['answer', 'run-step-question', '--json', '--']);

      const finish = showRun('step-finish');
      const f = () => finish.m.container.querySelector('.this-step .ask-panel[data-ask="finish"]')!;
      assert.equal(f().textContent?.includes('I wrote the assessment in docs/assessment.md.'), true, 'the summary shows');
      assert.equal(f().textContent?.includes('not an approval'), true, 'accepting says it is no approval');
      const fb = (reply: string) => f().querySelector(`[data-reply="${reply}"]`) as HTMLButtonElement;
      assert.equal(fb('change').disabled, true, 'a change needs its text');
      typeText(f().querySelector('#ask-change') as HTMLTextAreaElement, 'Name the risks.');
      click(fb('change'));
      assert.deepEqual(JSON.parse(actions(finish.m)[0].params!.answer), { action: 'change', text: 'Name the risks.' });
      deliver({ type: 'result', envelope: { v: 1, result: {} }, id: lastActionId(finish.m) });
      // A changed earlier answer reaches the agent only with a change: Accept waits.
      click(f().querySelector('[data-change="Who uses it?"]')!);
      typeText(f().querySelector('[data-earlier="Who uses it?"] textarea') as HTMLTextAreaElement, 'Auditors');
      assert.equal(fb('accept').disabled, true, 'accept would drop the new answer');
      click(f().querySelector('[data-earlier="Who uses it?"] button')!);
      assert.equal(fb('accept').disabled, false);
      click(fb('accept'));
      assert.deepEqual(JSON.parse(actions(finish.m).pop()!.params!.answer), { action: 'accept' });
    });

    it('resumes on another role, provider, model or account with only the values given, from More actions', () => {
      const { m } = showRun('stopped');
      assert.ok(m.container.querySelector('.resume-with') === null, 'closed until asked for');
      more(m);
      click(m.container.querySelector('.run-header [data-action="resume-with"]')!);
      assert.ok(m.container.querySelector('.run-header .menu') === null, 'the menu closes');
      const form = m.container.querySelector('.run-header .resume-with form')!;
      choose(form.querySelector('select[name="role"]') as HTMLSelectElement, 'reviewer');
      type(form.querySelector('input[name="model"]') as HTMLInputElement, 'opus');
      submit(form);
      const sent = actions(m);
      assert.deepEqual(sent, [{ type: 'action', argv: ['resume', 'run-stopped'], params: { role: 'reviewer', model: 'opus' } }]);
      assert.deepEqual(spawned(sent[0]), ['resume', 'run-stopped', '--role=reviewer', '--model=opus', '--json']);
      assert.ok(m.container.querySelector('.resume-with') === null, 'it closes once sent');
      const terminal = showRun('terminal');
      more(terminal.m);
      assert.ok(terminal.m.container.querySelector('[data-action="resume-with"]') === null, 'an interactive step takes no change');
    });

    it('becomes one column below 600px, with Steps as a tab and the short main action', () => {
      width(480);
      const { m, view } = showRun('approval');
      assert.ok(m.container.querySelector('main.narrow'));
      assert.deepEqual(all(m, '[role="tab"]').map((t) => t.textContent), ['Steps', 'This step', 'Output', 'Variables']);
      assert.ok(m.container.querySelector('.steps-side') === null);
      assert.equal(m.container.querySelector('.next-step .main-action')?.textContent, view.next_step.main!.short);
      tab(m, 'Steps');
      assert.equal(all(m, '.step').length, view.graph.nodes.length);
      // A pick goes to This step.
      pick(m, view.graph.nodes[0].id);
      assert.equal(m.container.querySelector('[role="tab"][aria-selected="true"]')?.textContent, 'This step');
    });
  });

  // Issue 198: the checks a setup run found, and Add a check, drawn from
  // what Go gives. The view models here are recorded ones with Go's checks
  // park or Add a check put in. Asserts compare strings and booleans, never
  // elements.
  describe('Checks', () => {
    const unit = { id: 'unit', command: "go test ./... && echo 'ok'", timeout_s: 600, required: true, network: false, source: 'README.md:3' };
    const addCheck = (forRun?: string): MainAction => ({
      id: 'add_check',
      label: 'Add a check',
      short: 'Add check',
      argv: ['profile', 'add-check'],
      params: forRun ? { for: forRun } : ({} as Record<string, string>),
      check: { ...unit, timeout_s: 120 },
    });

    /** Shows the recorded run in state, with change made to its view model. */
    function showChanged(state: string, change: (v: RunView) => void): Mounted {
      const m = mount();
      const envelope = fixture(`status-${state}`);
      const view = envelope.result as RunView;
      change(view);
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope });
      return m;
    }

    /** Sets a check field of the form in where, the n-th check's. */
    function field(m: Mounted, where: string, n: number, name: string): HTMLInputElement {
      return m.container.querySelector(`${where} [data-check="${n}"] [name="${name}"]`) as HTMLInputElement;
    }

    it('shows the checks a setup run found, each changed, removed or added, and confirms them with one answer', () => {
      const m = showChanged('form', (v) => {
        v.park!.step = 'checks';
        v.park!.data = {
          kind: 'checks',
          step: 'checks',
          source: 'the assessment',
          candidates: [unit, { id: 'lint', command: 'make lint', timeout_s: 120, required: false, network: false, source: 'Makefile:7' }],
          problems: ['candidate 3 has no command: ProdCaptain left it out'],
        };
      });
      const where = '.this-step .checks-panel';
      assert.ok(m.container.querySelector(where) !== null, 'the checks panel');
      assert.ok(m.container.querySelector('.this-step .form-panel:not(.checks-panel)') === null, 'no question panel');
      assert.equal(field(m, where, 0, 'check-command').value, "go test ./... && echo 'ok'");
      assert.deepEqual(all(m, `${where} .check-source`).map((s) => s.textContent), ['Found in README.md:3', 'Found in Makefile:7']);
      assert.deepEqual(all(m, `${where} .checks-problems li`).map((l) => l.textContent), ['candidate 3 has no command: ProdCaptain left it out']);
      assert.equal(actions(m).length, 0, 'nothing is sent before Confirm');
      // The lint is refused, the test's timeout raised, one more added.
      click(m.container.querySelector(`${where} [data-check="1"] .check-remove`)!);
      type(field(m, where, 0, 'check-timeout'), '900');
      click(m.container.querySelector(`${where} button.add-check`)!);
      type(field(m, where, 1, 'check-id'), 'e2e');
      type(field(m, where, 1, 'check-command'), 'make e2e');
      click(field(m, where, 1, 'check-required'));
      click(field(m, where, 1, 'check-network'));
      click(m.container.querySelector(`${where} [data-reply="confirm"]`)!);
      const sent = actions(m);
      assert.equal(sent.length, 1);
      const argv = spawned(sent[0]);
      assert.deepEqual(argv.slice(0, 4), ['answer', 'run-form', '--json', '--']);
      assert.deepEqual(JSON.parse(argv[4]), {
        action: 'confirm',
        checks: [
          { id: 'unit', command: "go test ./... && echo 'ok'", timeout_s: 900, required: true, network: false },
          { id: 'e2e', command: 'make e2e', timeout_s: 600, required: false, network: true },
        ],
      });
    });

    // Issue 332, J1.8: the first run's permissions, drawn from Go's choices,
    // start from what the profile allows, and Give sends the ticked IDs; the
    // checks form then shows what trying them found.
    it("asks the project's permissions on its first run, and sends the ones ticked", () => {
      const choice = (id: string, group: 'downloads' | 'uses' | 'evidence', platform?: string, source?: string) => ({ id, group, platform, source, text: `allows ${id}` });
      const m = showChanged('form', (v) => {
        v.park!.step = 'checks';
        v.park!.data = {
          kind: 'permissions',
          step: 'checks',
          choices: [
            choice('downloads', 'downloads'),
            choice('runtime', 'uses'),
            choice('ios.simulator', 'evidence', 'ios', 'simulator'),
            choice('ios.person', 'evidence', 'ios', 'person'),
            choice('android.simulator', 'evidence', 'android', 'simulator'),
          ],
          platforms: ['ios'],
          allowed: ['downloads'],
        };
      });
      const where = '.this-step .permissions-panel';
      assert.ok(m.container.querySelector(where) !== null, 'the permissions panel');
      assert.ok(m.container.querySelector('.this-step .form-panel:not(.permissions-panel)') === null, 'no question panel');
      const box = (id: string) => m.container.querySelector(`${where} [data-permission="${id}"] input`) as HTMLInputElement;
      assert.equal(box('downloads').checked, true, 'what the profile allows starts ticked');
      assert.equal(box('runtime').checked, false, 'nothing else is ticked');
      assert.deepEqual(
        all(m, `${where} .permission-platform`).map((p) => p.getAttribute('data-platform')),
        ['ios', 'android'],
      );
      assert.ok((m.container.querySelector(`${where} [data-platform="ios"] h4`)?.textContent ?? '').includes('found in the project'), 'iOS is found in the project');
      assert.equal((m.container.querySelector(`${where} [data-platform="android"] h4`)?.textContent ?? '').includes('found in the project'), false);
      assert.equal(actions(m).length, 0, 'nothing is sent before Give');
      click(box('downloads'));
      click(box('ios.simulator'));
      click(box('ios.person'));
      click(m.container.querySelector(`${where} [data-reply="allow"]`)!);
      const argv = spawned(actions(m)[0]);
      assert.deepEqual(argv.slice(0, 4), ['answer', 'run-form', '--json', '--']);
      assert.deepEqual(JSON.parse(argv[4]), { action: 'allow', allowed: ['ios.simulator', 'ios.person'] });
    });

    it('shows on the checks form what trying the permissions found', () => {
      const m = showChanged('form', (v) => {
        v.park!.data = {
          kind: 'checks',
          step: 'checks',
          source: 'the assessment',
          candidates: [],
          problems: [],
          tried: [
            { id: 'ios.person', works: true, text: 'nothing to try' },
            { id: 'ios.simulator', works: false, text: "Xcode's simulator tools are not installed" },
          ],
        };
      });
      assert.deepEqual(
        all(m, '.this-step .permissions-tried li').map((l) => `${l.getAttribute('data-permission')} ${l.getAttribute('data-works')}`),
        ['ios.person true', 'ios.simulator false'],
      );
    });

    it('says what confirming no required check means, and confirms none', () => {
      const m = showChanged('form', (v) => {
        v.park!.data = { kind: 'checks', step: 'checks', source: 'the plan', candidates: [], problems: [] };
      });
      assert.ok(m.container.querySelector('.this-step .checks-none') !== null, 'no issue can be developed yet');
      click(m.container.querySelector('.this-step .checks-panel [data-reply="confirm"]')!);
      assert.deepEqual(JSON.parse(spawned(actions(m)[0])[4]), { action: 'confirm', checks: [] });
    });

    it("adds a check from a blocked run's main action, prefilled, and continues that run", () => {
      const m = showChanged('blocked', (v) => {
        v.next_step.main = addCheck(v.run_id);
      });
      assert.ok(m.container.querySelector('.add-check-form') === null, 'no form before the button');
      click(m.container.querySelector('.next-step [data-main="add_check"]')!);
      assert.equal(field(m, '.add-check-form', 0, 'check-command').value, "go test ./... && echo 'ok'");
      assert.equal(field(m, '.add-check-form', 0, 'check-required').checked, true);
      click(field(m, '.add-check-form', 0, 'check-network'));
      click(m.container.querySelector('.add-check-form button.save-check')!);
      assert.deepEqual(spawned(actions(m)[0]), [
        'profile',
        'add-check',
        'unit',
        "--command=go test ./... && echo 'ok'",
        '--timeout=120',
        '--optional=false',
        '--network=true',
        '--for=run-blocked',
        '--json',
      ]);
      assert.ok(m.container.querySelector('.add-check-form') === null, 'the form closes once sent');
    });

    it('keeps the review as the main action, with Add a check beside it, when both block the run', () => {
      const m = showChanged('blocked-approvals', (v) => {
        v.next_step.also = addCheck(v.run_id);
      });
      assert.equal(m.container.querySelector('.next-step .main-action')?.getAttribute('data-main'), 'approve_contracts');
      click(m.container.querySelector('.next-step .also-action')!);
      assert.equal(field(m, '.add-check-form', 0, 'check-id').value, 'unit');
    });

    it("offers Add a check among a setup run's next actions", () => {
      const m = showChanged('completed', (v) => {
        v.next_actions = [{ id: 'add_check', label: 'Add a check', workflow: '', values: {}, why: 'No check is required.', check: unit } as NextAction];
        v.has_output = true;
      });
      tab(m, 'Output');
      click(m.container.querySelector('[data-next="add_check"] button.add-check')!);
      type(field(m, '.add-check-form', 0, 'check-timeout'), '60');
      click(m.container.querySelector('.add-check-form button.save-check')!);
      assert.deepEqual(spawned(actions(m)[0]).slice(0, 5), ['profile', 'add-check', 'unit', "--command=go test ./... && echo 'ok'", '--timeout=60']);
      assert.equal(spawned(actions(m)[0]).some((a) => a.startsWith('--for=')), false, 'no run to continue');
    });

    it("adds a check from Home's row, and the sidebar's opens the run", () => {
      const envelope = fixture('home');
      const view = envelope.result as HomeView;
      const row = view.runs.waiting.find((r) => r.run_id === 'run-blocked')!;
      row.next_step.main = addCheck('run-blocked');
      const m = mount();
      deliver({ type: 'snapshot', route: { screen: 'home' }, envelope });
      click(m.container.querySelector('[data-run="run-blocked"] [data-main="add_check"]')!);
      click(m.container.querySelector('[data-run="run-blocked"] .add-check-form button.save-check')!);
      assert.equal(spawned(actions(m)[0]).includes('--for=run-blocked'), true);

      const s = mount('sidebar');
      const home = fixture('home').result as HomeView;
      home.sidebar.groups.find((g) => g.id === 'waiting')!.runs.find((r) => r.run_id === 'run-blocked')!.next_step.main = addCheck('run-blocked');
      deliver({ type: 'home', home, live: 'on' });
      click(s.container.querySelector('[data-run="run-blocked"] [data-action="add_check"]')!);
      const route = { screen: 'run', runId: 'run-blocked', form: 'add_check' } as Route;
      assert.deepEqual(s.posted[s.posted.length - 1], { type: 'navigate', route });
      // That route opens the run's screen on the form, with one press (R1-5).
      const p = mount();
      const envelope2 = fixture('status-blocked');
      (envelope2.result as RunView).next_step.main = addCheck('run-blocked');
      deliver({ type: 'snapshot', route, envelope: envelope2, navigation: 1 });
      assert.equal(field(p, '.add-check-form', 0, 'check-id').value, 'unit');
      // Cancelled, a refresh of the same navigation leaves it closed, and the
      // sidebar's next press opens it again (R2-2).
      click(p.container.querySelector('.add-check-form button.keep')!);
      deliver({ type: 'snapshot', route, envelope: envelope2, navigation: 1 });
      assert.equal(p.container.querySelector('.add-check-form') === null, true);
      deliver({ type: 'snapshot', route, envelope: envelope2, navigation: 2 });
      assert.equal(field(p, '.add-check-form', 0, 'check-id').value, 'unit');
      // Cancelled, then the hidden panel reloads with its state: the same
      // navigation leaves the form closed, and a new one opens it (R3-2).
      click(p.container.querySelector('.add-check-form button.keep')!);
      const reloaded = mount('panel', p.states.at(-1));
      deliver({ type: 'snapshot', route, envelope: envelope2, navigation: 2 });
      assert.equal(reloaded.container.querySelector('.add-check-form') === null, true);
      deliver({ type: 'snapshot', route, envelope: envelope2, navigation: 3 });
      assert.equal(field(reloaded, '.add-check-form', 0, 'check-id').value, 'unit');
    });

    // Issue 289 (J5.7): a completed run with criteria not confirmed waits for
    // the operator. Record outcomes, on Home and in the sidebar, opens its
    // screen on the Output tab, where they are.
    it('records the outcomes of a completed run waiting for them, from Home and the sidebar', () => {
      const outcomes: MainAction = { id: 'record_outcomes', label: 'Record outcomes', short: 'Record' };
      const waitingRow = (rows: RunRow[]) => {
        const row = rows.find((r) => r.run_id === 'run-blocked')!;
        row.display_status = 'completed';
        row.waiting = true;
        row.next_step.main = outcomes;
        return row;
      };
      const envelope = fixture('home');
      waitingRow((envelope.result as HomeView).runs.waiting);
      const m = mount();
      deliver({ type: 'snapshot', route: { screen: 'home' }, envelope });
      click(m.container.querySelector('[data-run="run-blocked"] [data-main="record_outcomes"]')!);
      const route = { screen: 'run', runId: 'run-blocked', form: 'record_outcomes' } as Route;
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route });

      const s = mount('sidebar');
      const home = fixture('home').result as HomeView;
      waitingRow(home.sidebar.groups.find((g) => g.id === 'waiting')!.runs);
      deliver({ type: 'home', home, live: 'on' });
      assert.equal(s.container.querySelector('[data-run="run-blocked"] [data-action="record_outcomes"]')?.textContent, 'Record');
      click(s.container.querySelector('[data-run="run-blocked"] [data-action="record_outcomes"]')!);
      assert.deepEqual(s.posted[s.posted.length - 1], { type: 'navigate', route });

      // That route opens the run's screen on Output, with its criteria.
      const p = mount();
      const done = fixture('status-completed');
      const run = done.result as RunView;
      run.has_output = true;
      run.next_step.main = outcomes;
      run.criteria = [{ n: 1, criterion: 'The app launches on a real Mac', outcome: null, note: '' }];
      deliver({ type: 'snapshot', route: { ...route, runId: run.run_id }, envelope: done, navigation: 1 });
      assert.equal(p.container.querySelector('.run-output [data-record="1"]') !== null, true, 'the Output tab, with the criterion to record');
    });

    it("opens the sidebar's form once its run is drawn: not used up by a failed read, nor by a snapshot replaced before it was drawn (R4-1)", () => {
      const route = { screen: 'run', runId: 'run-blocked', form: 'add_check' } as Route;
      const good = fixture('status-blocked');
      (good.result as RunView).next_step.main = addCheck('run-blocked');
      const failed = { v: 1, error: { kind: 'internal', message: 'prodcaptain could not read the run' } } as Envelope;
      const m = mount();
      deliver({ type: 'snapshot', route, envelope: failed, navigation: 7 });
      assert.equal(m.container.querySelector('.add-check-form') === null, true);
      deliver({ type: 'snapshot', route, envelope: good, navigation: 7 });
      assert.equal(field(m, '.add-check-form', 0, 'check-id').value, 'unit');
      // The navigation is used up once drawn: cancelled, a refresh leaves it closed.
      click(m.container.querySelector('.add-check-form button.keep')!);
      deliver({ type: 'snapshot', route, envelope: good, navigation: 7 });
      assert.equal(m.container.querySelector('.add-check-form') === null, true);

      // The navigation's read and a refresh both come before React draws.
      const n = mount();
      act(() => {
        for (let i = 0; i < 2; i++) {
          dom.window.dispatchEvent(new dom.window.MessageEvent('message', { data: { type: 'snapshot', route, envelope: good, navigation: 8 } }));
        }
      });
      assert.equal(field(n, '.add-check-form', 0, 'check-id').value, 'unit');
    });

    it("shows Add a check beside the review on Home's row of a run blocked on both (R1-4)", () => {
      const envelope = fixture('home');
      const view = envelope.result as HomeView;
      const row = view.runs.waiting.find((r) => r.run_id === 'run-blocked-approvals')!;
      row.next_step.also = addCheck('run-blocked-approvals');
      const m = mount();
      deliver({ type: 'snapshot', route: { screen: 'home' }, envelope });
      const where = '[data-run="run-blocked-approvals"]';
      assert.equal(m.container.querySelector(`${where} .main-action`)?.getAttribute('data-main'), 'approve_contracts');
      click(m.container.querySelector(`${where} .also-action`)!);
      click(m.container.querySelector(`${where} .add-check-form button.save-check`)!);
      assert.equal(spawned(actions(m)[0]).includes('--for=run-blocked-approvals'), true);
    });
  });

  describe('Journeys', () => {
    /** Shows the recorded journey-builder run journeys-<n> on the Journey builder screen. */
    function showBuilder(n: number): { m: Mounted; view: RunView } {
      const m = mount();
      const envelope = fixture(`status-journeys-${n}`);
      const view = envelope.result as RunView;
      deliver({ type: 'snapshot', route: { screen: 'journeys', runId: view.run_id }, envelope });
      return { m, view };
    }

    /** Checks the builder shows question n of the recorded journey-builder run, beside its graph. */
    function checkBuilder(m: Mounted, n: number): void {
      const view = fixture(`status-journeys-${n}`).result as RunView;
      const form = view.park!.data as { question: string; options: string[]; open_questions: string[] };
      const builder = m.container.querySelector('.journey-builder')!;
      assert.equal(builder.querySelector('.builder-question .form-question')?.textContent, form.question, `question ${n}`);
      assert.deepEqual(
        all(m, '.builder-question .form-options input').map((i) => i.getAttribute('value')),
        form.options.filter((o) => o !== 'Done'),
        `question ${n}'s suggestions`,
      );
      assert.ok(builder.querySelector('[data-reply="done"]'), `question ${n}: Done`);
      assert.deepEqual(all(m, '.builder-question .form-open li').map((l) => l.textContent), form.open_questions, `question ${n}'s open questions`);
      assert.equal((builder.querySelector('textarea[name="form-text"]') as HTMLTextAreaElement).value, '', `question ${n}'s answer box`);
      const nodes = view.journeys?.nodes ?? [];
      assert.deepEqual(all(m, '.journey-canvas [data-node]').map((d) => d.getAttribute('data-node')).sort(), nodes.map((d) => d.id).sort(), `question ${n}'s graph`);
      for (const node of nodes) {
        assert.ok(builder.querySelector(`[data-node="${node.id}"]`)?.textContent?.includes(node.label), `${node.id} shows ${node.label}`);
      }
      if (nodes.length === 0) {
        assert.ok(builder.querySelector('.journey-canvas.empty'), 'an empty graph says so');
      }
    }

    it('updates the open Journey builder after each answer: the next question beside the graph it drew (J9.2, J9.3)', () => {
      const { m, view } = showBuilder(1);
      const route = { screen: 'journeys' as const, runId: view.run_id };
      checkBuilder(m, 1);
      for (const n of [2, 3]) {
        const before = fixture(`status-journeys-${n - 1}`).result as RunView;
        const choice = (before.park!.data as { options: string[] }).options[0];
        click(m.container.querySelector(`.builder-question input[value="${choice}"]`)!);
        click(m.container.querySelector('.builder-question [data-reply="answer"]')!);
        assert.deepEqual(spawned(actions(m).pop()), ['answer', view.run_id, '--json', '--', JSON.stringify({ action: 'answer', text: choice })]);
        deliver({ type: 'result', envelope: { v: 1, result: {} }, id: lastActionId(m) });
        deliver({ type: 'snapshot', route, envelope: fixture(`status-journeys-${n}`) });
        checkBuilder(m, n);
      }
    });

    it('answers in the Journey builder only with prodcaptain answer: Answer, Back, Skip and Done (J9.2, J9.5)', () => {
      const { m, view } = showBuilder(2);
      const answer = view.allowed.find((a) => a.id === 'answer')!;
      const button = (reply: string) => m.container.querySelector(`.builder-question [data-reply="${reply}"]`) as HTMLButtonElement;
      const sending = all(m, '.builder-question button:not(:disabled):not(.open-run)').map((b) => b.getAttribute('data-action'));
      assert.deepEqual(sending, ['answer', 'answer', 'answer'], 'Back, Skip and Done; Answer waits for an answer');
      assert.equal(all(m, '.journey-canvas button[data-action]').length, 0, 'the graph sends no action');
      click(m.container.querySelector('.builder-question input[value="Deliver an issue"]')!);
      const replies: [string, string][] = [
        ['answer', '{"action":"answer","text":"Deliver an issue"}'],
        ['back', '{"action":"back"}'],
        ['skip', '{"action":"skip"}'],
        ['done', '{"action":"answer","text":"Done"}'],
      ];
      for (const [i, [reply, json]] of replies.entries()) {
        click(button(reply));
        const sent = actions(m);
        assert.equal(sent.length, i + 1, `${reply} sends one action`);
        assert.deepEqual(sent[i], { type: 'action', argv: answer.argv, params: { answer: json } }, reply);
        deliver({ type: 'result', envelope: { v: 1, result: {} }, id: lastActionId(m) });
      }
      click(m.container.querySelector('.open-run')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: 'run', runId: 'run-journeys' } });
    });

    it('picks several suggestions for a list, each a line the operator can change, and removes an item from the draft (#192)', () => {
      const { m, view } = showBuilder(2);
      const answer = view.allowed.find((a) => a.id === 'answer')!;
      const box = () => m.container.querySelector('.builder-question textarea[name="form-text"]') as HTMLTextAreaElement;
      const option = (value: string) => m.container.querySelector(`.builder-question .form-options input[value="${value}"]`) as HTMLInputElement;
      assert.equal(option('Deliver an issue').type, 'checkbox');
      assert.equal(option("Don't know").type, 'radio', "Don't know is a whole answer");
      click(option('Deliver an issue'));
      click(option('Review a pull request'));
      assert.equal(box().value, 'Deliver an issue\nReview a pull request');
      click(option('Deliver an issue'));
      assert.equal(box().value, 'Review a pull request', 'unchecked, its line goes');
      click(option("Don't know"));
      assert.equal(box().value, "Don't know");
      click(option('Deliver an issue'));
      assert.equal(box().value, 'Deliver an issue', "a suggestion replaces Don't know");
      click(option('Review a pull request'));
      click(m.container.querySelector('.builder-question [data-reply="answer"]')!);
      assert.deepEqual(actions(m).pop(), { type: 'action', argv: answer.argv, params: { answer: JSON.stringify({ action: 'answer', text: 'Deliver an issue\nReview a pull request' }) } });
      deliver({ type: 'result', envelope: { v: 1, result: {} }, id: lastActionId(m) });

      const remove = m.container.querySelector('.builder-question [data-reply="remove"]') as HTMLButtonElement;
      assert.ok(remove.disabled, 'Remove waits for an item');
      const select = m.container.querySelector('.builder-question select[name="form-remove"]') as HTMLSelectElement;
      assert.deepEqual([...select.options].map((o) => o.value), ['', 'P1']);
      choose(select, 'P1');
      click(remove);
      assert.deepEqual(spawned(actions(m).pop()), ['answer', view.run_id, '--json', '--', '{"action":"remove","text":"P1"}']);
      deliver({ type: 'result', envelope: { v: 1, result: {} }, id: lastActionId(m) });

      // A question that takes one value keeps one choice.
      const one = showBuilder(3).m;
      assert.equal((one.container.querySelector('.builder-question .form-options input[value="An issue is ready"]') as HTMLInputElement).type, 'radio');
    });

    it('approves at the gate from the Journey builder, stops or abandons the run there, and shows its pull request once done (J9.5)', () => {
      const builder = fixture('status-journeys-3');
      const gate = fixture('status-approval').result as RunView;
      const view = builder.result as RunView;
      const rename = (argv: string[]) => argv.map((w) => (w === gate.run_id ? view.run_id : w));
      const atGate: RunView = {
        ...view,
        status: 'approval',
        step: 'docs/gate',
        park: { ...gate.park!, step: 'docs/gate' },
        gate: { ...gate.gate!, approve: { ...gate.gate!.approve!, argv: rename(gate.gate!.approve!.argv) } },
        allowed: gate.allowed.map((a) => ({ ...a, argv: rename(a.argv) })),
        unavailable: gate.unavailable,
      };
      const m = mount();
      const route = { screen: 'journeys' as const, runId: view.run_id };
      deliver({ type: 'snapshot', route, envelope: { ...builder, result: atGate } });
      const panel = m.container.querySelector('.builder-question .gate-panel')!;
      assert.ok(panel, 'the gate shows on the Journey builder screen');
      assert.ok(m.container.querySelector('.builder-waiting') === null);
      click(panel.querySelector('[data-action="approve"]')!);
      assert.deepEqual(spawned(actions(m).pop()), ['approve', view.run_id, `--sha256=${'a'.repeat(64)}`, '--json']);
      deliver({ type: 'result', envelope: { v: 1, result: {} }, id: lastActionId(m) });
      more(m);
      assert.deepEqual(enabled(m, '.run-header').sort(), ['abandon', 'resume', 'resume-with', 'stop']);
      click(m.container.querySelector('.run-header [data-action="stop"]')!);
      assert.deepEqual(spawned(actions(m).pop()), ['stop', view.run_id, '--json']);
      deliver({ type: 'result', envelope: { v: 1, result: {} }, id: lastActionId(m) });
      const before = actions(m).length;
      more(m);
      click(m.container.querySelector('.run-header [data-action="abandon"]')!);
      assert.equal(actions(m).length, before, 'Abandon asks first');
      click(m.container.querySelector('[role="dialog"] button.confirm-abandon')!);
      assert.deepEqual(spawned(actions(m).pop()), ['abandon', view.run_id, '--json']);
      deliver({ type: 'result', envelope: { v: 1, result: {} }, id: lastActionId(m) });
      const done: RunView = {
        ...view,
        status: 'completed',
        display_status: 'completed',
        step: 'docs/release',
        park: undefined,
        allowed: [],
        summary: { pr: { number: 12, url: 'https://github.com/example/sample/pull/12' }, handoff: { summary: 'wrote', operator_actions: ['read the journeys document in the pull request, then merge it'] } },
      };
      deliver({ type: 'snapshot', route, envelope: { ...builder, result: done } });
      const link = m.container.querySelector('.builder-question .run-pr a')!;
      assert.equal(link.getAttribute('href'), 'https://github.com/example/sample/pull/12');
      assert.deepEqual(all(m, '.builder-todo li').map((l) => l.textContent), ['read the journeys document in the pull request, then merge it']);
    });

    for (const state of runStates) {
      it(`does on the Journey builder what status-${state}.json's main action names: its action, or the place that shows it`, () => {
        const envelope = fixture(`status-${state}`);
        const view = envelope.result as RunView;
        const m = mount();
        deliver({ type: 'snapshot', route: { screen: 'journeys', runId: view.run_id }, envelope });
        const main = view.next_step.main;
        const button = m.container.querySelector('.next-step .main-action') as HTMLElement | null;
        assert.equal(button?.getAttribute('data-main') ?? undefined, main?.id, `${state}: the main action`);
        if (!main || !button) {
          return;
        }
        const action = view.allowed.find((a) => a.id === main.id);
        if (main.url) {
          assert.equal(button.getAttribute('href'), main.url, `${state}: a link`);
          return;
        }
        click(button);
        if (action) {
          assert.deepEqual(actions(m).pop()?.argv, action.argv, `${state}: runs ${main.id}`);
        } else {
          assert.deepEqual(actions(m), [], `${state}: ${main.id} is a place`);
          assert.ok(dom.window.document.activeElement === m.container.querySelector('.builder-question'), `${state}: shows ${main.id}`);
        }
      });
    }

    it("opens a journey-builder run's builder from its run screen", () => {
      const { m } = showRun('journeys-1');
      click(m.container.querySelector('button.open-builder')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: 'journeys', runId: 'run-journeys' } });
      const { m: other } = showRun('form');
      assert.ok(other.container.querySelector('button.open-builder') === null, 'only a journey-builder run has a builder');
    });

    it('draws the Journeys screen from home.json: the list, the first journey drawn with every step, and the builder', () => {
      const view = fixture('home').result as HomeView;
      const m = show('journeys', 'home');
      const part = m.container.querySelector('.journeys')!;
      assert.deepEqual(
        all(m, '.journey-list [data-journey]').map((li) => li.textContent),
        view.journeys.list.map((j) => `${j.id} ${j.title}${j.steps.length === 1 ? '1 step' : `${j.steps.length} steps`}`),
        'one row per journey: its ID, title and number of steps',
      );
      const first = view.journeys.list[0];
      assert.equal(part.querySelector('.journey-drawing h2')?.textContent, `${first.id} — ${first.title}`);
      assert.deepEqual(all(m, '.journey-canvas [data-node]').map((d) => d.getAttribute('data-node')).sort(), first.graph.nodes.map((n) => n.id).sort(), 'the graph Go drew');
      assert.deepEqual(all(m, '.step-list [data-step]').map((li) => li.textContent), first.steps.map((s) => `${s.id} ${s.step}`), "every step's text");
      // Selecting another journey draws it.
      const other = view.journeys.list[1];
      click(part.querySelector(`[data-journey="${other.id}"] button`)!);
      assert.equal(part.querySelector('.journey-drawing h2')?.textContent, `${other.id} — ${other.title}`);
      assert.equal(part.querySelector(`[data-journey="${other.id}"] button`)?.getAttribute('aria-pressed'), 'true');
      assert.deepEqual(all(m, '.journey-canvas [data-node]').map((d) => d.getAttribute('data-node')).sort(), other.graph.nodes.map((n) => n.id).sort());
      click(m.container.querySelector('.page-header button.open-builder')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: 'journeys', runId: view.journeys.builder!.run_id } });
      click(m.container.querySelector('.page-header button.open-document')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'host', command: 'open-journeys-document' });
      assert.equal(m.container.querySelector('.journey-canvas button[data-action]') === null, true, 'the drawing sends no action');
    });

    it("shows a picked step's details and only its citations, open first, closed and merged collapsed", () => {
      const env = fixture('home');
      const view = env.result as HomeView;
      const j = view.journeys.list[0];
      const step = j.steps[1];
      // Two more citations of the step: a merged pull request and a closed issue.
      step.cited_by = [
        ...step.cited_by,
        { kind: 'pr', number: 30, title: 'Merged', url: 'https://github.com/example/sample/pull/30', state: 'merged', ids: [step.id] },
        { kind: 'issue', number: 31, title: 'Closed', url: 'https://github.com/example/sample/issues/31', state: 'closed', ids: [step.id] },
      ];
      const m = mount();
      deliver({ type: 'snapshot', route: { screen: 'journeys' }, envelope: env });
      // From the drawing, with the keyboard's button.
      click(m.container.querySelector(`.journey-canvas button[data-step="${step.id}"]`)!);
      const details = m.container.querySelector(`[data-step-details="${step.id}"]`)!;
      assert.equal(details === null, false, 'the step shows its details');
      assert.equal(details.querySelector('h3')?.textContent, `${step.id} ${step.step}`);
      assert.equal(details.querySelector('.step-priority')?.textContent, step.priority);
      assert.equal(details.querySelector('.step-success')?.textContent, step.success);
      assert.equal(m.container.querySelector(`.journey-canvas [data-node] button[data-step="${step.id}"]`)?.getAttribute('aria-pressed'), 'true');
      const open = [...details.querySelectorAll('.citations > .citation-list [data-citation]')].map((c) => c.getAttribute('data-citation'));
      const closed = [...details.querySelectorAll('.closed-citations [data-citation]')].map((c) => c.getAttribute('data-citation'));
      assert.deepEqual(open, step.cited_by.filter((c) => c.state === 'open').map((c) => String(c.number)), 'the open ones');
      assert.deepEqual(closed, ['30', '31'], 'the closed and merged ones');
      assert.equal((details.querySelector('.closed-citations') as HTMLDetailsElement).open, false, 'collapsed');
      assert.equal(details.querySelector('.closed-citations summary')?.textContent, '2 closed or merged');
      // The journey's other citations are not the step's.
      const others = j.cited_by.filter((c) => !c.ids.includes(step.id)).map((c) => String(c.number));
      assert.equal([...open, ...closed].some((n) => others.includes(n ?? '')), false, "only the step's citations");
      // A step picked from the list shows its own; All steps goes back.
      click(details.querySelector('button.back-to-journey')!);
      click(m.container.querySelector(`.step-list [data-step="${j.steps[0].id}"] button`)!);
      assert.equal(m.container.querySelector(`[data-step-details="${j.steps[0].id}"]`) === null, false);
      // Its edge states, which the first step has.
      assert.equal(typeof j.steps[0].edge_states === 'string' && j.steps[0].edge_states !== '', true, 'the fixture gives the step edge states');
      assert.equal(m.container.querySelector(`[data-step-details="${j.steps[0].id}"] .step-edge`)?.textContent, j.steps[0].edge_states);
      assert.equal(m.container.querySelector(`[data-step-details="${j.steps[0].id}"] .uncited`)?.textContent, `No issue or pull request cites ${j.steps[0].id}.`);
    });

    it('says what each approval state means, with the main action Go chose', () => {
      const review = { argv: ['run', 'approve-contracts'], params: { documents: 'docs/journeys.md' } };
      const states: { state: string; line: string; main?: JourneyMain }[] = [
        { state: 'not_approved', line: 'Not approved: review it.', main: { id: 'review', label: 'Review and approve', ...review } },
        { state: 'changed', line: 'Changed since you approved it.', main: { id: 'review', label: 'Review and approve', ...review } },
        { state: 'approved', line: 'Approved. Nothing to do.' },
        { state: 'unknown', line: "ProdCaptain couldn't tell. Fix that, then refresh." },
      ];
      for (const c of states) {
        const env = fixture('home');
        (env.result as HomeView).journeys.approval = { state: c.state, line: c.line, ...(c.main ? { main: c.main } : {}) };
        const m = mount();
        deliver({ type: 'snapshot', route: { screen: 'journeys' }, envelope: env });
        const bar = m.container.querySelector('.journeys-approval')!;
        assert.equal(bar.getAttribute('data-approval'), c.state);
        assert.equal(bar.querySelector('.next-step-line')?.textContent, c.line, `${c.state}: its sentence`);
        assert.equal(bar.querySelector('.main-action')?.textContent ?? null, c.main?.label ?? null, `${c.state}: its main action`);
        assert.equal(bar.querySelector('.tone-attention') !== null, c.main !== undefined, `${c.state}: amber only for the operator's turn`);
        if (c.main) {
          click(bar.querySelector('.main-action')!);
          assert.deepEqual(actions(m), [{ type: 'action', ...review }], `${c.state}: Review and approve runs approve-contracts on the journeys document`);
          assert.deepEqual(spawned(m.posted[m.posted.length - 1]), ['run', 'approve-contracts', 'documents=docs/journeys.md', '--json']);
        }
        unmount(m);
      }
      // A run already waiting at a gate that lists the document: its gate opens.
      for (const screen of ['journeys', 'run'] as const) {
        const env = fixture('home');
        (env.result as HomeView).journeys.approval = { state: 'changed', line: 'Run r-1 waits at its contracts gate.', main: { id: 'open_gate', label: 'Open its gate', run_id: 'r-1', screen } };
        const m = mount();
        deliver({ type: 'snapshot', route: { screen: 'journeys' }, envelope: env });
        click(m.container.querySelector('.journeys-approval .main-action')!);
        assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen, runId: 'r-1' } });
        assert.deepEqual(actions(m), [], 'no second approval');
        unmount(m);
      }
      // Another project's journeys (issue 182): named, and reviewed there.
      const linked = fixture('home');
      Object.assign((linked.result as HomeView).journeys, {
        project: 'design',
        worktree: '/w/design',
        approval: { state: 'not_approved', line: 'Not approved.', main: { id: 'setup', label: 'Review and approve', workflow: 'approve-contracts', params: { documents: 'docs/journeys.md' }, project: 'design', worktree: '/w/design' } },
      });
      const m = mount();
      deliver({ type: 'snapshot', route: { screen: 'journeys' }, envelope: linked });
      assert.equal(m.container.querySelector('.journeys-source')?.textContent?.includes('design'), true, 'names the project that holds them');
      click(m.container.querySelector('.journeys-approval .main-action')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'open-project', worktree: '/w/design', start: { screen: 'contracts' } });
      // They are built there too (R3-1), even with journey-builder among the workflows.
      assert.equal((linked.result as HomeView).workflows.some((w) => w.name === 'journey-builder'), true, 'the fixture ships journey-builder');
      assert.equal(m.container.querySelector('.start-builder') === null, true, 'no Build journeys here');
      assert.equal(m.container.querySelector('.build-there')?.textContent, 'Build journeys in design');
      click(m.container.querySelector('.build-there')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'open-project', worktree: '/w/design', start: { screen: 'start', workflow: 'journey-builder', values: {} } });
      assert.deepEqual(actions(m), [], 'no approve-contracts or journey-builder run of this project');
    });

    it('says what is wrong and what to do: no document, one read in part, a journey with no steps', () => {
      const missing = fixture('home');
      Object.assign((missing.result as HomeView).journeys, { problem: "the user_journey document can't be read: no such file", list: [], approval: undefined });
      let m = mount();
      deliver({ type: 'snapshot', route: { screen: 'journeys' }, envelope: missing });
      assert.equal(m.container.querySelector('.journeys-problem')?.textContent?.includes("can't be read: no such file. Fix the document, or build the journeys with Build journeys."), true);
      assert.equal(m.container.querySelector('.journeys-body') === null, true, 'nothing to draw');
      unmount(m);

      const partly = fixture('home');
      (partly.result as HomeView).journeys.problem = 'bufio.Scanner: token too long';
      m = mount();
      deliver({ type: 'snapshot', route: { screen: 'journeys' }, envelope: partly });
      assert.equal(m.container.querySelector('.journeys-problem')?.textContent?.startsWith('The document was read only in part: bufio.Scanner: token too long. The journeys before the problem are shown.'), true);
      assert.equal(all(m, '.journey-list [data-journey]').length, (partly.result as HomeView).journeys.list.length);
      unmount(m);

      const empty = fixture('home');
      const j = (empty.result as HomeView).journeys.list[0];
      Object.assign(j, { steps: [], graph: { nodes: [], edges: [] } });
      m = mount();
      deliver({ type: 'snapshot', route: { screen: 'journeys' }, envelope: empty });
      assert.equal(m.container.querySelector('.no-steps')?.textContent?.startsWith(`${j.id} has no steps: its section has no step table.`), true);
      unmount(m);
    });

    it('becomes one column below 600px', () => {
      width(480);
      const m = show('journeys', 'home');
      assert.equal(m.container.querySelector('main.narrow .journeys-body') === null, false);
      // jsdom lays nothing out: the stylesheet's narrow rule is what makes the list, drawing and details one column.
      const styles = readFileSync(join(__dirname, '..', '..', '..', 'webview', 'styles.css'), 'utf8');
      const narrow = /(^|\n)([^{}\n]*\.narrow \.journeys-body\b[^{]*)\{([^}]*)\}/.exec(styles);
      assert.equal(narrow !== null, true, 'styles.css has a .narrow rule for .journeys-body');
      assert.match(narrow![3], /grid-template-columns:\s*minmax\(0, 1fr\);/);
      width(1200);
    });

    it("shows an approve-contracts run's contracts gate in place, with Approve, and leads back", () => {
      const env = fixture('status-approval');
      const view = env.result as RunView;
      view.workflow = 'approve-contracts';
      const m = mount();
      deliver({ type: 'snapshot', route: { screen: 'journeys', runId: view.run_id }, envelope: env });
      assert.equal(m.container.querySelector('.journey-review-screen h1')?.textContent, 'Review the journeys');
      assert.equal(m.container.querySelector('.journey-review .gate-docs') === null, false, 'the gate in place');
      // The main action is the gate's place: it sends nothing; Approve does.
      click(m.container.querySelector('.next-step .main-action')!);
      assert.deepEqual(actions(m), []);
      const approve = view.allowed.find((a) => a.id === 'approve')!;
      click(m.container.querySelector('.journey-review button[data-action="approve"]')!);
      assert.deepEqual(actions(m), [{ type: 'action', argv: approve.argv }]);
      click(m.container.querySelector('button.back-to-journeys')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: 'journeys' } });
    });

    it("says the citations couldn't be read, and calls no journey uncited, when GitHub's read failed (home-problem.json)", () => {
      const view = fixture('home-problem').result as HomeView;
      assert.ok(view.journeys.citations_problem, 'the recorded Home has a failed read');
      const m = show('journeys', 'home-problem');
      assert.equal(m.container.querySelector('.journeys .citations-problem')?.textContent, view.journeys.citations_problem);
      assert.equal(all(m, '.journeys .uncited').length, 0, 'no journey is said to be uncited');
      assert.equal(all(m, '.journeys [data-journey]').length, view.journeys.list.length, 'every journey is still shown');
    });

    it('offers to build journeys from Start a run when no builder is open', () => {
      const env = fixture('home');
      (env.result as HomeView).journeys.builder = undefined;
      const m = mount();
      deliver({ type: 'snapshot', route: { screen: 'journeys' }, envelope: env });
      click(m.container.querySelector('button.start-builder')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: 'start', workflow: 'journey-builder' } });
    });
  });

  describe('Contracts', () => {
    /** The recorded Contracts screen, with its documents selectable and reviewed together, as when no run approves them. */
    function reviewable(): Envelope {
      const env = fixture('contracts');
      const view = env.result as ContractsView;
      view.documents = [
        { ...view.documents[0] },
        { ...view.documents[0], role: 'adr_dir', path: 'docs/adr/ADR-001-old.md', cited_by: [] },
        { ...view.documents[0], role: 'architecture', path: 'docs/architecture.md', state: 'approved', cited_by: [] },
      ];
      for (const d of view.documents) {
        const needs = d.state !== 'approved';
        d.selectable = needs;
        d.approval = needs
          ? { state: d.state, line: 'Not approved at its current revision.', main: { id: 'review', label: 'Review and approve', argv: ['run', 'approve-contracts'], params: { documents: d.path } } }
          : { state: d.state, line: 'Approved.' };
      }
      view.need = 2;
      view.main = { id: 'review', label: 'Review and approve all 2 documents', argv: ['run', 'approve-contracts'], params: { documents: 'docs/journeys.md,docs/adr/ADR-001-old.md' } };
      view.review = { argv: ['run', 'approve-contracts'], param: 'documents' };
      return env;
    }

    it('lists every contract document with its role, state, meaning and citing issues, never in amber (contracts.json)', () => {
      const view = fixture('contracts').result as ContractsView;
      const m = show('contracts', 'contracts');
      assert.equal(m.container.querySelector('.contracts-screen h1')?.textContent, 'Contracts');
      assert.deepEqual(all(m, '.contract-doc').map((d) => d.getAttribute('data-path')), view.documents.map((d) => d.path));
      const row = m.container.querySelector(`.contract-doc[data-path="${view.documents[0].path}"]`)!;
      assert.equal(row.getAttribute('data-state'), view.documents[0].state);
      assert.equal(row.querySelector('.approval-line')?.textContent, view.documents[0].approval.line);
      assert.equal(row.querySelector('.cited-by a')?.textContent, `#${view.documents[0].cited_by[0].number} ${view.documents[0].cited_by[0].title}`);
      assert.equal(m.container.querySelector('.next-step.tone-attention') === null, true, 'not amber');
      assert.equal(m.container.querySelector('.next-step-line')?.textContent, view.line);
      // Open document asks the shim to open that document, which it checks against contracts.
      click(row.querySelector('button.open-document')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'open-contract', path: view.documents[0].path });
      // A run already waits at a gate that lists it: its gate opens, and no second approval is offered.
      assert.equal(view.main?.id, 'open_gate');
      click(m.container.querySelector('.next-step .main-action')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: view.main!.screen!, runId: view.main!.run_id! } });
      assert.equal(row.querySelector('input[type="checkbox"]') === null, true, 'not selectable while a gate lists it');
      assert.deepEqual(actions(m), []);
    });

    it('says no contract document is mapped, never that all are approved, and sets them up from Start a run (#182)', () => {
      const env = fixture('contracts');
      const view = env.result as ContractsView;
      Object.assign(view, { mapped: false, documents: [], need: 0, review: undefined, line: 'The profile maps no contract documents.' });
      view.main = { id: 'setup', label: 'Set up contracts', workflow: 'onboard-project', params: {} };
      const m = mount();
      deliver({ type: 'snapshot', route: { screen: 'contracts' }, envelope: env });
      assert.equal(m.container.querySelector('.next-step-headline')?.textContent, 'No contract documents are mapped');
      assert.equal(m.container.textContent?.includes('Every contract document is approved'), false);
      assert.equal(m.container.querySelector('.next-step.tone-done') === null, true, 'not done');
      assert.equal(m.container.querySelector('.no-contracts')?.textContent, 'No contract document is mapped.');
      click(m.container.querySelector('.next-step .main-action')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: 'start', workflow: 'onboard-project', values: {} } });
      assert.deepEqual(actions(m), [], 'nothing runs from here');
    });

    it("lists another project's contracts with that project, and opens it for their review (#182)", () => {
      const env = fixture('contracts');
      const view = env.result as ContractsView;
      const doc = { ...view.documents[0], project: 'design', worktree: '/w/design', selectable: false };
      doc.approval = { ...doc.approval, main: { id: 'setup', label: 'Review and approve in design', workflow: 'approve-contracts', params: { documents: doc.path }, project: 'design', worktree: '/w/design' } };
      Object.assign(view, { documents: [doc], need: 1, review: undefined, source: { id: 'design', worktree: '/w/design', repo: 'o/design', base_branch: 'main' } });
      view.main = { id: 'setup', label: 'Review and approve the contracts in design', workflow: 'approve-contracts', params: { documents: doc.path }, project: 'design', worktree: '/w/design' };
      const m = mount();
      deliver({ type: 'snapshot', route: { screen: 'contracts' }, envelope: env });
      assert.equal(m.container.querySelector('.contracts-source')?.textContent?.includes('design'), true);
      const row = m.container.querySelector(`.contract-doc[data-path="${doc.path}"]`)!;
      assert.equal(row.querySelector('.contract-project')?.textContent, 'in design');
      assert.equal(row.querySelector('input[type="checkbox"]') === null, true, 'not selectable here');
      click(m.container.querySelector('.next-step .main-action')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'open-project', worktree: '/w/design', start: { screen: 'contracts' } });
      click(row.querySelector('button.doc-main')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'open-project', worktree: '/w/design', start: { screen: 'contracts' } });
      assert.deepEqual(actions(m), [], 'no approve-contracts run of this project');
    });

    it('reviews one document, a selection or all of them, each as approve-contracts with the documents (J11.2)', () => {
      const m = mount();
      deliver({ type: 'snapshot', route: { screen: 'contracts' }, envelope: reviewable() });
      assert.equal(all(m, '.contract-doc input[type="checkbox"]').length, 2, 'only the documents that need approval are selectable');
      // Each action waits for the one before it to be answered.
      const answered = () => deliver({ type: 'result', envelope: { v: 1, result: {} }, id: lastActionId(m) });
      // All of them.
      click(m.container.querySelector('.next-step .main-action')!);
      answered();
      // One.
      click(m.container.querySelector('.contract-doc[data-path="docs/adr/ADR-001-old.md"] button.doc-main')!);
      answered();
      // A selection.
      assert.equal(m.container.querySelector('button.review-selected') === null, true, 'nothing selected yet');
      for (const path of ['docs/adr/ADR-001-old.md', 'docs/journeys.md']) {
        click(m.container.querySelector(`.contract-doc[data-path="${path}"] input[type="checkbox"]`)!);
      }
      assert.equal(m.container.querySelector('button.review-selected')?.textContent, 'Review and approve 2 selected documents');
      click(m.container.querySelector('button.review-selected')!);
      const argv = ['run', 'approve-contracts'];
      assert.deepEqual(actions(m), [
        { type: 'action', argv, params: { documents: 'docs/journeys.md,docs/adr/ADR-001-old.md' } },
        { type: 'action', argv, params: { documents: 'docs/adr/ADR-001-old.md' } },
        { type: 'action', argv, params: { documents: 'docs/journeys.md,docs/adr/ADR-001-old.md' } },
      ]);
      assert.deepEqual(spawned(m.posted[m.posted.length - 1]), ['run', 'approve-contracts', 'documents=docs/journeys.md,docs/adr/ADR-001-old.md', '--json']);
    });

    it("shows an approve-contracts run's gate in place, and whether the blocked run continued (J11.3)", () => {
      const env = fixture('status-approval');
      const view = env.result as RunView;
      view.workflow = 'approve-contracts';
      let m = mount();
      deliver({ type: 'snapshot', route: { screen: 'contracts', runId: view.run_id }, envelope: env });
      assert.equal(m.container.querySelector('.contracts-review-screen h1')?.textContent, 'Review contract documents');
      assert.equal(m.container.querySelector('.contracts-review .gate-docs') === null, false, 'the gate in place');
      click(m.container.querySelector('.contracts-review button[data-action="approve"]')!);
      assert.deepEqual(actions(m), [{ type: 'action', argv: view.allowed.find((a) => a.id === 'approve')!.argv }]);
      click(m.container.querySelector('button.back-to-contracts')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: 'contracts' } });
      unmount(m);

      const done = fixture('status-completed');
      const finished = done.result as RunView;
      finished.workflow = 'approve-contracts';
      finished.continued = { for: 'run-blocked', continued: true, status: 'running', line: 'The documents are approved, and run run-blocked continues: it checks its contracts again.' };
      m = mount();
      deliver({ type: 'snapshot', route: { screen: 'contracts', runId: finished.run_id }, envelope: done });
      assert.equal(m.container.querySelector('.review-state')?.textContent, 'Approved: the documents are approved at this revision.');
      assert.equal(m.container.querySelector('.continued')?.textContent?.startsWith(finished.continued.line), true);
      click(m.container.querySelector('button.open-continued')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: 'run', runId: 'run-blocked' } });
    });

    /** The recorded run blocked on contract approvals, as Home and the sidebar list it. */
    function blockedRow(view: HomeView): RunRow {
      const row = view.sidebar.groups.flatMap((g) => g.runs).find((r) => r.run_id === 'run-blocked-approvals');
      assert.ok(row, 'the recorded Home lists the run blocked on approvals');
      return row!;
    }
    const approveFor = { type: 'action', argv: ['run', 'approve-contracts'], params: { for: 'run-blocked-approvals' } };

    it('makes Review and approve n documents the main action of a run blocked on approvals, on its screen, Home and the sidebar (J11.3)', () => {
      // The Run screen.
      const { m, view } = showRun('blocked-approvals');
      assert.equal(view.next_step.main?.label, 'Review and approve 2 documents');
      assert.equal(m.container.querySelector('.next-step .main-action')?.textContent, 'Review and approve 2 documents');
      click(m.container.querySelector('.next-step .main-action')!);
      assert.deepEqual(actions(m), [approveFor]);
      assert.deepEqual(spawned(m.posted[m.posted.length - 1]), ['run', 'approve-contracts', 'for=run-blocked-approvals', '--json']);
      unmount(m);

      // Home.
      const home = fixture('home');
      const h = mount();
      deliver({ type: 'snapshot', route: { screen: 'home' }, envelope: home });
      const row = blockedRow(home.result as HomeView);
      assert.equal(row.next_step.main?.id, 'approve_contracts');
      click(h.container.querySelector('.waiting [data-run="run-blocked-approvals"] .main-action')!);
      assert.deepEqual(actions(h), [approveFor]);
      // Home shows how many documents need approval, and opens Contracts.
      assert.equal(h.container.querySelector('.contracts-need strong')?.textContent, '4 contract documents need approval');
      click(h.container.querySelector('button.open-contracts')!);
      assert.deepEqual(h.posted[h.posted.length - 1], { type: 'navigate', route: { screen: 'contracts' } });
      unmount(h);

      // The sidebar: the row's action, and the navigation's count, which is not amber.
      const s = mount('sidebar');
      deliver({ type: 'home', home: home.result as HomeView, live: 'on' });
      click(s.container.querySelector('[data-run="run-blocked-approvals"] .inline-action')!);
      assert.deepEqual(actions(s), [approveFor]);
      const nav = all(s, 'nav button').find((b) => b.textContent?.startsWith('Contracts'))!;
      assert.equal(nav.querySelector('.pill-count')?.textContent, '4');
      assert.equal(nav.querySelector('.pill-waiting') === null, true, 'not amber');
      click(nav);
      assert.deepEqual(s.posted[s.posted.length - 1], { type: 'navigate', route: { screen: 'contracts' } });
    });

    it('keeps the main action of a run blocked for another reason, and opens the gate of a run that already approves the documents', () => {
      const { m, view } = showRun('blocked');
      assert.equal(view.next_step.main?.id, 'resume');
      click(m.container.querySelector('.next-step .main-action')!);
      assert.deepEqual(
        actions(m).map((a) => a.argv),
        [view.allowed.find((a) => a.id === 'resume')!.argv],
      );
      unmount(m);

      const env = fixture('status-blocked-approvals');
      (env.result as RunView).next_step.main = { id: 'open_gate', label: 'Open its gate', short: 'Gate', run_id: 'run-approval', screen: 'contracts' };
      const g = mount();
      deliver({ type: 'snapshot', route: { screen: 'run', runId: 'run-blocked-approvals' }, envelope: env });
      click(g.container.querySelector('.next-step .main-action')!);
      assert.deepEqual(g.posted[g.posted.length - 1], { type: 'navigate', route: { screen: 'contracts', runId: 'run-approval' } });
      assert.deepEqual(actions(g), [], 'no second approval');
    });
  });

  describe('Sidebar', () => {
    /** Mounts the sidebar with the recorded Home. */
    function sidebar(name = 'home', live: 'on' | 'stopped' = 'on'): { m: Mounted; view: HomeView } {
      const m = mount('sidebar');
      const view = fixture(name).result as HomeView;
      deliver({ type: 'home', home: view, live });
      return { m, view };
    }

    it('asks for Home, and draws Start a run, the navigation and the runs in their groups', () => {
      const { m, view } = sidebar();
      assert.deepEqual(m.posted[0], { type: 'ready' });
      assert.deepEqual(
        all(m, '.group-head').map((h) => h.textContent),
        view.sidebar.groups.map((g) => `${g.label} (${g.count})`),
      );
      for (const g of view.sidebar.groups) {
        assert.deepEqual(
          all(m, `[data-group="${g.id}"] [data-run]`).map((r) => r.getAttribute('data-run')),
          g.runs.map((r) => r.run_id),
          g.id,
        );
      }
      assert.deepEqual(all(m, 'nav button').map((b) => b.textContent?.replace(/\d+$/, '')), ['Home', 'Workflows', 'Journeys', 'Contracts', 'Settings']);
      // Workflows opens Start a run.
      click(all(m, 'nav button').find((b) => b.textContent === 'Workflows')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: 'start' } });
      click(m.container.querySelector('button.start-a-run')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: 'start' } });
      click(m.container.querySelector('button.refresh')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'host', command: 'refresh' });
      // The panel's route is marked.
      deliver({ type: 'route', route: { screen: 'settings' } });
      assert.equal(m.container.querySelector('nav [aria-current="page"]')?.textContent, 'Settings');
      assert.equal(m.container.querySelector('.live')?.textContent, 'Live updates on');
    });

    it('shows each row with at most one worded action, the one Go chose, and opens the run on a click', () => {
      const { m, view } = sidebar();
      for (const g of view.sidebar.groups) {
        for (const r of g.runs) {
          const row = m.container.querySelector(`[data-run="${r.run_id}"]`)!;
          assert.equal(row.querySelector('.state')?.textContent, r.state, r.run_id);
          const buttons = [...row.querySelectorAll('button')];
          assert.ok(buttons.length <= 1, `${r.run_id}: one action at most`);
          const want = r.display_status === 'waiting' ? r.next_step.main?.id : r.inline;
          assert.equal(buttons[0]?.getAttribute('data-action') ?? undefined, want, r.run_id);
        }
      }
      click(m.container.querySelector('[data-run="run-running"] [data-action="stop"]')!);
      assert.deepEqual(spawned(m.posted[m.posted.length - 1]), ['stop', 'run-running', '--json']);
      click(m.container.querySelector('[data-run="run-failed"]')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: 'run', runId: 'run-failed' } });
      click(m.container.querySelector('[data-run="run-journeys"]')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: 'journeys', runId: 'run-journeys' } });
    });

    it('selects several runs and stops, abandons or deletes them together, each only where Go allows it (J5.9)', () => {
      const { m } = sidebar();
      click(m.container.querySelector('[data-run="run-running"]')!);
      const opened = m.posted.length;
      click(m.container.querySelector('[data-run="run-stopped"]')!, { metaKey: true });
      click(m.container.querySelector('[data-run="run-abandoned"]')!, { ctrlKey: true });
      assert.equal(m.posted.length, opened, 'a Cmd or Ctrl click selects, and opens nothing');
      assert.deepEqual(all(m, '[aria-selected="true"]').map((r) => r.getAttribute('data-run')), ['run-running', 'run-stopped', 'run-abandoned']);
      act(() => {
        m.container.querySelector('[data-run="run-stopped"]')!.dispatchEvent(new dom.window.MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 10, clientY: 10 }));
      });
      const menu = m.container.querySelector('.context-menu')!;
      // Each item says how many of the selected runs allow it.
      assert.deepEqual([...menu.querySelectorAll('button')].map((b) => b.textContent), ['Stop (1 of 3)', 'Abandon… (1 of 3)', 'Delete… (1 of 3)']);
      click(menu.querySelector('[data-action="abandon"]')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'bulk', action: 'abandon', runs: ['run-running', 'run-stopped', 'run-abandoned'] });
      assert.ok(m.container.querySelector('.context-menu') === null, 'the menu closes');
      // On a row outside the selection, the menu is for that row alone.
      act(() => {
        m.container.querySelector('[data-run="run-completed"]')!.dispatchEvent(new dom.window.MouseEvent('contextmenu', { bubbles: true, cancelable: true }));
      });
      const one = m.container.querySelector('.context-menu')!;
      assert.deepEqual([...one.querySelectorAll('button:disabled')].map((b) => b.getAttribute('data-action')), ['stop', 'abandon']);
      click(one.querySelector('[data-action="delete"]')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'bulk', action: 'delete', runs: ['run-completed'] });
      assert.deepEqual(actions(m), [], 'no action is sent from the menu: the shim asks and runs each');
    });

    it('selects with the keyboard: arrows move, Space selects, Enter opens, Shift+F10 opens the menu', () => {
      const { m } = sidebar();
      const row = (id: string) => m.container.querySelector(`[data-run="${id}"]`) as HTMLElement;
      const key = (el: Element, k: string, init: KeyboardEventInit = {}) =>
        act(() => {
          el.dispatchEvent(new dom.window.KeyboardEvent('keydown', { key: k, bubbles: true, cancelable: true, ...init }));
        });
      const first = all(m, '.run-row')[0] as HTMLElement;
      act(() => first.focus());
      key(first, 'ArrowDown');
      const second = all(m, '.run-row')[1];
      assert.ok(dom.window.document.activeElement === second, 'focus');
      key(second, ' ');
      assert.equal(second.getAttribute('aria-selected'), 'true');
      key(second, 'Enter');
      assert.equal(m.posted[m.posted.length - 1].type, 'navigate');
      key(row('run-running'), 'F10', { shiftKey: true });
      assert.ok(m.container.querySelector('.context-menu'));
      key(row('run-running'), 'Escape');
      assert.ok(m.container.querySelector('.context-menu') === null);
      // Enter or Space on a row's action is the action's own: the row
      // neither opens nor selects, and the button's click goes ahead.
      const running = row('run-running');
      const stop = running.querySelector('.inline-action') as HTMLButtonElement;
      const before = m.posted.length;
      for (const k of ['Enter', ' ']) {
        const e = new dom.window.KeyboardEvent('keydown', { key: k, bubbles: true, cancelable: true });
        act(() => {
          stop.dispatchEvent(e);
        });
        assert.equal(e.defaultPrevented, false, `${JSON.stringify(k)} still clicks the button`);
      }
      assert.equal(m.posted.length, before, 'the row did not open');
      assert.equal(running.getAttribute('aria-selected'), 'false', 'the row was not selected');
      click(stop);
      assert.deepEqual((m.posted[m.posted.length - 1] as { argv?: string[] }).argv, ['stop', 'run-running']);
    });

    it("shows why there is no Home, an action's failure, and the live updates' state with Restart", () => {
      const m = mount('sidebar');
      deliver({ type: 'home', message: 'no prodcaptain binary on PATH', live: 'off' });
      assert.equal(m.container.querySelector('.notice')?.textContent, 'no prodcaptain binary on PATH');
      assert.equal(m.container.querySelector('.live')?.textContent, 'Not connected');
      deliver({ type: 'home', home: fixture('home').result as HomeView, live: 'stopped' });
      click(m.container.querySelector('.live button.restart-watch')!);
      assert.deepEqual(m.posted[m.posted.length - 1], { type: 'host', command: 'restart-watch' });
      deliver({ type: 'failed', message: 'none of the 2 selected runs allows stop' });
      assert.equal(m.container.querySelector('.notice')?.textContent, 'none of the 2 selected runs allows stop');
    });

    it("runs the setup problem's fix from a worded button, only when Go gives it as a command", () => {
      const m = mount('sidebar');
      const view = fixture('home-problem').result as HomeView;
      view.project = null;
      view.setup = { message: 'no profile names the checkout /w', fix: 'prodcaptain profile import <earlier-profile.json>' };
      deliver({ type: 'home', home: view, message: `${view.setup.message}. Fix: ${view.setup.fix}`, live: 'on' });
      assert.equal(m.container.querySelector('.sidebar-fix') === null, true, 'a fix that is text has no button');
      const argv = ['profile', 'import', '/Users/me/.factory/projects/demo.json'];
      view.setup = { message: 'no profile names the checkout /w', fix: `prodcaptain ${argv.join(' ')}`, action: argv, label: 'Import the earlier profile' };
      deliver({ type: 'home', home: view, message: `${view.setup.message}. Fix: ${view.setup.fix}`, live: 'on' });
      const button = m.container.querySelector('.sidebar-fix button.fix-action')!;
      assert.equal(button.textContent, 'Import the earlier profile');
      click(button);
      const sent = actions(m);
      assert.deepEqual(sent, [{ type: 'action', argv }]);
      assert.deepEqual(spawned(sent[0]), [...argv, '--json']);
    });
  });

  // Issue 350 (J1.7, J5.7): the project's setup view, inside Settings, as
  // `prodcaptain setup --review --json` gives it, for three neutral stacks.
  describe('Setup view', () => {
    const buttons = (over: Partial<Record<'diagnose' | 'fix', { available: boolean; when?: string }>> = {}, stop = false): SetupView['buttons'] => [
      { id: 'diagnose', label: 'Diagnose', argv: ['setup', '--diagnose'], available: true, ...over.diagnose },
      { id: 'fix', label: 'Fix', argv: ['setup', '--fix'], available: true, ...over.fix },
      ...(stop ? [{ id: 'stop', label: 'Stop', argv: ['setup', '--stop'], available: true }] : []),
    ];
    const notAllowed = [{ id: 'downloads', allowed: false, text: 'ProdCaptain downloads nothing for this project until you allow it.' }];
    // A Python project in a fresh check environment: never diagnosed, and a
    // delivery waits for downloads.
    const python: SetupView = {
      project: 'py-notes',
      permissions: notAllowed,
      worked_out: [
        { text: 'python 3.12', source: '.python-version' },
        { text: 'prepare with `pip install -r requirements.txt`', source: "the project's own documented command" },
      ],
      repairs: [],
      missing: [
        {
          text: "pip can't download the project's packages; allow downloads with `prodcaptain setup --allow=downloads`.",
          check: 'pytest',
          deliveries: [{ run: 'run-py-1', issue: '12', since: '2026-12-29T10:00:00Z' }],
          answers: [
            { id: 'allow_downloads', label: 'Allow downloads', argv: ['setup', '--allow=downloads', '--fix'], params: { for: 'run-py-1' }, available: true },
            { id: 'check_again', label: 'Check again', argv: ['setup', '--fix'], params: { for: 'run-py-1' }, available: true },
          ],
        },
      ],
      proposals: [],
      diagnosis: null,
      working: null,
      buttons: buttons(),
    };
    // A Go project after a toolchain upgrade: its saved repair depended on
    // the old version, and a fix is on its first check now.
    const working = 'When the fix at work ends, or once you stop it.';
    const golang: SetupView = {
      project: 'go-desk',
      permissions: [{ id: 'downloads', allowed: true, text: 'ProdCaptain may download tools, packages and dependencies into its own folders for this project.' }],
      worked_out: [{ text: 'go 1.27.5', source: 'go.mod' }],
      repairs: [{ id: 'stale-build-files', run: 'run-go-3', at: '2026-12-20T09:00:00Z', versions: 'go1.27.4', text: 'removed build files git ignores that were made for another folder' }],
      missing: [],
      proposals: [{ check: 'go-test', text: 'Write the cache under $TMPDIR.', from: 'go test ./...', command: 'GOCACHE=$TMPDIR/go go test ./...' }],
      diagnosis: {
        at: '2026-12-29T09:00:00Z',
        checks: [
          { id: 'go-test', required: true, state: 'repairable', reason: 'the build files were made by go1.27.4, before the toolchain upgrade', repair: 'stale-build-files' },
          { id: 'go-vet', required: true, state: 'ready', reason: 'it ran and passed' },
        ],
        uncovered: [{ id: 'integration', command: 'go test -tags=integration ./...', runner: 'go', source: 'Makefile', why: 'No check runs the integration suite.' }],
      },
      working: { form: 'fix', check: 'go-test', n: 1, of: 2, since: '2026-12-29T09:05:00Z' },
      buttons: buttons({ diagnose: { available: false, when: working }, fix: { available: false, when: working } }, true),
    };
    // A mobile project whose verifier is unavailable: the iOS simulator is
    // missing for two deliveries, and a run is in progress.
    const busy = 'When run run-busy finishes: a fix waits while a run is in progress in the project.';
    const mobile: SetupView = {
      project: 'tide-app',
      permissions: notAllowed,
      worked_out: [],
      repairs: [],
      missing: [
        {
          text: 'The iOS simulator is not available; install Xcode and run its first launch.',
          check: 'ios-ui',
          deliveries: [
            { run: 'run-m-1', since: '2026-12-27T08:00:00Z' },
            { run: 'run-m-2', issue: '44', since: '2026-12-28T08:00:00Z' },
          ],
          answers: [{ id: 'check_again', label: 'Done: check again', argv: ['setup', '--fix'], available: false, when: busy }],
        },
      ],
      proposals: [],
      diagnosis: {
        at: '2026-12-28T07:00:00Z',
        checks: [
          { id: 'ios-ui', required: true, state: 'operator', reason: 'the iOS simulator is not available', next: 'install Xcode and run its first launch' },
          { id: 'android-ui', required: false, state: 'ready', reason: 'it ran and passed' },
        ],
        uncovered: [],
      },
      working: null,
      run_in_progress: 'run-busy',
      buttons: buttons({ fix: { available: false, when: busy } }),
    };

    function showSetup(view: SetupView, question?: string): Mounted {
      const m = mount();
      const route: Route = question ? { screen: 'settings', view: 'setup', question } : { screen: 'settings', view: 'setup' };
      deliver({ type: 'snapshot', route, envelope: { v: 1, result: view } });
      return m;
    }
    const button = (m: Mounted, selector: string) => m.container.querySelector(selector) as HTMLButtonElement | null;

    for (const [stack, view] of [
      ['Python', python],
      ['Go', golang],
      ['mobile', mobile],
    ] as const) {
      it(`shows the last known setup of a ${stack} project at once, inside Settings, and runs no check until asked`, () => {
        const m = showSetup(view);
        assert.equal(m.container.querySelector('[data-view="setup"] h1')?.textContent, 'Settings', 'inside Settings, no new screen');
        assert.equal(actions(m).length, 0, 'opening it runs nothing');
        const text = m.container.textContent ?? '';
        assert.equal(text.includes(view.project), true, 'the project');
        for (const p of view.permissions) {
          assert.equal(m.container.querySelector(`[data-permission="${p.id}"]`)?.getAttribute('data-allowed'), String(p.allowed), p.id);
        }
        for (const w of view.worked_out) {
          assert.equal(text.includes(w.source), true, `where ${w.text} comes from`);
        }
        if (view.diagnosis) {
          assert.deepEqual(
            all(m, '.setup-results [data-check]').map((c) => `${c.getAttribute('data-check')}:${c.getAttribute('data-state')}`),
            view.diagnosis.checks.map((c) => `${c.id}:${c.state}`),
          );
        } else {
          assert.equal(m.container.querySelector('.no-diagnosis') !== null, true, 'never diagnosed, and it says so');
        }
        // Each outstanding requirement as its question, with the deliveries waiting for it and its answers.
        assert.deepEqual(
          all(m, '.question').map((q) => q.getAttribute('data-check')),
          view.missing.map((q) => q.check),
        );
        for (const q of view.missing) {
          const at = `.question[data-check="${q.check}"]`;
          assert.equal(m.container.querySelector(`${at} .question-text`)?.textContent, q.text);
          assert.deepEqual(
            all(m, `${at} [data-run]`).map((d) => d.getAttribute('data-run')),
            q.deliveries.map((d) => d.run),
          );
          assert.deepEqual(
            all(m, `${at} [data-answer]`).map((b) => b.textContent),
            q.answers.map((a) => a.label),
          );
        }
        // Go's buttons, each enabled only when Go makes it available.
        assert.deepEqual(
          all(m, '.setup-buttons button').map((b) => `${b.getAttribute('data-button')}:${(b as HTMLButtonElement).disabled ? 'held' : 'on'}`),
          view.buttons.map((b) => `${b.id}:${b.available ? 'on' : 'held'}`),
        );
        // One blue button (ADR-017): the first question's first answer, else Fix.
        assert.deepEqual(
          all(m, '[data-view="setup"] button.primary').map((b) => b.getAttribute('data-answer') ?? b.getAttribute('data-button')),
          [view.missing[0]?.answers[0].id ?? 'fix'],
        );
      });
    }

    // A prodcaptain that gives a list as null, as one did for a fresh
    // project's repairs, draws it as empty and keeps the panel drawn.
    it('draws a setup whose lists are null as empty, and keeps the panel', () => {
      const nulls = {
        ...python,
        repairs: null,
        worked_out: null,
        proposals: null,
        missing: [{ ...python.missing[0], deliveries: null }],
        diagnosis: { at: '2026-12-29T09:00:00Z', checks: null, uncovered: null },
      } as unknown as SetupView;
      const m = showSetup(nulls);
      assert.equal(m.container.querySelector('main[data-view="panel"] [data-view="setup"]') !== null, true, 'the view is drawn');
      assert.equal(m.container.querySelector('.question[data-check="pytest"] .deliveries')?.textContent?.includes('No delivery waits'), true);
      assert.equal(all(m, '.setup-results [data-check]').length, 0);
    });

    it('runs Diagnose and Fix with their setup commands, and holds them while one works', () => {
      const m = showSetup(python);
      click(button(m, '[data-button="diagnose"]')!);
      assert.deepEqual(spawned(m.posted[m.posted.length - 1]), ['setup', '--diagnose', '--json']);
      // While Diagnose works, nothing else starts.
      assert.equal(button(m, '[data-button="fix"]')?.disabled, true, 'Fix is held while Diagnose works');
      deliver({ type: 'result', envelope: { v: 1, result: python }, id: lastActionId(m) });
      click(button(m, '[data-button="fix"]')!);
      assert.deepEqual(spawned(m.posted[m.posted.length - 1]), ['setup', '--fix', '--json']);
    });

    it('shows which check the work is on, offers Stop, and says when a held button will be available', () => {
      const m = showSetup(golang);
      assert.equal(m.container.querySelector('.setup-working')?.textContent?.includes('Fixing: check go-test, 1 of 2.'), true, m.container.querySelector('.setup-working')?.textContent ?? '');
      for (const id of ['diagnose', 'fix']) {
        const b = button(m, `[data-button="${id}"]`)!;
        assert.equal(b.disabled, true, `${id} is held`);
        const when = m.container.querySelector(`#${b.getAttribute('aria-describedby')}`);
        assert.equal(when?.textContent, `Diagnose and Fix: ${working}`, `${id} says when, once for both`);
      }
      click(button(m, '[data-button="stop"]')!);
      assert.deepEqual(spawned(m.posted[m.posted.length - 1]), ['setup', '--stop', '--json']);
      // Stop stays available while its command runs: it is never held by the work it stops.
      assert.equal(button(m, '[data-button="stop"]')?.disabled, false);
      // The work moves on: the view shows the next check from the next snapshot.
      deliver({ type: 'snapshot', route: { screen: 'settings', view: 'setup' }, envelope: { v: 1, result: { ...golang, working: { ...golang.working!, check: 'go-vet', n: 2 } } } });
      assert.equal(m.container.querySelector('.setup-working')?.textContent?.includes('check go-vet, 2 of 2'), true);
      // The toolchain upgrade's repair, with the version it depended on, and the proposal only the operator confirms.
      assert.equal(m.container.querySelector('[data-repair="stale-build-files"]')?.textContent?.includes('go1.27.4'), true);
      assert.equal(m.container.querySelector('[data-proposal="go-test"]')?.textContent?.includes('prodcaptain setup --confirm=go-test'), true);
      assert.equal(m.container.querySelector('[data-uncovered="integration"]')?.textContent?.includes('go test -tags=integration ./...'), true);
    });

    it("answers a question with Go's command and params, so the delivery waiting for it continues", () => {
      const m = showSetup(python);
      click(button(m, '.question[data-check="pytest"] [data-answer="allow_downloads"]')!);
      assert.deepEqual(spawned(m.posted[m.posted.length - 1]), ['setup', '--allow=downloads', '--fix', '--for=run-py-1', '--json']);
      deliver({ type: 'result', envelope: { v: 1, result: python }, id: lastActionId(m) });
      click(button(m, '.question[data-check="pytest"] [data-answer="check_again"]')!);
      assert.deepEqual(spawned(m.posted[m.posted.length - 1]), ['setup', '--fix', '--for=run-py-1', '--json']);
      // What the command did, as Go says it.
      deliver({
        type: 'snapshot',
        route: { screen: 'settings', view: 'setup' },
        envelope: { v: 1, result: { ...python, missing: [], changed: 'downloads allowed', continued: ['Run run-py-1 continues: what it waited for is met.'] } },
      });
      assert.equal(m.container.querySelector('.setup-changed')?.textContent, 'Downloads allowed.');
      assert.equal(m.container.querySelector('.setup-continued')?.textContent, 'Run run-py-1 continues: what it waited for is met.');
      assert.equal(m.container.querySelector('.nothing-missing') !== null, true);
    });

    it('holds an answer while a run is in progress, saying when, and opens at the question a delivery waits for', () => {
      const m = showSetup(mobile, 'ios-ui');
      assert.equal(dom.window.document.activeElement?.id, 'question-ios-ui', 'the question takes the focus');
      const answer = button(m, '[data-answer="check_again"]')!;
      assert.equal(answer.disabled, true);
      assert.equal(m.container.querySelector(`#${answer.getAttribute('aria-describedby')}`)?.textContent, `Done: check again: ${busy}`);
      assert.equal(button(m, '[data-button="fix"]')?.disabled, true, 'Fix waits for the run');
      assert.equal(button(m, '[data-button="diagnose"]')?.disabled, false, 'Diagnose, on a copy, does not');
      click(answer);
      assert.equal(actions(m).length, 0, 'a held answer sends nothing');
      // Answered meanwhile: the view says nothing waits for it any more.
      const n = showSetup({ ...mobile, missing: [] }, 'ios-ui');
      assert.equal(n.container.querySelector('.question-answered')?.textContent?.includes('ios-ui'), true);
    });

    it('opens from Home and from This project, and Back to Settings goes back', () => {
      const home = show('home', 'home');
      click(home.container.querySelector('button.review-setup')!);
      assert.deepEqual(home.posted[home.posted.length - 1], { type: 'navigate', route: { screen: 'settings', view: 'setup' } });
      assert.equal(show('home', 'home-no-profile').container.querySelector('button.review-setup') === null, true, 'no project, no setup to review');
      const settings = mount();
      deliver({ type: 'snapshot', route: { screen: 'settings' }, envelope: fixture('config') });
      click(settings.container.querySelector('.project-setup button.review-setup')!);
      assert.deepEqual(settings.posted[settings.posted.length - 1], { type: 'navigate', route: { screen: 'settings', view: 'setup' } });
      const setup = showSetup(python);
      click(setup.container.querySelector('button.back-to-settings')!);
      assert.deepEqual(setup.posted[setup.posted.length - 1], { type: 'navigate', route: { screen: 'settings' } });
      assert.equal([home, settings, setup].every((m) => actions(m).length === 0), true, 'opening the view runs nothing');
    });

    it("opens a pending delivery's question from Waiting for you on Home and in the sidebar (J5.7)", () => {
      const view = fixture('home').result as HomeView;
      const row: RunRow = {
        ...view.runs.waiting[0],
        run_id: 'run-m-1',
        display_status: 'waiting',
        next_step: {
          headline: "This run is blocked: a check can't run here",
          line: 'The iOS simulator is not available; install Xcode and run its first launch.',
          tone: 'attention',
          main: { id: 'answer_setup', label: 'Answer in setup', short: 'Answer', question: 'ios-ui' },
        },
        actions: [],
      };
      const home = { ...view, runs: { ...view.runs, waiting: [row] }, sidebar: { groups: [{ id: 'waiting', label: 'Waiting for you', tone: 'attention', count: 1, runs: [row] }] }, waiting: 1 };
      const want = { type: 'navigate', route: { screen: 'settings', view: 'setup', question: 'ios-ui' } };
      const m = mount();
      deliver({ type: 'snapshot', route: { screen: 'home' }, envelope: { v: 1, result: home } });
      const main = m.container.querySelector('.waiting [data-run="run-m-1"] .main-action')!;
      assert.equal(main.textContent, 'Answer in setup');
      click(main);
      assert.deepEqual(m.posted[m.posted.length - 1], want);
      const s = mount('sidebar');
      deliver({ type: 'home', home, live: 'on' });
      click(s.container.querySelector('[data-run="run-m-1"] [data-action="answer_setup"]')!);
      assert.deepEqual(s.posted[s.posted.length - 1], want);
      assert.equal(actions(m).length + actions(s).length, 0, 'it opens the question, and answers nothing');
    });
  });
});
