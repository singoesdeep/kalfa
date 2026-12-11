// The Doctor view: the overall verdict first, then every check with its
// status, detail and remedy, and a control to run the checks again.

import { h, mount } from '../dom.js';
import { badge, button, table, errorState, loadingState } from '../components.js';

export function render({ api }) {
  const el = h('div', { class: 'view view--doctor' });
  let ticket = 0;

  async function load() {
    const my = ++ticket;
    mount(el, header(null), loadingState('Running the checks'));
    let report;
    try {
      report = await api.get('/api/doctor');
    } catch (err) {
      if (my !== ticket || err.status === 401) return;
      mount(el, header(null), errorState('The checks could not run', `${err.message} Try again, or run \`kalfa doctor\` in a terminal.`, [button('Run again', { icon: 'refresh', onClick: load })]));
      return;
    }
    if (my !== ticket) return;
    const failing = report.checks.filter((c) => c.status === 'fail');
    mount(
      el,
      header(report),
      failing.length
        ? h('section', { class: 'section' }, h('h2', null, 'Fix these first'), h('ul', { class: 'needs' }, failing.map((c) => h('li', { class: 'needs-item' }, badge('fail'), h('span', { class: 'needs-text' }, h('strong', null, c.label), c.detail ? ` — ${c.detail}` : '', c.remedy ? h('span', { class: 'block' }, c.remedy) : null)))))
        : null,
      h(
        'section',
        { class: 'section' },
        h('h2', null, 'Every check'),
        table(
          [{ label: 'Status' }, { label: 'Check' }, { label: 'Detail', class: 'task-title' }, { label: 'What to do', class: 'task-title' }],
          report.checks.map((c) => ({
            key: c.id,
            cells: [
              badge(c.status),
              h('span', null, c.label, h('span', { class: 'mono muted block' }, c.id)),
              h('span', null, c.detail || h('span', { class: 'muted' }, '—'), c.lines?.length ? h('ul', { class: 'check-lines' }, c.lines.map((l) => h('li', { class: 'mono' }, l))) : null),
              c.remedy ?? h('span', { class: 'muted' }, '—'),
            ],
          })),
          { caption: 'Doctor checks' },
        ),
      ),
    );
  }

  function header(report) {
    const verdict = report ? (report.ok ? badge('ok', { label: report.counts.warn ? 'Ready, with warnings' : 'Ready to run' }) : badge('fail', { label: 'Not ready: a check failed' })) : null;
    const tally = report ? h('span', { class: 'muted' }, ['ok', 'warn', 'fail', 'skip'].filter((k) => report.counts[k]).map((k) => `${report.counts[k]} ${k}`).join(' · ')) : null;
    return h(
      'header',
      { class: 'view-head' },
      h('div', { class: 'view-title' }, h('h1', null, 'Doctor'), h('div', { class: 'btn-row' }, verdict, tally), h('p', { class: 'muted' }, 'Whether this machine and repository can run Kalfa: tools, agents, config, plan and gates. The same checks as `kalfa doctor`.')),
      button('Run again', { icon: 'refresh', onClick: load }),
    );
  }

  load();
  return {
    el,
    destroy() {
      ticket += 1;
    },
  };
}
