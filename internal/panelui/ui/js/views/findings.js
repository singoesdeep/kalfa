// The Findings view: the ledger (kalfa.findings.json) as a table filterable
// by status and severity, the round trend, and links to the review documents.

import { h, mount } from '../dom.js';
import { badge, table, emptyState, errorState, loadingState, notice } from '../components.js';
import { isProblem } from '../lib/board.js';
import { filterFindings, countFindings, findingLocation, adrNumber, SEVERITIES, STATUSES } from '../lib/findings.js';
import { formatCost, plural } from '../lib/format.js';
import { documentHash, routeHash } from '../lib/routes.js';

export function render({ api }) {
  const el = h('div', { class: 'view view--findings' });
  const filter = { status: 'all', severity: 'all', text: '' };
  let alive = true;
  let data = null;
  let adrs = new Map();
  const results = h('div', { class: 'section', 'aria-live': 'polite' });

  async function load() {
    mount(el, head(), loadingState('Reading the ledger'));
    try {
      const [findings, docs] = await Promise.all([api.get('/api/findings'), api.get('/api/docs').catch(() => ({ docs: [] }))]);
      data = findings;
      adrs = new Map(docs.docs.filter((d) => d.kind === 'adr' && d.root === 'repo').map((d) => [d.number, d]));
    } catch (err) {
      if (alive && err.status !== 401) mount(el, head(), errorState('Cannot read the findings', `${err.message} Reload the page; if it persists, check that \`kalfa panel\` is still running.`));
      return;
    }
    if (alive) draw();
  }

  function select(id, label, value, options) {
    return h(
      'div',
      { class: 'field' },
      h('label', { class: 'field-label', for: id }, label),
      h(
        'select',
        { class: 'select', id, onchange: (ev) => { filter[value] = ev.target.value; drawResults(); } },
        options.map(([v, text]) => h('option', { value: v, selected: filter[value] === v }, text)),
      ),
    );
  }

  function evidence(f) {
    if (f.test) return h('span', null, h('span', { class: 'muted' }, 'test '), h('span', { class: 'mono' }, f.test));
    if (f.adr) {
      const n = adrNumber(f.adr);
      const doc = n !== null ? adrs.get(n) : null;
      return doc ? h('a', { href: documentHash(doc.root, doc.path) }, `ADR ${f.adr}`, doc.title ? h('span', { class: 'muted' }, ` ${doc.title}`) : null) : h('span', { class: 'mono' }, `ADR ${f.adr}`);
    }
    return h('span', { class: 'muted' }, f.status === 'open' ? 'not yet handled' : 'none named');
  }

  function drawResults() {
    const all = data.ledger.findings;
    const shown = filterFindings(all, filter);
    mount(
      results,
      h('p', { class: 'muted' }, shown.length === all.length ? plural(all.length, 'finding') : `${shown.length} of ${plural(all.length, 'finding')}`),
      shown.length
        ? table(
            [{ label: 'Status' }, { label: 'Severity' }, { label: 'Finding', class: 'task-title' }, { label: 'Where' }, { label: 'Closed by' }, { label: 'Round', num: true }],
            shown.map((f) => ({
              key: f.id,
              cells: [
                badge(f.status),
                badge(f.severity),
                h('span', null, f.message, h('span', { class: 'mono muted block' }, f.id, f.reopens ? ` · reopens ${f.reopens}` : '')),
                findingLocation(f) ? h('span', { class: 'mono' }, findingLocation(f)) : '—',
                evidence(f),
                h('a', { href: routeHash('history', f.runId), title: `Run ${f.runId}` }, String(f.round)),
              ],
            })),
            { caption: 'Findings ledger' },
          )
        : emptyState('Nothing matches', 'No finding has that status and severity. Widen the filter to see the rest.', []),
    );
  }

  function draw() {
    const { ledger, trend, reviews } = data;
    const reviewList = reviews.length
      ? h('section', { class: 'section' }, h('h2', null, 'Review documents'), h('ul', { class: 'doc-links' }, reviews.map((d) => h('li', null, h('a', { class: 'mono', href: documentHash(d.root, d.path) }, d.path)))))
      : null;
    if (ledger === null || isProblem(ledger)) {
      mount(
        el,
        head(),
        ledger === null
          ? emptyState('No findings ledger yet', 'kalfa.findings.json is written by `kalfa followup`, which carries a finished run’s review findings forward into a follow-up plan.', [h('a', { class: 'btn', href: routeHash('commands', 'followup') }, 'Open followup')])
          : errorState('The ledger cannot be read', `${ledger.problem} Fix kalfa.findings.json by hand; it is committed, so git has its history.`),
        reviewList,
      );
      return;
    }
    const c = countFindings(ledger.findings);
    const trendSection = isProblem(trend)
      ? notice(`The round trend could not be computed: ${trend.problem}`)
      : trend.length
        ? h('section', { class: 'section' }, h('h2', null, 'Round trend'), table([{ label: 'Round', num: true }, { label: 'Findings', num: true }, { label: 'Cost', num: true }], trend.map((t) => ({ cells: [String(t.round), String(t.findings), t.costUsd === undefined || t.costUsd === null ? '—' : formatCost(t.costUsd)] })), { caption: 'Findings per follow-up round' }))
        : null;
    mount(
      el,
      head(h('div', { class: 'counts' }, STATUSES.filter((s) => c.byStatus[s]).map((s) => badge(s, { label: `${c.byStatus[s]} ${s}` })))),
      h(
        'div',
        { class: 'filter-bar', role: 'search' },
        select('f-status', 'Status', 'status', [['all', 'Any status'], ...STATUSES.map((s) => [s, s[0].toUpperCase() + s.slice(1)])]),
        select('f-severity', 'Severity', 'severity', [['all', 'Any severity'], ...SEVERITIES.map((s) => [s, s[0].toUpperCase() + s.slice(1)])]),
        h('div', { class: 'field' }, h('label', { class: 'field-label', for: 'f-text' }, 'Search'), h('input', { class: 'input', id: 'f-text', type: 'search', placeholder: 'File, task or words', value: filter.text, oninput: (ev) => { filter.text = ev.target.value; drawResults(); } })),
      ),
      results,
      trendSection,
      reviewList,
    );
    drawResults();
  }

  const head = (extra) => h('header', { class: 'view-head' }, h('div', { class: 'view-title' }, h('h1', null, 'Findings'), extra ?? null, h('p', { class: 'muted' }, 'Every review finding carried forward, and what closed it: the regression test that proves a fix, or the decision record that rejects it.')));

  load();
  return {
    el,
    destroy() {
      alive = false;
    },
  };
}
