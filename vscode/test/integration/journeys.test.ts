// The Journey builder's graph on the real page (J9.3). jsdom has no layout,
// so React Flow draws no edges in the unit tests; VS Code's webview does.
// The panel is the extension's own, and its read answers with the recorded
// status --graph of a journey-builder run at its third question, whose graph
// has a persona, a journey and its start and end, joined.
import * as assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import type { Browser, Frame } from 'playwright-core';
import * as vscode from 'vscode';
import { PanelManager } from '../../src/panel';
import type { Envelope } from '../../src/runner';
import type { RunView } from '../../webview/protocol';
import { api, connect, until } from './support';

const recorded = join(__dirname, '..', '..', '..', '..', 'testdata', 'viewmodels', 'status-journeys-3.json');

describe('the Journey builder on the real page', function () {
  this.timeout(120000);
  let browser: Browser;
  let panel: PanelManager | undefined;

  before(async () => {
    await api();
    browser = await connect();
  });

  after(async () => {
    panel?.dispose();
    await browser?.close();
  });

  /** The frame that draws the Journey builder's canvas. */
  function builder(): Promise<Frame> {
    return until(
      async () => {
        for (const page of browser.contexts().flatMap((c) => c.pages())) {
          for (const f of page.frames()) {
            if ((await f.locator('.journey-builder .journey-canvas .react-flow__node').count().catch(() => 0)) > 0) {
              return f;
            }
          }
        }
        return undefined;
      },
      30000,
      "the Journey builder's canvas",
    );
  }

  it("draws every node and edge of the snapshot's journey graph (J9.3)", async () => {
    const envelope = JSON.parse(readFileSync(recorded, 'utf8')) as Envelope;
    const view = envelope.result as RunView;
    const graph = view.journeys!;
    assert.ok(graph.edges.length > 0, 'the recorded graph has edges');
    const ext = vscode.extensions.getExtension('prodcaptain.prodcaptain');
    assert.ok(ext, 'the extension is not installed in the test host');
    panel = new PanelManager(ext.extensionUri, {
      read: async () => envelope,
      act: () => Promise.reject(new Error('this test sends no actions')),
      log: () => undefined,
    });
    panel.show({ screen: 'journeys', runId: view.run_id });
    const page = await builder();
    const edges = page.locator('.journey-canvas .react-flow__edge');
    await until(async () => (await edges.count()) === graph.edges.length, 30000, 'every edge');
    // Each edge joins the nodes Go joined, in its direction: React Flow names
    // an edge's real ends in the label it gives it.
    const drawn = await edges.evaluateAll((es) => es.map((e) => e.getAttribute('aria-label') ?? ''));
    assert.deepEqual(drawn.sort(), graph.edges.map((e) => `Edge from ${e.from} to ${e.to}`).sort());
    const nodes = await page.locator('.journey-canvas [data-node]').evaluateAll((ns) => ns.map((n) => n.getAttribute('data-node') ?? ''));
    assert.deepEqual(nodes.sort(), graph.nodes.map((n) => n.id).sort());
  });
});
