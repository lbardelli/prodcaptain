// The design system's tokens are the only colours the webview names
// (ADR-017): tokens.css alone holds colour literals and --vscode-*
// variables, no declaration names a colour, the neutrals follow the editor's
// theme, every colour token has a light and a dark value, the focus ring is
// drawn, and no text is set under 12px.
import * as assert from 'node:assert/strict';
import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';

// The webview's sources, from out/test/unit.
const webview = join(__dirname, '..', '..', '..', 'webview');
const sources = readdirSync(webview).filter((f) => /\.(css|tsx?)$/.test(f));

/** A colour literal: a hex colour, or rgb(), hsl() and the like. */
const COLOUR = /#[0-9a-fA-F]{3,8}\b|\b(?:rgba?|hsla?|hwb|lab|lch|oklab|oklch|color)\(/g;

/** The CSS named colours (CSS Color 4), which a declaration could name instead of a token. */
const NAMED = new RegExp(
  `\\b(?:${[
    'aliceblue antiquewhite aqua aquamarine azure beige bisque black blanchedalmond blue blueviolet brown burlywood cadetblue chartreuse chocolate coral',
    'cornflowerblue cornsilk crimson cyan darkblue darkcyan darkgoldenrod darkgray darkgreen darkgrey darkkhaki darkmagenta darkolivegreen darkorange',
    'darkorchid darkred darksalmon darkseagreen darkslateblue darkslategray darkslategrey darkturquoise darkviolet deeppink deepskyblue dimgray dimgrey',
    'dodgerblue firebrick floralwhite forestgreen fuchsia gainsboro ghostwhite gold goldenrod gray green greenyellow grey honeydew hotpink indianred indigo',
    'ivory khaki lavender lavenderblush lawngreen lemonchiffon lightblue lightcoral lightcyan lightgoldenrodyellow lightgray lightgreen lightgrey lightpink',
    'lightsalmon lightseagreen lightskyblue lightslategray lightslategrey lightsteelblue lightyellow lime limegreen linen magenta maroon mediumaquamarine',
    'mediumblue mediumorchid mediumpurple mediumseagreen mediumslateblue mediumspringgreen mediumturquoise mediumvioletred midnightblue mintcream mistyrose',
    'moccasin navajowhite navy oldlace olive olivedrab orange orangered orchid palegoldenrod palegreen paleturquoise palevioletred papayawhip peachpuff peru',
    'pink plum powderblue purple rebeccapurple red rosybrown royalblue saddlebrown salmon sandybrown seagreen seashell sienna silver skyblue slateblue',
    'slategray slategrey snow springgreen steelblue tan teal thistle tomato turquoise violet wheat white whitesmoke yellow yellowgreen',
  ]
    .join(' ')
    .split(' ')
    .join('|')})\\b`,
  'i',
);

/** Each declaration value of a CSS source that names a colour, as path:line; var() references are left out. */
function namedColours(file: string): string[] {
  return readFileSync(join(webview, file), 'utf8')
    .replace(/\/\*[\s\S]*?\*\//g, (c) => c.replace(/[^\n]/g, ' '))
    .split('\n')
    .flatMap((line, i) =>
      [...line.matchAll(/:([^;{}]*)/g)].some((m) => NAMED.test(m[1].replace(/var\([^)]*\)/g, ''))) ? [`${file}:${i + 1}`] : [],
    );
}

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
    assert.deepEqual(
      sources.filter((f) => f.endsWith('.css')).flatMap(namedColours),
      [],
      'named colours, which bypass the tokens',
    );
  });

  it('maps each neutral to the editor theme, and fixes only the accent, attention and danger colours', () => {
    const css = readFileSync(join(webview, 'tokens.css'), 'utf8');
    // ADR-017: the neutrals follow the editor's theme.
    const neutrals: Record<string, string> = {
      canvas: '--vscode-editor-background',
      surface: '--vscode-editorWidget-background',
      sunken: '--vscode-sideBar-background',
      line: '--vscode-panel-border',
      text: '--vscode-foreground',
      'text-quiet': '--vscode-descriptionForeground',
      field: '--vscode-input-background',
    };
    for (const [token, variable] of Object.entries(neutrals)) {
      const m = new RegExp(`--pc-${token}:\\s*var\\((--vscode-[A-Za-z-]+)`).exec(css);
      assert.equal(m?.[1], variable, `--pc-${token} follows ${variable}`);
    }
    // Every fixed value is one of the three families, or the text drawn on them.
    const fixed = [...css.matchAll(/(--pc-[a-z-]+):\s*#/g)].map((m) => m[1]);
    assert.ok(fixed.length > 0);
    assert.deepEqual(
      fixed.filter((t) => !/^--pc-(?:on-)?(?:accent|attention|danger)(?:-|$)/.test(t)),
      [],
      'fixed colours outside accent, attention and danger',
    );
  });

  it('draws a visible focus ring: 3px of the accent, 2px off the element', () => {
    const tokens = readFileSync(join(webview, 'tokens.css'), 'utf8');
    assert.match(tokens, /--pc-focus-width:\s*3px;/);
    assert.match(tokens, /--pc-focus-offset:\s*2px;/);
    const styles = readFileSync(join(webview, 'styles.css'), 'utf8');
    const rule = /(^|\n):focus-visible[^{]*\{([^}]*)\}/.exec(styles);
    assert.ok(rule, 'styles.css has a :focus-visible rule');
    assert.match(rule[2], /outline:\s*var\(--pc-focus-width\)\s+solid\s+var\(--pc-accent\);/);
    assert.match(rule[2], /outline-offset:\s*var\(--pc-focus-offset\);/);
    // Nothing takes the ring away.
    assert.deepEqual(
      sources.filter((f) => f.endsWith('.css')).flatMap((f) => hits(f, /outline(?:-style)?:\s*(?:none|0)\b/)),
      [],
      'a rule that removes the focus outline',
    );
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
