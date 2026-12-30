// The project's setup view against the real prodcaptain (J1.7, issue 350):
// ProdCaptain: Review Setup opens it inside Settings from the command
// palette, as Review setup does from Home and from This project. It shows
// `setup --review` at once, with Go's buttons and the outstanding
// requirement's question, and runs no check: the project's setup file gains
// no diagnosis.
import * as assert from 'node:assert/strict';
import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import type { Browser, Frame } from 'playwright-core';
import * as vscode from 'vscode';
import type { Request } from '../../src/commandTable';
import type { Api } from '../../src/extension';
import { api, connect, until, webview } from './support';

describe('The setup view against a real prodcaptain', function () {
  this.timeout(120000);
  let a: Api;
  let browser: Browser;
  let page: Frame;
  const setupFile = join(process.env.PRODCAPTAIN_HOME ?? '', 'setup', 'demo.json');

  before(async () => {
    a = await api();
    await a.ready();
    browser = await connect();
  });

  after(async () => {
    rmSync(setupFile, { force: true });
    await browser?.close();
  });

  it('opens from the command palette, Home and This project, shows the last known setup and runs no check', async () => {
    // A mobile check's verifier is missing for one delivery.
    mkdirSync(join(process.env.PRODCAPTAIN_HOME ?? '', 'setup'), { recursive: true });
    const recorded = {
      version: 1,
      requirements: [
        {
          text: 'The iOS simulator is not available; install Xcode and run its first launch.',
          check: 'true',
          deliveries: [{ run: 'run-pending', issue: '7', since: '2026-12-29T10:00:00Z' }],
        },
      ],
    };
    writeFileSync(setupFile, JSON.stringify(recorded));

    await vscode.commands.executeCommand('prodcaptain.reviewSetup');
    page = await webview(browser);
    const view = page.locator('[data-view="setup"]');
    await view.waitFor();
    assert.equal(await view.locator('h1').textContent(), 'Settings', 'inside Settings');
    assert.equal(await view.locator('.no-diagnosis').count(), 1, 'never diagnosed, and it says so');
    const question = view.locator('.question[data-check="true"]');
    assert.equal(await question.locator('.question-text').textContent(), recorded.requirements[0].text);
    assert.equal(await question.locator('[data-run="run-pending"]').count(), 1, 'the delivery waiting for it');
    assert.equal(await question.locator('[data-answer="check_again"]').count(), 1, 'its answer');
    assert.equal(await view.locator('[data-button="diagnose"]').isEnabled(), true);
    // Fix is available, or says when it will be: a run an earlier test left in progress holds it.
    const fix = view.locator('[data-button="fix"]');
    assert.equal((await fix.isEnabled()) || (await fix.getAttribute('aria-describedby')) !== null, true, 'Fix, or when it will be available');
    assert.equal(await view.locator('[data-button="stop"]').count(), 0, 'no Stop while nothing works');
    // No check ran: the setup file is as it was written.
    assert.deepEqual(JSON.parse(readFileSync(setupFile, 'utf8')), recorded);

    // Back to Settings, and This project's Review setup opens it again.
    await view.locator('button.back-to-settings').click();
    await page.locator('#scope-tab-project').waitFor();
    await page.locator('.project-setup button.review-setup').click();
    await page.locator('[data-view="setup"] .question[data-check="true"]').waitFor();

    // Home's Review setup does too.
    await vscode.commands.executeCommand('prodcaptain.openHome');
    await until(async () => (await page.locator('.home button.review-setup').count()) === 1, 30000, "Home's Review setup");
    await page.locator('.home button.review-setup').click();
    await page.locator('[data-view="setup"]').waitFor();
    assert.equal(existsSync(setupFile) && !('diagnosis' in JSON.parse(readFileSync(setupFile, 'utf8'))), true, 'opening the view never diagnoses');
  });

  // While Diagnose or Fix works, watch's setup_changed reads the setup view
  // again, so it shows which check the work is on; no other screen is read
  // for it, and neither is Home.
  it('reads the setup view again on setup_changed, and nothing else', async () => {
    const idle = () => until(() => a.homeReadsStarted === a.homeReadsFinished && a.panel.snapshotsStarted === a.panel.snapshotsFinished, 30000, 'the reads to end');
    const line = (type: string) => (a as unknown as { watchLine(l: { v: number; type: string }): void }).watchLine({ v: 1, type });
    const runner = a.runner!;
    const run = runner.run.bind(runner);
    const read: string[] = [];
    runner.run = (r: Request) => {
      read.push(r.spec.id);
      return run(r);
    };
    try {
      await vscode.commands.executeCommand('prodcaptain.reviewSetup');
      await idle();
      read.length = 0;
      line('setup_changed');
      await until(() => read.includes('setup-review'), 10000, 'the setup view to be read again');
      await idle();

      // On Home, the line starts no read: checked at once, before any other
      // watch line can come.
      await vscode.commands.executeCommand('prodcaptain.openHome');
      await idle();
      const before = [a.panel.snapshotsStarted, a.homeReadsStarted];
      line('setup_changed');
      assert.deepEqual([a.panel.snapshotsStarted, a.homeReadsStarted], before, 'a change of setup reads neither Home nor the panel on Home');
    } finally {
      runner.run = run;
      await idle();
    }
  });
});
