// The webview draws Home, Config and Run from the view models Go recorded in
// testdata/viewmodels, and sends only what they give: every message it posts
// passes the shim's router, and every action is a view model's argv or a
// config set of a key the config view names (P22).
import * as assert from 'node:assert/strict';
import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { JSDOM } from 'jsdom';
import { act } from 'react';
import type { Root } from 'react-dom/client';
import { toArgv } from '../../src/commandTable';
import { parseMessage } from '../../src/router';
import { App } from '../../webview/App';
import { place } from '../../webview/layout';
import type { Action, CheckResult, ConfigView, Envelope, HomeView, PanelMessage, Route, RunView, WebviewMessage } from '../../webview/protocol';

// The recorded view models, from out/test/unit.
const viewModels = join(__dirname, '..', '..', '..', '..', 'testdata', 'viewmodels');

function fixture(name: string): Envelope {
  return JSON.parse(readFileSync(join(viewModels, `${name}.json`), 'utf8')) as Envelope;
}

const MARKS: Record<string, string> = { ok: '✓', problem: '✗', warning: '!', skipped: '–' };

/** A mounted webview: what it posted, and what it kept as its state. */
interface Mounted {
  posted: WebviewMessage[];
  states: { route: Route }[];
  container: HTMLElement;
  root: Root;
}

let dom: JSDOM;
// react-dom is loaded once the DOM is in place: it looks for one when it loads.
let createRoot: typeof import('react-dom/client').createRoot;
const mounted: Mounted[] = [];
const globals = globalThis as unknown as Record<string, unknown>;

/** Mounts the app with a fake VS Code API whose messages must pass the shim's router. */
function mount(): Mounted {
  const m: Mounted = { posted: [], states: [], container: dom.window.document.createElement('div'), root: undefined as unknown as Root };
  dom.window.document.body.appendChild(m.container);
  const api = {
    postMessage: (msg: WebviewMessage) => {
      parseMessage(msg); // throws a Refusal for anything the router would refuse
      m.posted.push(msg);
    },
    setState: (s: { route: Route }) => m.states.push(s),
  };
  m.root = createRoot(m.container);
  act(() => m.root.render(<App api={api} />));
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

/** Picks a node on the canvas, as a click does. */
function pick(m: Mounted, id: string): void {
  click(m.container.querySelector(`.react-flow__node[data-id="${id}"]`)!);
}

/**
 * The action of every enabled button inside selector that sends a command:
 * all of them but Keep it, which only closes a question. One that names no
 * action comes out as its text, so no list of actions matches it.
 */
function enabled(m: Mounted, selector: string): string[] {
  return all(m, `${selector} button:not(:disabled):not(.keep)`).map((b) => b.getAttribute('data-action') ?? `no action: ${b.textContent}`);
}

/** Unmounts m, as VS Code does to a hidden webview, which loads again when shown. */
function unmount(m: Mounted): void {
  act(() => m.root.unmount());
  m.container.remove();
  mounted.splice(mounted.indexOf(m), 1);
}

function deliver(msg: PanelMessage): void {
  act(() => {
    dom.window.dispatchEvent(new dom.window.MessageEvent('message', { data: msg }));
  });
}

function show(screen: Route['screen'], name: string): Mounted {
  const m = mount();
  deliver({ type: 'snapshot', route: { screen }, envelope: fixture(name) });
  return m;
}

function click(el: Element): void {
  act(() => {
    el.dispatchEvent(new dom.window.MouseEvent('click', { bubbles: true }));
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
    click(all(m, 'nav button').find((b) => b.textContent === 'Config')!);
    assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: 'config' } });
    assert.deepEqual(actions(m), []);
  });

  for (const name of ['home', 'home-problem']) {
    it(`draws Home from ${name}.json: the project, the progress and each prerequisite's mark and fix`, () => {
      const view = fixture(name).result as HomeView;
      const m = show('home', name);
      const text = m.container.textContent ?? '';
      assert.ok(text.includes(view.project!.id) && text.includes(view.project!.repo!), 'the project');
      assert.ok(text.includes(`${view.progress.runs} runs`), 'the run count');
      for (const w of Object.keys(view.progress.by_workflow)) {
        assert.ok(all(m, '.progress td').some((td) => td.textContent === w), `the progress of ${w}`);
      }
      for (const w of view.workflows) {
        const card = m.container.querySelector(`[data-workflow="${w.name}"]`);
        assert.ok(card, `a card for ${w.name}`);
        for (const c of w.checks) {
          const li: Element | null = card.querySelector(`[data-check="${c.id}"]`);
          assert.equal(li?.querySelector('.mark')?.textContent, MARKS[c.status], `${w.name}: ${c.id} is ${c.status}`);
          // Each problem on its own element, in order: its message, then its fix.
          const drawn: Element[] = li ? [...li.querySelectorAll('.problem')] : [];
          assert.equal(drawn.length, c.problems.length, `${w.name}: ${c.id} draws each problem`);
          c.problems.forEach((p, i) => {
            assert.equal(drawn[i].querySelector('.problem-message')?.textContent, p.message, `${w.name}: ${c.id} problem ${i + 1}'s message`);
            assert.equal(drawn[i].querySelector('.problem-fix code')?.textContent, p.fix, `${w.name}: ${c.id} problem ${i + 1}'s fix`);
          });
        }
        // Run is enabled exactly when Go lists the run action.
        const run = card.querySelector('button.run') as HTMLButtonElement;
        assert.equal(run.disabled, !w.actions.some((a) => a.id === 'run'), `${w.name}: Run enabled`);
      }
      assert.deepEqual(actions(m), []);
    });
  }

  it('home-problem.json shows ✗ and the fix text for gh, and offers no run of the workflows that need it', () => {
    const m = show('home', 'home-problem');
    for (const name of ['develop-issue', 'review-pr']) {
      const card = m.container.querySelector(`[data-workflow="${name}"]`)!;
      assert.equal(card.querySelector('[data-check="tool.gh"] .mark')?.textContent, '✗');
      assert.ok(card.textContent?.includes('https://github.com/cli/cli#installation'));
      assert.equal((card.querySelector('button.run') as HTMLButtonElement).disabled, true);
    }
  });

  it("runs each prerequisite's fix action as exactly its listed CLI command, and nothing for a fix that is text", () => {
    // No shipped workflow's prerequisite has a fix that is a command yet, so
    // a card is given the check doctor recorded with Claude signed out,
    // whose fix is `prodcaptain account login claude 1`.
    const signedOut = fixture('doctor-signed-out').error!.detail as { checks: CheckResult[] };
    const signIn = signedOut.checks.find((c) => c.id === 'accounts.signin')!;
    const env = fixture('home-problem');
    const view = env.result as HomeView;
    view.workflows[0].checks.push(signIn);
    let clicked = 0;
    for (const envelope of [fixture('home'), fixture('home-problem'), env]) {
      const m = mount();
      deliver({ type: 'snapshot', route: { screen: 'home' }, envelope });
      // Each problem's Fix button is looked for on that problem's own element.
      for (const w of (envelope.result as HomeView).workflows) {
        for (const c of w.checks) {
          const drawn = [...m.container.querySelectorAll(`[data-workflow="${w.name}"] [data-check="${c.id}"] .problem`)];
          assert.equal(drawn.length, c.problems.length, `${w.name}: ${c.id} draws each problem`);
          c.problems.forEach((p, i) => {
            const buttons = [...drawn[i].querySelectorAll('button')];
            const where = `${w.name}: ${c.id} problem ${i + 1}`;
            if (!p.action) {
              assert.equal(buttons.length, 0, `${where}: a fix that is text has no button`);
              return;
            }
            assert.equal(buttons.length, 1, `${where}: one Fix button`);
            const before = actions(m).length;
            click(buttons[0]);
            clicked++;
            const sent = actions(m).slice(before);
            assert.deepEqual(sent, [{ type: 'action', argv: p.action }], `${where}: Fix sends only ${p.fix}`);
            assert.equal(['prodcaptain', ...spawned(sent[0]).filter((a) => a !== '--json')].join(' '), p.fix);
          });
        }
      }
    }
    assert.equal(clicked, 1, 'the sign-in fix was clicked');
    assert.deepEqual(signIn.problems[0].action, ['account', 'login', 'claude', '1']);
  });

  it("starts a workflow with Go's run action and the parameters given", () => {
    const m = show('home', 'home');
    const card = m.container.querySelector('[data-workflow="develop-issue"]')!;
    type(card.querySelector('input[name="issue"]') as HTMLInputElement, '47');
    submit(card.querySelector('form')!);
    const sent = actions(m);
    assert.deepEqual(sent, [{ type: 'action', argv: ['run', 'develop-issue'], params: { issue: '47' } }]);
    assert.deepEqual(spawned(sent[0]), ['run', 'develop-issue', 'issue=47', '--json']);
  });

  it('draws Config from config.json: accounts with their sign-in, role defaults, models and budgets', () => {
    const view = fixture('config').result as ConfigView;
    const m = show('config', 'config');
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
    const m = show('config', 'config');
    for (const a of view.accounts) {
      const before = actions(m).length;
      click(m.container.querySelector(`[data-account="${a.provider} ${a.n}"] button.action-login`)!);
      const sent = actions(m).slice(before);
      assert.deepEqual(sent, [{ type: 'action', argv: a.actions[0].argv }]);
      assert.deepEqual(spawned(sent[0]), ['account', 'login', a.provider, String(a.n), '--json']);
    }
  });

  it('saves a changed setting with config set, its value after --', () => {
    const m = show('config', 'config');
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
    const m = show('config', 'config');
    const input = (key: string) => m.container.querySelector(`[data-key="${key}"] input`) as HTMLInputElement;
    const saveButton = (key: string) => m.container.querySelector(`[data-key="${key}"] button`) as HTMLButtonElement;
    const save = (key: string, v: string): number => {
      type(input(key), v);
      submit(m.container.querySelector(`[data-key="${key}"]`)!);
      return lastActionId(m);
    };
    assert.equal(input('budgets.research').value, '3');
    // An edit not saved, in another editor.
    type(input('roles.reviewer.effort'), 'high');
    // Two saves at once: a refused one, and one that clears a budget at its
    // default, which leaves the effective value 3.
    const refused = save('budgets.check_repair', '99');
    const cleared = save('budgets.research', '');
    assert.notEqual(refused, cleared, 'each action has its own id');
    // Another action's outcome comes first, then the refusal, then the
    // success: each editor acts only on its own save's outcome.
    deliver({ type: 'result', envelope: { v: 1, result: {} }, id: cleared + 100 });
    deliver({ type: 'result', envelope: { v: 1, result: {} } });
    deliver({ type: 'result', envelope: { v: 1, error: { kind: 'invalid_input', message: 'budgets.check_repair is over its ceiling of 5' } }, id: refused });
    deliver({ type: 'snapshot', route: { screen: 'config' }, envelope: config });
    assert.equal(input('budgets.research').value, '', 'still waiting for its own outcome');
    deliver({ type: 'result', envelope: { v: 1, result: { key: 'budgets.research', value: 3 } }, id: cleared });
    deliver({ type: 'snapshot', route: { screen: 'config' }, envelope: config });
    assert.equal(input('budgets.research').value, '3', 'the snapshot value, after its save succeeded');
    assert.equal(saveButton('budgets.research').disabled, true, 'nothing left to save');
    assert.equal(input('budgets.check_repair').value, '99', 'the refused save keeps its draft');
    assert.equal(saveButton('budgets.check_repair').disabled, false);
    assert.equal(input('roles.reviewer.effort').value, 'high', 'the other editor keeps its unsaved edit');
    // A refusal from the shim's router answers the save by its id too.
    const again = save('budgets.research', '4');
    deliver({ type: 'refused', message: 'not a command of the table', id: again });
    deliver({ type: 'snapshot', route: { screen: 'config' }, envelope: config });
    assert.equal(input('budgets.research').value, '4', 'a refused save keeps its draft');
  });

  it('settles no save with the outcome of an action an earlier load of the webview sent', () => {
    const config = fixture('config');
    const input = (m: Mounted, key: string) => m.container.querySelector(`[data-key="${key}"] input`) as HTMLInputElement;
    // An action sent by a load of the webview that is then hidden.
    const earlier = (): number => {
      const m = show('config', 'config');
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

    // The earlier action fails after the new load's save is sent: the save
    // waits for its own outcome, and its success shows the snapshot's value.
    let old = earlier();
    let m = show('config', 'config');
    let mine = saveResearch(m);
    assert.notEqual(mine, old, 'a new load gives its actions new ids');
    deliver({ type: 'result', envelope: { v: 1, error: { kind: 'account_refused', message: 'sign-in failed' } }, id: old });
    deliver({ type: 'snapshot', route: { screen: 'config' }, envelope: config });
    deliver({ type: 'result', envelope: { v: 1, result: { key: 'budgets.research', value: 3 } }, id: mine });
    deliver({ type: 'snapshot', route: { screen: 'config' }, envelope: config });
    assert.equal(input(m, 'budgets.research').value, '3', "its own success shows the snapshot's value");
    unmount(m);

    // The earlier action succeeds before the new load's save is sent: the
    // save is not settled by it, and its own refusal keeps the draft.
    old = earlier();
    m = show('config', 'config');
    deliver({ type: 'result', envelope: { v: 1, result: {} }, id: old });
    mine = saveResearch(m);
    assert.notEqual(mine, old, 'a new load gives its actions new ids');
    deliver({ type: 'snapshot', route: { screen: 'config' }, envelope: config });
    assert.equal(input(m, 'budgets.research').value, '', 'still waiting for its own outcome');
    deliver({ type: 'refused', message: 'not a command of the table', id: mine });
    deliver({ type: 'snapshot', route: { screen: 'config' }, envelope: config });
    assert.equal(input(m, 'budgets.research').value, '', 'its own refusal keeps the draft');
  });

  it("shows a command's error instead of its screen, and an action's error as a notice", () => {
    const m = mount();
    const failed = fixture('doctor-problem');
    deliver({ type: 'snapshot', route: { screen: 'config' }, envelope: failed });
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
    assert.ok(all(m, 'button.run').length > 0, 'the snapshot has actions');
    deliver({ type: 'snapshot-failed', route: { screen: 'config' }, message: 'prodcaptain printed no JSON envelope' });
    // Only the navigation is left; the route that failed shows why.
    // Compared as text: a failed assertion on DOM elements would make assert
    // walk the whole jsdom window.
    assert.deepEqual(all(m, 'button').filter((b) => !b.closest('nav')).map((b) => b.textContent), []);
    assert.equal(all(m, 'input').length, 0);
    assert.equal(m.container.querySelector('.error h1')?.textContent, 'Config');
    assert.equal(m.container.querySelector('.error [role="alert"]')?.textContent, 'prodcaptain printed no JSON envelope');
    // The route kept for a restored panel is the one that failed.
    assert.deepEqual(m.states[m.states.length - 1], { route: { screen: 'config' } });
    // A new snapshot draws its screen again.
    deliver({ type: 'snapshot', route: { screen: 'home' }, envelope: fixture('home') });
    assert.ok(all(m, 'button.run').length > 0);
  });

  // Every recorded `status --graph`, one per status J5.1 names.
  const runStates = readdirSync(viewModels).flatMap((f) => /^status-(.+)\.json$/.exec(f)?.[1] ?? []);

  describe('allowedActions', () => {
    it('has a recorded run for every status', () => {
      const statuses = new Set(runStates.map((s) => (fixture(`status-${s}`).result as RunView).status));
      for (const s of ['running', 'approval', 'form', 'terminal', 'blocked', 'quota', 'stopped', 'interrupted', 'failed', 'completed', 'abandoned']) {
        assert.ok(statuses.has(s), `no recorded ${s} run`);
      }
    });

    for (const state of runStates) {
      it(`enables exactly the actions status-${state}.json allows, in the top bar and on each node`, () => {
        const { m, view } = showRun(state);
        const ids = (actions: Action[]) => actions.map((a) => a.id).sort();
        // Approve and answer are the parked step's own: its panel shows what
        // they act on, the gate's diff or the question.
        const parkIds = ['approve', 'answer'];
        const runIds = ids(view.allowed.filter((a) => !parkIds.includes(a.id)));
        // The panel also resumes with changes, when Go's resume takes any.
        const withChanges = view.allowed.filter((a) => a.id === 'resume' && a.params).map((a) => a.id);
        // With a node picked: the run's actions and the node's, in the top
        // bar and the panel. At the parked step: Approve at the gate; Back
        // and Skip at a question, whose Answer waits for the answer's text.
        const check = (node: RunView['graph']['nodes'][number]) => {
          const want = [...runIds, ...ids(node.actions)].sort();
          assert.deepEqual(enabled(m, '.top-bar').sort(), want, `${node.id}: the top bar`);
          const parked = node.id !== view.park?.step ? [] : view.park.kind === 'approval' ? ['approve'] : view.park.kind === 'form' ? ['answer', 'answer'] : [];
          assert.deepEqual(enabled(m, '.node-panel').sort(), [...want, ...withChanges, ...parked].sort(), `${node.id}: the node panel`);
        };
        const waiting = view.park && parkIds.some((id) => view.allowed.some((a) => a.id === id)) ? view.park.step : undefined;
        if (waiting) {
          // Before any pick, the panel shows the step waiting for an approval or an answer.
          check(view.graph.nodes.find((n) => n.id === waiting)!);
        } else {
          // With no node picked, only the run's own actions.
          assert.deepEqual(enabled(m, '.top-bar').sort(), runIds);
          assert.deepEqual(enabled(m, '.node-panel'), []);
        }
        for (const node of view.graph.nodes) {
          pick(m, node.id);
          check(node);
        }
        assert.deepEqual(actions(m), []);
      });
    }
  });

  it("runs each allowed action as exactly its argv, from the top bar and the node panel, one at a time", () => {
    for (const state of ['running', 'stopped', 'completed', 'abandoned']) {
      const { m, view } = showRun(state);
      const node = view.graph.nodes.find((n) => n.actions.length > 0) ?? view.graph.nodes[0];
      pick(m, node.id);
      for (const place of ['.top-bar', '.node-panel']) {
        for (const a of [...view.allowed, ...node.actions]) {
          const before = actions(m).length;
          click(m.container.querySelector(`${place} [data-action="${a.id}"]`)!);
          if (a.id === 'abandon' || a.id === 'delete') {
            // Abandon and delete ask first: nothing is sent until it is confirmed.
            assert.equal(actions(m).length, before);
            click(m.container.querySelector(`${place} button.keep`)!);
            assert.equal(actions(m).length, before);
            click(m.container.querySelector(`${place} [data-action="${a.id}"]`)!);
            click(m.container.querySelector(`${place} button.confirm-${a.id}`)!);
          }
          assert.deepEqual(actions(m).slice(before), [{ type: 'action', argv: a.argv }], `${state} ${place} ${a.id}`);
          // Until its outcome comes, no other action can be sent.
          assert.deepEqual([...enabled(m, '.top-bar'), ...enabled(m, '.node-panel')], [], `${state} ${place} ${a.id}: waiting`);
          deliver({ type: 'result', envelope: { v: 1, result: {} }, id: lastActionId(m) });
        }
      }
    }
    // A question already open, and the resume with changes, wait as well.
    const { m } = showRun('interrupted');
    pick(m, 'checks/repair');
    click(m.container.querySelector('.top-bar [data-action="abandon"]')!);
    assert.ok(enabled(m, '.top-bar').includes('abandon'), 'the confirmation can be answered');
    click(m.container.querySelector('.node-panel [data-action="stop"]')!);
    assert.equal(all(m, '.confirm-abandon:disabled, .resume-with button[type="submit"]:disabled').length, 2);
    assert.deepEqual([...enabled(m, '.top-bar'), ...enabled(m, '.node-panel')], []);
  });

  it("deletes only a closed run, and only once its own question is answered", () => {
    for (const state of runStates) {
      const { m, view } = showRun(state);
      const closed = view.status === 'completed' || view.status === 'abandoned';
      assert.equal(enabled(m, '.top-bar').includes('delete'), closed, `${state}: Delete enabled`);
    }
    const { m, view } = showRun('abandoned');
    click(m.container.querySelector('.top-bar [data-action="delete"]')!);
    assert.match(m.container.querySelector('.top-bar .confirm')?.textContent ?? '', /Delete this run's folder\? This can't be undone\./);
    assert.equal(m.container.querySelector('.top-bar button.confirm-abandon'), null, 'only the delete question is open');
    assert.deepEqual(actions(m), []);
    click(m.container.querySelector('.top-bar button.confirm-delete')!);
    assert.deepEqual(actions(m), [{ type: 'action', argv: ['delete', view.run_id] }]);
  });

  for (const state of runStates) {
    it(`draws every step of status-${state}.json with its state and badges`, () => {
      const { m, view } = showRun(state);
      const drawn = all(m, '.step');
      assert.deepEqual(drawn.map((d) => d.getAttribute('data-step')).sort(), view.graph.nodes.map((n) => n.id).sort());
      for (const n of view.graph.nodes) {
        const el = drawn.find((d) => d.getAttribute('data-step') === n.id)!;
        assert.equal(el.querySelector('.step-state')?.textContent, n.state, n.id);
        const badges = [...el.querySelectorAll('.badge')].map((b) => b.textContent);
        for (const b of n.badges) {
          assert.ok(badges.includes(b), `${n.id} has the badge ${b}`);
        }
      }
    });
  }

  it("draws a loop's pass and repairs, and what the picked node ran on and how it ended", () => {
    // The interrupted run is in its check loop's first pass, with its repair.
    const { m } = showRun('interrupted');
    const checks = m.container.querySelector('.step[data-step="checks"]')!;
    assert.deepEqual([...checks.querySelectorAll('.badge')].map((b) => b.textContent), ['pass 1 of 6', 'repair 1 of 2']);

    // What the picked node ran on and how it ended, through a refresh too.
    const failed = showRun('failed');
    pick(failed.m, 'implement');
    const fact = (name: string) => failed.m.container.querySelector(`.node-panel [data-fact="${name}"] dd`)?.textContent;
    const facts = () => ['Role', 'CLI', 'Model', 'Account', 'Last run', 'Tokens'].map(fact);
    const want = ['implementer', 'claude', 'opus', '1', 'success in 1 min 1 s', '1200 in, 300 out'];
    assert.deepEqual(facts(), want);
    deliver({ type: 'snapshot', route: { screen: 'run', runId: failed.view.run_id }, envelope: fixture('status-failed') });
    assert.deepEqual(facts(), want);
    assert.ok(failed.m.container.querySelector('.top-bar')?.textContent?.includes(failed.view.reason!));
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

  it("shows the run's parameters and captured values, and the skill's output", () => {
    const { m, view } = showRun('failed');
    const value = (name: string) => m.container.querySelector(`[data-variable="${name}"] pre`)?.textContent;
    assert.equal(value('issue'), view.params!.issue);
    assert.deepEqual(JSON.parse(value('opened')!), { number: '8' });
    assert.equal(value('scope'), "the review's");
    assert.equal(m.container.querySelector('.run-output'), null, 'no output yet');
    const done = fixture('status-completed');
    (done.result as RunView).summary = { handoff: { summary: 'Read the code.', operator_actions: ['read it'] } };
    deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: done });
    assert.match(m.container.querySelector('.run-output')?.textContent ?? '', /Read the code\..*read it/);
    // The pull request the run opened, from its summary.
    (done.result as RunView).summary = { pr: { number: 8, url: 'https://github.com/example/sample/pull/8' } };
    deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: done });
    assert.equal(m.container.querySelector('.run-output .run-pr a')?.getAttribute('href'), 'https://github.com/example/sample/pull/8');
  });

  it('opens on the step waiting for an approval or an answer, and lets a pick of another step win until asked back', () => {
    for (const [state, panel, label] of [
      ['approval', '.gate-panel', 'Show the documents to approve'],
      ['form', '.form-panel', 'Show the question'],
    ]) {
      const { m, view } = showRun(state);
      // No click: the parked step is picked, and its panel shows what it waits for.
      assert.ok(m.container.querySelector(`.node-panel ${panel}`), `${state}: the parked step's panel shows at once`);
      assert.equal(m.container.querySelector('.node-panel code')?.textContent, view.park!.step, state);
      assert.equal(m.container.querySelector('button.show-waiting'), null, `${state}: nothing to go back to`);
      // The operator's pick wins.
      const other = view.graph.nodes.find((n) => n.id !== view.park!.step && !view.graph.nodes.some((c) => c.parent === n.id))!;
      pick(m, other.id);
      assert.equal(m.container.querySelector(`.node-panel ${panel}`), null, `${state}: another step's panel`);
      assert.equal(m.container.querySelector('.node-panel code')?.textContent, other.id, state);
      // A snapshot keeps the pick.
      deliver({ type: 'snapshot', route: { screen: 'run', runId: view.run_id }, envelope: fixture(`status-${state}`) });
      assert.equal(m.container.querySelector('.node-panel code')?.textContent, other.id, `${state}: after a snapshot`);
      const back = m.container.querySelector('button.show-waiting')!;
      assert.equal(back.textContent, label, state);
      click(back);
      assert.ok(m.container.querySelector(`.node-panel ${panel}`), `${state}: back at the parked step`);
      assert.deepEqual(actions(m), [], `${state}: nothing sent`);
    }
    // A run that waits for neither picks nothing.
    const { m } = showRun('blocked');
    assert.equal(m.container.querySelector('.node-panel h2'), null);
    assert.equal(m.container.querySelector('button.show-waiting'), null);
  });

  it('approves the contracts gate at the revision it shows, with no Reject', () => {
    const { m, view } = showRun('approval');
    const panel = m.container.querySelector('.node-panel .gate-panel')!;
    assert.match(panel.querySelector('.gate-diff')?.textContent ?? '', /\+v2/);
    assert.deepEqual(all(m, '.gate-docs [data-doc]').map((d) => d.getAttribute('data-doc')), ['docs/architecture.md']);
    // Approve and Stop; no button rejects.
    const labels = all(m, '.node-panel button').map((b) => b.textContent ?? '');
    assert.ok(labels.includes('Approve') && labels.includes('Stop'), `the panel offers ${labels}`);
    assert.ok(!labels.some((l) => /reject/i.test(l)), `the panel offers ${labels}`);
    click(panel.querySelector('[data-action="approve"]')!);
    const approve = view.allowed.find((a) => a.id === 'approve')!;
    const sent = actions(m);
    assert.deepEqual(sent, [{ type: 'action', argv: approve.argv }]);
    assert.deepEqual(spawned(sent[0]), ['approve', 'run-approval', `--sha256=${'a'.repeat(64)}`, '--json']);
  });

  it('answers a question with the option picked, or goes back or skips it', () => {
    const { m } = showRun('form');
    const panel = () => m.container.querySelector('.node-panel .form-panel')!;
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

  it('resumes on another role, provider, model or account with only the values given', () => {
    const { m } = showRun('stopped');
    pick(m, 'review/review');
    const form = m.container.querySelector('.resume-with form')!;
    choose(form.querySelector('select[name="role"]') as HTMLSelectElement, 'reviewer');
    type(form.querySelector('input[name="model"]') as HTMLInputElement, 'opus');
    submit(form);
    const sent = actions(m);
    assert.deepEqual(sent, [{ type: 'action', argv: ['resume', 'run-stopped'], params: { role: 'reviewer', model: 'opus' } }]);
    assert.deepEqual(spawned(sent[0]), ['resume', 'run-stopped', '--role=reviewer', '--model=opus', '--json']);
    // At an interactive step resume opens a terminal, and takes no change.
    const terminal = showRun('terminal');
    pick(terminal.m, 'discuss');
    assert.equal(terminal.m.container.querySelector('.resume-with'), null);
  });

  it("launches a workflow on an issue picked from GitHub's open ones, once", () => {
    const m = show('home', 'home');
    const card = m.container.querySelector('[data-workflow="develop-issue"]')!;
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

  it('launches a skill from the choices Go gives (J10.1)', () => {
    const m = show('home', 'home');
    const form = m.container.querySelector('[data-workflow="run-skill"] form')!;
    choose(form.querySelector('select[name="skill"]') as HTMLSelectElement, 'code-review');
    assert.equal((form.querySelector('select[name="class"]') as HTMLSelectElement).value, 'edit', "the workflow's default");
    choose(form.querySelector('select[name="class"]') as HTMLSelectElement, 'read-only');
    submit(form);
    assert.deepEqual(actions(m), [{ type: 'action', argv: ['run', 'run-skill'], params: { skill: 'code-review', class: 'read-only', schema: 'handoff' } }]);
  });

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
    // Done is its own button; every other option is a suggestion to pick (J9.4).
    assert.deepEqual(
      all(m, '.builder-question .form-options input').map((i) => i.getAttribute('value')),
      form.options.filter((o) => o !== 'Done'),
      `question ${n}'s suggestions`,
    );
    assert.ok(builder.querySelector('[data-reply="done"]'), `question ${n}: Done`);
    assert.deepEqual(all(m, '.builder-question .form-open li').map((l) => l.textContent), form.open_questions, `question ${n}'s open questions`);
    // The answer box starts empty at each new question.
    assert.equal((builder.querySelector('textarea[name="form-text"]') as HTMLTextAreaElement).value, '', `question ${n}'s answer box`);
    // The graph is the one Go drew from the answers so far.
    const nodes = view.journeys?.nodes ?? [];
    assert.deepEqual(all(m, '.journey-canvas [data-node]').map((d) => d.getAttribute('data-node')).sort(), nodes.map((d) => d.id).sort(), `question ${n}'s graph`);
    for (const node of nodes) {
      assert.ok(builder.querySelector(`[data-node="${node.id}"]`)?.textContent?.includes(node.label), `${node.id} shows ${node.label}`);
    }
    if (nodes.length === 0) {
      assert.ok(builder.querySelector('.journey-canvas.empty'), 'an empty graph says so');
    }
    // jsdom has no layout, so React Flow draws no edges here: the real page
    // checks them (test/integration/journeys.test.ts).
  }

  it('updates the open Journey builder after each answer: the next question beside the graph it drew (J9.2, J9.3)', () => {
    const { m, view } = showBuilder(1);
    const route = { screen: 'journeys' as const, runId: view.run_id };
    checkBuilder(m, 1);
    for (const n of [2, 3]) {
      // The operator answers the question shown; the run's next snapshot follows.
      const before = fixture(`status-journeys-${n - 1}`).result as RunView;
      const pick = (before.park!.data as { options: string[] }).options[0];
      click(m.container.querySelector(`.builder-question input[value="${pick}"]`)!);
      click(m.container.querySelector('.builder-question [data-reply="answer"]')!);
      assert.deepEqual(spawned(actions(m).pop()), ['answer', view.run_id, '--json', '--', JSON.stringify({ action: 'answer', text: pick })]);
      deliver({ type: 'result', envelope: { v: 1, result: {} }, id: lastActionId(m) });
      deliver({ type: 'snapshot', route, envelope: fixture(`status-journeys-${n}`) });
      checkBuilder(m, n);
    }
  });

  it("answers in the Journey builder only with prodcaptain answer: Answer, Back, Skip and Done (J9.2, J9.5)", () => {
    const { m, view } = showBuilder(2);
    const answer = view.allowed.find((a) => a.id === 'answer')!;
    const button = (reply: string) => m.container.querySelector(`.builder-question [data-reply="${reply}"]`) as HTMLButtonElement;
    // Every enabled button of the question but Open the run, which only
    // navigates, sends the answer action; the graph's are its zoom controls,
    // which send nothing.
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
      // Each press sends exactly one action: this reply's answer.
      const sent = actions(m);
      assert.equal(sent.length, i + 1, `${reply} sends one action`);
      assert.deepEqual(sent[i], { type: 'action', argv: answer.argv, params: { answer: json } }, reply);
      assert.deepEqual(spawned(sent[i]), ['answer', 'run-journeys', '--json', '--', json], reply);
      deliver({ type: 'result', envelope: { v: 1, result: {} }, id: lastActionId(m) });
    }
    assert.equal(actions(m).length, replies.length, 'one action per press, and nothing else');
    click(m.container.querySelector('.open-run')!);
    assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: 'run', runId: 'run-journeys' } });
  });

  it('approves at the gate from the Journey builder, stops or abandons the run there, and shows its pull request once done (J9.5)', () => {
    // The journey-builder run past Done, parked at its contracts gate.
    const builder = fixture('status-journeys-3');
    const gate = fixture('status-approval').result as RunView;
    const view = builder.result as RunView;
    const atGate: RunView = {
      ...view,
      status: 'approval',
      step: 'docs/gate',
      park: { ...gate.park!, step: 'docs/gate' },
      allowed: gate.allowed.map((a) => ({ ...a, argv: a.argv.map((w) => (w === gate.run_id ? view.run_id : w)) })),
    };
    const m = mount();
    const route = { screen: 'journeys' as const, runId: view.run_id };
    deliver({ type: 'snapshot', route, envelope: { ...builder, result: atGate } });
    const panel = m.container.querySelector('.builder-question .gate-panel')!;
    assert.ok(panel, 'the gate panel shows on the Journey builder screen');
    assert.match(panel.querySelector('.gate-diff')?.textContent ?? '', /\+v2/);
    assert.equal(m.container.querySelector('.builder-waiting'), null);
    click(panel.querySelector('[data-action="approve"]')!);
    assert.deepEqual(spawned(actions(m).pop()), ['approve', view.run_id, `--sha256=${'a'.repeat(64)}`, '--json']);
    deliver({ type: 'result', envelope: { v: 1, result: {} }, id: lastActionId(m) });
    // Stop and Abandon are there too; Abandon asks first.
    assert.deepEqual(enabled(m, '.builder-controls').sort(), ['abandon', 'resume', 'stop']);
    click(m.container.querySelector('.builder-controls [data-action="stop"]')!);
    assert.deepEqual(spawned(actions(m).pop()), ['stop', view.run_id, '--json']);
    deliver({ type: 'result', envelope: { v: 1, result: {} }, id: lastActionId(m) });
    const before = actions(m).length;
    click(m.container.querySelector('.builder-controls [data-action="abandon"]')!);
    assert.equal(actions(m).length, before, 'Abandon asks first');
    click(m.container.querySelector('.builder-controls button.confirm-abandon')!);
    assert.deepEqual(spawned(actions(m).pop()), ['abandon', view.run_id, '--json']);
    deliver({ type: 'result', envelope: { v: 1, result: {} }, id: lastActionId(m) });
    // Once done: the pull request, and what is left to do.
    const done: RunView = {
      ...view,
      status: 'completed',
      step: 'docs/release',
      park: undefined,
      allowed: [],
      summary: { pr: { number: 12, url: 'https://github.com/example/sample/pull/12' }, handoff: { summary: 'wrote', operator_actions: ['read the journeys document in the pull request, then merge it'] } },
    };
    deliver({ type: 'snapshot', route, envelope: { ...builder, result: done } });
    const link = m.container.querySelector('.builder-question .run-pr a')!;
    assert.equal(link.getAttribute('href'), 'https://github.com/example/sample/pull/12');
    assert.equal(link.textContent, '#12');
    assert.deepEqual(all(m, '.builder-todo li').map((l) => l.textContent), ['read the journeys document in the pull request, then merge it']);
  });

  it("opens a journey-builder run's builder from its run screen", () => {
    const { m } = showRun('journeys-1');
    click(m.container.querySelector('button.open-builder')!);
    assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: 'journeys', runId: 'run-journeys' } });
    const { m: other } = showRun('form');
    assert.equal(other.container.querySelector('button.open-builder'), null, 'only a journey-builder run has a builder');
  });

  it("draws Home's User journeys from home.json: the issues and pull requests citing each, and the document's approval", () => {
    const view = fixture('home').result as HomeView;
    const m = show('home', 'home');
    const part = m.container.querySelector('.journeys')!;
    assert.ok(part.querySelector('.journeys-document')?.textContent?.includes('Not approved'), 'the approval state');
    for (const j of view.journeys.list) {
      const li = part.querySelector(`[data-journey="${j.id}"]`)!;
      assert.ok(li.textContent?.includes(`${j.id} — ${j.title}`), `${j.id}'s title`);
      assert.deepEqual(
        [...li.querySelectorAll('[data-citation]')].map((c) => c.getAttribute('data-citation')),
        j.cited_by.map((c) => String(c.number)),
        `${j.id}'s citations`,
      );
    }
    const pr = part.querySelector('[data-journey="J1"] [data-citation="8"]')!;
    assert.equal(pr.querySelector('a')?.getAttribute('href'), 'https://github.com/example/sample/pull/8');
    assert.ok(pr.textContent?.includes('(pull request, merged) cites J1'), pr.textContent ?? '');
    // The open journey-builder run's builder.
    click(part.querySelector('button.open-builder')!);
    assert.deepEqual(m.posted[m.posted.length - 1], { type: 'navigate', route: { screen: 'journeys', runId: view.journeys.builder!.run_id } });
    assert.deepEqual(actions(m), []);
  });

  it("says the citations couldn't be read, and calls no journey uncited, when GitHub's read failed (home-problem.json)", () => {
    const view = fixture('home-problem').result as HomeView;
    assert.ok(view.journeys.citations_problem, 'the recorded Home has a failed read');
    const m = show('home', 'home-problem');
    assert.equal(m.container.querySelector('.journeys .citations-problem')?.textContent, view.journeys.citations_problem);
    assert.equal(all(m, '.journeys .uncited').length, 0, 'no journey is said to be uncited');
    assert.equal(all(m, '.journeys [data-journey]').length, view.journeys.list.length, 'every journey is still shown');
  });

  it("draws Home's Design and Backlog part, with the Feature intake and Plan to issues cards", () => {
    const view = fixture('home').result as HomeView;
    const m = show('home', 'home');
    const part = m.container.querySelector('.design-backlog')!;
    const runs = view.design_backlog.design.runs;
    assert.ok(part.querySelector('[data-stage="design"]')?.textContent?.startsWith(`${runs} ${runs === 1 ? 'run' : 'runs'}`), 'the design runs');
    assert.ok(part.querySelector('[data-stage="backlog"]')?.textContent?.startsWith('0 runs'), 'the backlog runs');
    // The ledger's items by status: pending and failed ones are not published.
    assert.equal(part.querySelector('[data-stage="issues"]')?.previousElementSibling?.textContent, 'Plan items, by publication status');
    assert.ok(!part.textContent?.includes('Issues published'), 'no row calls every item published');
    assert.deepEqual(all(m, '.design-backlog [data-workflow]').map((c) => c.getAttribute('data-workflow')), ['feature-intake', 'plan-to-issues']);
    // Each card is drawn once, in this part.
    for (const name of view.design_backlog.cards) {
      assert.equal(all(m, `[data-workflow="${name}"]`).length, 1, name);
    }
    // Feature intake's launch form: a goal, an issue from the picker, and
    // the paths it presets, automatic first (J2.1).
    const intake = part.querySelector('[data-workflow="feature-intake"]')!;
    assert.ok(!(intake.querySelector('button.run') as HTMLButtonElement).disabled, 'feature intake runs');
    assert.ok(intake.querySelector('input[name="goal"]'), 'a goal');
    assert.equal(intake.querySelector('input[name="issue"]')?.closest('.param')?.querySelector('button.pick')?.textContent, 'List open issues');
    const path = intake.querySelector('select[name="path"]') as HTMLSelectElement;
    assert.deepEqual(Array.from(path.options).map((o) => o.textContent), ['auto', 'architecture', 'standard_design', 'direct', 'stop']);
    assert.equal(path.value, 'auto');
    assert.ok(!(part.querySelector('[data-workflow="plan-to-issues"] button.run') as HTMLButtonElement).disabled, 'plan-to-issues runs');
  });

  it('draws the Journeys screen from Home: the journeys, and the journey-builder card', () => {
    const m = show('journeys', 'home');
    assert.ok(m.container.querySelector('.journeys [data-journey="J1"]'), 'the journeys');
    assert.ok(m.container.querySelector('[data-workflow="journey-builder"] button.run'), "the journey builder's launch form");
    assert.deepEqual(actions(m), []);
  });
});
