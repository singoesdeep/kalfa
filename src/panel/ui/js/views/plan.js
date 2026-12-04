// The Plan view: the goal, the tasks in execution order with dependencies,
// files and acceptance criteria, the parallel waves, each task's blast
// radius, and the dependency warnings. Read-only.

import { h, mount } from '../dom.js';
import { kv, table, emptyState, errorState, loadingState, notice } from '../components.js';
import { isProblem } from '../lib/board.js';
import { plural } from '../lib/format.js';
import { routeHash } from '../lib/routes.js';

export function render({ api }) {
  const el = h('div', { class: 'view view--plan' });
  let alive = true;

  async function load() {
    mount(el, head(), loadingState('Reading the plan'));
    let res;
    try {
      res = await api.get('/api/plan');
    } catch (err) {
      if (alive && err.status !== 401) mount(el, head(), errorState('Cannot read the plan', `${err.message} Reload the page, or run Validate from Commands.`));
      return;
    }
    if (!alive) return;
    if (res.plan === null) {
      mount(el, head(), emptyState('No plan yet', 'Kalfa works from kalfa.plan.json at the repository root. Write one with `kalfa plan "<goal>"` from Commands, then validate it.', [h('a', { class: 'btn btn--primary', href: routeHash('commands', 'plan') }, 'Write a plan'), h('a', { class: 'btn', href: routeHash('commands', 'validate') }, 'Validate')]));
      return;
    }
    if (isProblem(res.plan)) {
      mount(el, head(), errorState('The plan does not validate', res.plan.problem, [h('a', { class: 'btn', href: routeHash('commands', 'validate') }, 'Validate from Commands')]), h('p', { class: 'muted mono' }, res.path));
      return;
    }
    const plan = res.plan;
    const byId = new Map(plan.tasks.map((t) => [t.id, t]));
    const order = (res.order ?? plan.tasks.map((t) => t.id)).map((id) => byId.get(id)).filter(Boolean);
    const waveOf = new Map();
    (res.waves?.waves ?? []).forEach((w, i) => w.forEach((id) => waveOf.set(id, i + 1)));
    const radius = res.blastRadius ?? {};

    const tasks = order.map((t, i) =>
      h(
        'li',
        { class: 'plan-task', id: `task-${t.id}` },
        h('h3', null, h('span', { class: 'plan-step num' }, String(i + 1)), h('span', { class: 'mono' }, t.id), ` ${t.title}`),
        kv([
          ['After', t.deps.length ? h('span', null, t.deps.map((d, n) => [n ? ', ' : '', h('a', { class: 'mono', href: `#task-${d}`, onclick: (ev) => { ev.preventDefault(); el.querySelector(`[id="task-${CSS.escape(d)}"]`)?.scrollIntoView(); } }, d)])) : 'nothing'],
          ['Wave', waveOf.has(t.id) ? String(waveOf.get(t.id)) : null],
          ['Blast radius', typeof radius[t.id] === 'number' ? (radius[t.id] === 0 ? 'no task depends on it' : `${plural(radius[t.id], 'task')} wait on it`) : null],
          ['Files', t.files.length ? h('span', { class: 'mono' }, t.files.join(', ')) : null],
        ]),
        t.details ? h('p', { class: 'task-text' }, t.details) : null,
        t.acceptance?.length ? h('div', { class: 'section' }, h('h4', null, 'Acceptance'), h('ul', null, t.acceptance.map((a) => h('li', null, a)))) : null,
      ),
    );

    mount(
      el,
      h(
        'header',
        { class: 'view-head' },
        h(
          'div',
          { class: 'view-title' },
          h('h1', null, plan.goal),
          kv(
            [
              ['Plan', h('span', { class: 'mono' }, res.path)],
              ['Tasks', String(plan.tasks.length)],
              ['Parallel', res.waves ? String(res.waves.parallel) : null],
              ['Follows run', plan.parentRunId ? h('a', { class: 'mono', href: routeHash('history', plan.parentRunId) }, plan.parentRunId) : null],
            ],
            { strip: true },
          ),
        ),
      ),
      res.warnings?.length ? h('section', { class: 'section' }, h('h2', null, 'Dependency warnings'), res.warnings.map((w) => notice(w))) : null,
      res.waves?.waves?.length
        ? h(
            'section',
            { class: 'section' },
            h('div', { class: 'section-head' }, h('h2', null, 'Waves'), h('span', { class: 'muted' }, res.deps?.isChain ? 'A single chain: every task waits on the one before.' : 'Tasks in one wave do not depend on each other.')),
            table(
              [{ label: 'Wave', num: true }, { label: 'Tasks' }],
              res.waves.waves.map((w, i) => ({ cells: [String(i + 1), h('span', { class: 'mono' }, w.join(', '))] })),
              { caption: 'Parallel waves' },
            ),
          )
        : null,
      h('section', { class: 'section' }, h('h2', null, 'Tasks in execution order'), h('ol', { class: 'plan-tasks' }, tasks)),
    );
  }

  const head = () => h('header', { class: 'view-head' }, h('div', { class: 'view-title' }, h('h1', null, 'Plan'), h('p', { class: 'muted' }, 'kalfa.plan.json as Kalfa reads it. Read-only.')));

  load();
  return {
    el,
    destroy() {
      alive = false;
    },
  };
}
