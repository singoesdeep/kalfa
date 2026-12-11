import { describe, expect, it } from 'vitest';
import { readFileSync, readdirSync } from 'node:fs';
import { join, sep } from 'node:path';
import { fileURLToPath } from 'node:url';
import { diffTotals, parseDiff, unquotePath } from '../internal/panelui/ui/js/lib/diff.js';
import { inlineText, linkKind, parseInline, parseMarkdown } from '../internal/panelui/ui/js/lib/markdown.js';
import { parseToolLog, summariseToolCall, toolCounts } from '../internal/panelui/ui/js/lib/tools.js';
import { artifactKind, attemptEntries, attemptRelative, gateFile, gateRows } from '../internal/panelui/ui/js/lib/artifacts.js';
import { adrNumber, countFindings, filterFindings, findingLocation, groupBySeverity } from '../internal/panelui/ui/js/lib/findings.js';
import { attemptHash, parseRoute } from '../internal/panelui/ui/js/lib/routes.js';
import { formatBytes } from '../internal/panelui/ui/js/lib/format.js';

/**
 * The reading views' pure logic (docs/PANEL.md, P5): the diff, markdown and
 * tool-log parsers, the artifact classifier and the findings filter, checked
 * against fixtures shaped like the files `ArtifactStore` writes.
 */

const FIXTURES = fileURLToPath(new URL('./fixtures/panel/', import.meta.url));
const fixture = (...parts: string[]): string => readFileSync(join(FIXTURES, ...parts), 'utf8').replace(/\r\n/g, '\n');
const UI = fileURLToPath(new URL('../internal/panelui/ui/', import.meta.url));

// The parsers return untyped trees from plain JS; tests read them loosely.
// eslint-disable-next-line @typescript-eslint/no-explicit-any
type Any = any;

describe('the reading views are built', () => {
  it('none of the six P5 view modules renders the placeholder P4 left', () => {
    for (const view of ['history', 'plan', 'findings', 'documents', 'doctor', 'config']) {
      const text = readFileSync(join(UI, 'js', 'views', `${view}.js`), 'utf8');
      expect(text, view).not.toContain('This view is not built yet');
      expect(text, view).not.toContain('Registered in the shell; its content is built in the next task');
      expect(text, view).toMatch(/export function render\(/);
    }
  });

  it('no view module or viewer builds markup from strings', () => {
    for (const name of readdirSync(join(UI, 'js', 'views'))) {
      expect(readFileSync(join(UI, 'js', 'views', name), 'utf8'), name).not.toMatch(/DOMParser|createContextualFragment|srcdoc/);
    }
  });
});

describe('unified diff parser', () => {
  const parsed: Any = parseDiff(fixture('attempt', 'diff.patch'));

  it('lists every file with its status and +/- counts', () => {
    expect(parsed.files.map((f: Any) => [f.path, f.status, f.added, f.removed, f.binary])).toEqual([
      ['src/util.ts', 'modified', 3, 2, false],
      ['docs/new name.md', 'renamed', 1, 1, false],
      ['assets/logo.png', 'added', 0, 0, true],
      ['tests/util.test.ts', 'added', 2, 0, false],
    ]);
    expect(diffTotals(parsed)).toEqual({ files: 4, added: 6, removed: 3 });
  });

  it('reads a rename with its old and new path and similarity', () => {
    const f = parsed.files[1];
    expect(f.oldPath).toBe('docs/old name.md');
    expect(f.newPath).toBe('docs/new name.md');
    expect(f.similarity).toBe(90);
  });

  it('numbers old and new lines through each hunk', () => {
    const [h1, h2] = parsed.files[0].hunks;
    expect([h1.oldStart, h1.oldLines, h1.newStart, h1.newLines]).toEqual([1, 5, 1, 6]);
    expect(h1.lines.map((l: Any) => [l.type, l.oldNo, l.newNo])).toEqual([
      ['context', 1, 1],
      ['del', 2, null],
      ['add', null, 2],
      ['add', null, 3],
      ['context', 3, 4],
      ['context', 4, 5],
      ['context', 5, 6],
    ]);
    expect(h2.section).toBe('export function sub(a: number, b: number): number {');
    expect(h2.lines.map((l: Any) => [l.type, l.oldNo, l.newNo, l.text])).toEqual([
      ['context', 10, 11, 'export function mul(a: number, b: number): number {'],
      // A removed line that starts with "--" is still a removed line.
      ['del', 11, null, '-- a comment that starts like a header'],
      ['add', null, 12, '  return a * b;'],
      ['context', 12, 13, '}'],
    ]);
  });

  it('marks the line "No newline at end of file" follows, counting it toward neither side', () => {
    const h2 = parsed.files[0].hunks[1];
    expect(h2.lines.at(-1).noNewline).toBe(true);
    expect(h2.lines.filter((l: Any) => l.noNewline)).toHaveLength(1);
    expect(h2.lines).toHaveLength(4);
  });

  it('reads a new file from /dev/null and a hunk with an omitted count', () => {
    const f = parsed.files[3];
    expect(f.oldPath).toBeNull();
    expect(f.hunks[0].lines.map((l: Any) => l.newNo)).toEqual([1, 2]);
    const one: Any = parseDiff('--- a/x\n+++ b/x\n@@ -3 +3 @@\n-a\n+b\n');
    expect(one.files[0].hunks[0]).toMatchObject({ oldStart: 3, oldLines: 1, newStart: 3, newLines: 1 });
    expect(one.files[0].added).toBe(1);
  });

  it('reads a deleted file, a pure rename, a quoted path and CRLF input', () => {
    const text = [
      'diff --git a/gone.txt b/gone.txt',
      'deleted file mode 100644',
      '--- a/gone.txt',
      '+++ /dev/null',
      '@@ -1 +0,0 @@',
      '-bye',
      'diff --git a/a.txt b/b.txt',
      'similarity index 100%',
      'rename from a.txt',
      'rename to b.txt',
      'diff --git "a/t\\303\\251st.txt" "b/t\\303\\251st.txt"',
      '--- "a/t\\303\\251st.txt"',
      '+++ "b/t\\303\\251st.txt"',
      '@@ -1 +1 @@',
      '-x',
      '+y',
      '',
    ].join('\r\n');
    const p: Any = parseDiff(text);
    expect(p.files.map((f: Any) => [f.path, f.status, f.added, f.removed])).toEqual([
      ['gone.txt', 'deleted', 0, 1],
      ['b.txt', 'renamed', 0, 0],
      ['tést.txt', 'modified', 1, 1],
    ]);
    expect(p.files[1].hunks).toEqual([]);
    expect(unquotePath('"a\\tb"')).toBe('a\tb');
  });

  it('returns no files for empty or non-diff text', () => {
    expect(parseDiff('').files).toEqual([]);
    expect(parseDiff('just some words\n').files).toEqual([]);
  });
});

describe('markdown parser', () => {
  const kinds = (nodes: Any[]) => nodes.map((n) => n.type);

  it('parses headings, paragraphs and emphasis', () => {
    const tree: Any = parseMarkdown('# Title\n\nSome **bold** and *it* and _also_ text.\nSecond line.\n\n### Small ##');
    expect(tree.type).toBe('root');
    expect(kinds(tree.children)).toEqual(['heading', 'paragraph', 'heading']);
    expect(tree.children[0]).toEqual({ type: 'heading', level: 1, children: [{ type: 'text', value: 'Title' }] });
    expect(tree.children[2].level).toBe(3);
    expect(inlineText(tree.children[2].children)).toBe('Small');
    const p = tree.children[1].children;
    expect(kinds(p)).toEqual(['text', 'strong', 'text', 'emphasis', 'text', 'emphasis', 'text']);
    expect(inlineText(p)).toBe('Some bold and it and also text.\nSecond line.');
    expect(parseInline('snake_case_name')).toEqual([{ type: 'text', value: 'snake_case_name' }]);
    expect(parseInline('2 * 3 * 4')).toEqual([{ type: 'text', value: '2 * 3 * 4' }]);
  });

  it('parses nested lists, ordered lists and their tightness', () => {
    const tree: Any = parseMarkdown('- a\n  - a1\n  - a2\n- b\n\n3. three\n4. four\n\n- x\n\n- y\n');
    expect(kinds(tree.children)).toEqual(['list', 'list', 'list']);
    const [ul, ol, loose] = tree.children;
    expect(ul).toMatchObject({ ordered: false, tight: true });
    expect(ul.items).toHaveLength(2);
    expect(kinds(ul.items[0].children)).toEqual(['paragraph', 'list']);
    expect(ul.items[0].children[1].items.map((i: Any) => inlineText(i.children[0].children))).toEqual(['a1', 'a2']);
    expect(ol).toMatchObject({ ordered: true, start: 3 });
    expect(ol.items).toHaveLength(2);
    expect(loose.tight).toBe(false);
    expect(loose.items).toHaveLength(2);
  });

  it('parses fenced code with its language, keeping markup inside it literal', () => {
    const tree: Any = parseMarkdown('```ts\nconst a = `x` **b** <i>\n\n  indented\n```\nafter');
    expect(tree.children[0]).toEqual({ type: 'code', lang: 'ts', text: 'const a = `x` **b** <i>\n\n  indented' });
    expect(tree.children[1].type).toBe('paragraph');
    expect(parseMarkdown('~~~\nopen fence runs to the end').children[0].text).toBe('open fence runs to the end');
  });

  it('parses inline code, which takes precedence over emphasis and links', () => {
    expect(parseInline('run `npm *test*` and ``a ` b``')).toEqual([
      { type: 'text', value: 'run ' },
      { type: 'code', value: 'npm *test*' },
      { type: 'text', value: ' and ' },
      { type: 'code', value: 'a ` b' },
    ]);
    expect(parseInline('`[x](y)`')).toEqual([{ type: 'code', value: '[x](y)' }]);
  });

  it('parses tables with alignment, escaped pipes and pipes in code', () => {
    const tree: Any = parseMarkdown('| A | B | C |\n|:--|--:|:-:|\n| 1 | `a|b` | x \\| y |\n| 2 |\n');
    const t = tree.children[0];
    expect(t.type).toBe('table');
    expect(t.align).toEqual(['left', 'right', 'center']);
    expect(t.head.map(inlineText)).toEqual(['A', 'B', 'C']);
    expect(t.rows.map((r: Any) => r.map(inlineText))).toEqual([
      ['1', 'a|b', 'x | y'],
      ['2', '', ''],
    ]);
  });

  it('parses blockquotes, nested blocks inside them, and rules', () => {
    const tree: Any = parseMarkdown('> quoted **text**\nlazy line\n> - item\n\n---\n');
    expect(kinds(tree.children)).toEqual(['blockquote', 'rule']);
    expect(kinds(tree.children[0].children)).toEqual(['paragraph', 'list']);
    expect(inlineText(tree.children[0].children[0].children)).toBe('quoted text\nlazy line');
  });

  it('parses http, https and relative links, and autolinks', () => {
    const nodes: Any = parseInline('[spec](../docs/SPEC.md) [site](https://example.invalid/a_(b)) [anchor](#top) <https://example.invalid>');
    const links = nodes.filter((n: Any) => n.type === 'link');
    expect(links.map((l: Any) => [l.href, l.kind, inlineText(l.children)])).toEqual([
      ['../docs/SPEC.md', 'relative', 'spec'],
      ['https://example.invalid/a_(b)', 'external', 'site'],
      ['#top', 'relative', 'anchor'],
      ['https://example.invalid', 'external', 'https://example.invalid'],
    ]);
    expect(parseInline('[t](http://x.invalid "Title")')[0]).toMatchObject({ type: 'link', href: 'http://x.invalid', kind: 'external' });
  });

  it('renders javascript: and data: links as plain text, whatever their spelling', () => {
    for (const href of ['javascript:alert(1)', 'JavaScript:alert(1)', 'java\tscript:alert(1)', ' javascript:x', 'data:text/html;base64,PGI+', 'vbscript:x', '//evil.invalid/x', '\\\\evil.invalid']) {
      expect(linkKind(href), href).toBeNull();
    }
    const src = 'a [bad](javascript:alert(1)) b [img](data:text/html;base64,PGI+) c <javascript:alert(1)>';
    const nodes: Any = parseInline(src);
    expect(nodes.some((n: Any) => n.type === 'link')).toBe(false);
    expect(nodes).toEqual([{ type: 'text', value: src }]);
    const tree: Any = parseMarkdown(fixture('attempt', 'builder.report.md'));
    const all = JSON.stringify(tree);
    expect(all).not.toMatch(/"href":"(?:javascript|data):/i);
    expect(all).toContain('[bad link](javascript:alert(1))');
  });

  it('keeps raw HTML in the source as text nodes', () => {
    const tree: Any = parseMarkdown('<script>alert(1)</script>\n\nText with <b onclick="x()">tags</b> inline.');
    expect(tree.children[0]).toEqual({ type: 'paragraph', children: [{ type: 'text', value: '<script>alert(1)</script>' }] });
    expect(tree.children[1].children).toEqual([{ type: 'text', value: 'Text with <b onclick="x()">tags</b> inline.' }]);
  });

  it('parses the builder report fixture into the expected block sequence', () => {
    const tree: Any = parseMarkdown(fixture('attempt', 'builder.report.md'));
    expect(kinds(tree.children)).toEqual(['heading', 'paragraph', 'heading', 'list', 'list', 'blockquote', 'table', 'code', 'paragraph', 'paragraph']);
    expect(tree.children[0].children.map((n: Any) => n.type)).toEqual(['text', 'code']);
  });
});

describe('tool-call summariser', () => {
  it('summarises Kalfa tool events, vendor lines and unreadable lines', () => {
    const rows: Any = parseToolLog(fixture('attempt', 'builder.tools.jsonl'));
    expect(rows.map((r: Any) => [r.line, r.ok, r.name, r.summary])).toEqual([
      [1, true, 'Read', 'src/util.ts'],
      [2, true, 'Edit', 'src/util.ts'],
      [3, true, 'Bash', 'npm test'],
      [4, true, 'Grep', 'export function add'],
      [5, false, 'unreadable', 'not json at all'],
    ]);
    expect(rows[0].at).toBe('2026-12-04T10:00:01.000Z');
    expect(JSON.parse(rows[2].json)).toMatchObject({ name: 'Bash', detail: 'npm test' });
    expect(toolCounts(rows)).toEqual([['Edit', 1], ['Bash', 1], ['Grep', 1], ['Read', 1]].sort((a, b) => String(a[0]).localeCompare(String(b[0]))));
  });

  it('keeps a summary to one line of bounded length', () => {
    const s = summariseToolCall({ name: 'Bash', detail: `echo a\necho b ${'x'.repeat(400)}` });
    expect(s.summary).not.toContain('\n');
    expect(s.summary.length).toBeLessThanOrEqual(160);
    expect(summariseToolCall({ name: 'Edit', input: { file_path: 'a.ts', old_string: 'x' } })).toEqual({ name: 'Edit', summary: 'a.ts' });
    expect(summariseToolCall({ item: { type: 'command_execution', command: 'ls' } })).toEqual({ name: 'command_execution', summary: 'ls' });
  });
});

describe('artifact-kind classifier', () => {
  it('maps each artifact to its viewer, and everything else to plain text', () => {
    const cases: Array<[string, string]> = [
      ['artifacts/T1/1/diff.patch', 'diff'],
      ['artifacts/T1/1/builder.report.md', 'markdown'],
      ['artifacts/T1/1/builder.prompt.md', 'markdown'],
      ['plan.rev-1.md', 'markdown'],
      ['artifacts/T1/1/builder.tools.jsonl', 'tools'],
      ['artifacts/T1/1/review.findings.json', 'findings'],
      ['artifacts/T1/1/review.second.findings.json', 'findings'],
      ['artifacts/T1/1/decision.json', 'decision'],
      ['artifacts/T1/1/gates/unit_tests.stdout.log', 'gate'],
      ['artifacts/T1/1/landing-gates/build.stderr.log', 'gate'],
      ['artifacts/T1/1/setup/install.stdout.log', 'gate'],
      ['setup/install.stdout.log', 'gate'],
      ['artifacts/T1/1/builder.stdout.log', 'text'],
      ['artifacts/T1/1/review.raw.txt', 'text'],
      ['artifacts/T1/1/review.request.json', 'text'],
      ['artifacts/T1/1/diff.stat.txt', 'text'],
      ['plan.rev-2.json', 'text'],
      ['artifacts/T1/1/unknown.bin', 'text'],
    ];
    for (const [path, kind] of cases) expect(artifactKind(path), path).toBe(kind);
    const viewers = new Set(cases.map(([, k]) => k));
    expect(viewers.size).toBe(7);
  });

  it('strips exactly the attempt prefix, so a task named like a gate folder is not a gate', () => {
    expect(attemptRelative('artifacts/setup/2/diff.patch')).toBe('diff.patch');
    expect(artifactKind('artifacts/setup/2/diff.patch')).toBe('diff');
    expect(artifactKind('artifacts/gates/1/builder.stdout.log')).toBe('text');
    expect(gateFile('artifacts/T1/1/gates/unit_tests.stderr.log')).toEqual({ folder: 'gates', name: 'unit_tests', stream: 'stderr' });
  });

  it('groups gate output by folder and joins each gate to its recorded result by its file-safe name', () => {
    const base = join(FIXTURES, 'attempt');
    const walk = (dir: string): string[] => readdirSync(dir, { withFileTypes: true }).flatMap((e) => (e.isDirectory() ? walk(join(dir, e.name)) : [join(dir, e.name)]));
    const files = walk(base).map((abs) => ({ path: `artifacts/T1/1/${abs.slice(base.length + 1).split(sep).join('/')}`, size: 1 }));
    const entries: Any = attemptEntries(files);
    expect(entries.map((e: Any) => [e.id, e.kind])).toEqual([
      ['decision.json', 'decision'],
      ['diff.patch', 'diff'],
      ['review.findings.json', 'findings'],
      ['builder.report.md', 'markdown'],
      ['builder.tools.jsonl', 'tools'],
      ['gates', 'gate'],
      ['landing-gates', 'gate'],
      ['builder.stdout.log', 'text'],
    ]);
    const gates = entries.find((e: Any) => e.id === 'gates');
    const decision = JSON.parse(fixture('attempt', 'decision.json'));
    const rows: Any = gateRows(gates.files, decision.gates);
    expect(rows.map((r: Any) => [r.name, r.ok, r.durationMs, r.stdout?.path.split('/').at(-1), r.stderr?.path.split('/').at(-1)])).toEqual([
      ['typecheck', true, 4200, 'typecheck.stdout.log', 'typecheck.stderr.log'],
      ['unit tests', false, 9100, 'unit_tests.stdout.log', 'unit_tests.stderr.log'],
    ]);
    const landing: Any = gateRows(entries.find((e: Any) => e.id === 'landing-gates').files, []);
    expect(landing).toEqual([{ name: 'build', ok: null, exitCode: null, durationMs: null, skipped: false, stdout: expect.objectContaining({ size: 1 }), stderr: null }]);
    // A gate that printed nothing leaves no files, yet the record still lists it.
    const silent: Any = gateRows([], [{ name: 'lint', ok: true, exitCode: 0, durationMs: 5 }, { name: 'e2e', ok: false, exitCode: -1, durationMs: 0, skipped: true }]);
    expect(silent.map((r: Any) => [r.name, r.ok, r.skipped, r.stdout])).toEqual([['lint', true, false, null], ['e2e', false, true, null]]);
  });
});

describe('findings filter', () => {
  const ledger = JSON.parse(fixture('kalfa.findings.json')).findings;

  it('narrows the ledger by status', () => {
    expect(filterFindings(ledger, { status: 'open' }).map((f: Any) => f.id)).toEqual(['R1:T2:1', 'R2:T1:1']);
    expect(filterFindings(ledger, { status: 'fixed' }).map((f: Any) => f.id)).toEqual(['R1:T1:1']);
    expect(filterFindings(ledger, { status: 'rejected' }).map((f: Any) => f.id)).toEqual(['R1:T1:2']);
  });

  it('narrows the ledger by severity, and by both', () => {
    expect(filterFindings(ledger, { severity: 'major' }).map((f: Any) => f.id)).toEqual(['R1:T2:1', 'R2:T1:1']);
    expect(filterFindings(ledger, { severity: 'blocker' }).map((f: Any) => f.id)).toEqual(['R1:T1:1']);
    expect(filterFindings(ledger, { status: 'open', severity: 'blocker' })).toEqual([]);
    expect(filterFindings(ledger, { status: 'all', severity: 'all' })).toHaveLength(4);
    expect(filterFindings(ledger, {})).toHaveLength(4);
    expect(filterFindings(ledger, { text: 'SRC/B.TS' }).map((f: Any) => f.id)).toEqual(['R2:T1:1']);
  });

  it('counts, groups and locates findings', () => {
    expect(countFindings(ledger)).toEqual({ byStatus: { open: 2, fixed: 1, rejected: 1 }, bySeverity: { blocker: 1, major: 2, minor: 1 }, total: 4 });
    const review = JSON.parse(fixture('attempt', 'review.findings.json'));
    expect(groupBySeverity(review.findings).map((g: Any) => [g.severity, g.findings.length])).toEqual([
      ['blocker', 1],
      ['major', 1],
      ['minor', 1],
    ]);
    expect(findingLocation(ledger[0])).toBe('src/util.ts:12');
    expect(findingLocation(ledger[2])).toBe('');
    expect(adrNumber('0035')).toBe(35);
    expect(adrNumber('ADR 0007')).toBe(7);
    expect(adrNumber(undefined)).toBeNull();
  });
});

describe('deep link to an artifact', () => {
  it('extends the attempt link with an optional file, leaving the three-part link unchanged', () => {
    expect(attemptHash('R1', 'T1', 2)).toBe('#/history/R1/T1/2');
    expect(attemptHash('R1', 'T1', 2, 'gates')).toBe('#/history/R1/T1/2/gates');
    expect(parseRoute(attemptHash('R1', 'T1', 2, 'gates/unit_tests.stdout.log'))).toEqual({ view: 'history', segments: ['R1', 'T1', '2', 'gates/unit_tests.stdout.log'] });
  });

  it('formats byte sizes', () => {
    expect(formatBytes(512)).toBe('512 B');
    expect(formatBytes(2048)).toBe('2.0 KB');
    expect(formatBytes(5_400_000)).toBe('5.1 MB');
    expect(formatBytes(undefined)).toBe('—');
  });
});
