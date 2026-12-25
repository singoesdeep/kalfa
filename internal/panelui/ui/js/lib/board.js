// The Run view's model: overview + journal events (+ the docs list) -> header, task board,
// what needs the operator, and the global run state (ADR 0034). Pure: no DOM.

/** Phase (src/types.ts) -> the four stages the board names, and the sentence `kalfa status` prints. */
export const PHASES = {
  worktree: { stage: 'builder', label: 'preparing its worktree' },
  preparing: { stage: 'builder', label: 'preparing prompt' },
  builder: { stage: 'builder', label: 'builder running' },
  collecting_diff: { stage: 'builder', label: 'collecting diff' },
  retry: { stage: 'builder', label: 'persisting retry' },
  gate: { stage: 'gates', label: 'running gate' },
  review: { stage: 'review', label: 'reviewer running' },
  second_opinion: { stage: 'review', label: 'reviewer running (second opinion)' },
  commit: { stage: 'landing', label: 'committing' },
  landing: { stage: 'landing', label: 'landing on the run branch' },
  stash: { stage: 'wrap-up', label: 'stashing abandoned work' },
  blocked: { stage: 'wrap-up', label: 'writing block report' },
};

export const STAGE_LABEL = { builder: 'Builder', gates: 'Gates', review: 'Review', landing: 'Landing', 'wrap-up': 'Wrapping up' };

/** Events that end a task's current phase. */
const ENDS_TASK = new Set(['task_done', 'task_blocked', 'task_skipped', 'task_interrupted', 'task_landed', 'lane_failed']);

export const isProblem = (v) => typeof v === 'object' && v !== null && !Array.isArray(v) && typeof v.problem === 'string';
const value = (field) => (field && !isProblem(field) ? field : null);

function phaseOf(raw, detail) {
  const known = PHASES[raw];
  const base = known ?? { stage: 'other', label: String(raw).replace(/_/g, ' ') };
  return {
    key: String(raw),
    stage: base.stage,
    stageLabel: STAGE_LABEL[base.stage] ?? base.label,
    label: base.label,
    detail: typeof detail === 'string' && detail !== '' ? detail : null,
  };
}

/**
 * The phase each task is in, from the journal: the last `phase` event (or
 * event carrying a `phase`) for it since its last start, cleared when the
 * task ends. Events for other runs are ignored when `runId` is given.
 */
export function phasesFromEvents(events, runId) {
  const phases = new Map();
  for (const item of events ?? []) {
    const e = item && item.event ? item.event : item;
    if (!e || typeof e.taskId !== 'string') continue;
    if (runId && e.runId !== runId) continue;
    if (ENDS_TASK.has(e.type)) phases.delete(e.taskId);
    else if (e.type === 'task_start' || e.type === 'attempt_start' || e.type === 'task_restarted') {
      phases.set(e.taskId, phaseOf(e.type === 'attempt_start' ? 'builder' : 'preparing', null));
    } else if (e.type === 'phase' && typeof e.phase === 'string') phases.set(e.taskId, phaseOf(e.phase, e.detail));
    else if (typeof e.phase === 'string') phases.set(e.taskId, phaseOf(e.phase, null));
  }
  return phases;
}

/** The run's state for the indicator: none | live | finished | needs-you | died | problem. */
export function runState(overview) {
  if (!overview) return 'none';
  if (isProblem(overview.run)) return 'problem';
  const run = overview.run;
  if (!run) return 'none';
  if (overview.live) return 'live';
  if (!run.finishedAt) return 'died';
  const tasks = Object.values(run.tasks ?? {});
  const needs = tasks.some((t) => t.status === 'blocked' || (t.protectedPaths ?? []).length > 0) || Boolean(run.stoppedEarly);
  return needs ? 'needs-you' : 'finished';
}

/** Task rows in the plan's execution order (the overview already orders them). */
function boardTasks(overview, phases, live) {
  const plan = value(overview?.plan);
  const run = value(overview?.run);
  const planned = plan?.tasks ?? [];
  const seen = new Set();
  const rows = planned.map((t) => {
    seen.add(t.id);
    return row(t, t.record ?? run?.tasks?.[t.id] ?? null, phases, live);
  });
  // Tasks the state knows and the plan does not (a revised plan dropped them).
  for (const [id, record] of Object.entries(run?.tasks ?? {})) {
    if (!seen.has(id)) rows.push(row({ id, title: id, retired: true }, record, phases, live));
  }
  return rows;
}

const strings = (list) => (Array.isArray(list) ? list.filter((s) => typeof s === 'string') : []);

/**
 * What a finished task that no test stands behind is called, as the runner
 * recorded it (`reviewed, not tested`); null for any other task. The record's
 * `checked` decides, not its `kind` (ADR 0350).
 */
export function reviewedOnly(record) {
  return record?.status === 'done' && typeof record.checked === 'string' && record.checked !== '' ? record.checked : null;
}

/** An attempt's outcome in words. Only an attempt at a product has a `producer`, and passing there is the reviewer's word alone. */
export function outcomeLabel(attempt, labels) {
  if (attempt?.outcome === 'passed' && attempt.producer) return labels.reviewed;
  return labels[attempt?.outcome] ?? attempt?.outcome;
}

/** The task's kind when it makes a product rather than code, else null. */
function productKind(task, record) {
  let kind = task.kind;
  if (reviewedOnly(record)) kind = record.kind ?? task.kind ?? 'product';
  // The plan no longer says (a retired task), or never did: the record of a
  // blocked task still does. A task rewritten as a build one keeps its old kind
  // in the record, so nothing else goes by that.
  else if (!kind && (task.retired || record?.status === 'blocked')) kind = record?.kind;
  return typeof kind === 'string' && kind !== '' && kind !== 'build' ? kind : null;
}

/** A product's criteria: the last review's verdicts, then the planned ones it did not judge, with `verdict` null. */
function criteriaOf(task, record) {
  const judged = (Array.isArray(record?.criteria) ? record.criteria : [])
    .filter((c) => c && typeof c.criterion === 'string')
    .map((c) => ({ criterion: c.criterion, verdict: String(c.verdict ?? ''), saw: typeof c.saw === 'string' ? c.saw : '', files: strings(c.files) }));
  const known = new Set(judged.map((c) => c.criterion));
  return [...judged, ...strings(task.criteria).filter((c) => !known.has(c)).map((criterion) => ({ criterion, verdict: null, saw: '', files: [] }))];
}

function row(task, record, phases, live) {
  const kind = productKind(task, record);
  let status = record?.status ?? 'pending';
  // `running` once the run is no longer live: interrupted, a resume restarts it.
  if (status === 'running' && !live) status = 'interrupted';
  const attempts = record?.attempts ?? [];
  return {
    id: task.id,
    title: task.title ?? task.id,
    details: task.details ?? '',
    acceptance: task.acceptance ?? [],
    files: task.files ?? [],
    deps: task.deps ?? [],
    retired: Boolean(task.retired),
    status,
    attempts,
    attemptCount: attempts.length,
    costUsd: typeof record?.costUsd === 'number' ? record.costUsd : null,
    durationMs: typeof record?.durationMs === 'number' ? record.durationMs : null,
    commit: record?.commit ?? null,
    reason: record?.reason ?? null,
    protectedPaths: record?.protectedPaths ?? [],
    modifiedTests: (record?.protectedPaths ?? []).length > 0,
    // Null and empty for a build task.
    kind,
    reviewed: kind ? reviewedOnly(record) : null,
    criteria: kind ? criteriaOf(task, record) : [],
    products: kind ? strings(record?.products) : [],
    phase: status === 'running' ? phases.get(task.id) ?? null : null,
  };
}

/** What needs the operator: blocked tasks, tasks that touched tests or checks, BLOCKED.md. */
export function needsYou(tasks, docs) {
  const items = [];
  for (const t of tasks) {
    if (t.status === 'blocked') items.push({ kind: 'blocked', taskId: t.id, title: t.title, text: t.reason ?? 'blocked without a recorded reason', attempts: t.attemptCount });
  }
  for (const t of tasks) {
    if (t.modifiedTests) items.push({ kind: 'protected', taskId: t.id, title: t.title, text: t.protectedPaths.join(', '), attempts: t.attemptCount });
  }
  for (const d of Array.isArray(docs) ? docs : []) {
    if (d && d.kind === 'blocked') items.push({ kind: 'blocked-md', root: d.root, path: d.path, text: `${d.path} exists in the ${d.root === 'worktree' ? 'run worktree' : 'repository'}` });
  }
  return items;
}

/** Everything the Run view draws, from the overview, the journal events and the docs list. */
export function buildRunModel(overview, events, docs) {
  const run = value(overview?.run);
  const state = runState(overview);
  const phases = phasesFromEvents(events, run?.runId);
  const tasks = boardTasks(overview, phases, Boolean(overview?.live));
  let goal = value(overview?.plan)?.goal ?? null;
  for (const item of events ?? []) {
    const e = item?.event;
    if (e?.type === 'run_start' && typeof e.goal === 'string' && (!run || e.runId === run.runId)) goal = goal ?? e.goal;
  }
  return {
    state,
    run,
    runProblem: isProblem(overview?.run) ? overview.run.problem : null,
    planProblem: isProblem(overview?.plan) ? overview.plan.problem : null,
    goal,
    tasks,
    needsYou: needsYou(tasks, docs),
    counts: overview?.counts ?? null,
    cost: {
      usd: overview?.costUsd ?? null,
      estimated: Boolean(overview?.costEstimated),
      incomplete: Boolean(overview?.costIncomplete),
      chain: overview?.chain ?? null,
    },
    branch: overview?.branch ?? null,
    worktree: overview?.worktree ?? null,
    repo: overview?.repo ?? null,
    canStop: state === 'live',
    canResume: state === 'died',
  };
}

/** Merge newly arrived journal events into a list, by `seq`, keeping order. */
export function mergeEvents(list, incoming) {
  const bySeq = new Map((list ?? []).map((e) => [e.seq, e]));
  for (const e of incoming ?? []) if (e && typeof e.seq === 'number') bySeq.set(e.seq, e);
  return [...bySeq.values()].sort((a, b) => a.seq - b.seq);
}

/** The route-line segment for each row: travelled (behind the run), current, or ahead. */
export function routeSegments(tasks) {
  let lastSettled = -1;
  tasks.forEach((t, i) => {
    if (t.status !== 'pending') lastSettled = i;
  });
  return tasks.map((t, i) => {
    if (t.status === 'running') return 'current';
    if (t.status === 'blocked') return 'broken';
    return i <= lastSettled ? 'travelled' : 'ahead';
  });
}
