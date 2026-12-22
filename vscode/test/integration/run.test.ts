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
import { api, connect, until, webview } from './support';

const work = process.env.PRODCAPTAIN_TEST_CLAUDE ?? '';
const DRAFT = 'read-only/draft';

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

  it("runControls: Open terminal at an interactive step opens the CLI's terminal, from the next-step bar and the menu", async () => {
    const step = 'interactive/implement';
    const id = await start('project-intake', 'interactive');
    await shows(id, 'terminal');
    for (const place of ['main', 'controls'] as const) {
      await pick(step);
      const before = launches();
      const opened = new Promise<vscode.Terminal>((resolve) => {
        const d = vscode.window.onDidOpenTerminal((t) => {
          d.dispose();
          resolve(t);
        });
      });
      await click(place, 'resume');
      const terminal = await opened;
      const options = terminal.creationOptions as vscode.TerminalOptions;
      assert.equal(options.isTransient, true);
      assert.deepEqual(options.shellArgs, ['resume', id, '--attach']);
      // Closed before the step is done, the run waits there still.
      await until(() => launches() > before, 30000, 'the agent to start in the terminal');
      terminal.dispose();
      await until(async () => (await status(id)).allowed.some((x) => x.id === 'resume'), 30000, 'the run to offer resume again');
      assert.equal((await status(id)).step, step);
      await until(async () => page.locator('.next-step .main-action[data-main="resume"]').isEnabled(), 30000, 'Open terminal to be enabled again');
    }
    await click('controls', 'abandon');
    await shows(id, 'abandoned');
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
      assert.equal(await page.locator(`.step[data-step="${DRAFT}"] .step-status`).textContent(), '✓ Done');
    } finally {
      rmSync(join(work, 'finish'));
    }
  });
});
