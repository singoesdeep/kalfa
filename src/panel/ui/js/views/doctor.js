// The Doctor view. Registered in the shell; its content is built in the next task (docs/PANEL.md, P5).

import { h, emptyState } from '../components.js';
import { routeHash } from '../lib/routes.js';

export function render() {
  const el = h(
    'div',
    { class: 'view view--doctor' },
    h('header', { class: 'view-head' }, h('div', { class: 'view-title' }, h('h1', null, 'Doctor'))),
    emptyState(
      'This view is not built yet',
      'The doctor report as a list of checks with status, detail and remedy, and a control to run it again.' + ' ' + 'Until then, run `kalfa doctor` from Commands: its output streams into the console.',
      [h('a', { class: 'btn', href: routeHash('commands') }, 'Open Commands'), h('a', { class: 'btn btn--quiet', href: routeHash('run') }, 'Back to the run')],
    ),
  );
  return { el };
}
