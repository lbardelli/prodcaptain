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

/** How many times the stub agent has been started. */
function launches(): number {
  const file = join(work, 'launches');
  return existsSync(file) ? readFileSync(file, 'utf8').split('\n').length - 1 : 0;
}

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
      async () => (await page.locator('h1').textContent())?.includes(id) && (await page.locator('.top-bar .run-status').textContent()) === want,
      30000,
      `the canvas to show run ${id} as ${want}`,
    );
    return view;
  }

  /** Starts a read-only skill from Home's launch form; its canvas opens. */
  async function launch(): Promise<string> {
    const before = launches();
    await vscode.commands.executeCommand('prodcaptain.openHome');
    page = await webview(browser);
    const card = page.locator('[data-workflow="run-skill"]');
    await card.locator('select[name="skill"]').selectOption('code-review');
    await card.locator('select[name="class"]').selectOption('read-only');
    await card.locator('button.run').click();
    await page.locator('.run-screen').waitFor();
    const id = a.panel.current.runId ?? '';
    await until(() => launches() > before, 30000, 'the agent to start');
    await shows(id, 'running');
    return id;
  }

  /** Clicks an action in the top bar or the node panel, and waits for the agent when it starts one. */
  async function click(place: string, action: string): Promise<void> {
    const before = launches();
    await page.locator(`${place} [data-action="${action}"]`).click();
    if (action === 'abandon') {
      await page.locator(`${place} .confirm-abandon`).click();
    }
    if (['resume', 'resume_from', 'rerun'].includes(action)) {
      await until(() => launches() > before, 30000, `${action} from ${place} to start the agent`);
    }
  }

  /** Picks the agent's step on the canvas. */
  async function pickDraft(): Promise<void> {
    await page.locator('.react-flow__controls-fitview').click();
    await page.locator(`.react-flow__node[data-id="${DRAFT}"]`).click();
    await page.locator(`.node-panel code:text-is("${DRAFT}")`).waitFor();
  }

  /** How many times the run has composed the agent's prompt, which only a re-run of the node repeats. */
  const prompts = (v: RunView) =>
    readFileSync(join(v.dir, 'events.jsonl'), 'utf8')
      .split('\n')
      .filter((l) => l.includes('"step_end"') && l.includes('"path":["read-only","prompt"]')).length;

  it('runControls: Stop, Resume, Re-run node and Abandon, from the top bar and the node panel', async () => {
    let id = await launch();
    // The real page draws the whole graph, styled: nodes placed, edges joined.
    const { graph } = await status(id);
    assert.equal(await page.locator('.react-flow__node').count(), graph.nodes.length);
    await until(async () => (await page.locator('.react-flow__edge').count()) === graph.edges.length, 30000, 'every edge');
    assert.equal(await page.locator('.react-flow__node').first().evaluate((n) => getComputedStyle(n).position), 'absolute');

    for (const place of ['.top-bar', '.node-panel']) {
      await pickDraft();
      await click(place, 'stop');
      let view = await shows(id, 'stopped');
      assert.equal(view.step, DRAFT);
      const composed = prompts(view);

      await click(place, 'resume');
      view = await shows(id, 'running');
      assert.equal(prompts(view), composed, 'resume runs only the incomplete step again');
      await click(place, 'stop');
      await shows(id, 'stopped');

      await click(place, 'resume_from');
      view = await shows(id, 'running');
      assert.equal(prompts(view), composed + 1, "re-running the node makes its inputs again");
      await click(place, 'stop');
      await shows(id, 'stopped');

      await click(place, 'abandon');
      await shows(id, 'abandoned');
      assert.equal(await page.locator('.top-bar [data-action="resume"]').isDisabled(), true, 'an abandoned run is closed');

      // Re-run (J5.5) starts a new run and opens its canvas.
      await click(place, 'rerun');
      const next = await until(() => a.panel.current.runId !== id && a.panel.current.runId, 30000, "the new run's canvas");
      assert.equal((await shows(next, 'running')).parent, id);
      id = next;
    }
    await click('.top-bar', 'stop');
    await shows(id, 'stopped');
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
      assert.match((await page.locator('.run-output').textContent()) ?? '', /Read the code\./);
      assert.equal(await page.locator(`.step[data-step="${DRAFT}"] .step-state`).textContent(), 'done');
    } finally {
      rmSync(join(work, 'finish'));
    }
  });
});
