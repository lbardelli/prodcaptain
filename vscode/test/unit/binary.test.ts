// The binary is the prodcaptain.path setting, then the first on PATH, then
// ~/.local/bin, must answer `version --json` in envelope version 1, and must
// have the commands the extension reads.
import * as assert from 'node:assert/strict';
import { mkdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { configLacksFields, find, homeLacksFields, locate } from '../../src/binary';
import { argvEcho, homeShape, onlyVersion, SPAWNING_MS, tempDir } from './support';

describe('binary lookup', () => {
  const root = tempDir();
  const home = join(root, 'home');
  const local = join(home, '.local', 'bin');
  const pathA = join(root, 'a');
  const pathB = join(root, 'b');
  const set = join(root, 'set');
  for (const d of [local, pathA, pathB, set]) {
    mkdirSync(d, { recursive: true });
  }
  const atLocal = argvEcho(local);
  const atB = argvEcho(pathB);
  const atSet = argvEcho(set, 'my-prodcaptain');
  // Not executable: PATH lookup passes over it.
  writeFileSync(join(pathA, 'prodcaptain'), '');
  const path = [pathA, pathB].join(':');

  it('takes the setting, then PATH, then ~/.local/bin', () => {
    assert.deepEqual(find(atSet, path, home), { binary: atSet });
    assert.deepEqual(find('', path, home), { binary: atB });
    assert.deepEqual(find(undefined, pathA, home), { binary: atLocal });
    assert.deepEqual(find('~/.local/bin/prodcaptain', '', home), { binary: atLocal });
  });

  it('reports a setting that names no executable instead of passing over it', () => {
    assert.match(find(join(set, 'missing'), path, home).problem ?? '', /not an executable file/);
    assert.match(find('bin/prodcaptain', path, home).problem ?? '', /absolute path/);
    assert.match(find('', pathA, join(root, 'nobody')).problem ?? '', /no prodcaptain binary/);
  });

  it('checks version --json, and reports a missing binary or another envelope version', async () => {
    const ok = await locate('', path, root, home);
    assert.deepEqual(ok, { status: 'ok', binary: atB, version: 'test' });
    const missing = await locate('', '', root, join(root, 'nobody'));
    assert.equal(missing.status, 'missing');
    const v2 = argvEcho(join(root, 'set'), 'v2-prodcaptain', 2);
    const mismatch = await locate(v2, '', root, home);
    assert.equal(mismatch.status, 'mismatch');
    assert.match(mismatch.status === 'mismatch' ? mismatch.message : '', /envelope version 2/);
  }).timeout(SPAWNING_MS);

  it('reports a binary without the commands it reads, but not one whose commands fail for another reason', async () => {
    const old = onlyVersion(set, 'old-prodcaptain', { kind: 'invalid_input', message: 'usage:\n  prodcaptain version [--json]' });
    const mismatch = await locate(old, '', root, home);
    assert.equal(mismatch.status, 'mismatch');
    const message = mismatch.status === 'mismatch' ? mismatch.message : '';
    assert.match(message, /older than this extension.*Rebuild or update prodcaptain, then choose Find Again/);
    assert.doesNotMatch(message, /usage:/);
    const failing = onlyVersion(set, 'failing-prodcaptain', { kind: 'invalid_input', message: 'neither PRODCAPTAIN_HOME nor HOME is set' });
    assert.deepEqual(await locate(failing, '', root, home), { status: 'ok', binary: failing, version: 'test' });
  }).timeout(SPAWNING_MS);

  it("reports a binary whose Home lacks the fields the webview reads, with the too-old fix, and takes one that has them", async () => {
    // The base revision's Home: no design_backlog, journeys without cited_by or graph, and no run groups.
    const before = { project: null, journeys: { list: [{ id: 'J1', title: 't', steps: [] }] }, workflows: [] };
    for (const [name, result] of [
      ['before-design', before],
      ['before-citations', { ...before, design_backlog: { cards: [] } }],
      ['before-design-system', { ...before, journeys: { list: [{ id: 'J1', title: 't', steps: [], cited_by: [] }] }, design_backlog: { cards: [] } }],
    ] as const) {
      const old = homeShape(set, name, result);
      const mismatch = await locate(old, '', root, home);
      assert.equal(mismatch.status, 'mismatch', name);
      assert.match(mismatch.status === 'mismatch' ? mismatch.message : '', /older than this extension.*Rebuild or update prodcaptain, then choose Find Again/, name);
    }
    // The recovery: a prodcaptain with the current Home is taken.
    const current = homeShape(set, 'current', {
      ...before,
      journeys: { list: [{ id: 'J1', title: 't', steps: [{ id: 'J1.1', step: 's', cited_by: [] }], cited_by: [], graph: { nodes: [], edges: [] } }] },
      design_backlog: { cards: [] },
      sidebar: { groups: [] },
      runs: { waiting: [], in_progress: [] },
      waiting: 0,
    });
    assert.deepEqual(await locate(current, '', root, home), { status: 'ok', binary: current, version: 'test' });
  }).timeout(SPAWNING_MS);

  it("finds Home too old when a journey lacks its drawing or a step its own citations (J9.6), and current when each has them", () => {
    const home = (journey: object) => ({
      journeys: { list: [journey] },
      design_backlog: { cards: [] },
      sidebar: { groups: [] },
      runs: { waiting: [], in_progress: [] },
      waiting: 0,
    });
    const graph = { nodes: [], edges: [] };
    const step = { id: 'J1.1', step: 's', cited_by: [] };
    for (const [name, journey] of [
      ['steps as IDs, no graph: before the Journeys screen', { id: 'J1', title: 't', steps: ['J1.1'], cited_by: [] }],
      ['no graph', { id: 'J1', title: 't', steps: [step], cited_by: [] }],
      ['a step without its citations', { id: 'J1', title: 't', steps: [{ id: 'J1.1', step: 's' }], cited_by: [], graph }],
    ] as const) {
      assert.equal(homeLacksFields(home(journey)), true, name);
    }
    assert.equal(homeLacksFields(home({ id: 'J1', title: 't', steps: [step], cited_by: [], graph })), false, 'current');
    assert.equal(homeLacksFields(home({ id: 'J1', title: 't', steps: [], cited_by: [], graph })), false, 'a journey with no steps');
  });

  it('tells a Settings read without the Local CI notice, from a prodcaptain before #81', () => {
    assert.equal(configLacksFields({ ci: { mode: 'hosted' } }), true, 'no notice');
    assert.equal(configLacksFields({ local_ci_notice: '' }), true, 'an empty notice');
    assert.equal(configLacksFields(undefined), true, 'no result');
    assert.equal(configLacksFields({ local_ci_notice: 'Local CI runs the checks on this Mac.' }), false, 'current');
  });
});
