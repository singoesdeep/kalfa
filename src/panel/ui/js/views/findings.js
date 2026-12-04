// The Findings view. Registered in the shell; its content is built in the next task (docs/PANEL.md, P5).

import { h, emptyState } from '../components.js';
import { routeHash } from '../lib/routes.js';

export function render() {
  const el = h(
    'div',
    { class: 'view view--findings' },
    h('header', { class: 'view-head' }, h('div', { class: 'view-title' }, h('h1', null, 'Findings'))),
    emptyState(
      'This view is not built yet',
      'The review findings ledger, filterable by status and severity, with the round trend and the review documents.' + ' ' + 'Until then, run `kalfa followup` from Commands to carry a run’s findings forward.',
      [h('a', { class: 'btn', href: routeHash('commands') }, 'Open Commands'), h('a', { class: 'btn btn--quiet', href: routeHash('run') }, 'Back to the run')],
    ),
  );
  return { el };
}
