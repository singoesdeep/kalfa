// The Documents view. Registered in the shell; its content is built in the next task (docs/PANEL.md, P5).

import { h, emptyState } from '../components.js';
import { routeHash } from '../lib/routes.js';

export function render() {
  const el = h(
    'div',
    { class: 'view view--documents' },
    h('header', { class: 'view-head' }, h('div', { class: 'view-title' }, h('h1', null, 'Documents'))),
    emptyState(
      'This view is not built yet',
      'The decision records, SPEC, PRD, review documents, and the run worktree’s TASKS.md and BLOCKED.md, rendered.' + ' ' + 'Until then, read them in docs/ in the repository.',
      [h('a', { class: 'btn', href: routeHash('commands') }, 'Open Commands'), h('a', { class: 'btn btn--quiet', href: routeHash('run') }, 'Back to the run')],
    ),
  );
  return { el };
}
