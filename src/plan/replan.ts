import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { basename, dirname, isAbsolute, join, relative, resolve, sep } from 'node:path';
import { checkedTreePath } from '../git/tree-path.js';
import { z } from 'zod';
import type { AgentInvoker } from '../agents/provider.js';
import { ProviderPaused } from '../runner/provider-wait.js';
import type { AgentConfig, KalfaConfig } from '../config/schema.js';
import type { Journal } from '../journal/journal.js';
import { readSpec } from '../spec/spec.js';
import { repoRelative, runDir } from '../state/dir.js';
import type { StateStore } from '../state/store.js';
import * as git from '../git/git.js';
import type { ReplanChange, ReplanRecord } from '../types.js';
import { formatDepWarnings } from './deps.js';
import { configuredPlannerAgent, extractJson, formatValidationErrors, plannerUnavailableMessage } from './generate.js';
import { PlanSchema, TaskSchema, topoOrder, type Plan, type Task } from './schema.js';

/**
 * Replanning: consulting the planner again when a task blocks.
 *
 * Without it a blocked task takes every task that declared a dependency on it
 * down with it, whether or not the dependency was real, and the plan that was
 * wrong at task 4 is still wrong at task 5. The planner is the one agent that
 * can say "this task was impossible as written, here it is rewritten" or "T6
 * never needed T4".
 *
 * It is consulted with the same constraint as `kalfa plan` — read-only, its
 * output validated before anything is written, errors fed back verbatim, at
 * most three tries — plus the ones a mid-run revision needs:
 *
 *   - history is immutable. Done tasks cannot be changed, re-declared or
 *     depended on differently; tasks that already ran in this run cannot be
 *     edited; a rewritten task gets a NEW id, so `T4` in the journal always
 *     means the task that blocked.
 *   - nothing may depend on the task that blocked, or on one that was dropped.
 *   - a revision changes the work, not the checks on it: `gates` and `review`
 *     cannot be altered, so "rewrite T4 without the failing gate" is refused.
 *   - every change carries a one-line reason, and Kalfa checks the list
 *     against its own diff of the plan: a change the planner did not declare is
 *     a validation error, not a silent edit.
 *
 * A planner that cannot produce such a revision in three tries is not retried
 * further; the run falls back to skipping the dependents, as it did before,
 * and says that replanning failed.
 */

const ChangeSchema = z
  .object({
    kind: z.enum(['rewrite', 'split', 'drop', 'edit', 'remove_dep', 'add']),
    task: z.string().min(1),
    into: z.array(z.string()).optional(),
    dep: z.string().optional(),
    why: z
      .string()
      .transform((s) => s.replace(/\s+/g, ' ').trim())
      .pipe(z.string().min(1, 'every change needs a one-line `why`')),
  })
  .strict();

export const RevisionPayloadSchema = z
  .object({
    /** One sentence: what the planner decided. */
    summary: z.string().default(''),
    /** The revised REMAINING tasks — never the done ones. */
    tasks: z.array(TaskSchema),
    changes: z.array(ChangeSchema),
  })
  .strict();

/** What the planner is told, and what its answer is checked against. */
export interface ReplanInput {
  plan: Plan;
  /** The task that just blocked. */
  trigger: Task;
  reason: string;
  /** BLOCKED.md's account: gates, last feedback, worker report, stash. */
  detail?: string;
  /** Done tasks with the commit that landed each. Immutable. */
  done: Array<{ id: string; title: string; commit?: string }>;
  /**
   * Tasks that already ran in this run and did not finish (blocked earlier,
   * skipped). Carried into the revised plan unchanged; nothing new may depend
   * on them.
   */
  settled: string[];
  /**
   * Tasks being built right now in other parallel lanes. Carried over
   * unchanged like done ones and, unlike settled ones, may be depended on:
   * they may yet land.
   */
  running?: string[];
  /**
   * Every id this run has a record of, plus every id an earlier revision
   * retired. A new task may not reuse one: the history under that name
   * belongs to the old task.
   */
  usedIds: string[];
  /** The SPEC's non-goals, when there is a SPEC. */
  nonGoals?: string;
}

export interface Revision {
  plan: Plan;
  summary: string;
  changes: ReplanChange[];
  /** Tasks taken out of the plan: the trigger, and anything dropped. */
  retired: Array<{ id: string; title: string }>;
  /** The dependency-shape advice on the revised plan, for the log. */
  warnings: string[];
}

/** The read-only agent that revises a plan mid-run. */
export function replanAgent(config: KalfaConfig): AgentConfig {
  if (config.agents.planner) {
    // An override is honoured, except where it would let the planner write. The
    // run's tree must be exactly as the block left it when the plan is written.
    return configuredPlannerAgent(config);
  }
  // plannerAgent is claude-only; a codex builder's model id means nothing to it.
  const builder = config.agents.builder;
  return configuredPlannerAgent(config, builder.provider === 'claude' ? builder.model : undefined);
}

/**
 * The Non-goals section of a SPEC, or undefined when it has none.
 *
 * Only that section is handed over. The rest of the SPEC is what the plan was
 * already made from; the non-goals are what stop a revision from "fixing" a
 * blocked task by widening its scope.
 */
export function extractNonGoals(spec: string): string | undefined {
  const lines = spec.split(/\r?\n/);
  const start = lines.findIndex((l) => /^#{1,6}\s.*non-?goals?/i.test(l));
  if (start === -1) return undefined;
  const level = /^(#+)/.exec(lines[start]!)![1]!.length;
  const end = lines.findIndex((l, i) => i > start && new RegExp(`^#{1,${level}}\\s`).test(l));
  const body = lines.slice(start, end === -1 ? undefined : end).join('\n').trim();
  return body.length > 0 ? body : undefined;
}

/** The tasks the planner may revise: in the plan, not done, not yet run. */
export function remainingTasks(
  input: Pick<ReplanInput, 'plan' | 'trigger' | 'done' | 'settled' | 'running'>,
): Task[] {
  const done = new Set(input.done.map((t) => t.id));
  const settled = new Set([...input.settled, ...(input.running ?? [])]);
  return topoOrder(input.plan).filter(
    (t) => t.id !== input.trigger.id && !done.has(t.id) && !settled.has(t.id),
  );
}

export function replanPrompt(input: ReplanInput, repair?: string): string {
  const remaining = remainingTasks(input);
  const done =
    input.done.length > 0
      ? input.done.map((t) => `- ${t.id}: ${t.title}${t.commit ? ` (commit ${t.commit.slice(0, 8)})` : ''}`).join('\n')
      : '(none)';
  const settled = input.settled.length > 0 ? input.settled.join(', ') : '(none)';
  const nonGoals = input.nonGoals
    ? `\n## Non-goals from the specification\nThese still hold. Do not get round a blocked task by widening its scope.\n\n${input.nonGoals}\n`
    : '';
  const running = input.running ?? [];
  // Only said when there is something to say, so a one-at-a-time run's prompt
  // is exactly what it always was.
  const runningBlock =
    running.length > 0
      ? `\n## Running now, in parallel — immutable\n${running.join(', ')}\n` +
        `These are being built at this moment and may still land. You cannot change\n` +
        `or re-declare them. A remaining task MAY depend on them.\n`
      : '';
  const repairBlock = repair
    ? `\n## Your previous revision was rejected\n\`\`\`\n${repair}\n\`\`\`\nFix exactly these problems.\n`
    : '';

  return `You are revising a plan that Kalfa, an unattended build runner, is part-way
through executing. No human is present. Each task is built by a coding agent
that cannot ask questions, then gated (typecheck, tests) and reviewed.

A task has just BLOCKED: it used all its attempts and its work was stashed.
Without your revision, every task that declared a dependency on it is skipped.

## The goal
${input.plan.goal}
${nonGoals}
## Done — immutable
These are committed. You cannot change them, re-declare them or remove them.
${done}
${runningBlock}
## Already ran in this run and did not finish — immutable
${settled}
Nothing may depend on these.

## The task that blocked
\`\`\`json
${JSON.stringify(input.trigger, null, 2)}
\`\`\`
Reason: ${input.reason}
${input.detail ? `\nWhat the last attempt hit:\n\`\`\`\n${input.detail.slice(0, 6000)}\n\`\`\`\n` : ''}
## The remaining tasks, not yet run
\`\`\`json
${JSON.stringify(remaining, null, 2)}
\`\`\`
${repairBlock}
## Your job
Inspect the repository if it helps — you can read it, you cannot change it.
Work out WHY the task blocked: was it impossible as written, too big, or
blocked by an acceptance criterion the code cannot meet? Then revise the
remaining part of the plan so the run can continue.

You may:
- **rewrite** the blocked task. It MUST get a new id (e.g. \`${input.trigger.id}b\`): the old
  id names the attempt that failed, and history has to stay honest.
- **split** the blocked task into several new tasks, each with a new id.
- **drop** the blocked task, or a remaining one, when it should not be done.
- **edit** a remaining task's title, details, files, acceptance or deps.
- **remove_dep**: delete a dependency edge that was never real. Planners
  invent dependencies; a remaining task that does not actually need the
  blocked task's code should simply stop depending on it.
- **add** a new task, when the revision genuinely needs one.

You may NOT:
- change, re-declare or depend differently on a done task;
- depend on the blocked task, on a dropped task, or on a task listed as
  already ran;
- reuse an id this run has already used: ${input.usedIds.join(', ') || '(none)'};
- change any task's \`gates\` or \`review\` fields. A revision changes the work,
  not the checks on it.

Every change needs a one-line \`why\`. Kalfa diffs your revision against the
current plan and rejects any change you did not declare.

Reply with ONLY this JSON, no prose, no code fence. \`tasks\` is the complete
revised list of REMAINING tasks (not the done ones) — what is not in it is
dropped:
{"summary":"one sentence on what you decided","tasks":[{"id":"${input.trigger.id}b","title":"...","details":"...","deps":[],"files":[],"acceptance":["..."]}],"changes":[{"kind":"rewrite","task":"${input.trigger.id}","into":["${input.trigger.id}b"],"why":"..."},{"kind":"remove_dep","task":"T6","dep":"${input.trigger.id}","why":"..."}]}`;
}

/** The fields that make up a task's work, for spotting an undeclared edit. */
function workOf(task: Task): string {
  return JSON.stringify([task.title, task.details, task.files, task.acceptance, [...task.deps].sort()]);
}

const same = (a: unknown, b: unknown): boolean => JSON.stringify(a) === JSON.stringify(b);

/**
 * Check a planner's revision against everything it was not allowed to do, and
 * assemble the full plan from it.
 *
 * Pure. Errors are phrased for the planner, because they go back to it
 * verbatim on the next try.
 */
export function validateRevision(
  input: ReplanInput,
  raw: unknown,
): { ok: true; revision: Revision } | { ok: false; errors: string } {
  const parsed = RevisionPayloadSchema.safeParse(raw);
  if (!parsed.success) return { ok: false, errors: formatValidationErrors(parsed.error) };
  const payload = parsed.data;

  const errors: string[] = [];
  const trigger = input.trigger;
  const doneIds = new Set(input.done.map((t) => t.id));
  const settled = new Set(input.settled);
  const running = new Set(input.running ?? []);
  const remaining = remainingTasks(input);
  const before = new Map(remaining.map((t) => [t.id, t]));
  const out = payload.tasks;
  const outIds = new Set(out.map((t) => t.id));
  const used = new Set(input.usedIds);

  for (const task of out) {
    if (task.id === trigger.id) {
      errors.push(
        `tasks: "${trigger.id}" is the task that blocked. A rewrite of it needs a new id (e.g. "${trigger.id}b") so the history stays honest.`,
      );
    } else if (doneIds.has(task.id)) {
      errors.push(`tasks: "${task.id}" is done and cannot be changed or re-declared. Leave done tasks out — Kalfa carries them over.`);
    } else if (settled.has(task.id)) {
      errors.push(`tasks: "${task.id}" already ran in this run and cannot be changed.`);
    } else if (running.has(task.id)) {
      errors.push(
        `tasks: "${task.id}" is being built right now and cannot be changed or re-declared. Leave it out — Kalfa carries it over.`,
      );
    } else if (!before.has(task.id) && used.has(task.id)) {
      errors.push(`tasks: id "${task.id}" was already used in this run. Pick an id that has not been used.`);
    }

    // The checks on the work are not the planner's to change.
    const original = before.get(task.id) ?? (task.id === trigger.id ? undefined : trigger);
    if (original && (!same(task.gates, original.gates) || !same(task.review, original.review))) {
      errors.push(
        `tasks: "${task.id}" changes \`gates\` or \`review\` (from ${JSON.stringify({ gates: original.gates, review: original.review })}). ` +
          'A revision may change the work, not the checks on it — leave both as they were.',
      );
    }

    for (const dep of task.deps) {
      if (dep === trigger.id) {
        errors.push(`tasks: "${task.id}" depends on "${dep}", which blocked. It can never be satisfied — drop the dependency or depend on its replacement.`);
      } else if (settled.has(dep)) {
        errors.push(`tasks: "${task.id}" depends on "${dep}", which already ran in this run and did not finish.`);
      } else if (!doneIds.has(dep) && !outIds.has(dep) && !running.has(dep)) {
        errors.push(`tasks: "${task.id}" depends on "${dep}", which is neither done nor in your revised tasks.`);
      }
    }
  }

  for (const change of payload.changes) {
    if (doneIds.has(change.task)) {
      errors.push(`changes: "${change.task}" is done and cannot be changed.`);
    } else if (running.has(change.task)) {
      errors.push(`changes: "${change.task}" is being built right now and cannot be changed.`);
    }
  }

  // Kalfa's own diff, held against the changes the planner declared.
  const mentioned = new Set(payload.changes.flatMap((c) => [c.task, ...(c.into ?? [])]));
  const removed = [trigger, ...remaining].filter((t) => !outIds.has(t.id));
  const added = out.filter((t) => !before.has(t.id) && t.id !== trigger.id);
  const modified = out.filter((t) => before.has(t.id) && workOf(t) !== workOf(before.get(t.id)!));

  for (const task of removed) {
    if (!mentioned.has(task.id)) {
      errors.push(`changes: "${task.id}" is no longer in the plan but no change says why. Add a rewrite, split or drop entry for it.`);
    }
  }
  for (const task of added) {
    if (!mentioned.has(task.id)) {
      errors.push(`changes: "${task.id}" is new but no change says why. Name it in the \`into\` of a rewrite/split, or add an "add" entry.`);
    }
  }
  for (const task of modified) {
    if (!mentioned.has(task.id)) {
      errors.push(`changes: "${task.id}" was changed but no change says why. Add an "edit" entry for it.`);
    }
    const lost = before.get(task.id)!.deps.filter((d) => !task.deps.includes(d));
    for (const dep of lost) {
      const declared = payload.changes.some((c) => c.kind === 'remove_dep' && c.task === task.id && c.dep === dep);
      if (!declared) {
        errors.push(`changes: "${task.id}" no longer depends on "${dep}". Declare it: {"kind":"remove_dep","task":"${task.id}","dep":"${dep}","why":"..."}.`);
      }
    }
  }

  // Done and settled tasks are carried over verbatim, in their original order.
  const carried = input.plan.tasks.filter((t) => doneIds.has(t.id) || settled.has(t.id) || running.has(t.id));
  const assembled = PlanSchema.safeParse({
    version: 1,
    goal: input.plan.goal,
    // A revised follow-up plan is still a follow-up of the same run.
    ...(input.plan.parentRunId ? { parentRunId: input.plan.parentRunId } : {}),
    tasks: [...carried, ...out],
  });
  if (!assembled.success) errors.push(formatValidationErrors(assembled.error));

  if (errors.length > 0 || !assembled.success) return { ok: false, errors: [...new Set(errors)].join('\n') };

  const plan = assembled.data;
  return {
    ok: true,
    revision: {
      plan,
      summary: payload.summary.replace(/\s+/g, ' ').trim(),
      changes: payload.changes.map((c) => ({
        kind: c.kind,
        task: c.task,
        ...(c.into ? { into: c.into } : {}),
        ...(c.dep ? { dep: c.dep } : {}),
        why: c.why,
      })),
      retired: removed.map((t) => ({ id: t.id, title: t.title })),
      warnings: formatDepWarnings(plan, '').map((l) => l.trim()).filter(Boolean),
    },
  };
}

export interface RequestResult {
  paused?: boolean;
  /** Paused because the planner's own provider gave up; `error` names it. */
  plannerUnavailable?: boolean;
  revision?: Revision;
  /** Why no revision, when there is none: the last validation errors. */
  error?: string;
  tries: number;
  costUsd: number;
  costKnown: boolean;
}

/**
 * The repair loop from `generatePlan`, pointed at a revision: validation
 * errors go back verbatim, at most `maxTries` times, then give up.
 */
export async function requestRevision(
  planner: Pick<AgentInvoker, 'invoke' | 'provider'>,
  input: ReplanInput,
  opts: { cwd: string; signal?: AbortSignal; maxTries?: number; onTry?: (attempt: number, errors?: string) => void },
): Promise<RequestResult> {
  const maxTries = opts.maxTries ?? 3;
  let repair: string | undefined;
  let costUsd = 0;
  let costKnown = true;
  let tries = 0;

  for (let attempt = 1; attempt <= maxTries; attempt += 1) {
    if (opts.signal?.aborted) return { error: 'aborted by user', tries, costUsd, costKnown };
    opts.onTry?.(attempt, repair);
    tries = attempt;

    let run;
    try {
      run = await planner.invoke(replanPrompt(input, repair), {
        cwd: opts.cwd,
        ...(opts.signal ? { signal: opts.signal } : {}),
      });
    } catch (err) {
      if (err instanceof ProviderPaused) {
        // The wait stopped the run on this planner's own provider failure:
        // say so the way an unwrapped planner would (docs/QUEUE.md Q1).
        if (err.failure) {
          const error = plannerUnavailableMessage(err.failure.provider, err.failure.failure);
          return { paused: true, plannerUnavailable: true, error, tries, costUsd, costKnown };
        }
        return { paused: true, error: err.message, tries, costUsd, costKnown };
      }
      return { error: `the planner could not be started: ${(err as Error).message}`, tries, costUsd, costKnown };
    }
    costUsd += run.costUsd;
    if (run.costKnown === false) costKnown = false;

    // A provider failure is not a bad revision: asking again cannot fix it.
    if (run.providerFailure) {
      return { error: plannerUnavailableMessage(planner.provider, run.providerFailure), tries, costUsd, costKnown };
    }
    if (!run.ok) {
      repair = run.error ?? 'the planner process failed';
      continue;
    }
    const json = extractJson(run.text);
    if (json === undefined) {
      repair = 'Your reply contained no parseable JSON object. Reply with JSON only.';
      continue;
    }
    const checked = validateRevision(input, json);
    if (checked.ok) return { revision: checked.revision, tries, costUsd, costKnown };
    repair = checked.errors;
  }

  return {
    error: `the planner did not produce a valid revision in ${maxTries} tries. Last problems:\n${repair ?? 'unknown'}`,
    tries,
    costUsd,
    costKnown,
  };
}

/** The human-readable account of a revision, kept beside the plan it produced. */
export function renderRationale(opts: {
  revision: number;
  trigger: Task;
  reason: string;
  result: Revision;
  at: string;
}): string {
  const { result } = opts;
  return [
    `# Plan revision ${opts.revision} — after ${opts.trigger.id} blocked`,
    '',
    `- **When:** ${opts.at}`,
    `- **Blocked:** ${opts.trigger.id}: ${opts.trigger.title}`,
    `- **Reason:** ${opts.reason}`,
    ...(result.summary ? [`- **Planner's summary:** ${result.summary}`] : []),
    '',
    '## Changes',
    '',
    ...result.changes.map((c) => `- ${describeChange(c)}`),
    '',
    ...(result.retired.length > 0
      ? ['## Taken out of the plan', '', ...result.retired.map((t) => `- ${t.id}: ${t.title}`), '']
      : []),
    ...(result.warnings.length > 0
      ? ['## Dependency shape of the revised plan', '', '```', ...result.warnings, '```', '']
      : []),
    '## Execution order now',
    '',
    ...topoOrder(result.plan).map(
      (t, i) => `${i + 1}. ${t.id}: ${t.title}${t.deps.length > 0 ? `  <- ${t.deps.join(', ')}` : ''}`,
    ),
    '',
  ].join('\n');
}

/** One change, one line: `rewrite T4 -> T4b: why`. */
export function describeChange(change: ReplanChange): string {
  const target =
    change.kind === 'remove_dep' && change.dep
      ? `${change.task} no longer depends on ${change.dep}`
      : change.into && change.into.length > 0
        ? `${change.task} -> ${change.into.join(', ')}`
        : change.task;
  return `**${change.kind}** ${target} — ${change.why}`;
}

/** Where a revision lives in the run's state directory. */
export function revisionPaths(runDirAbs: string, revision: number): { plan: string; rationale: string } {
  return {
    plan: join(runDirAbs, `plan.rev-${revision}.json`),
    rationale: join(runDirAbs, `plan.rev-${revision}.md`),
  };
}

/**
 * Persist a revision: the plan and its rationale under the run's state
 * directory, and the original as `plan.rev-0.json` the first time, so every
 * revision can be diffed against what the run started with.
 */
export function writeRevision(
  runDirAbs: string,
  revision: number,
  plan: Plan,
  rationale: string,
  original: Plan,
): { plan: string; rationale: string } {
  const paths = revisionPaths(runDirAbs, revision);
  const zero = revisionPaths(runDirAbs, 0).plan;
  if (!existsSync(zero)) writeFileSync(zero, `${JSON.stringify(original, null, 2)}\n`, 'utf8');
  writeFileSync(paths.plan, `${JSON.stringify(plan, null, 2)}\n`, 'utf8');
  writeFileSync(paths.rationale, rationale, 'utf8');
  return paths;
}

/**
 * Load the revision a resumed run must follow.
 *
 * Throws rather than falling back to the original plan: the original still
 * names the task the revision retired, and silently running it again is the
 * expensive failure this file exists to prevent.
 */
export function loadRevision(cwd: string, path: string): Plan {
  const abs = resolve(cwd, path);
  if (!existsSync(abs)) {
    throw new Error(
      `this run was replanned, and its active plan ${path} is missing. ` +
        'Kalfa will not fall back to the original plan, which still contains the task the replan retired.',
    );
  }
  let raw: unknown;
  try {
    raw = JSON.parse(readFileSync(abs, 'utf8'));
  } catch (err) {
    throw new Error(`the run's active plan ${path} is not valid JSON: ${(err as Error).message}`);
  }
  const parsed = PlanSchema.safeParse(raw);
  if (!parsed.success) {
    throw new Error(`the run's active plan ${path} is not a valid plan:\n${formatValidationErrors(parsed.error)}`);
  }
  return parsed.data;
}

/** What the runner lends a replan. Kept narrow so the runner's hook stays small. */
export interface ReplanHost {
  /** The tree the run works in: the worktree when isolated. */
  cwd: string;
  /**
   * Where `.kalfa/` lives — the user's checkout. Defaults to `cwd`. Revisions
   * and their rationale are run state and go here; the plan file itself is on
   * the run branch and goes in `cwd`.
   */
  stateDir?: string;
  runId: string;
  config: KalfaConfig;
  /** The plan file the run was started from; the revision is written over it. */
  planPath: string;
  plan: Plan;
  store: StateStore;
  journal: Journal;
  signal?: AbortSignal;
  /** The planner, built on first use. Undefined means none is available. */
  planner: () => Pick<AgentInvoker, 'invoke' | 'label' | 'provider'> | undefined;
  trigger: Task;
  reason: string;
  detail?: string;
  /** Ids that already ran in this invocation and did not finish. */
  settled: string[];
  /** Ids in flight in other parallel lanes: immutable, but may be depended on. */
  running?: string[];
  /** Adopt the revised plan and re-render the board, before the commit. */
  adopt: (plan: Plan) => void;
  commitBookkeeping: (message: string) => void;
}

export type ReplanOutcome =
  | { kind: 'revised'; plan: Plan; record: ReplanRecord }
  | { kind: 'failed'; record: ReplanRecord }
  | { kind: 'skipped'; reason: string };

/**
 * Why this block should not be replanned, or undefined when it should.
 *
 * Ordered so nothing is spent on a plan the run will not use.
 */
export function replanSkipReason(
  host: Pick<ReplanHost, 'config' | 'store' | 'signal' | 'reason'>,
): string | undefined {
  const policy = host.config.policy;
  if (!policy.replan) return 'policy.replan is off';
  if (host.signal?.aborted) return 'aborted by user';
  // A reviewer that cannot run is an environment problem, not a plan problem.
  // A revised plan would meet the same broken reviewer.
  if (host.reason.startsWith('reviewer could not run')) {
    return 'the reviewer could not run — a revised plan would not fix that';
  }
  const ceiling = policy.max_run_cost_usd;
  if (ceiling !== undefined && host.store.totalCostUsd() >= ceiling) {
    return `run cost ceiling $${ceiling.toFixed(2)} reached — a replan costs money too`;
  }
  if (host.store.replanCount() >= policy.max_replans) {
    return `max_replans (${policy.max_replans}) already used in this run`;
  }
  return undefined;
}

/**
 * Consult the planner after a block, and leave a trace of the result
 * everywhere the morning reader looks: state, journal, BLOCKED.md, the run's
 * state directory, and — when the plan changed — the plan file, committed.
 */
export async function replanAfterBlock(host: ReplanHost): Promise<ReplanOutcome> {
  const { cwd, store, journal, trigger } = host;
  const stateDir = host.stateDir ?? cwd;

  const skip = replanSkipReason(host);
  const planner = skip ? undefined : host.planner();
  if (skip || !planner) {
    const reason = skip ?? 'no planner available';
    journal.event('replan_skipped', { taskId: trigger.id, reason });
    // Limits the operator set are worth a line in the report: they are why
    // the dependents were skipped rather than replanned.
    if (skip && (skip.startsWith('max_replans') || skip.startsWith('run cost ceiling'))) {
      journal.appendBlocked(`\n### Not replanned after ${trigger.id}\n- ${skip}. Its dependents are skipped.\n`, cwd);
    }
    return { kind: 'skipped', reason };
  }

  const revision = store.replanCount() + 1;
  const at = new Date().toISOString();
  const retiredBefore = (store.run.replans ?? []).flatMap((r) => (r.retired ?? []).map((t) => t.id));
  const input: ReplanInput = {
    plan: host.plan,
    trigger,
    reason: host.reason,
    ...(host.detail ? { detail: host.detail } : {}),
    done: topoOrder(host.plan)
      .filter((t) => store.isDone(t.id))
      .map((t) => {
        const commit = store.task(t.id).commit;
        return { id: t.id, title: t.title, ...(commit ? { commit } : {}) };
      }),
    settled: host.settled.filter((id) => id !== trigger.id && !store.isDone(id)),
    ...(host.running && host.running.length > 0
      ? { running: host.running.filter((id) => id !== trigger.id && !store.isDone(id)) }
      : {}),
    usedIds: [...new Set([...Object.keys(store.run.tasks), ...retiredBefore])],
  };
  const spec = readSpec(cwd);
  const nonGoals = spec ? extractNonGoals(spec) : undefined;
  if (nonGoals) input.nonGoals = nonGoals;

  journal.event('replan_start', { taskId: trigger.id, revision, reason: host.reason, planner: planner.label });
  // Compared before and after, rather than "is the tree clean": with
  // commit_per_task off, the board and BLOCKED.md are legitimately dirty here.
  const headBefore = git.headSha(cwd);
  const statusBefore = git.statusLines(cwd).join('\n');
  const result = await requestRevision(planner, input, {
    cwd,
    ...(host.signal ? { signal: host.signal } : {}),
    onTry: (attempt, errors) => journal.event('replan_try', { taskId: trigger.id, revision, attempt, errors }),
  });
  if (!result.costKnown) store.setRunMeta({ costIncomplete: true });

  // Ctrl-C while the planner ran is not the planner failing. It does not use
  // up a replan or write a failure note; its spend is put on the blocked task
  // so the total stays honest.
  if (host.signal?.aborted && !result.revision) {
    const blocked = store.task(trigger.id);
    store.setStatus(trigger.id, blocked.status, { costUsd: blocked.costUsd + result.costUsd });
    journal.event('replan_skipped', { taskId: trigger.id, reason: 'aborted by user', costUsd: result.costUsd });
    return { kind: 'skipped', reason: 'aborted by user' };
  }

  // The planner is read-only by configuration. Checked anyway: the next
  // commit is `git add --all`, and it must not carry anything the planner left.
  let error = result.error;
  if (git.headSha(cwd) !== headBefore || git.statusLines(cwd).join('\n') !== statusBefore) {
    // Only parked when the tree was clean before, so a stash can never take
    // Kalfa's own uncommitted bookkeeping with it.
    const stash =
      statusBefore === '' && !git.isClean(cwd)
        ? git.stashAll(cwd, `kalfa ${host.runId} replan after ${trigger.id} left changes`)
        : undefined;
    error = `the planner changed the repository, which it must not do${stash ? ` (parked in stash ${stash.slice(0, 8)})` : ''}`;
  }

  if (result.paused) {
    store.addTaskCost(trigger.id, result.costUsd);
    const reason = error ?? 'provider paused';
    journal.event('replan_skipped', { taskId: trigger.id, reason, costUsd: result.costUsd });
    // Not a failed replan: the run stops on it (docs/AUTOPILOT.md A0), so no
    // replan is used up and no dependent is skipped. But the morning reader
    // should see that the planner, not the plan, is what stopped it.
    if (result.plannerUnavailable && error === result.error) {
      const note = `- ${reason}. The run stopped; its dependents were left pending.`;
      journal.appendBlocked(`\n### Not replanned after ${trigger.id}\n${note}\n`, cwd);
    }
    return { kind: 'skipped', reason };
  }

  const base: ReplanRecord = {
    revision,
    at,
    trigger: { id: trigger.id, title: trigger.title, reason: host.reason },
    outcome: 'failed',
    changes: [],
    tries: result.tries,
    costUsd: result.costUsd,
  };

  if (error || !result.revision) {
    const record: ReplanRecord = { ...base, error: error ?? 'no revision' };
    store.addReplan(record);
    journal.event('replan_failed', {
      taskId: trigger.id,
      revision,
      error: record.error,
      tries: result.tries,
      costUsd: result.costUsd,
    });
    journal.appendBlocked(
      [
        '',
        `### Replanning after ${trigger.id} failed`,
        `- ${record.error!.split('\n')[0]}`,
        `- Fell back to skipping its dependents, as Kalfa did before replanning existed.`,
        '',
      ].join('\n'), cwd);
    return { kind: 'failed', record };
  }

  const revised = result.revision;
  const source = resolve(stateDir, host.planPath);
  let planOutput = source;
  if (stateDir !== cwd) {
    const fromWorktree = relative(cwd, source);
    const fromState = relative(stateDir, source);
    const isLocal = (path: string): boolean => !!path && path !== '..' && !path.startsWith(`..${sep}`) && !isAbsolute(path);
    planOutput = checkedTreePath(cwd, isLocal(fromWorktree) ? fromWorktree : isLocal(fromState) ? fromState : basename(source));
    mkdirSync(dirname(planOutput), { recursive: true });
  }
  const dir = runDir(stateDir, host.runId);
  const rationale = renderRationale({ revision, trigger, reason: host.reason, result: revised, at });
  const paths = writeRevision(dir, revision, revised.plan, rationale, host.plan);
  const record: ReplanRecord = {
    ...base,
    outcome: 'revised',
    ...(revised.summary ? { summary: revised.summary } : {}),
    changes: revised.changes,
    retired: revised.retired,
    warnings: revised.warnings,
    planFile: repoRelative(stateDir, paths.plan),
    rationaleFile: repoRelative(stateDir, paths.rationale),
  };
  // State first: from here a resume follows the revision, never the original.
  store.addReplan(record, { path: record.planFile!, revision });

  // The plan file on the run branch is the revision too, so `git log` shows
  // the plan changing in the commit that changed it.
  writeFileSync(stateDir === cwd ? planOutput : checkedTreePath(cwd, planOutput), `${JSON.stringify(revised.plan, null, 2)}\n`, 'utf8');

  journal.event('plan_revised', {
    taskId: trigger.id,
    revision,
    summary: revised.summary,
    changes: revised.changes,
    retired: revised.retired,
    warnings: revised.warnings,
    planFile: record.planFile,
    rationaleFile: record.rationaleFile,
    order: topoOrder(revised.plan).map((t) => t.id),
    tries: result.tries,
    costUsd: result.costUsd,
  });
  journal.appendBlocked(
    [
      '',
      `### Replanned after ${trigger.id} (revision ${revision})`,
      ...(revised.summary ? [`- **Decided:** ${revised.summary}`] : []),
      ...revised.changes.map((c) => `- ${describeChange(c)}`),
      `- **Revised plan:** committed as \`kalfa: replan after ${trigger.id}\`; rationale in \`${record.rationaleFile}\``,
      '',
    ].join('\n'), cwd);

  host.adopt(revised.plan);
  host.commitBookkeeping(
    [
      `kalfa: replan after ${trigger.id}`,
      '',
      ...(revised.summary ? [revised.summary, ''] : []),
      ...revised.changes.map((c) => describeChange(c).replace(/\*\*/g, '')),
      '',
      `kalfa-run: ${host.runId}`,
      `kalfa-plan-revision: ${revision}`,
    ].join('\n'),
  );
  return { kind: 'revised', plan: revised.plan, record };
}
