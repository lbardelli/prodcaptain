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

/**
 * Sizes VS Code's window so the panel's page is width by height pixels, or
 * back to its own size without them.
 */
export async function panelSize(browser: Browser, page: Frame, width?: number, height?: number): Promise<void> {
  const top = browser.contexts().flatMap((c) => c.pages()).find((p) => p.frames().includes(page))!;
  const cdp = await top.context().newCDPSession(top);
  try {
    await cdp.send('Emulation.clearDeviceMetricsOverride');
    if (width === undefined || height === undefined) {
      return;
    }
    // What VS Code draws around the panel stays; the panel takes the rest.
    for (let i = 0; i < 3; i++) {
      const [w, h] = await page.evaluate(() => [innerWidth, innerHeight]);
      const [ow, oh] = await top.evaluate(() => [innerWidth, innerHeight]);
      if (w === width && h === height) {
        return;
      }
      await cdp.send('Emulation.setDeviceMetricsOverride', { width: ow + width - w, height: oh + height - h, deviceScaleFactor: 0, mobile: false });
      await until(async () => (await page.evaluate(() => [innerWidth, innerHeight])).join() !== [w, h].join(), 5000, 'the panel to resize').catch(() => undefined);
    }
  } finally {
    await cdp.detach();
  }
}
