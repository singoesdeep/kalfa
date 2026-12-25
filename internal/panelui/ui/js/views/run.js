// The Run view: is it still going and going well, and what needs me.
// Built on the shell's store (overview poll + journal stream).

import { h, icon, mount, append } from '../dom.js';
import { badge, button, kv, table, emptyState, errorState, loadingState, notice, confirmAction, stickyPane } from '../components.js';
import { buildRunModel, routeSegments, isProblem, outcomeLabel } from '../lib/board.js';
import { formatCost, formatDuration, formatElapsed, formatTime, shortSha, plural } from '../lib/format.js';
import { attemptHash, documentHash, jobHash, routeHash } from '../lib/routes.js';
import { productList } from '../products.js';

const OUTCOME = { passed: 'passed', reviewed: 'review passed', gate_failed: 'gates failed', review_failed: 'review failed', agent_failed: 'builder failed' };
const FEED_TONE = { task_blocked: 'blocked', setup_failed: 'blocked', lane_failed: 'blocked', task_done: 'done', task_landed: 'done' };

export function render({ api, store, navigate }) {
  const el = h('div', { class: 'view view--run' });
  const actionNote = h('div', { 'aria-live': 'polite' });
  let selected = null;
  let lastKey = '';
  const feedShown = new Set();
  let feedLastSeq = 0;
  let feedRun;
  let feedList = null;
  let feedSticky = null;
  let elapsedNode = null;
  let model = null;
  // The selected task's products, kept across redraws so that an image is not
  // fetched again at every event of a live run.
  let products = null;

  function closeProducts() {
    products?.list.close();
    products = null;
  }

  function productsOf(m, t) {
    if (!m.run || !t || t.products.length === 0) {
      closeProducts();
      return null;
    }
    const of = { runId: m.run.runId, taskId: t.id, commit: t.commit, paths: t.products };
    const key = JSON.stringify(of);
    if (products?.key !== key) {
      closeProducts();
      products = { key, list: productList(api, of) };
    }
    return products.list.el;
  }

  async function startJob(command, values, confirm) {
    mount(actionNote);
    try {
      const { job } = await api.post('/api/jobs', { command, values, ...(confirm ? { confirm: true } : {}) });
      store.refresh();
      navigate(jobHash(job.id));
    } catch (err) {
      if (err.status === 401) return;
      mount(actionNote, notice(err.message, 'error'));
    }
  }

  async function ceilingLines() {
    try {
      const res = await api.get('/api/config');
      // `kalfa run` refuses to start without a valid config file (loadConfig), so say that, not what it would spend.
      if (res.config === null) return ['No kalfa.yaml was found. `kalfa run` needs a valid config file and will refuse to start without one — run `kalfa init` to write a starter one.'];
      if (isProblem(res.config)) return [`kalfa.yaml has a problem, and \`kalfa run\` needs a valid config file, so it will refuse to start: ${res.config.problem}`];
      const p = res.config.policy ?? {};
      // The runner's budget(): the run and chain ceilings stop the whole run; the task
      // ceiling counts everything recorded for that task, earlier attempts included, and
      // stops only that task.
      const runParts = [
        p.max_run_cost_usd !== undefined ? `this run ${formatCost(p.max_run_cost_usd)}` : null,
        p.max_chain_cost_usd !== undefined ? `the follow-up chain ${formatCost(p.max_chain_cost_usd)}` : null,
      ].filter(Boolean);
      const lines = [];
      if (runParts.length) lines.push(`Run cost ceilings from kalfa.yaml: ${runParts.join(', ')}. The whole run stops when one is reached.`);
      if (p.max_task_cost_usd !== undefined) {
        lines.push(`Task cost ceiling from kalfa.yaml: ${formatCost(p.max_task_cost_usd)} per task, counting everything spent on that task across all its attempts. Reaching it stops that task, not the run.`);
      }
      return lines.length ? lines : ['No cost ceiling is configured in kalfa.yaml: the run spends until it finishes or is stopped.'];
    } catch (err) {
      return [`The cost ceilings could not be read: ${err.message}`];
    }
  }

  async function onStart() {
    const fresh = model?.state === 'died';
    const lines = [
      'Starts `kalfa run` in this repository, detached: it keeps running if you close this page or stop the panel.',
      fresh ? `Run ${model.run.runId} is unfinished; this starts a fresh run with --new instead of resuming it. The old run stays resumable by its id.` : 'Agents will be invoked and will spend money.',
      ...(await ceilingLines()),
    ];
    const values = fresh ? { new: true } : {};
    const ok = await confirmAction({ title: 'Start a run', command: fresh ? 'kalfa run --new' : 'kalfa run', lines, confirmLabel: 'Start run' });
    if (ok) await startJob('run', values, true);
  }

  async function onResume() {
    const run = model.run;
    const left = model.tasks.filter((t) => t.status !== 'done').length;
    const lines = [
      `Resumes run ${run.runId} where it stopped: ${plural(model.counts?.done ?? 0, 'task')} done, ${left} left. Interrupted tasks restart from the run tip.`,
      'Runs detached: it keeps running if you close this page or stop the panel.',
      ...(await ceilingLines()),
    ];
    const ok = await confirmAction({ title: 'Resume the run', command: `kalfa run --run-id ${run.runId}`, lines, confirmLabel: 'Resume run' });
    if (ok) await startJob('run', { runId: run.runId }, true);
  }

  async function onStop() {
    const pid = store.state.overview?.lock?.pid;
    const ok = await confirmAction({
      title: 'Stop the run',
      command: 'kalfa stop',
      lines: [
        `Ends the running kalfa process${pid ? ` (pid ${pid})` : ''} and every process it started, including the agent working now.`,
        'The task in progress is left for a resume; nothing landed is undone. The run stays resumable.',
      ],
      confirmLabel: 'Stop run',
    });
    if (ok) await startJob('stop', {}, true);
  }

  const onDryRun = () => startJob('run', { dryRun: true }, false);

  function actions(m) {
    return h(
      'div',
      { class: 'btn-row' },
      m.canStop ? button('Stop', { variant: 'danger', icon: 'stop', onClick: onStop }) : null,
      m.canResume ? button('Resume', { variant: 'primary', icon: 'resume', onClick: onResume }) : null,
      !m.canStop ? button(m.canResume ? 'Start fresh' : 'Start run', { variant: m.canResume ? undefined : 'primary', icon: 'play', onClick: onStart }) : null,
      button('Dry run', { variant: 'quiet', onClick: onDryRun }),
    );
  }

  function header(m, autopilot) {
    const run = m.run;
    const live = m.state === 'live';
    elapsedNode = h('span', { class: 'num' }, formatElapsed(run.startedAt, Date.now(), run.finishedAt));
    const cost = h(
      'span',
      { class: 'num' },
      formatCost(m.cost.usd ?? 0, { estimated: m.cost.estimated, incomplete: m.cost.incomplete }),
      m.cost.chain ? h('span', { class: 'muted' }, ` · chain ${formatCost(m.cost.chain.costUsd)} over ${plural(m.cost.chain.runs, 'run')}`) : null,
    );
    return h(
      'header',
      { class: 'view-head' },
      h(
        'div',
        { class: 'view-title' },
        h('h1', null, m.goal ?? `Run ${run.runId}`),
        h('div', { class: 'btn-row' }, badge(m.state === 'problem' ? 'problem' : m.state), m.counts ? counts(m.counts) : null, reviewedCount(m)),
        kv(
          [
            ['Run', h('span', { class: 'mono' }, run.runId)],
            ['Branch', m.branch ? h('span', { class: 'mono' }, m.branch) : null],
            ['Worktree', m.worktree ? h('span', { class: 'mono' }, m.worktree) : null],
            ['Started', formatTime(run.startedAt, Date.now())],
            [live ? 'Elapsed' : 'Took', elapsedNode],
            ['Cost', cost],
          ],
          { strip: true },
        ),
        autopilot ? h(
          'p', { class: 'muted' },
          'Autopilot ', h('span', { class: 'mono' }, autopilot.chainId), ` · round ${autopilot.round}`,
          autopilot.latestEvent ? ` · ${autopilot.latestEvent.description ?? autopilot.latestEvent.event.type}` : null,
          autopilot.hasReport ? [' · ', h('a', { href: documentHash('auto', autopilot.chainId) }, 'Read report')] : null,
        ) : null,
      ),
      actions(m),
    );
  }

  /** Beside the count of done tasks: how many of them no test stands behind. */
  function reviewedCount(m) {
    const reviewed = m.tasks.filter((t) => t.reviewed);
    return reviewed.length ? h('span', { class: 'reviewed-note' }, `${reviewed.length} ${reviewed[0].reviewed}`) : null;
  }

  function counts(c) {
    const order = ['done', 'running', 'blocked', 'skipped', 'pending'];
    return h('span', { class: 'counts' }, order.filter((s) => c[s] > 0).map((s) => badge(s, { label: `${c[s]} ${s}` })));
  }

  function needsSection(m) {
    if (m.needsYou.length === 0) return null;
    const items = m.needsYou.map((n) => {
      if (n.kind === 'blocked-md') {
        return h('li', { class: 'needs-item' }, icon('document'), h('span', { class: 'needs-text' }, h('strong', null, 'BLOCKED.md'), ` — ${n.text}`), h('a', { class: 'btn btn--small', href: documentHash(n.root, n.path) }, 'Read it'));
      }
      const evidence = evidenceLink(m, n);
      return h(
        'li',
        { class: 'needs-item' },
        badge(n.kind === 'blocked' ? 'blocked' : 'needs-you', { label: n.kind === 'blocked' ? 'Blocked' : 'Tests changed' }),
        h('span', { class: 'needs-text' }, h('strong', { class: 'mono' }, n.taskId), ` ${n.title} — `, n.kind === 'protected' ? h('span', { class: 'mono' }, n.text) : n.text),
        evidence,
      );
    });
    return h('section', { class: 'section', 'aria-labelledby': 'needs-head' }, h('div', { class: 'section-head' }, h('h2', { id: 'needs-head' }, 'What needs you'), h('span', { class: 'muted' }, plural(m.needsYou.length, 'item'))), h('ul', { class: 'needs' }, items));
  }

  /**
   * The evidence for a needs-you item, by the attempt numbers the runner
   * recorded (ADR 0046): never the count of attempts, which a resume restarts.
   * Blocked: the last recorded attempt's decision.json, else the block report.
   * Tests changed: the diff of the attempt the latest `protected_paths_touched`
   * event names, else the last recorded attempt's.
   */
  function evidenceLink(m, n) {
    if (!m.run) return null;
    const task = m.tasks.find((t) => t.id === n.taskId);
    const last = task?.attempts.length ? task.attempts[task.attempts.length - 1].attempt : null;
    const link = (href, label) => h('a', { class: 'btn btn--small', href }, label);
    if (n.kind === 'blocked') {
      if (last !== null && last !== undefined) return link(attemptHash(m.run.runId, n.taskId, last, 'decision.json'), 'Last attempt');
      const report = (store.state.docs ?? []).find((d) => d && d.kind === 'blocked');
      return report ? link(documentHash(report.root, report.path), 'Block report') : link(routeHash('history', m.run.runId), 'Run evidence');
    }
    let flagged = null;
    for (const item of store.state.events ?? []) {
      const e = item?.event;
      if (e?.type === 'protected_paths_touched' && e.taskId === n.taskId && e.runId === m.run.runId && typeof e.attempt === 'number') flagged = e.attempt;
    }
    const attempt = flagged ?? last;
    return attempt !== null && attempt !== undefined ? link(attemptHash(m.run.runId, n.taskId, attempt, 'diff.patch'), 'Read the diff') : null;
  }

  function board(m) {
    if (m.tasks.length === 0) {
      return emptyState('No tasks to show', m.planProblem ? `The plan could not be read: ${m.planProblem}` : 'The run has no plan tasks yet. Validate the plan from Commands.', [h('a', { class: 'btn', href: routeHash('commands', 'validate') }, 'Validate the plan')]);
    }
    const segments = routeSegments(m.tasks);
    const rows = m.tasks.map((t, i) => ({
      key: t.id,
      selected: t.id === selected,
      onSelect: () => select(t.id),
      cells: [
        h(
          'span',
          { class: 'route-stop' },
          badge(t.status),
          t.reviewed ? h('span', { class: 'reviewed-note' }, t.reviewed) : null,
          t.phase ? h('span', { class: 'route-phase' }, t.phase.stageLabel, h('span', { class: 'muted' }, ` · ${t.phase.detail ?? t.phase.label}`)) : null,
        ),
        h('span', null, h('button', { type: 'button', class: 'btn btn--quiet btn--small task-id', 'aria-pressed': String(t.id === selected), onclick: () => select(t.id) }, t.id), ' ', t.title, t.kind ? h('span', { class: 'muted' }, ` · ${t.kind}`) : null, t.retired ? h('span', { class: 'muted' }, ' (retired)') : null),
        t.attemptCount || '—',
        t.costUsd !== null && t.attemptCount ? formatCost(t.costUsd) : '—',
        t.commit ? h('span', { class: 'mono' }, shortSha(t.commit)) : '—',
        t.deps.length ? h('span', { class: 'deps' }, t.deps.join(', ')) : '—',
        t.modifiedTests ? h('span', { class: 'flag' }, icon('needs-you'), ' tests') : '',
      ],
    }));
    const wrap = table(
      [{ label: 'State', class: 'route' }, { label: 'Task', class: 'task-title' }, { label: 'Tries', num: true }, { label: 'Cost', num: true }, { label: 'Commit' }, { label: 'After' }, { label: 'Flags' }],
      rows,
      { class: 'board', caption: 'Tasks in execution order' },
    );
    wrap.querySelectorAll('tbody td.route').forEach((td, i) => (td.dataset.segment = segments[i]));
    return wrap;
  }

  function side(m) {
    const t = m.tasks.find((x) => x.id === selected) ?? m.tasks.find((x) => x.status === 'running') ?? m.tasks.find((x) => x.status === 'blocked') ?? null;
    const made = productsOf(m, t);
    if (!t) return h('aside', { class: 'run-side' }, h('p', { class: 'muted' }, 'Select a task to see its details, acceptance criteria and attempts.'));
    return h(
      'aside',
      { class: 'run-side', 'aria-label': `Task ${t.id}` },
      h('div', { class: 'btn-row' }, badge(t.status), t.reviewed ? h('span', { class: 'reviewed-note' }, t.reviewed) : null, t.phase ? h('span', { class: 'route-phase' }, `${t.phase.stageLabel} · ${t.phase.detail ?? t.phase.label}`) : null),
      h('h2', null, h('span', { class: 'mono' }, t.id), ` ${t.title}`),
      t.reason ? notice(t.reason, t.status === 'blocked' ? 'error' : 'warn') : null,
      t.details ? h('p', { class: 'task-text' }, t.details) : null,
      t.acceptance.length ? h('div', { class: 'section' }, h('h3', null, 'Acceptance'), h('ul', null, t.acceptance.map((a) => h('li', null, a)))) : null,
      criteriaSection(t),
      made ? h('div', { class: 'section' }, h('h3', null, 'Products'), made) : null,
      kv([
        ['Kind', t.kind],
        ['After', t.deps.length ? h('span', { class: 'mono' }, t.deps.join(', ')) : 'nothing'],
        ['Files', t.files.length ? h('span', { class: 'mono' }, t.files.join(', ')) : null],
        ['Commit', t.commit ? h('span', { class: 'mono' }, t.commit) : null],
        ['Tests changed', t.modifiedTests ? h('span', { class: 'mono' }, t.protectedPaths.join(', ')) : null],
        ['Time', t.durationMs ? formatDuration(t.durationMs) : null],
      ]),
      h(
        'div',
        { class: 'section' },
        h('h3', null, 'Attempts'),
        t.attempts.length === 0
          ? h('p', { class: 'muted' }, t.status === 'running' ? 'The first attempt is under way.' : 'Not attempted yet.')
          : h(
              'ol',
              { class: 'attempt-list' },
              t.attempts.map((a) =>
                h(
                  'li',
                  null,
                  m.run ? h('a', { href: attemptHash(m.run.runId, t.id, a.attempt) }, `Attempt ${a.attempt}`) : `Attempt ${a.attempt}`,
                  h('span', null, outcomeLabel(a, OUTCOME)),
                  h('span', { class: 'num muted' }, formatCost((a.agentCostUsd ?? 0) + (a.reviewCostUsd ?? 0))),
                  h('span', { class: 'num muted' }, formatDuration(a.durationMs)),
                ),
              ),
            ),
      ),
    );
  }

  /** Each criterion with its verdict in words, and what the reviewer saw. */
  function criteriaSection(t) {
    if (t.criteria.length === 0) return null;
    const judged = t.criteria.some((c) => c.verdict !== null);
    return h(
      'div',
      { class: 'section' },
      h('h3', null, 'Criteria'),
      judged && !t.reviewed ? h('p', { class: 'muted' }, 'The verdicts are from the last review.') : null,
      h(
        'ul',
        { class: 'finding-list' },
        t.criteria.map((c) =>
          h(
            'li',
            { class: 'finding' },
            h('div', { class: 'finding-head' }, c.verdict === null ? badge('pending', { label: 'Not judged yet' }) : badge(c.verdict)),
            h('p', { class: 'finding-text' }, c.criterion),
            c.saw ? h('p', { class: 'finding-suggestion' }, h('strong', null, 'Reviewer saw: '), c.saw) : null,
            c.files.length ? h('p', { class: 'finding-suggestion mono' }, c.files.join(', ')) : null,
          ),
        ),
      ),
    );
  }

  function feedSection() {
    feedList = h('ol', { class: 'feed', tabindex: '0', 'aria-label': 'Journal events, newest last' });
    const wrap = h('div', null, feedList);
    feedSticky = stickyPane(feedList, wrap);
    feedShown.clear();
    feedLastSeq = 0;
    return h('section', { class: 'section', 'aria-labelledby': 'feed-head' }, h('div', { class: 'section-head' }, h('h2', { id: 'feed-head' }, 'Live feed'), h('span', { class: 'muted' }, 'Journal events as the run writes them')), wrap);
  }

  /**
   * The store supplies unique events in seq order. Append new tail events
   * directly and walk the existing rows once when catch-up fills a gap.
   */
  function appendFeed(events) {
    const fresh = events.filter((e) => e.description && !feedShown.has(e.seq));
    if (fresh.length === 0) return;
    feedSticky.add(() => {
      if (feedShown.size === 0) feedList.firstChild?.remove();
      let before = fresh[0].seq < feedLastSeq ? feedList.firstChild : null;
      for (const e of fresh) {
        while (before && Number(before.dataset.seq) < e.seq) before = before.nextSibling;
        const li = h('li', { class: 'feed-line', dataset: { tone: FEED_TONE[e.event.type], seq: String(e.seq) } }, h('span', { class: 'feed-time' }, formatTime(e.event.at, Date.now())), h('span', { class: 'feed-text' }, e.description));
        feedList.insertBefore(li, before);
        feedShown.add(e.seq);
      }
      feedLastSeq = Math.max(feedLastSeq, fresh[fresh.length - 1].seq);
    });
  }

  function select(id) {
    selected = id;
    lastKey = '';
    draw(store.state);
  }

  function draw(state) {
    if (!state.loaded) {
      mount(el, loadingState('Loading the run'));
      return;
    }
    if (state.overviewError && !state.overview) {
      mount(el, errorState('Cannot read the run', `${state.overviewError.message} The panel retries every few seconds.`));
      return;
    }
    model = buildRunModel(state.overview, state.events, state.docs);
    if (model.state === 'none' || model.state === 'problem') {
      closeProducts();
      const key = `none:${model.runProblem}:${model.tasks.length}`;
      if (key === lastKey) return;
      lastKey = key;
      mount(
        el,
        model.state === 'problem' ? notice(`The run state file could not be read: ${model.runProblem}`, 'error') : null,
        emptyState(
          'No run yet',
          'Kalfa has not run in this repository. Check the machine and repository with Doctor, make sure the plan validates, then start a run — it works unattended and keeps going if you close this page.',
          [
            button('Run doctor', { onClick: () => startJob('doctor', {}, false) }),
            button('Validate the plan', { onClick: () => startJob('validate', {}, false) }),
            button('Start run', { variant: 'primary', icon: 'play', onClick: onStart }),
          ],
        ),
        actionNote,
      );
      feedList = null;
      return;
    }
    // Everything drawn: the whole model, the selection, the journal problem and the evidence the links name.
    const flags = (state.events ?? []).filter((e) => e?.event?.type === 'protected_paths_touched').map((e) => e.seq);
    const autopilot = state.overview?.autopilot;
    const key = JSON.stringify([model, autopilot, selected, state.journalProblem, flags, (state.docs ?? []).filter((d) => d?.kind === 'blocked')]);
    if (key !== lastKey || !feedList || feedRun !== model.run.runId) {
      lastKey = key;
      const keepFeed = feedList && feedRun === model.run.runId ? feedList.closest('section') : null;
      mount(
        el,
        header(model, autopilot),
        actionNote,
        model.planProblem ? notice(`The plan could not be read: ${model.planProblem}`, 'error') : null,
        state.journalProblem ? notice(state.journalProblem) : null,
        needsSection(model),
        h('div', { class: 'run-work' }, h('div', { class: 'section' }, h('h2', { class: 'visually-hidden' }, 'Tasks'), board(model), keepFeed ?? feedSection()), side(model)),
      );
      if (!keepFeed) {
        feedRun = model.run.runId;
        append(feedList, [h('li', { class: 'feed-line feed-empty' }, h('span'), h('span', { class: 'muted' }, 'Nothing yet. Events appear here as the run writes them.'))]);
      }
    }
    appendFeed(state.events);
  }

  const unsubscribe = store.subscribe(draw);
  const tick = setInterval(() => {
    if (model?.state === 'live' && elapsedNode && model.run) elapsedNode.textContent = formatElapsed(model.run.startedAt, Date.now());
  }, 1000);
  draw(store.state);

  return {
    el,
    destroy() {
      unsubscribe();
      clearInterval(tick);
      closeProducts();
    },
  };
}
