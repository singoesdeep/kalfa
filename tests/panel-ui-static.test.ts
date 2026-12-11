import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { existsSync, readFileSync, readdirSync } from 'node:fs';
import { dirname, extname, join, relative, resolve, sep } from 'node:path';
import { fileURLToPath } from 'node:url';
import { createPanelServer, type PanelServer } from '../src/panel/server.js';

/**
 * Static checks on the panel UI (docs/PANEL.md, P4): the CSP-safe page, no
 * markup-parsing DOM APIs, colour only through tokens, every referenced file
 * present, every view with a module, and the whole UI served by the server.
 */

const ROOT = fileURLToPath(new URL('..', import.meta.url));
const UI = join(ROOT, 'internal', 'panelui', 'ui');
const read = (...parts: string[]): string => readFileSync(join(UI, ...parts), 'utf8').replace(/\r\n/g, '\n');

const walk = (dir: string): string[] =>
  readdirSync(dir, { withFileTypes: true }).flatMap((e) => (e.isDirectory() ? walk(join(dir, e.name)) : [join(dir, e.name)]));
const files = walk(UI);
const byExt = (ext: string): string[] => files.filter((f) => extname(f) === ext);
const rel = (f: string): string => relative(UI, f).split(sep).join('/');

const stripCssComments = (css: string): string => css.replace(/\/\*[\s\S]*?\*\//g, '');

/** Every `property: value` declaration value in a stylesheet (selectors and at-rule preludes excluded). */
function declarationValues(css: string): Array<{ property: string; value: string }> {
  const out: Array<{ property: string; value: string }> = [];
  const body = stripCssComments(css);
  // Declarations live between `{` or `;` and the next `;` or `}`. A CSS escape is
  // consumed one way only: a hex escape takes its whole run of up to six digits
  // (fewer only when no hex digit follows), and any other escape is a non-hex
  // character, so a name that fails to become a declaration cannot backtrack
  // through every way of splitting its escapes.
  const re = /[{;]\s*((?:[-_a-zA-Z0-9\u0080-\uFFFF]|\\(?:(?:[0-9a-fA-F]{1,5}(?![0-9a-fA-F])|[0-9a-fA-F]{6})(?:\r\n|[ \t\r\n\f])?|[^\r\n\f0-9a-fA-F]))+)\s*:\s*([^;{}]+)(?=[;}])/g;
  for (const m of body.matchAll(re)) out.push({ property: m[1]!, value: m[2]!.trim() });
  return out;
}

// Every <named-color> keyword in CSS Color 4 (148). `transparent` and `currentColor`
// carry no hue of their own, so they are not colour literals here.
const NAMED_COLOURS = [
  'aliceblue', 'antiquewhite', 'aqua', 'aquamarine', 'azure', 'beige', 'bisque', 'black', 'blanchedalmond', 'blue',
  'blueviolet', 'brown', 'burlywood', 'cadetblue', 'chartreuse', 'chocolate', 'coral', 'cornflowerblue', 'cornsilk',
  'crimson', 'cyan', 'darkblue', 'darkcyan', 'darkgoldenrod', 'darkgray', 'darkgreen', 'darkgrey', 'darkkhaki',
  'darkmagenta', 'darkolivegreen', 'darkorange', 'darkorchid', 'darkred', 'darksalmon', 'darkseagreen',
  'darkslateblue', 'darkslategray', 'darkslategrey', 'darkturquoise', 'darkviolet', 'deeppink', 'deepskyblue',
  'dimgray', 'dimgrey', 'dodgerblue', 'firebrick', 'floralwhite', 'forestgreen', 'fuchsia', 'gainsboro',
  'ghostwhite', 'gold', 'goldenrod', 'gray', 'green', 'greenyellow', 'grey', 'honeydew', 'hotpink', 'indianred',
  'indigo', 'ivory', 'khaki', 'lavender', 'lavenderblush', 'lawngreen', 'lemonchiffon', 'lightblue', 'lightcoral',
  'lightcyan', 'lightgoldenrodyellow', 'lightgray', 'lightgreen', 'lightgrey', 'lightpink', 'lightsalmon',
  'lightseagreen', 'lightskyblue', 'lightslategray', 'lightslategrey', 'lightsteelblue', 'lightyellow', 'lime',
  'limegreen', 'linen', 'magenta', 'maroon', 'mediumaquamarine', 'mediumblue', 'mediumorchid', 'mediumpurple',
  'mediumseagreen', 'mediumslateblue', 'mediumspringgreen', 'mediumturquoise', 'mediumvioletred', 'midnightblue',
  'mintcream', 'mistyrose', 'moccasin', 'navajowhite', 'navy', 'oldlace', 'olive', 'olivedrab', 'orange',
  'orangered', 'orchid', 'palegoldenrod', 'palegreen', 'paleturquoise', 'palevioletred', 'papayawhip', 'peachpuff',
  'peru', 'pink', 'plum', 'powderblue', 'purple', 'rebeccapurple', 'red', 'rosybrown', 'royalblue', 'saddlebrown',
  'salmon', 'sandybrown', 'seagreen', 'seashell', 'sienna', 'silver', 'skyblue', 'slateblue', 'slategray',
  'slategrey', 'snow', 'springgreen', 'steelblue', 'tan', 'teal', 'thistle', 'tomato', 'turquoise', 'violet',
  'wheat', 'white', 'whitesmoke', 'yellow', 'yellowgreen',
];
const COLOUR_LITERAL = new RegExp(
  `#[0-9a-fA-F]{3,8}\\b|\\b(?:rgba?|hsla?|oklch|oklab|lab|lch|hwb|color)\\(|\\b(?:${NAMED_COLOURS.join('|')})\\b`,
  'i',
);

/**
 * The colour literals in a declaration value. Only custom-property names
 * (`--color-ansi-red`) are taken out before matching: a `var()` fallback such
 * as `var(--color-text, #fff)` is a value and is checked like any other.
 */
const colourLiterals = (value: string): string[] =>
  [...value.replace(/--[-_a-zA-Z0-9]+/g, '').matchAll(new RegExp(COLOUR_LITERAL.source, 'gi'))].map((m) => m[0]);

/** Every colour literal in a stylesheet, as `property: value (literal)`; the check every non-token sheet must pass. */
const colourViolations = (css: string): string[] =>
  declarationValues(css).flatMap(({ property, value }) => colourLiterals(value).map((lit) => `${property}: ${value} (${lit})`));

describe('panel UI: structure', () => {
  it('has the P4 layout', () => {
    for (const f of ['index.html', 'css/tokens.css', 'css/base.css', 'css/components.css', 'css/views.css', 'js/main.js', 'js/api.js', 'js/dom.js']) {
      expect(existsSync(join(UI, ...f.split('/'))), f).toBe(true);
    }
    expect(byExt('.js').filter((f) => rel(f).startsWith('js/lib/')).length).toBeGreaterThan(0);
  });

  it('has the P5 readers: pure parsers in js/lib and their DOM builders outside it', () => {
    for (const f of ['js/lib/diff.js', 'js/lib/markdown.js', 'js/lib/tools.js', 'js/lib/artifacts.js', 'js/lib/findings.js', 'js/viewers.js']) {
      expect(existsSync(join(UI, ...f.split('/'))), f).toBe(true);
    }
    // External links rendered from markdown never get the opener.
    expect(read('js', 'viewers.js')).toContain("rel: 'noopener noreferrer'");
  });

  it('has one module per view named in the shell, and the shell imports each', async () => {
    const { VIEWS } = await import('../internal/panelui/ui/js/lib/routes.js');
    expect(VIEWS.map((v: { id: string }) => v.id)).toEqual(['run', 'commands', 'history', 'queue', 'plan', 'findings', 'documents', 'doctor', 'config']);
    const main = read('js', 'main.js');
    for (const v of VIEWS as Array<{ id: string }>) {
      expect(existsSync(join(UI, 'js', 'views', `${v.id}.js`)), v.id).toBe(true);
      expect(main).toContain(`from './views/${v.id}.js'`);
    }
  });

  it('index.html has no inline script body, no style attribute and no http(s) URL', () => {
    const html = read('index.html');
    for (const m of html.matchAll(/<script\b([^>]*)>([\s\S]*?)<\/script>/g)) {
      expect(m[1]).toMatch(/\bsrc=/);
      expect(m[2]!.trim()).toBe('');
    }
    expect(html).not.toMatch(/\sstyle\s*=/i);
    expect(html).not.toMatch(/<style\b/i);
    expect(html).not.toMatch(/https?:\/\//i);
  });

  it('every asset index.html references exists', () => {
    const html = read('index.html');
    const refs = [...html.matchAll(/\b(?:src|href)="([^"]+)"/g)].map((m) => m[1]!);
    expect(refs.length).toBeGreaterThanOrEqual(5);
    for (const ref of refs) {
      expect(ref.startsWith('/'), ref).toBe(true);
      const path = ref.split(/[?#]/)[0]!;
      expect(existsSync(join(UI, ...path.slice(1).split('/'))), ref).toBe(true);
    }
  });

  it('every relative import under js/ resolves to an existing file', () => {
    let count = 0;
    for (const file of byExt('.js')) {
      const text = readFileSync(file, 'utf8');
      for (const m of text.matchAll(/(?:import|export)\s[^'"]*?from\s*['"]([^'"]+)['"]|import\s*\(\s*['"]([^'"]+)['"]\s*\)|import\s+['"]([^'"]+)['"]/g)) {
        const spec = (m[1] ?? m[2] ?? m[3])!;
        expect(spec.startsWith('./') || spec.startsWith('../'), `${rel(file)}: ${spec} is not relative`).toBe(true);
        expect(spec.endsWith('.js'), `${rel(file)}: ${spec}`).toBe(true);
        expect(existsSync(resolve(dirname(file), spec)), `${rel(file)}: ${spec}`).toBe(true);
        count += 1;
      }
    }
    expect(count).toBeGreaterThan(20);
  });

  it('every icon the code names exists in the sprite', () => {
    const sprite = read('icons.svg');
    const ids = new Set([...sprite.matchAll(/<symbol id="([^"]+)"/g)].map((m) => m[1]));
    for (const file of byExt('.js')) {
      const text = readFileSync(file, 'utf8');
      for (const m of text.matchAll(/\bicon\(\s*'([a-z-]+)'/g)) expect(ids.has(m[1]), `${rel(file)}: icon ${m[1]}`).toBe(true);
      for (const m of text.matchAll(/icon:\s*'([a-z-]+)'/g)) expect(ids.has(m[1]), `${rel(file)}: icon ${m[1]}`).toBe(true);
    }
  });
});

describe('panel UI: safety', () => {
  it('no file under internal/panelui/ui uses innerHTML, outerHTML, insertAdjacentHTML or document.write', () => {
    for (const file of files) {
      expect(readFileSync(file, 'utf8'), rel(file)).not.toMatch(/innerHTML|outerHTML|insertAdjacentHTML|document\.write/);
    }
  });

  it('no file makes a request to another host, and the token never reaches web storage', () => {
    for (const file of files) {
      // The SVG namespace is an identifier, not a request.
      const text = readFileSync(file, 'utf8').replaceAll('http://www.w3.org/2000/svg', '');
      expect(text, rel(file)).not.toMatch(/https?:\/\//);
      expect(text, rel(file)).not.toMatch(/localStorage|\beval\(|new Function\(/);
    }
  });

  it('JS sets no style attribute: computed values go through element.style only', () => {
    for (const file of byExt('.js')) {
      expect(readFileSync(file, 'utf8'), rel(file)).not.toMatch(/setAttribute\(\s*['"]style['"]|\.style\s*=|style:\s*['"]/);
    }
  });
});

describe('panel UI: CSS', () => {
  const sheets = byExt('.css');

  it('no colour literal appears in any css file other than tokens.css', () => {
    expect(sheets.length).toBe(4);
    for (const file of sheets.filter((f) => !f.endsWith(`${sep}tokens.css`))) {
      // Token names (var(--color-ansi-red)) are not colours; everything else in the value, var() fallbacks included, is checked.
      expect(colourViolations(readFileSync(file, 'utf8')), rel(file)).toEqual([]);
    }
  });

  it('the colour check catches what it should', () => {
    const bad = ['a{color:#fff}', 'a{color: rgb(1 2 3)}', 'a{background:oklch(0.5 0.1 200)}', 'a{border-color: red}', 'a{fill:hsl(1,2%,3%)}'];
    for (const css of bad) expect(declarationValues(css).some((d) => COLOUR_LITERAL.test(d.value)), css).toBe(true);
    expect(declarationValues('.ansi-fg-red{color:var(--color-ansi-red)}').some((d) => COLOUR_LITERAL.test(d.value.replace(/--[-_a-zA-Z0-9]+/g, '')))).toBe(false);
  });

  it('the stylesheet check sees a raw colour in a var() fallback and every CSS named colour', () => {
    for (const css of [
      'a{color: var(--color-text, #fff)}',
      'a{color: var(--color-text, rgb(1 2 3))}',
      'a{background: var(--color-surface, var(--color-bg, red))}',
      'a{color: rebeccapurple}',
      'a{border: 1px solid lightgoldenrodyellow}',
      'a{background: linear-gradient(papayawhip, var(--color-bg))}',
      'a{--local: whitesmoke}',
    ]) {
      expect(colourViolations(css), css).not.toEqual([]);
    }
    // CSS Color 4 names 148 colours; a name dropped from the list would go unchecked.
    expect(new Set(NAMED_COLOURS.map((n) => n.toLowerCase())).size).toBe(148);
    for (const name of NAMED_COLOURS) expect(colourViolations(`a{color:${name}}`), name).not.toEqual([]);
    // Custom-property names, even ones spelling a colour, stay out of the check.
    for (const css of [
      '.ansi-fg-red{color:var(--color-ansi-red)}',
      'a{color: var(--color-text, var(--color-muted))}',
      'a{background: transparent; stroke: currentColor}',
    ]) {
      expect(colourViolations(css), css).toEqual([]);
    }
  });

  it('checks colour fallbacks in custom properties with digits in their names', () => {
    expect(colourViolations('a{--local-2: var(--color-text, rebeccapurple)}')).toEqual([
      '--local-2: var(--color-text, rebeccapurple) (rebeccapurple)',
    ]);
    expect(colourViolations('a{--local_2: var(--color-text)}')).toEqual([]);
  });

  it('scans an escaped custom-property name followed by a brace-delimited value in linear time', () => {
    const name = `--${'\\61'.repeat(17)}`;
    const css = `a{${name}: {x}; color: red}`;
    const started = performance.now();
    const violations = colourViolations(css);
    const elapsed = performance.now() - started;
    expect(violations).toEqual(['color: red (red)']);
    expect(elapsed).toBeLessThan(500);
    // Escaped names still parse as declarations, a hex escape with its trailing space included.
    expect(declarationValues(`a{${name}: x; --\\61 b: y; --a\\:b: z; --\\1234567: w}`)).toEqual([
      { property: name, value: 'x' },
      { property: '--\\61 b', value: 'y' },
      { property: '--a\\:b', value: 'z' },
      { property: '--\\1234567', value: 'w' },
    ]);
  });

  it('no pixel literal outside tokens.css except hairlines', () => {
    for (const file of sheets.filter((f) => !f.endsWith(`${sep}tokens.css`))) {
      for (const { property, value } of declarationValues(readFileSync(file, 'utf8'))) {
        for (const m of value.matchAll(/(\d*\.?\d+)px\b/g)) expect(m[1], `${rel(file)} ${property}: ${value}`).toBe('1');
      }
      // Media queries are in em, so they follow the reader's font size.
      expect(stripCssComments(readFileSync(file, 'utf8')), rel(file)).not.toMatch(/@media[^{]*\d+px/);
    }
  });

  it('every var() a stylesheet uses is defined in tokens.css', () => {
    const tokens = read('css', 'tokens.css');
    const defined = new Set([...tokens.matchAll(/(--[a-z0-9-]+)\s*:/g)].map((m) => m[1]));
    for (const file of sheets) {
      for (const m of readFileSync(file, 'utf8').matchAll(/var\(\s*(--[a-z0-9-]+)/g)) expect(defined.has(m[1]), `${rel(file)}: ${m[1]}`).toBe(true);
    }
  });

  it('tokens.css defines a light and a dark theme, in OKLCH', () => {
    const tokens = stripCssComments(read('css', 'tokens.css'));
    expect(tokens).toMatch(/:root\s*\{[^}]*color-scheme:\s*light/);
    expect(tokens).toMatch(/:root\[data-theme="dark"\]\s*\{[^}]*color-scheme:\s*dark/);
    expect(tokens).toMatch(/@media\s*\(prefers-color-scheme:\s*dark\)/);
    for (const m of tokens.matchAll(/--color-[a-z0-9-]+\s*:\s*([^;]+);/g)) expect(m[1], m[0]).toMatch(/^oklch\(/);
    // Never pure black or white.
    expect(tokens).not.toMatch(/oklch\(\s*(?:0|1)(?:\.0+)?\s+0(?:\.0+)?\s/);
  });

  it('has a prefers-reduced-motion rule and a :focus-visible rule', () => {
    const all = sheets.map((f) => readFileSync(f, 'utf8')).join('\n');
    expect(all).toMatch(/@media\s*\(prefers-reduced-motion:\s*reduce\)/);
    expect(all).toMatch(/:focus-visible\s*[,{]/);
  });

  it('every colour token docs/PANEL-DESIGN.md names is defined in tokens.css', () => {
    const doc = readFileSync(join(ROOT, 'docs', 'PANEL-DESIGN.md'), 'utf8');
    const tokens = read('css', 'tokens.css');
    const named = [...doc.matchAll(/--color-[a-z0-9-]+/g)].map((m) => m[0]).filter((t) => !t.endsWith('-'));
    expect(new Set(named).size).toBeGreaterThan(20);
    for (const t of new Set(named)) expect(tokens, t).toMatch(new RegExp(`${t}\\s*:`));
    for (const section of ['Use scene', 'Colour strategy', 'Type', 'Density', 'signature move', 'Component vocabulary']) {
      expect(doc.toLowerCase()).toContain(section.toLowerCase());
    }
  });
});

describe('panel UI: served', () => {
  let server: PanelServer;
  let port: number;
  beforeAll(async () => {
    server = createPanelServer({ cwd: ROOT, port: 0 });
    port = await server.listen();
  });
  afterAll(async () => {
    await server.close();
  });

  it('GET / and every css, js and svg file under internal/panelui/ui answer 200 with the right Content-Type', async () => {
    const root = await fetch(`http://127.0.0.1:${port}/`);
    expect(root.status).toBe(200);
    expect(root.headers.get('content-type')).toBe('text/html; charset=utf-8');
    await root.text();
    const types: Record<string, string> = {
      '.css': 'text/css; charset=utf-8',
      '.js': 'text/javascript; charset=utf-8',
      '.svg': 'image/svg+xml',
      '.html': 'text/html; charset=utf-8',
    };
    for (const file of files) {
      const res = await fetch(`http://127.0.0.1:${port}/${rel(file)}`);
      expect(res.status, rel(file)).toBe(200);
      expect(res.headers.get('content-type'), rel(file)).toBe(types[extname(file)]);
      expect(await res.text()).toBe(readFileSync(file, 'utf8'));
    }
  });
});
