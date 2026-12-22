// The design system's tokens are the only colours the webview names
// (ADR-017): tokens.css alone holds colour literals and --vscode-*
// variables, every colour token has a light and a dark value, and no text is
// set under 12px.
import * as assert from 'node:assert/strict';
import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';

// The webview's sources, from out/test/unit.
const webview = join(__dirname, '..', '..', '..', 'webview');
const sources = readdirSync(webview).filter((f) => /\.(css|tsx?)$/.test(f));

/** A colour literal: a hex colour, or rgb(), hsl() and the like. */
const COLOUR = /#[0-9a-fA-F]{3,8}\b|\b(?:rgba?|hsla?|hwb|lab|lch|oklab|oklch|color)\(/g;

/** Each line of a source that matches re, as path:line. */
function hits(file: string, re: RegExp): string[] {
  return readFileSync(join(webview, file), 'utf8')
    .split('\n')
    .flatMap((line, i) => (new RegExp(re.source, 'g').test(line.replace(/\/\/.*$|\/\*.*?\*\//g, '')) ? [`${file}:${i + 1}`] : []));
}

describe('design tokens', () => {
  it('keeps every colour literal and --vscode-* variable in tokens.css', () => {
    assert.ok(sources.includes('tokens.css') && sources.includes('styles.css'), sources.join(', '));
    const outside = sources.filter((f) => f !== 'tokens.css');
    assert.deepEqual(outside.flatMap((f) => hits(f, COLOUR)), [], 'colour literals outside tokens.css');
    assert.deepEqual(outside.flatMap((f) => hits(f, /--vscode-/)), [], '--vscode-* variables outside tokens.css');
  });

  it('gives each of ProdCaptain\'s own colours a light and a dark value', () => {
    const css = readFileSync(join(webview, 'tokens.css'), 'utf8');
    const block = (selector: string) => {
      const at = css.indexOf(selector);
      assert.ok(at >= 0, `tokens.css has ${selector}`);
      return css.slice(at, css.indexOf('}', at));
    };
    const names = (text: string) => [...text.matchAll(/(--pc-[a-z-]+):\s*#/g)].map((m) => m[1]).sort();
    const light = names(block('body.vscode-light'));
    const dark = names(block('body.vscode-dark'));
    for (const token of ['--pc-accent', '--pc-accent-soft', '--pc-accent-line', '--pc-attention', '--pc-attention-soft', '--pc-danger']) {
      assert.ok(light.includes(token), `${token} has a light value`);
    }
    assert.deepEqual(dark, light, 'the same colours, light and dark');
  });

  it('sets no text under 12px', () => {
    const small = sources
      .filter((f) => f.endsWith('.css'))
      .flatMap((f) =>
        readFileSync(join(webview, f), 'utf8')
          .split('\n')
          .flatMap((line, i) => [...line.matchAll(/(?:font(?:-size)?:[^;]*?)\b(\d+(?:\.\d+)?)px\s*\//g), ...line.matchAll(/font-size:\s*(\d+(?:\.\d+)?)px/g)].filter((m) => Number(m[1]) < 12).map(() => `${f}:${i + 1}`)),
      );
    assert.deepEqual(small, []);
  });
});
