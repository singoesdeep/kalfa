// The Documents view: the operator documents GET /api/docs lists — decision
// records, SPEC, PRD, review documents, and the current run's TASKS.md and
// BLOCKED.md — in a list beside the selected one, rendered.
//
//   #/documents                      the list, first document open
//   #/documents/<root>/<path>        that document (ADR 0033)
//   #/documents/auto/<chainId>         an autopilot report (ADR 0061)

import { h, mount } from '../dom.js';
import { badge, emptyState, errorState, loadingState } from '../components.js';
import { formatBytes } from '../lib/format.js';
import { documentHash, routeHash } from '../lib/routes.js';
import { markdownView, truncatedNotice } from '../viewers.js';

const GROUPS = [
  { kinds: ['blocked', 'tasks'], title: 'Current run' },
  { kinds: ['spec', 'prd'], title: 'Specification' },
  { kinds: ['review'], title: 'Review documents' },
  { kinds: ['adr'], title: 'Decision records' },
];

const LABEL = { spec: 'SPEC', prd: 'PRD', tasks: 'TASKS.md', blocked: 'BLOCKED.md' };

/** Resolve `href` against the directory of `path`, posix-style; null when it climbs out. */
function resolvePath(path, href) {
  const parts = path.split('/').slice(0, -1);
  for (const p of href.split('/')) {
    if (p === '' || p === '.') continue;
    if (p === '..') {
      if (parts.length === 0) return null;
      parts.pop();
    } else parts.push(p);
  }
  return parts.join('/');
}

export function render({ api, segments }) {
  const el = h('div', { class: 'view view--documents' });
  const list = h('nav', { class: 'doc-nav', 'aria-label': 'Documents' });
  const reader = h('article', { class: 'doc-reader', 'aria-live': 'polite' });
  let seg = segments;
  let docs = null;
  let ticket = 0;
  let alive = true;

  const label = (d) => (d.kind === 'adr' ? `${String(d.number).padStart(4, '0')} ${d.title ?? d.path}` : LABEL[d.kind] ?? d.path);
  const isSel = (d, sel) => sel && d.root === sel.root && d.path === sel.path;

  function drawList(sel) {
    mount(
      list,
      GROUPS.map((g) => {
        const items = docs.filter((d) => g.kinds.includes(d.kind));
        if (items.length === 0) return null;
        return h(
          'section',
          { class: 'doc-group' },
          h('h2', null, g.title),
          h(
            'ul',
            { class: 'doc-list' },
            items.map((d) =>
              h(
                'li',
                null,
                h(
                  'a',
                  { class: 'doc-link', href: documentHash(d.root, d.path), 'aria-current': isSel(d, sel) ? 'page' : null },
                  h('span', { class: d.kind === 'adr' ? 'doc-title' : 'doc-title mono' }, label(d)),
                  d.kind === 'adr' && d.status ? h('span', { class: 'doc-meta' }, d.status) : d.root === 'worktree' ? h('span', { class: 'doc-meta' }, 'run worktree') : d.kind === 'review' ? h('span', { class: 'doc-meta mono' }, d.path.split('/').pop()) : null,
                ),
              ),
            ),
          ),
        );
      }),
    );
  }

  async function drawDoc(sel) {
    const my = ++ticket;
    mount(reader, loadingState('Reading the document'));
    let body;
    try {
      body = await api.get(`/api/docs/file?root=${encodeURIComponent(sel.root)}&path=${encodeURIComponent(sel.path)}`);
    } catch (err) {
      if (my === ticket && err.status !== 401) mount(reader, errorState('Cannot read this document', `${err.message} Pick it again from the list; if it keeps failing, open it in an editor.`));
      return;
    }
    if (my !== ticket || !alive) return;
    // A relative link reaches another listed document in the panel; anything else is shown as text (ADR 0036).
    const resolve = (href) => {
      const [path] = href.split('#');
      if (!path) return null;
      let decoded;
      try {
        decoded = decodeURIComponent(path);
      } catch {
        return null;
      }
      const target = resolvePath(sel.path, decoded);
      const doc = target !== null && docs.find((d) => d.root === sel.root && d.path === target);
      return doc ? documentHash(doc.root, doc.path) : null;
    };
    mount(
      reader,
      h('header', { class: 'doc-head' }, h('div', { class: 'btn-row' }, sel.kind === 'adr' && sel.status ? badge(sel.status === 'accepted' ? 'done' : /superseded/.test(sel.status) ? 'skipped' : 'pending', { label: sel.status }) : null, h('span', { class: 'mono muted' }, `${sel.root === 'worktree' ? 'run worktree: ' : ''}${sel.path}`), h('span', { class: 'muted' }, formatBytes(body.size)))),
      truncatedNotice(body),
      markdownView(body.text, { resolve }),
    );
  }

  async function draw() {
    const [root, path] = seg;
    const my = ++ticket;
    if (root === 'auto' && path) {
      const title = h('header', { class: 'view-head' }, h('h1', null, `Autopilot report · ${path}`));
      mount(el, title, loadingState('Reading the report'));
      try {
        const body = await api.get(`/api/auto/${encodeURIComponent(path)}/report`);
        if (my === ticket && alive) mount(el, title, truncatedNotice(body), markdownView(body.text));
      } catch (err) {
        if (my === ticket && alive && err.status !== 401) {
          mount(el, title, errorState('Cannot read this report', err.message, [h('a', { class: 'btn', href: routeHash('run') }, 'Back to Run')]));
        }
      }
      return;
    }

    if (docs === null) {
      mount(el, head(), loadingState('Listing documents'));
      try {
        docs = (await api.get('/api/docs')).docs;
      } catch (err) {
        if (alive && my === ticket && err.status !== 401) mount(el, head(), errorState('Cannot list the documents', `${err.message} Reload the page; if it persists, check that \`kalfa panel\` is still running.`));
        return;
      }
      if (!alive || my !== ticket) return;
    }
    if (docs.length === 0) {
      mount(el, head(), emptyState('No documents yet', 'Decision records (docs/adr/), docs/SPEC.md, docs/PRD.md and review documents appear here once a run or `kalfa spec` writes them, and the current run’s TASKS.md and BLOCKED.md while it has a worktree.', [h('a', { class: 'btn', href: routeHash('commands', 'spec') }, 'Write a spec')]));
      return;
    }
    if (reader.parentNode?.parentNode !== el) {
      mount(el, head(), h('div', { class: 'documents-work' }, list, reader));
    }
    const asked = root && path ? docs.find((d) => d.root === root && d.path === path) : null;
    const sel = asked ?? (root && path ? null : docs.find((d) => d.kind === 'blocked') ?? docs.find((d) => d.kind === 'spec') ?? docs[0]);
    drawList(sel);
    if (!sel) {
      mount(reader, emptyState('No such document', `${path} is not one of the documents the panel lists. It may have been removed, or the run that wrote it has moved on.`, [h('a', { class: 'btn', href: routeHash('documents') }, 'All documents')]));
      return;
    }
    drawDoc(sel);
  }

  const head = () => h('header', { class: 'view-head' }, h('div', { class: 'view-title' }, h('h1', null, 'Documents'), h('p', { class: 'muted' }, 'What the runs wrote down for you: decisions made instead of asking, the spec, reviews, and the current run’s task list and blockers.')));

  draw();
  return {
    el,
    update(next) {
      seg = next;
      draw();
    },
    destroy() {
      alive = false;
      ticket += 1;
    },
  };
}
