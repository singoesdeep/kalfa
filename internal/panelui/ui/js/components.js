// The component set the views share (docs/PANEL-DESIGN.md, "Component vocabulary").

import { h, icon, mount, clear, append } from './dom.js';
import { statusInfo } from './lib/status.js';
import { createAnsiParser } from './lib/ansi.js';
import { stickDecision } from './lib/scroll.js';

/** Status badge: icon + label, tone from the status model. */
export function badge(status, opts = {}) {
  const info = statusInfo(status);
  return h(
    'span',
    { class: `badge${opts.plain ? ' badge--plain' : ''}`, dataset: { tone: info.tone, status } },
    icon(info.icon),
    opts.label ?? info.label,
  );
}

export function button(label, opts = {}) {
  const cls = ['btn', ...(opts.variant ? [`btn--${opts.variant}`] : []), ...(opts.small ? ['btn--small'] : []), ...(opts.class ? [opts.class] : [])];
  return h(
    'button',
    { type: opts.type ?? 'button', class: cls.join(' '), onclick: opts.onClick, disabled: opts.disabled, title: opts.title, 'aria-pressed': opts.pressed === undefined ? null : String(opts.pressed) },
    opts.icon ? icon(opts.icon) : null,
    label,
  );
}

/** A key-value list. `items`: [[label, value]]; values may be nodes. Empty values are skipped. */
export function kv(items, opts = {}) {
  const rows = items
    .filter(([, v]) => v !== null && v !== undefined && v !== '')
    .map(([k, v]) => h('div', null, h('dt', null, k), h('dd', null, v)));
  return h('dl', { class: `kv${opts.strip ? ' kv--strip' : ''}` }, opts.strip ? rows : rows.flatMap((r) => [...r.childNodes]));
}

/**
 * A table. `columns`: [{ label, num?, class? }]; `rows`: [{ cells: [...], selected?, onSelect?, key? }].
 * A selectable row is reachable by keyboard: it holds a button in its first cell.
 */
export function table(columns, rows, opts = {}) {
  const head = h('thead', null, h('tr', null, columns.map((c) => h('th', { scope: 'col', class: c.num ? 'num' : c.class }, c.label))));
  const body = h('tbody', null, rows.map((r) => tableRow(columns, r)));
  return h('div', { class: 'table-wrap' }, h('table', { class: `table${opts.class ? ` ${opts.class}` : ''}` }, opts.caption ? h('caption', { class: 'visually-hidden' }, opts.caption) : null, head, body));
}

export function tableRow(columns, row) {
  return h(
    'tr',
    {
      class: row.onSelect ? 'is-clickable' : null,
      'aria-selected': row.onSelect ? String(Boolean(row.selected)) : null,
      onclick: row.onSelect ? (ev) => (ev.target.closest('a, button') ? null : row.onSelect()) : null,
      dataset: { key: row.key },
    },
    row.cells.map((cell, i) => h('td', { class: [columns[i]?.num ? 'num' : null, columns[i]?.class].filter(Boolean).join(' ') || null }, cell)),
  );
}

export function disclosure(summary, body, open = false) {
  return h('details', { class: 'disclosure', open }, h('summary', null, icon('chevron'), summary), h('div', { class: 'disclosure-body' }, body));
}

/** Designed states: an icon, what is true, what to do next, and the actions. */
export function stateBox(kind, title, text, actions = []) {
  const glyph = kind === 'error' ? 'failed' : kind === 'loading' ? 'running' : kind === 'unauthorized' ? 'key' : 'none';
  return h(
    'div',
    { class: `state state--${kind === 'unauthorized' ? 'error' : kind}`, role: kind === 'error' ? 'alert' : 'status' },
    h('h2', { class: 'state-title' }, icon(glyph), title),
    text ? h('p', null, text) : null,
    actions.length ? h('div', { class: 'btn-row' }, actions) : null,
  );
}

export const emptyState = (title, text, actions) => stateBox('empty', title, text, actions);
export const errorState = (title, text, actions) => stateBox('error', title, text, actions);

export function loadingState(label = 'Loading') {
  return h(
    'div',
    { class: 'state state--loading', role: 'status', 'aria-busy': 'true' },
    h('span', { class: 'visually-hidden' }, label),
    h('div', { class: 'skeleton', 'aria-hidden': 'true' }, [0, 1, 2, 3].map(() => h('div', { class: 'skeleton-line' }))),
  );
}

export function notice(text, kind = 'warn') {
  return h('p', { class: `notice${kind === 'error' ? ' notice--error' : ''}`, role: kind === 'error' ? 'alert' : null }, icon(kind === 'error' ? 'failed' : 'needs-you'), h('span', null, text));
}

/**
 * The confirmation for a dangerous action: a native <dialog>. `lines` say
 * exactly what will happen. Resolves true when confirmed.
 */
export function confirmAction({ title, command, lines = [], confirmLabel = 'Confirm', danger = true }) {
  return new Promise((resolve) => {
    const dialog = h('dialog', { class: 'dialog', 'aria-labelledby': 'confirm-title' });
    const cancel = button('Cancel', { variant: 'quiet', onClick: () => dialog.close('cancel') });
    const ok = button(confirmLabel, { variant: danger ? 'danger' : 'primary', type: 'submit' });
    ok.value = 'confirm';
    const form = h(
      'form',
      { method: 'dialog', class: 'dialog-form' },
      h('h2', { class: 'dialog-title', id: 'confirm-title' }, icon('needs-you'), title),
      command ? h('code', { class: 'dialog-command' }, command) : null,
      lines.length ? h('ul', { class: 'dialog-list' }, lines.map((l) => h('li', null, l))) : null,
      h('div', { class: 'dialog-actions' }, cancel, ok),
    );
    dialog.append(form);
    dialog.addEventListener('close', () => {
      resolve(dialog.returnValue === 'confirm');
      dialog.remove();
    });
    document.body.append(dialog);
    dialog.showModal();
    cancel.focus();
  });
}

/**
 * A pane that sticks to its end while the operator is there, and offers
 * "Jump to latest" when they have scrolled up. Returns `{ add(fn) }`: `fn`
 * appends the new content; the stick decision is made around it.
 */
export function stickyPane(pane, jumpHost) {
  const jump = button('Jump to latest', { small: true, icon: 'arrow-down', class: 'jump', onClick: () => toEnd() });
  jump.hidden = true;
  (jumpHost ?? pane).append(jump);
  const toEnd = () => {
    pane.scrollTop = pane.scrollHeight;
    jump.hidden = true;
  };
  pane.addEventListener('scroll', () => {
    if (stickDecision(pane).stick) jump.hidden = true;
  });
  return {
    add(fn) {
      const { stick } = stickDecision(pane);
      fn();
      if (stick) toEnd();
      else jump.hidden = false;
    },
    toEnd,
  };
}

/** Render ANSI-parsed segments as spans with token classes. */
export function ansiSpans(parser, text) {
  return parser.push(text).map((seg) => {
    const s = seg.style;
    const cls = [s.fg && `ansi-fg-${s.fg}`, s.bg && `ansi-bg-${s.bg}`, s.bold && 'ansi-bold', s.bright && 'ansi-bright', s.dim && 'ansi-dim', s.italic && 'ansi-italic', s.underline && 'ansi-underline'].filter(Boolean);
    return cls.length ? h('span', { class: cls.join(' ') }, seg.text) : document.createTextNode(seg.text);
  });
}

/**
 * The console body for one job's output: stdout plain, stderr marked, stdin
 * echoed. Each stream has its own ANSI parser so styles do not bleed across.
 */
export function createConsoleBody() {
  const body = h('pre', { class: 'console-body', tabindex: '0', 'aria-label': 'Output', 'aria-live': 'off', dataset: { wrap: 'false' } });
  const parsers = { stdout: createAnsiParser(), stderr: createAnsiParser(), stdin: createAnsiParser() };
  const sticky = stickyPane(body);
  const seen = new Set();
  let current = null;
  let currentStream = null;
  let text = '';

  const lineFor = (stream) => {
    if (!current || currentStream !== stream) {
      current = h('span', { class: `console-line console-line--${stream}` });
      currentStream = stream;
      body.insertBefore(current, body.querySelector('.jump'));
    }
    return current;
  };

  return {
    el: body,
    /** Append one output chunk; chunks already shown (by seq) are ignored. */
    chunk(chunk) {
      if (typeof chunk?.seq === 'number') {
        if (seen.has(chunk.seq)) return;
        seen.add(chunk.seq);
      }
      const stream = chunk.stream === 'stderr' || chunk.stream === 'stdin' ? chunk.stream : 'stdout';
      text += chunk.text;
      sticky.add(() => {
        const parts = String(chunk.text).split('\n');
        parts.forEach((part, i) => {
          if (part !== '') append(lineFor(stream), ansiSpans(parsers[stream], part));
          if (i < parts.length - 1) {
            if (!current || currentStream !== stream) lineFor(stream);
            current = null;
          }
        });
      });
    },
    note(textNote) {
      sticky.add(() => {
        current = null;
        body.insertBefore(h('span', { class: 'console-line console-line--note' }, textNote), body.querySelector('.jump'));
      });
    },
    reset() {
      for (const node of [...body.childNodes]) if (!(node instanceof Element && node.classList.contains('jump'))) node.remove();
      seen.clear();
      for (const k of Object.keys(parsers)) parsers[k] = createAnsiParser();
      current = null;
      text = '';
    },
    text: () => text,
    setWrap(on) {
      body.dataset.wrap = String(on);
    },
  };
}

export { h, icon, mount, clear };
