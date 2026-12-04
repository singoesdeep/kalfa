// The History view. Registered in the shell; its content is built in the next task (docs/PANEL.md, P5).

import { h, emptyState } from '../components.js';
import { routeHash } from '../lib/routes.js';

export function render() {
  const el = h(
    'div',
    { class: 'view view--history' },
    h('header', { class: 'view-head' }, h('div', { class: 'view-title' }, h('h1', null, 'History'))),
    emptyState(
      'This view is not built yet',
      'Every run, newest first, with its tasks, attempts and artifacts: diffs, reports, tool calls, reviews and gate output.' + ' ' + 'Until then, the Run view shows the current run and `kalfa status` prints it in a terminal.',
      [h('a', { class: 'btn', href: routeHash('commands') }, 'Open Commands'), h('a', { class: 'btn btn--quiet', href: routeHash('run') }, 'Back to the run')],
    ),
  );
  return { el };
}
