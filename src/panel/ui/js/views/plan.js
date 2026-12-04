// The Plan view. Registered in the shell; its content is built in the next task (docs/PANEL.md, P5).

import { h, emptyState } from '../components.js';
import { routeHash } from '../lib/routes.js';

export function render() {
  const el = h(
    'div',
    { class: 'view view--plan' },
    h('header', { class: 'view-head' }, h('div', { class: 'view-title' }, h('h1', null, 'Plan'))),
    emptyState(
      'This view is not built yet',
      'The plan in execution order, with dependencies, files, acceptance criteria, parallel waves and each task’s blast radius.' + ' ' + 'Until then, run `kalfa validate` from Commands to check the plan.',
      [h('a', { class: 'btn', href: routeHash('commands') }, 'Open Commands'), h('a', { class: 'btn btn--quiet', href: routeHash('run') }, 'Back to the run')],
    ),
  );
  return { el };
}
