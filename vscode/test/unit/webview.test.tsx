// The webview draws Home and Config from the view models Go recorded in
// testdata/viewmodels, and sends only what they give: every message it posts
// passes the shim's router, and every action is a view model's argv or a
// config set of a key the config view names (P22).
import * as assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { JSDOM } from 'jsdom';
import { act } from 'react';
import type { Root } from 'react-dom/client';
import { toArgv } from '../../src/commandTable';
import { parseMessage } from '../../src/router';
import { App } from '../../webview/App';
import type { CheckResult, ConfigView, Envelope, HomeView, PanelMessage, Route, WebviewMessage } from '../../webview/protocol';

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

describe('webview', () => {
  before(() => {
    dom = new JSDOM('<!DOCTYPE html><body></body>');
    globals.window = dom.window;
    globals.document = dom.window.document;
    globals.IS_REACT_ACT_ENVIRONMENT = true;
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
    submit(card.querySelector('form.run-form')!);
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
});
