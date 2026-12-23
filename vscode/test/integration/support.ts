// What the integration tests share: the extension's API, waiting on a
// condition, and the panel's webview as the operator sees it.
import * as assert from 'node:assert/strict';
import { Browser, chromium, Frame } from 'playwright-core';
import * as vscode from 'vscode';
import type { Api } from '../../src/extension';

export async function api(): Promise<Api> {
  const ext = vscode.extensions.getExtension<Api>('prodcaptain.prodcaptain');
  assert.ok(ext, 'the extension is not installed in the test host');
  return ext.activate();
}

/** Waits until cond holds, polling, for at most ms. */
export async function until<T>(cond: () => T | undefined | false | Promise<T | undefined | false>, ms = 30000, what = 'a condition'): Promise<T> {
  const end = Date.now() + ms;
  for (;;) {
    const v = await cond();
    if (v) {
      return v;
    }
    if (Date.now() > end) {
      throw new Error(`timed out waiting for ${what}`);
    }
    await new Promise((r) => setTimeout(r, 50));
  }
}

/** This VS Code, through its debugging port; disconnect it with close. */
export function connect(): Promise<Browser> {
  return chromium.connectOverCDP(`http://127.0.0.1:${process.env.PRODCAPTAIN_TEST_DEBUG_PORT}`);
}

/** The frame that holds the panel's page, once it has drawn (not the sidebar's, from the same bundle). */
export function webview(browser: Browser): Promise<Frame> {
  return until(
    async () => {
      for (const page of browser.contexts().flatMap((c) => c.pages())) {
        for (const f of page.frames()) {
          // A frame VS Code replaces meanwhile answers nothing.
          if ((await f.locator('#root main[data-view="panel"]').count().catch(() => 0)) > 0) {
            return f;
          }
        }
      }
      return undefined;
    },
    30000,
    "the panel's webview",
  );
}
