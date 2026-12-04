// The Config view. Registered in the shell; its content is built in the next task (docs/PANEL.md, P5).

import { h, emptyState } from '../components.js';
import { routeHash } from '../lib/routes.js';

export function render() {
  const el = h(
    'div',
    { class: 'view view--config' },
    h('header', { class: 'view-head' }, h('div', { class: 'view-title' }, h('h1', null, 'Config'))),
    emptyState(
      'This view is not built yet',
      'The effective configuration grouped as agents, gates, policy, observability, notify, isolation and pricing, with the raw YAML and the autonomy contract.' + ' ' + 'Until then, read kalfa.yaml in the repository, or run `kalfa validate` from Commands.',
      [h('a', { class: 'btn', href: routeHash('commands') }, 'Open Commands'), h('a', { class: 'btn btn--quiet', href: routeHash('run') }, 'Back to the run')],
    ),
  );
  return { el };
}
