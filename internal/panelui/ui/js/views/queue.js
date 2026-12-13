// The Queue view (docs/QUEUE.md Q2, "Panel"): the newest goal queue from
// `GET /api/queue`, one row per goal with its status, branch and cost, and a
// link to each goal's chain report in Documents. Read-only: goals are added
// from Commands. With no queue yet, an empty state points there.

import { h, mount } from '../dom.js';
import { badge, button, kv, table, emptyState, errorState, loadingState, notice } from '../components.js';
import { isProblem } from '../lib/board.js';
import { formatCost, plural } from '../lib/format.js';
import { documentHash, routeHash } from '../lib/routes.js';

const END_REASONS = {
  no_pending: 'Finished: no pending goals left',
  max_goals: 'Finished: goal limit reached',
  cost: 'Finished: queue cost limit reached',
  blocked: 'Ended: a chain left tasks blocked',
};
const STOP_REASONS = {
  interrupted: 'Stopped: interrupted, ready to resume',
  provider_unavailable: 'Stopped: provider unavailable, ready to resume',
};

const addGoalLink = () => h('a', { class: 'btn btn--primary', href: routeHash('commands', 'queue-add') }, 'Add a goal');
const mono = (text) => (text ? h('span', { class: 'mono' }, text) : h('span', { class: 'muted' }, '—'));

/** Where the queue is: ended, stopped resumably, or still going. */
function queueState(q) {
  if (q.endReason) return END_REASONS[q.endReason] ?? `Finished: ${q.endReason}`;
  if (q.lastStop) return `${STOP_REASONS[q.lastStop.reason] ?? `Stopped: ${q.lastStop.reason}`} — ${q.lastStop.detail}`;
  if (q.current) return `Goal ${q.current.goalId} is ${q.current.phase}`;
  return 'Between goals';
}

function goalsTable(goals, caption) {
  return table(
    [{ label: 'Id' }, { label: 'Goal', class: 'task-title' }, { label: 'Status' }, { label: 'Branch' }, { label: 'Cost', num: true }, { label: 'Report' }],
    goals.map((g) => ({
      key: g.id,
      cells: [
        h('span', { class: 'mono' }, g.id),
        h('span', null, g.goal, g.reason ? h('span', { class: 'muted' }, ` — ${g.reason}`) : null),
        h('span', null, badge(g.status), g.endReason ? h('span', { class: 'muted mono' }, ` ${g.endReason}`) : null),
        mono(g.finalBranch),
        formatCost(g.costUsd),
        g.reportAvailable && g.chainId ? h('a', { href: documentHash('auto', g.chainId) }, 'Read report') : h('span', { class: 'muted' }, '—'),
      ],
    })),
    { caption },
  );
}

export function render({ api }) {
  const el = h('div', { class: 'view view--queue' });
  let alive = true;

  const head = (queueId) =>
    h(
      'header',
      { class: 'view-head' },
      h(
        'div',
        { class: 'view-title' },
        h('h1', null, 'Queue'),
        h('p', { class: 'muted' }, 'The goals `kalfa auto --queue` works through, each planned and run as its own chain, stacked on the last.'),
        queueId ? h('span', { class: 'mono muted' }, `queue ${queueId}`) : null,
      ),
      button('Refresh', { small: true, icon: 'refresh', onClick: load }),
    );

  async function load() {
    mount(el, head(), loadingState('Reading the queue'));
    let res;
    try {
      res = await api.get('/api/queue');
    } catch (err) {
      if (alive && err.status !== 401) mount(el, head(), errorState('Cannot read the queue', `${err.message} Reload the page.`));
      return;
    }
    if (!alive) return;
    const file = res.file;
    const fileNote = isProblem(file) ? notice(`kalfa.queue.json does not validate: ${file.problem}`) : null;
    const q = res.queue;

    if (isProblem(q)) {
      mount(el, head(), errorState('The queue state cannot be read', q.problem), fileNote);
      return;
    }
    if (q === null) {
      const pending = file && !isProblem(file) ? file.goals : [];
      mount(
        el,
        head(),
        emptyState(
          'No queue has run',
          pending.length
            ? `kalfa.queue.json holds ${plural(pending.length, 'goal')}. Run \`kalfa auto --queue\` from Commands to work through them, or add another goal.`
            : 'Add goals to kalfa.queue.json with `kalfa queue add`, then run `kalfa auto --queue` to plan and run each one overnight.',
          [addGoalLink()],
        ),
        fileNote,
        pending.length ? h('section', { class: 'section' }, h('h2', null, 'kalfa.queue.json'), goalsTable(pending.map((g) => ({ ...g, reportAvailable: false })), 'Goals in kalfa.queue.json')) : null,
      );
      return;
    }

    // The checkout's file: goals added since this queue started appear here first.
    const known = new Set(q.goals.map((g) => g.id));
    const added = file && !isProblem(file) ? file.goals.filter((g) => !known.has(g.id)) : [];
    mount(
      el,
      head(q.queueId),
      fileNote,
      h(
        'section',
        { class: 'section' },
        kv(
          [
            ['State', queueState(q)],
            ['Cost', formatCost(q.costUsd)],
            ['Final branch', q.finalBranch ? h('span', { class: 'mono' }, q.finalBranch) : null],
            ['Current chain', q.current?.chainId ? h('span', { class: 'mono' }, q.current.chainId) : null],
          ],
          { strip: true },
        ),
      ),
      h(
        'section',
        { class: 'section' },
        h('h2', null, `Goals · ${q.goals.length}`),
        q.goals.length ? goalsTable(q.goals, 'Goals of the queue') : h('p', { class: 'muted' }, 'This queue holds no goals.'),
        h('p', null, addGoalLink()),
      ),
      added.length
        ? h(
            'section',
            { class: 'section' },
            h('h2', null, `Not in this queue yet · ${added.length}`),
            h('p', { class: 'muted' }, 'In kalfa.queue.json but not in the queue above; the next `kalfa auto --queue` picks up the pending ones.'),
            goalsTable(added.map((g) => ({ ...g, reportAvailable: false })), 'Goals in kalfa.queue.json not in this queue'),
          )
        : null,
    );
  }

  load();
  return {
    el,
    update() {
      load();
    },
    destroy() {
      alive = false;
    },
  };
}
