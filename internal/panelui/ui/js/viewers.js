// DOM builders for the reading views: the markdown tree and each artifact
// viewer. They consume the pure trees from js/lib/ and create nodes; every
// string from a file reaches the page as a text node.

import { h, icon } from './dom.js';
import { badge, kv, table, disclosure, notice } from './components.js';
import { parseMarkdown } from './lib/markdown.js';
import { parseDiff, diffTotals } from './lib/diff.js';
import { parseToolLog } from './lib/tools.js';
import { gateRows, gatesFromDecision, attemptRelative } from './lib/artifacts.js';
import { groupBySeverity, findingLocation } from './lib/findings.js';
import { formatBytes, formatDuration, formatTime, plural } from './lib/format.js';

// Markdown.

const HEADING_TAG = { 1: 'h2', 2: 'h3', 3: 'h4', 4: 'h4', 5: 'h4', 6: 'h4' };

/**
 * Render a markdown tree. `opts.resolve(href)` maps a relative link to a
 * panel hash (or null): a relative link with no in-panel target is shown as
 * text, because the panel serves no repository files (ADR 0036).
 */
export function markdownNodes(tree, opts = {}) {
  const inline = (nodes) =>
    nodes.map((n) => {
      switch (n.type) {
        case 'text':
          return n.value;
        case 'code':
          return h('code', null, n.value);
        case 'emphasis':
          return h('em', null, inline(n.children));
        case 'strong':
          return h('strong', null, inline(n.children));
        case 'break':
          return h('br');
        case 'link': {
          if (n.kind === 'external') return h('a', { href: n.href, target: '_blank', rel: 'noopener noreferrer' }, inline(n.children));
          const target = opts.resolve ? opts.resolve(n.href) : null;
          return target ? h('a', { href: target }, inline(n.children)) : h('span', { class: 'prose-dead-link', title: n.href }, inline(n.children));
        }
        default:
          return null;
      }
    });
  const block = (n, tight = false) => {
    switch (n.type) {
      case 'heading':
        return h(HEADING_TAG[n.level] ?? 'h4', null, inline(n.children));
      case 'paragraph':
        return tight ? inline(n.children) : h('p', null, inline(n.children));
      case 'list':
        return h(
          n.ordered ? 'ol' : 'ul',
          { start: n.ordered && n.start !== 1 ? n.start : null },
          n.items.map((item) => h('li', null, item.children.map((c) => block(c, n.tight)))),
        );
      case 'code':
        return h('pre', { class: 'prose-code', tabindex: '0', dataset: { lang: n.lang } }, h('code', null, n.text));
      case 'blockquote':
        return h('blockquote', null, n.children.map((c) => block(c)));
      case 'table':
        return h(
          'div',
          { class: 'table-wrap' },
          h(
            'table',
            { class: 'table' },
            h('thead', null, h('tr', null, n.head.map((c, i) => h('th', { scope: 'col', dataset: { align: n.align[i] } }, inline(c))))),
            h('tbody', null, n.rows.map((r) => h('tr', null, r.map((c, i) => h('td', { dataset: { align: n.align[i] } }, inline(c)))))),
          ),
        );
      case 'rule':
        return h('hr');
      default:
        return null;
    }
  };
  return h('div', { class: 'prose' }, tree.children.map((n) => block(n)));
}

export const markdownView = (text, opts) => markdownNodes(parseMarkdown(text), opts);

// Shared pieces.

export function truncatedNotice(body) {
  return body?.truncated ? notice(`This file is ${formatBytes(body.size)}; only the first ${formatBytes(body.text?.length ?? 0)} is shown.`) : null;
}

export const plainText = (text) => h('pre', { class: 'artifact-text', tabindex: '0' }, text === '' ? h('span', { class: 'muted' }, '(empty)') : text);

function parseJson(text) {
  try {
    return { ok: true, value: JSON.parse(text) };
  } catch (err) {
    return { ok: false, error: err instanceof Error ? err.message : String(err) };
  }
}

/** A JSON artifact that did not parse: say so, then show it as text. */
const jsonFallback = (text, error) => [notice(`This file is not valid JSON (${error}); it is shown as text.`), plainText(text)];

// Diff.

const SIGN = { add: '+', del: '−', context: ' ' };
const STATUS_WORD = { added: 'added', deleted: 'deleted', renamed: 'renamed', copied: 'copied', modified: 'modified' };

/** Big diffs render file by file: a file over this many lines starts collapsed. */
const OPEN_LIMIT = 400;

export function diffView(text) {
  const parsed = parseDiff(text);
  if (parsed.files.length === 0) return [h('p', { class: 'muted' }, 'This diff changes no files.'), text.trim() ? plainText(text) : null];
  const totals = diffTotals(parsed);
  const counts = (f) => h('span', { class: 'diff-counts' }, h('span', { class: 'diff-add' }, `+${f.added}`), ' ', h('span', { class: 'diff-del' }, `−${f.removed}`));
  const fileId = (i) => `diff-file-${i}`;
  const summary = table(
    [{ label: 'File' }, { label: 'Change' }, { label: 'Lines', num: true }],
    parsed.files.map((f, i) => ({
      key: f.path,
      cells: [
        h('a', { class: 'mono', href: `#${fileId(i)}`, onclick: (ev) => { ev.preventDefault(); document.getElementById(fileId(i))?.scrollIntoView(); } }, f.status === 'renamed' || f.status === 'copied' ? `${f.oldPath} → ${f.newPath}` : f.path),
        STATUS_WORD[f.status] + (f.binary ? ', binary' : ''),
        f.binary ? '—' : counts(f),
      ],
    })),
    { caption: 'Files changed' },
  );
  const fileBody = (f) => {
    if (f.binary) return h('p', { class: 'muted diff-note' }, 'Binary file: no line changes to show.');
    if (f.hunks.length === 0) return h('p', { class: 'muted diff-note' }, f.status === 'renamed' ? 'Renamed without changes.' : 'No line changes.');
    const rows = [];
    for (const hunk of f.hunks) {
      rows.push(h('tr', { class: 'diff-hunk' }, h('td', { colspan: '4' }, hunk.header)));
      for (const line of hunk.lines) {
        rows.push(
          h(
            'tr',
            { class: `diff-line diff-line--${line.type}` },
            h('td', { class: 'diff-no' }, line.oldNo ?? ''),
            h('td', { class: 'diff-no' }, line.newNo ?? ''),
            h('td', { class: 'diff-sign', 'aria-label': line.type === 'add' ? 'added' : line.type === 'del' ? 'removed' : null }, SIGN[line.type]),
            h('td', { class: 'diff-text' }, line.text, line.noNewline ? h('span', { class: 'diff-eof' }, ' No newline at end of file') : null),
          ),
        );
      }
    }
    return h('div', { class: 'diff-scroll' }, h('table', { class: 'diff' }, h('tbody', null, rows)));
  };
  const files = parsed.files.map((f, i) => {
    const size = f.hunks.reduce((n, hk) => n + hk.lines.length, 0);
    const label = h('span', { class: 'diff-file-name' }, h('span', { class: 'mono' }, f.status === 'renamed' ? `${f.oldPath} → ${f.newPath}` : f.path), ' ', h('span', { class: 'muted' }, STATUS_WORD[f.status]), ' ', f.binary ? null : counts(f));
    const d = disclosure(label, null, size <= OPEN_LIMIT);
    d.id = fileId(i);
    const host = d.querySelector('.disclosure-body');
    // Build the lines only when the file is first opened.
    const fill = () => {
      if (host.childNodes.length === 0) host.append(fileBody(f));
    };
    if (d.open) fill();
    d.addEventListener('toggle', () => d.open && fill());
    return d;
  });
  return [
    h('p', { class: 'muted' }, `${plural(totals.files, 'file')} changed, `, h('span', { class: 'diff-add' }, `+${totals.added}`), ' ', h('span', { class: 'diff-del' }, `−${totals.removed}`)),
    summary,
    h('div', { class: 'diff-files' }, files),
  ];
}

// Tool calls.

/** Rows are built a page at a time; "Show more" appends the next page, so every row stays reachable. */
const TOOL_PAGE = 2000;

export function toolsView(text) {
  const rows = parseToolLog(text);
  if (rows.length === 0) return h('p', { class: 'muted' }, 'No tool calls were recorded.');
  const row = (r) => {
      const pre = h('pre', { class: 'artifact-text', tabindex: '0' });
      const d = disclosure(
        h('span', { class: 'tool-row' }, h('span', { class: 'tool-time' }, r.at ? formatTime(r.at, Date.now()) : `#${r.line}`), h('strong', { class: r.ok ? 'tool-name' : 'tool-name tool-name--bad' }, r.name), h('span', { class: 'tool-summary' }, r.summary)),
        pre,
      );
      d.addEventListener('toggle', () => {
        if (d.open && !pre.firstChild) pre.textContent = r.json;
      });
      return h('li', null, d);
  };
  const list = h('ol', { class: 'tool-list' });
  const status = h('p', { class: 'muted', 'aria-live': 'polite' });
  const more = h('button', { type: 'button', class: 'btn' });
  let shown = 0;
  const page = () => {
    const next = rows.slice(shown, shown + TOOL_PAGE);
    list.append(...next.map(row));
    shown += next.length;
    const left = rows.length - shown;
    status.textContent = left > 0 ? `Showing ${shown} of ${rows.length} entries.` : '';
    more.textContent = `Show ${Math.min(left, TOOL_PAGE)} more`;
    more.hidden = left <= 0;
  };
  more.addEventListener('click', page);
  page();
  return [h('p', { class: 'muted' }, `${plural(rows.length, 'entry', 'entries')}. Open one to see its JSON.`), status, list, h('div', { class: 'btn-row' }, more)];
}

// Review findings.

function findingItem(f) {
  const loc = findingLocation(f);
  return h(
    'li',
    { class: 'finding' },
    h('div', { class: 'finding-head' }, badge(f.severity ?? 'unknown'), loc ? h('span', { class: 'mono' }, loc) : h('span', { class: 'muted' }, 'No file named'), f.claim ? h('span', { class: 'muted finding-claim' }, `claim ${f.claim}`) : null, f.check?.status ? h('span', { class: 'muted finding-check' }, `check ${f.check.status}`) : null),
    h('p', { class: 'finding-text' }, f.summary ?? f.message ?? ''),
    f.suggestion ? h('p', { class: 'finding-suggestion' }, h('strong', null, 'Suggestion: '), f.suggestion) : null,
    f.check?.reason ? h('p', { class: 'muted' }, f.check.reason) : null,
  );
}

export function findingsList(findings) {
  return groupBySeverity(findings).map((g) => h('section', { class: 'section' }, h('h3', null, `${badgeLabel(g.severity)} · ${g.findings.length}`), h('ul', { class: 'finding-list' }, g.findings.map(findingItem))));
}

const badgeLabel = (s) => ({ blocker: 'Blockers', major: 'Major', minor: 'Minor' })[s] ?? 'Other';

export function findingsView(text) {
  const parsed = parseJson(text);
  if (!parsed.ok) return jsonFallback(text, parsed.error);
  const v = parsed.value ?? {};
  const findings = Array.isArray(v.findings) ? v.findings : Array.isArray(v) ? v : null;
  if (!findings) return [notice('This file holds no findings list; it is shown as text.'), plainText(text)];
  // The writer lists a refuted finding in `findings` (every finding, with its
  // check) and again in `discarded`: show it once, under Discarded only.
  const listed = Array.isArray(v.discarded) ? v.discarded : [];
  const refuted = (f) => f?.check?.status === 'unsupported';
  const key = (f) => JSON.stringify(f);
  const known = new Set(listed.map(key));
  const discarded = [...listed, ...findings.filter((f) => refuted(f) && !known.has(key(f)))];
  const standing = findings.filter((f) => !refuted(f) && !known.has(key(f)));
  return [
    findings.length === 0 ? h('p', null, 'The reviewer found nothing.') : standing.length === 0 ? h('p', null, 'Every finding was discarded by the claim check.') : findingsList(standing),
    discarded.length ? h('section', { class: 'section' }, disclosure(`Discarded by the claim check · ${discarded.length}`, h('ul', { class: 'finding-list' }, discarded.map(findingItem)))) : null,
  ];
}

// Decision.

const NEXT = { retry: 'Retry the task', block: 'Block the task', commit: 'Commit the work' };

export function decisionView(text, ctx = {}) {
  const parsed = parseJson(text);
  if (!parsed.ok) return jsonFallback(text, parsed.error);
  const d = parsed.value ?? {};
  const gates = gatesFromDecision(d);
  const evidence = Array.isArray(d.evidence) ? d.evidence : [];
  return [
    h('p', { class: 'decision-next' }, h('strong', null, NEXT[d.next] ?? String(d.next ?? 'Unknown')), d.outcome ? h('span', { class: 'muted' }, ` · outcome ${String(d.outcome).replace(/_/g, ' ')}`) : null),
    d.reason ? h('p', { class: 'task-text' }, d.reason) : null,
    kv([
      ['Decided', d.at ? formatTime(d.at, Date.now()) : null],
      ['Task', d.taskId ? h('span', { class: 'mono' }, `${d.taskId} attempt ${d.attempt ?? '?'}`) : null],
    ]),
    Array.isArray(d.blocking) && d.blocking.length ? h('section', { class: 'section' }, h('h3', null, 'Blocking findings'), h('ul', { class: 'finding-list' }, d.blocking.map(findingItem))) : null,
    gates.length
      ? h('section', { class: 'section' }, h('h3', null, 'Gates'), table([{ label: 'Result' }, { label: 'Gate' }, { label: 'Exit', num: true }, { label: 'Time', num: true }], gates.map((g) => ({ cells: [badge(g.skipped ? 'skip' : g.ok ? 'passed' : 'failed', g.skipped ? { label: 'Not run' } : {}), g.name, String(g.exitCode ?? '—'), formatDuration(g.durationMs)] }))))
      : null,
    evidence.length
      ? h(
          'section',
          { class: 'section' },
          h('h3', null, 'Evidence'),
          h(
            'ul',
            { class: 'evidence-list' },
            evidence.map((p) => {
              const target = ctx.evidenceHref ? ctx.evidenceHref(String(p)) : null;
              return h('li', null, target ? h('a', { class: 'mono', href: target }, String(p)) : h('span', { class: 'mono' }, String(p)));
            }),
          ),
        )
      : null,
    Array.isArray(d.adrsRenumbered) && d.adrsRenumbered.length ? h('section', { class: 'section' }, h('h3', null, 'Decision records renumbered'), h('ul', null, d.adrsRenumbered.map((r) => h('li', { class: 'mono' }, `${r.from ?? r.old ?? '?'} → ${r.to ?? r.new ?? '?'}`)))) : null,
  ];
}

// Gate output.

/**
 * One gate group (`gates/`, `landing-gates/`, `setup/`): each gate with its
 * result when the record knows it, and its stdout, its stderr and the log of
 * its server, fetched with `load(file)` (returns the artifact body) when the operator opens it.
 * `opts.open` names one file (attempt-relative): its stream starts open and
 * loaded, which is where an evidence link to that file lands.
 */
export function gatesView(files, recordGates, load, opts = {}) {
  const rows = gateRows(files, recordGates);
  if (rows.length === 0) return h('p', { class: 'muted' }, 'No gate output was written.');
  return h(
    'ul',
    { class: 'gate-list' },
    rows.map((g) => {
      const status = g.skipped ? badge('skip', { label: 'Not run' }) : g.ok === null ? badge('pending', { label: 'Result not recorded' }) : badge(g.ok ? 'passed' : 'failed');
      const stream = (label, file) => {
        if (!file) return null;
        const host = h('div', null);
        const rel = attemptRelative(file.path);
        const cited = opts.open !== undefined && opts.open !== null && rel === opts.open;
        const d = disclosure(h('span', null, label, ' ', h('span', { class: 'mono muted' }, rel), ' ', h('span', { class: 'muted' }, formatBytes(file.size))), host, cited);
        const fill = async () => {
          if (host.firstChild) return;
          host.append(h('p', { class: 'muted' }, 'Loading…'));
          try {
            const body = await load(file);
            host.replaceChildren(truncatedNotice(body) ?? '', plainText(body.text));
          } catch (err) {
            host.replaceChildren(notice(`Could not read ${rel}: ${err.message}`, 'error'));
          }
        };
        d.addEventListener('toggle', () => (d.open ? fill() : undefined));
        if (cited) {
          fill();
          setTimeout(() => d.scrollIntoView?.({ block: 'nearest' }), 0);
        }
        return d;
      };
      return h(
        'li',
        { class: 'gate-item' },
        h('div', { class: 'finding-head' }, status, h('strong', null, g.name), g.exitCode !== null ? h('span', { class: 'muted num' }, `exit ${g.exitCode}`) : null, g.durationMs !== null ? h('span', { class: 'muted num' }, formatDuration(g.durationMs)) : null),
        stream('stdout', g.stdout),
        stream('stderr', g.stderr),
        stream('server', g.serve),
        !g.stdout && !g.stderr && !g.serve ? h('p', { class: 'muted' }, g.skipped ? 'It did not run.' : 'It printed nothing.') : null,
        gateOutputs(g),
      );
    }),
  );
}

/**
 * The files a gate declared as its outputs, as paths only: the panel does not
 * serve them. Null when the gate has none.
 */
function gateOutputs(g) {
  if (g.outputs.length === 0 && g.skippedOutputs.length === 0) return null;
  return h(
    'div',
    null,
    h('span', { class: 'muted' }, 'Outputs'),
    h(
      'ul',
      { class: 'evidence-list' },
      g.outputs.map((p) => h('li', null, h('span', { class: 'mono' }, p))),
      g.skippedOutputs.map((p) => h('li', null, h('span', { class: 'mono' }, p), ' ', h('span', { class: 'muted' }, 'over the cap, not kept'))),
    ),
  );
}

export { icon };
