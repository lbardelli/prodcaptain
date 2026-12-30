// The Run screen in VS Code, end to end (J5.1–J5.6, J10.1, P20): the tests
// click the real webview, whose buttons run the real prodcaptain on a real run,
// with only the agent CLI a stub that works until it is told to finish.
import * as assert from 'node:assert/strict';
import { existsSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import type { Browser, Frame } from 'playwright-core';
import * as vscode from 'vscode';
import { request } from '../../src/commandTable';
import type { Api } from '../../src/extension';
import type { RunView } from '../../webview/protocol';
import { api, connect, panelSize as resize, until, webview } from './support';

const work = process.env.PRODCAPTAIN_TEST_CLAUDE ?? '';
const DRAFT = 'read-only/draft';
const PROMPT = 'read-only/prompt';
const PINS = 'read-only/pins';

/** The model each launch of the stub agent was given, '' for none. */
function models(): string[] {
  const file = join(work, 'launches');
  return existsSync(file) ? readFileSync(file, 'utf8').split('\n').slice(0, -1) : [];
}

/** How many times the stub agent has been started. */
const launches = () => models().length;

describe('the Run screen against a real run', function () {
  this.timeout(180000);
  let a: Api;
  let browser: Browser;
  let page: Frame;

  before(async () => {
    a = await api();
    await a.ready();
    browser = await connect();
  });

  after(async () => {
    await browser?.close();
  });

  /** The run as the CLI shows it. */
  async function status(id: string): Promise<RunView> {
    const env = await a.runner!.run(request('status-graph', { run: id }));
    assert.equal(env.error, undefined, JSON.stringify(env));
    return env.result as RunView;
  }

  /** Waits until the CLI and the canvas both show the run in this status. */
  async function shows(id: string, want: string): Promise<RunView> {
    const view = await until(async () => {
      const v = await status(id);
      return v.status === want && v;
    }, 30000, `run ${id} to be ${want}`);
    await until(
      async () =>
        (await page.locator('.run-header .subtitle').textContent())?.includes(id) &&
        (await page.locator('.run-header .pill').getAttribute('data-status')) === view.display_status,
      30000,
      `the Run screen to show run ${id} as ${view.display_status}`,
    );
    return view;
  }

  /** Starts a skill from Start a run; its Run screen opens. */
  async function start(skill: string, permission: string): Promise<string> {
    await vscode.commands.executeCommand('prodcaptain.startRun', 'run-skill');
    page = await webview(browser);
    const card = page.locator('.workflow-form[data-workflow="run-skill"]');
    await card.locator('select[name="skill"]').selectOption(skill);
    await card.locator('select[name="class"]').selectOption(permission);
    await card.locator('button.start-run-button').click();
    await page.locator('.run-screen').waitFor();
    return a.panel.current.runId ?? '';
  }

  /** Starts a read-only skill, whose agent then works until it is told to finish. */
  async function launch(): Promise<string> {
    const before = launches();
    const id = await start('code-review', 'read-only');
    await until(() => launches() > before, 30000, 'the agent to start');
    await shows(id, 'running');
    return id;
  }

  /**
   * Runs an action from the run's controls, or with the next-step bar's main
   * action when it is that one, and waits for the agent when it starts one.
   * Stop is beside More actions while the run allows it; the others are in
   * the menu. Abandon asks first.
   */
  /**
   * Runs action from the next-step bar, or from the run's controls where the
   * layout puts it: Stop and Abandon in the header while the run allows them,
   * re-running from a step on This step, the others under More actions.
   */
  async function click(place: 'controls' | 'main', action: string): Promise<void> {
    const before = launches();
    const header = page.locator(`.run-header .run-controls > [data-action="${action}"]`);
    if (place === 'main') {
      await page.locator(`.next-step .main-action[data-main="${action}"]`).click();
    } else if (action === 'resume_from') {
      await page.locator('.this-step .step-actions [data-action="resume_from"]').click();
    } else if (await header.count()) {
      await header.click();
    } else {
      await openMenu();
      await page.locator(`.run-header .menu [data-action="${action}"]`).click();
    }
    if (action === 'abandon') {
      await page.locator('[role="dialog"] .confirm-abandon').click();
    }
    if (['resume', 'resume_from', 'rerun'].includes(action)) {
      await until(() => launches() > before, 30000, `${action} from the ${place} to start the agent`);
    }
  }

  async function openMenu(): Promise<void> {
    if ((await page.locator('.run-header .menu').count()) === 0) {
      await page.locator('.run-header button.more').click();
    }
  }

  /** Picks a step on the canvas. */
  async function pick(step: string): Promise<void> {
    await page.locator('.react-flow__controls-fitview').click();
    await page.locator(`.react-flow__node[data-id="${step}"]`).click();
    await page.locator(`.this-step[data-node="${step}"]`).waitFor();
  }

  /** How many times the run has composed the agent's prompt, which only a re-run of the node repeats. */
  const prompts = (v: RunView) =>
    readFileSync(join(v.dir, 'events.jsonl'), 'utf8')
      .split('\n')
      .filter((l) => l.includes('"step_end"') && l.includes('"path":["read-only","prompt"]')).length;

  it("runControls: Stop, Resume, Re-run the step, Abandon and Re-run, from the run's controls and the next-step bar", async () => {
    let id = await launch();
    // The real page draws the whole graph, styled: nodes placed, edges joined.
    const { graph } = await status(id);
    assert.equal(await page.locator('.react-flow__node').count(), graph.nodes.length);
    await until(async () => (await page.locator('.react-flow__edge').count()) === graph.edges.length, 30000, 'every edge');
    assert.equal(await page.locator('.react-flow__node').first().evaluate((n) => getComputedStyle(n).position), 'absolute');

    // Each control from the menu, then the ones the next-step bar offers as its main action.
    for (const place of ['controls', 'main'] as const) {
      await pick(DRAFT);
      await click('controls', 'stop');
      let view = await shows(id, 'stopped');
      assert.equal(view.step, DRAFT);
      const composed = prompts(view);

      await click(place, 'resume');
      view = await shows(id, 'running');
      assert.equal(prompts(view), composed, 'resume runs only the incomplete step again');
      await click('controls', 'stop');
      await shows(id, 'stopped');

      await pick(DRAFT);
      await click('controls', 'resume_from');
      view = await shows(id, 'running');
      assert.equal(prompts(view), composed + 1, 're-running the step makes its inputs again');
      await click('controls', 'stop');
      await shows(id, 'stopped');

      await click('controls', 'abandon');
      await shows(id, 'abandoned');
      await openMenu();
      assert.equal(await page.locator('.run-header .menu [data-action="resume"]').isDisabled(), true, 'an abandoned run is closed');
      assert.equal(
        await page.locator('.run-header .menu [data-action="resume"]').getAttribute('title'),
        'An ended run can\'t resume. Re-run it instead.',
        'it says why',
      );
      // Escape closes the menu, which no longer covers the next-step bar.
      await page.locator('.run-header .menu').press('Escape');
      await page.locator('.run-header .menu').waitFor({ state: 'detached' });

      // Re-run (J5.5) starts a new run and opens its screen.
      await click(place, 'rerun');
      const next = await until(() => a.panel.current.runId !== id && a.panel.current.runId, 30000, "the new run's screen");
      assert.equal((await shows(next, 'running')).parent, id);
      id = next;
    }
    await click('controls', 'stop');
    await shows(id, 'stopped');
  });

  it("runControls: Resume with a role's model changed, from More actions", async () => {
    // Long enough that the step on the canvas has no room for all of it.
    const model = 'claude-opus-5-5-with-a-long-name-20261221';
    const id = await launch();
    await click('controls', 'stop');
    await shows(id, 'stopped');
    await pick(DRAFT);
    await openMenu();
    await page.locator('.run-header .menu [data-action="resume-with"]').click();
    const form = page.locator('.run-header .resume-with form');
    await form.locator('select[name="role"]').selectOption('drafter');
    await form.locator('input[name="model"]').fill(model);
    const before = launches();
    await form.locator('button[type="submit"]').click();
    await until(() => launches() > before, 30000, 'the agent to start again');
    assert.equal(models().at(-1), model);
    const view = (await shows(id, 'running')) as RunView & { pins: { changes: { key: string; to: string }[] } };
    assert.ok(view.pins.changes.some((c) => c.key === 'roles.drafter.model' && c.to === model), JSON.stringify(view.pins.changes));
    const agent = view.graph.nodes.find((n) => n.id === DRAFT)?.agent;
    assert.deepEqual([agent?.role, agent?.model], ['drafter', model]);
    await until(async () => (await page.locator('.this-step [data-fact="Model"] dd').textContent()) === model, 30000, 'This step to show the model');
    // The card says who runs the step, and its status stays inside the card.
    const card = page.locator(`.step[data-step="${DRAFT}"]`);
    assert.match((await card.locator('.step-who').textContent()) ?? '', new RegExp(`${model}$`));
    const outside = await card.evaluate((el) => {
      const right = el.getBoundingClientRect().right;
      return [...el.querySelectorAll('.step-name, .step-who, .step-status')].filter((b) => b.getBoundingClientRect().right > right + 0.5).map((b) => b.textContent);
    });
    assert.deepEqual(outside, [], 'text past the card');
    await click('controls', 'stop');
    await shows(id, 'stopped');
    await click('controls', 'abandon');
    await shows(id, 'abandoned');
  });

  // Issue 320: a long issue title wraps in the header, in a narrow panel and
  // a wide one, and never runs past the panel or over the run's controls.
  // The stopped run's own view is given the issue, as a develop-issue run's
  // status gives it, and delivered to the page as the extension delivers it.
  it('wraps a long issue title in the header without covering the run controls (issue 320)', async () => {
    const id = await launch();
    await click('controls', 'stop');
    await shows(id, 'stopped');
    try {
      const env = await a.runner!.run(request('status-graph', { run: id }));
      const title = Array(4).fill('Recover runs blocked by dirty worktrees or branches held by another checkout').join(' and ');
      (env.result as RunView).issue = { number: 319, title };
      const message = { type: 'snapshot', route: { screen: 'run', runId: id }, envelope: env };
      for (const [width, height] of [
        [480, 700],
        [1000, 700],
      ] as const) {
        await panelSize(width, height);
        const header = await until(
          async () => {
            // A late refresh of the run shows its own view again: deliver this one until it shows.
            await page.evaluate((data) => window.dispatchEvent(new MessageEvent('message', { data })), message);
            const got = await page.evaluate(() => {
              const h1 = document.querySelector('.run-header h1')!;
              const box = h1.getBoundingClientRect();
              const crosses = (a: DOMRect, b: DOMRect) => a.left < b.right && b.left < a.right && a.top < b.bottom && b.top < a.bottom;
              const controls = [...document.querySelectorAll('.run-header .run-controls > *')].map((c) => c.getBoundingClientRect());
              return {
                text: h1.textContent,
                past: box.right > innerWidth + 0.5 || h1.scrollWidth > h1.clientWidth + 1,
                covered: controls.filter((c) => crosses(box, c) || c.right > innerWidth + 0.5).length,
                controls: controls.length,
                lines: Math.round(box.height / parseFloat(getComputedStyle(h1).fontSize)),
              };
            });
            return got.text === `#319 ${title}` && got;
          },
          5000,
          `the header to show the long title at ${width}×${height}`,
        );
        assert.ok(header.controls > 0, 'the run controls show');
        assert.deepEqual([header.past, header.covered], [false, 0], `at ${width}×${height}: the title runs past the panel, or covers a control`);
        assert.ok(header.lines > 1, `at ${width}×${height}: the title wraps`);
      }
    } finally {
      await panelSize();
      await click('controls', 'abandon');
      await shows(id, 'abandoned');
    }
  });

  // ADR-019: from the extension, an interactive step asks in the box on its
  // Run screen and opens no terminal; the answer goes back to the agent,
  // which then proposes to finish.
  it('asks an interactive step\'s question in the box, and opens no terminal', async () => {
    let opened = 0;
    const d = vscode.window.onDidOpenTerminal(() => opened++);
    try {
      const id = await start('project-intake', 'interactive');
      await shows(id, 'form');
      const box = page.locator('.this-step .ask-panel[data-ask="questions"]');
      await box.waitFor();
      assert.equal(await box.locator('.ask-question legend').textContent(), 'Users');
      assert.equal(await box.locator('.ask-description').first().textContent(), 'People who run it');
      await box.locator('input[value="Operators"]').check();
      await box.locator('[data-reply="answer"]').click();
      const finish = page.locator('.this-step .ask-panel[data-ask="finish"]');
      await finish.waitFor({ timeout: 30000 });
      assert.ok((await finish.textContent())?.includes('I wrote the brief.'));
      assert.equal((await status(id)).step, 'interactive/implement');
      assert.equal(opened, 0, 'no terminal opened');
      await click('controls', 'abandon');
      await shows(id, 'abandoned');
    } finally {
      d.dispose();
    }
  });

  /** Sizes the panel's page, as support's panelSize does. */
  function panelSize(width?: number, height?: number): Promise<void> {
    return resize(browser, page, width, height);
  }

  /** Where the card of step is: wholly inside the panel and the canvas, and how far its centre is from the canvas's. */
  function cardPlace(step: string): Promise<{ visible: boolean; off: number }> {
    return page.evaluate((id) => {
      const card = document.querySelector(`.react-flow__node[data-id="${id}"]`)!.getBoundingClientRect();
      const canvas = document.querySelector('.canvas')!.getBoundingClientRect();
      const inside = (r: DOMRect, b: { left: number; top: number; right: number; bottom: number }) =>
        r.left >= b.left - 0.5 && r.top >= b.top - 0.5 && r.right <= b.right + 0.5 && r.bottom <= b.bottom + 0.5;
      const visible = inside(card, { left: 0, top: 0, right: innerWidth, bottom: innerHeight }) && inside(card, canvas);
      const off = Math.hypot(card.x + card.width / 2 - (canvas.x + canvas.width / 2), card.y + card.height / 2 - (canvas.y + canvas.height / 2));
      return { visible, off };
    }, step);
  }

  /** Drags the canvas from the top left of its visible part, as the operator moves it, away from the card of step. */
  async function moveCanvas(step = DRAFT): Promise<void> {
    const [x, y] = await page.evaluate(() => {
      const c = document.querySelector('.canvas')!.getBoundingClientRect();
      return [Math.max(c.left, 0) + 8, Math.max(c.top, 0) + 8];
    });
    const frame = (await (await page.frameElement()).boundingBox())!;
    const mouse = page.page().mouse;
    await mouse.move(frame.x + x, frame.y + y);
    await mouse.down();
    await mouse.move(frame.x + x + 120, frame.y + y + 120, { steps: 8 });
    await mouse.up();
    await until(async () => (await cardPlace(step)).off > 50, 5000, 'the canvas to move away');
  }

  it('goToCurrent: Go to current step opens This step on the step, its card in view, and the canvas follows the run (issue 190)', async () => {
    const id = await launch();
    try {
      // The screen opened as the run started; the canvas went with it to the agent's step.
      await until(async () => (await cardPlace(DRAFT)).off < 2, 10000, 'the canvas to follow the run to its step');

      // From the Output tab, in a panel 300 px high, then in a narrow one.
      for (const [width, height, narrow] of [
        [1000, 300, false],
        [480, 300, true],
        [480, 700, true],
        [1000, 700, false],
      ] as const) {
        await panelSize(width, height);
        await until(async () => (await page.locator('main.narrow').count()) === (narrow ? 1 : 0), 10000, `the panel at ${width}×${height}`);
        assert.deepEqual(await page.evaluate(() => [innerWidth, innerHeight]), [width, height], 'the panel took the size');
        await page.locator(`[role="tab"]:text-is("${narrow ? 'Steps' : 'Output'}")`).click();
        await page.evaluate(() => scrollTo(0, document.body.scrollHeight));
        // Moved away, as the operator does.
        await moveCanvas();
        await page.locator('button.go-current').click();
        if (!narrow) {
          await until(async () => (await page.locator('[role="tab"][aria-selected="true"]').textContent()) === 'This step', 5000, 'This step to open');
          assert.equal(await page.locator('.this-step').getAttribute('data-node'), DRAFT);
        }
        await until(async () => (await cardPlace(DRAFT)).visible, 5000, `the card in view at ${width}×${height}`);
      }

      // The run moves on while the screen is open (review R1-2). The stub
      // agent waits at one step, so the run's own view, read from the CLI
      // while the run is stopped and can still go on, is moved to another
      // step and delivered to the page as the extension delivers it.
      await click('controls', 'stop');
      const stopped = await shows(id, 'stopped');
      assert.equal(await page.locator('button.go-current').count(), 1, 'a stopped run still offers it');
      for (const step of [PINS, PROMPT]) {
        assert.ok(stopped.graph.nodes.some((n) => n.id === step), `the run has a step ${step}`);
      }
      // The screen shows the run at the step it was moved to: a late refresh
      // of the stopped run, which shows it back at its own step, gets the
      // moved view again.
      let moved: { mark: string; message: unknown } | undefined;
      const held = async () => {
        if (moved && (await page.locator('.next-step-headline').textContent()) !== moved.mark) {
          await page.evaluate((data) => window.dispatchEvent(new MessageEvent('message', { data })), moved.message);
        }
        return true;
      };
      const movesOn = async (step: string) => {
        const env = await a.runner!.run(request('status-graph', { run: id }));
        const view = env.result as RunView;
        const mark = `The run is at ${step}`;
        view.step = step;
        view.next_step = { ...view.next_step, headline: mark };
        moved = { mark, message: { type: 'snapshot', route: { screen: 'run', runId: id }, envelope: env } };
        // A late refresh can also come before the page shows it.
        await until(async () => (await held()) && (await page.locator('.next-step-headline').textContent()) === mark, 5000, `the screen to show the run at ${step}`);
      };
      /** Waits until the card of step is centred, the run held at the step it was moved to. */
      const centred = (step: string, what: string) => until(async () => (await held()) && (await cardPlace(step)).off < 2, 5000, what);
      const viewport = () => page.locator('.react-flow__viewport').getAttribute('style');
      // The canvas moves in 200 ms; this waits longer before checking it didn't.
      const settled = () => new Promise((r) => setTimeout(r, 600));

      // Followed, the canvas goes with the run.
      await page.locator('button.go-current').click();
      await until(async () => (await cardPlace(DRAFT)).off < 2, 5000, 'the canvas back on the step');
      await movesOn(PROMPT);
      await centred(PROMPT, 'the canvas to follow the run to its new step');

      // Moved by the operator, it stays; Go to current step brings it back.
      await moveCanvas(PROMPT);
      let before = await viewport();
      await movesOn(DRAFT);
      await settled();
      assert.equal(await viewport(), before, 'the canvas stayed where the operator moved it as the run moved on');
      await held();
      await page.locator('button.go-current').click();
      await centred(DRAFT, 'Go to current step to bring the new step back');
      assert.equal(await page.locator('.this-step').getAttribute('data-node'), DRAFT);

      // Another step picked, it stays; Go to current step brings it back.
      await page.locator(`.react-flow__node[data-id="${PROMPT}"]`).click();
      await until(async () => (await page.locator('.this-step').getAttribute('data-node')) === PROMPT, 5000, 'the picked step');
      before = await viewport();
      await movesOn(PINS);
      await settled();
      assert.equal(await viewport(), before, 'the canvas stayed on the picked step as the run moved on');
      assert.equal(await page.locator('.this-step').getAttribute('data-node'), PROMPT, 'the picked step stays on This step');
      await held();
      await page.locator('button.go-current').click();
      await centred(PINS, 'Go to current step to bring the new step back');
      assert.equal(await page.locator('.this-step').getAttribute('data-node'), PINS);
      await click('controls', 'abandon');
      await shows(id, 'abandoned');
      assert.equal(await page.locator('button.go-current').count(), 0, 'an abandoned run has no current step');
    } finally {
      await panelSize();
    }
  });

  // Issue 3: refreshes a few milliseconds apart left the cards unmeasured, so
  // the canvas lost its links and Go to current step stopped moving it. The
  // stopped run's own view is delivered six times, 0 to 9 ms apart, as the
  // extension delivers it, with Go to current step clicked after the third.
  it('keeps the links and Go to current step through refreshes close together (issue 3)', async () => {
    const id = await launch();
    await click('controls', 'stop');
    const view = await shows(id, 'stopped');
    assert.equal(view.step, DRAFT);
    const links = view.graph.edges.length;
    assert.ok(links > 0, 'the run has links between its steps');
    const drawn = () => page.locator('.react-flow__edge').count();
    await until(async () => (await drawn()) === links, 30000, 'every link drawn');
    const env = await a.runner!.run(request('status-graph', { run: id }));
    const message = { type: 'snapshot', route: { screen: 'run', runId: id }, envelope: env };
    try {
      for (let round = 1; round <= 20; round++) {
        await moveCanvas();
        // The gaps change from round to round, each from 0 to 9 ms.
        const gaps = [0, 1, 2, 3, 4, 5].map((i) => (round * 7 + i * 3) % 10);
        await page.evaluate(
          async ({ data, gaps }) => {
            for (const [i, gap] of gaps.entries()) {
              await new Promise((r) => setTimeout(r, gap));
              window.dispatchEvent(new MessageEvent('message', { data }));
              if (i === 2) {
                document.querySelector<HTMLButtonElement>('button.go-current')!.click();
              }
            }
          },
          { data: message, gaps },
        );
        // Later refreshes, the watch's own included, may come meanwhile.
        let found = { off: Infinity, drawn: 0 };
        await until(
          async () => {
            found = { off: (await cardPlace(DRAFT)).off, drawn: await drawn() };
            return found.off < 2 && found.drawn === links;
          },
          5000,
        ).catch(() =>
          assert.fail(
            `round ${round}: the step is ${found.off.toFixed(0)} px from the centre with ${found.drawn} of ${links} links drawn; ` +
              'want it centred, under 2 px, with every link drawn',
          ),
        );
      }
    } finally {
      await click('controls', 'abandon');
      await shows(id, 'abandoned');
    }
  });

  it('survivesWatchRestart: the run and the canvas go on after watch is killed', async () => {
    const id = await launch();
    const driver = (await status(id)) as RunView & { pid: number };
    const w = a.watch!;
    const killed = await until(() => w.pid);
    process.kill(killed, 'SIGKILL');
    await until(() => w.pid !== undefined && w.pid !== killed, 30000, 'the shim to restart watch');
    const view = (await shows(id, 'running')) as RunView & { pid: number };
    assert.equal(view.pid, driver.pid, 'the same driver still runs it');
    // The run's end reaches the canvas through the new watch alone.
    writeFileSync(join(work, 'finish'), '');
    try {
      await shows(id, 'completed');
      await page.locator('[role="tab"]:text-is("Output")').click();
      assert.match((await page.locator('.run-output').textContent()) ?? '', /Read the code\./);
      assert.equal(await page.locator('button.go-current').count(), 0, 'a completed run has no current step to go to');
      assert.equal(await page.locator(`.step[data-step="${DRAFT}"] .step-status`).textContent(), '✓ Done');
    } finally {
      rmSync(join(work, 'finish'));
    }
  });
});
