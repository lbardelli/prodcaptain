// Settings in VS Code against the real prodcaptain (issue 272): the operator
// changes a value for the open folder's project by keyboard in the real
// webview, its next run's source shows on both scopes, an invalid value is
// refused with its reason and changes no byte of the profile, and both
// scopes fit a 420 px panel.
import * as assert from 'node:assert/strict';
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import type { Browser, Frame } from 'playwright-core';
import * as vscode from 'vscode';
import { request } from '../../src/commandTable';
import type { Api } from '../../src/extension';
import type { ConfigView } from '../../webview/protocol';
import { api, connect, panelSize, until, webview } from './support';

describe('Settings against a real prodcaptain', function () {
  this.timeout(120000);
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

  /** Settings' view model, as the CLI gives it now. */
  async function config(): Promise<ConfigView> {
    const env = await a.runner!.run(request('config-get'));
    assert.equal(env.error, undefined, JSON.stringify(env));
    return env.result as ConfigView;
  }

  /** Whether nothing on the page reaches past the panel's right edge. */
  function fits(): Promise<boolean> {
    return page.evaluate(() => document.documentElement.scrollWidth <= innerWidth && [...document.querySelectorAll('.settings *')].every((e) => e.getBoundingClientRect().right <= innerWidth + 0.5));
  }

  it("sets, refuses and removes the project's own budget by keyboard, and fits 420 px", async () => {
    const profile = join(process.env.PRODCAPTAIN_HOME ?? '', 'projects', 'demo.json');
    // The demo profile is every later test's too: its bytes, to give back
    // however this test ends.
    const original = readFileSync(profile);
    await vscode.commands.executeCommand('prodcaptain.openSettings');
    page = await webview(browser);
    const tab = (scope: string) => page.locator(`#scope-tab-${scope}`);
    await tab('project').waitFor();
    assert.equal(await tab('project').textContent(), 'This project: demo');
    assert.equal(await tab('project').getAttribute('aria-selected'), 'true');
    const keyboard = page.page().keyboard;
    // The panel's own size, to give back: clearing the override from a new
    // CDP session leaves the one an earlier session set, so the later tests
    // would see a narrow panel.
    const [width, height] = await page.evaluate(() => [innerWidth, innerHeight]);
    try {
      // Both scopes, by keyboard, in a narrow panel.
      await panelSize(browser, page, 420, 700);
      assert.deepEqual(await page.evaluate(() => innerWidth), 420, 'the panel took the width');
      await tab('project').focus();
      await keyboard.press('ArrowRight');
      await until(async () => (await tab('all').getAttribute('aria-selected')) === 'true', 5000, 'All projects to open');
      assert.equal(await page.evaluate(() => document.activeElement?.id), 'scope-tab-all');
      await page.locator('[data-scope="all"] .accounts').waitFor();
      assert.equal(await fits(), true, 'All projects fits 420 px');
      await keyboard.press('ArrowLeft');
      await page.locator('[data-scope="project"]').waitFor();
      assert.equal(await fits(), true, 'This project fits 420 px');

      // Set: Tab to the field, type, Enter.
      const research = page.locator('[data-scope="project"] [data-key="budgets.research"]');
      await research.locator('input').focus();
      await keyboard.type('4');
      await keyboard.press('Enter');
      await until(async () => (await config()).project?.values['budgets.research']?.source === 'project', 10000, 'the project to set its research budget');
      assert.deepEqual((await config()).project?.values['budgets.research'], { value: 4, source: 'project' });
      await until(async () => (await research.locator('.setting-note').textContent()) === 'Next run: 4, from this project.', 10000, 'the source to show');
      assert.equal(await fits(), true, 'a project value with Remove fits 420 px');

      // Under All projects, the setting says the project overrides it.
      await tab('all').click();
      const note = page.locator('[data-scope="all"] [data-key="budgets.research"] .overridden');
      await note.waitFor();
      assert.equal(await note.textContent(), 'This project, demo, overrides it: its runs use 4. Go to it');
      await note.locator('button').click();
      await until(async () => (await tab('project').getAttribute('aria-selected')) === 'true', 5000, 'Go to it to open This project');

      // Refused: its reason shows, and the profile keeps every byte.
      const before = readFileSync(profile, 'utf8');
      await research.locator('input').fill('9');
      await research.locator('input').press('Enter');
      const notice = page.locator('.notice');
      await notice.waitFor();
      assert.equal((await notice.textContent())?.includes('$.budgets.research: must be at most 5'), true, (await notice.textContent()) ?? '');
      assert.equal(readFileSync(profile, 'utf8'), before, 'the refused value changed the profile');
      assert.equal((await config()).project?.values['budgets.research']?.value, 4);

      // Remove gives the settings', or the default, back.
      await research.locator('button.remove-project-value').focus();
      await keyboard.press('Enter');
      await until(async () => (await config()).project?.values['budgets.research']?.source !== 'project', 10000, 'the project value to go');
      await until(async () => (await research.locator('button.remove-project-value').count()) === 0, 10000, 'Remove to go');
      assert.deepEqual(JSON.parse(readFileSync(profile, 'utf8')), JSON.parse(original.toString('utf8')), 'Remove left the profile as it was before the test');
    } finally {
      if (!readFileSync(profile).equals(original)) {
        writeFileSync(profile, original);
      }
      await panelSize(browser, page, width, height);
      await panelSize(browser, page);
      await until(async () => (await page.evaluate(() => innerWidth)) === width, 5000, 'the panel to take its own width back');
    }
  });
});
