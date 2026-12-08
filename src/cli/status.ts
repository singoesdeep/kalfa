import type { Plan } from '../plan/schema.js';
import { loadPlan } from '../config/load.js';
import { loadRevision } from '../plan/replan.js';
import { costCaveat, costLabel, renderBoardPlain, retiredWithHistory } from '../board/board.js';
import { reviewHints } from '../runner/workspace.js';
import { isRunLive } from '../state/lock.js';
import { readRunRecord } from '../state/store.js';
import { ancestorCost, recordCostUsd, type AncestorCost } from '../state/chain.js';
import { StateError, remedyFor } from '../state/schema.js';
import type { RunRecord } from '../types.js';
import { readChains } from '../auto/state.js';
import { showHeadAt } from '../git/git.js';
import { PlanSchema } from '../plan/schema.js';
import { PLAN_FILE } from '../followup/followup.js';
import { readQueues, type QueueState } from '../queue/state.js';

/**
 * `kalfa status`, once.
 *
 * A run with no `finishedAt` is only "in progress" if a live process still
 * holds its lock. The interrupted tohum run was stopped by killing its
 * processes by hand, and status went on printing "in progress" for a run
 * nothing was running — which is exactly the moment the operator needs to be
 * told to resume, not to wait.
 */

export interface StatusOptions {
  cwd: string;
  /** Plan file, relative to `cwd`. */
  planPath: string;
  json: boolean;
  write: (text: string) => void;
  stateDir?: string;
  /** Injection seam for tests; the real pid check otherwise. */
  isAlive?: (pid: number) => boolean;
}

const usd = (n: number): string => `$${n.toFixed(4)}`;

export interface QueueStatus {
  queueId: string;
  goalId?: string;
  /** The goal's 1-based position among the queue's goals. */
  position?: number;
  total: number;
  /** planning or running for the goal in progress; pending for the goal a resume starts next. */
  phase: 'planning' | 'running' | 'pending';
  costUsd: number;
  lastStop?: QueueState['lastStop'];
}

/**
 * The newest queue with no endReason: the one `kalfa auto --queue --resume`
 * would continue. Between goals, or after a stop that sent its goal back to
 * pending, the goal shown is the next pending one.
 */
export function unfinishedQueue(cwd: string): QueueStatus | undefined {
  const queue = readQueues(cwd).find((candidate) => !candidate.endReason);
  if (!queue) return undefined;
  const goalId = queue.current?.goalId ?? queue.goals.find((goal) => goal.status === 'pending')?.id;
  const index = goalId ? queue.goals.findIndex((goal) => goal.id === goalId) : -1;
  return {
    queueId: queue.queueId,
    ...(goalId ? { goalId } : {}),
    ...(index >= 0 ? { position: index + 1 } : {}),
    total: queue.goals.length,
    phase: queue.current?.phase ?? 'pending',
    costUsd: queue.costUsd,
    ...(queue.lastStop ? { lastStop: queue.lastStop } : {}),
  };
}

export function renderQueueStatus(queue: QueueStatus): string {
  const goal = queue.goalId ? ` · goal ${queue.goalId} (${queue.position} of ${queue.total})` : '';
  const stop = queue.lastStop ? ` · stopped (${queue.lastStop.reason}), continue with kalfa auto --queue --resume` : '';
  return `queue ${queue.queueId}${goal} · ${queue.phase}${stop}\n`;
}

/** Returns the process exit code; writes everything, errors included. */
export function showStatus(opts: StatusOptions): number {
  const { cwd, write } = opts;
  const stateDir = opts.stateDir ?? '.kalfa';
  const fail = (message: string): number => {
    write(`kalfa: ${message}\n`);
    return 1;
  };

  let queue: QueueStatus | undefined;
  try {
    queue = unfinishedQueue(cwd);
  } catch (err) {
    // An unreadable queue file must not hide the run's status.
    if (!opts.json) write(`kalfa: ${err instanceof Error ? err.message : String(err)}\n`);
  }

  let run: RunRecord | undefined;
  try {
    run = readRunRecord(cwd, stateDir);
  } catch (err) {
    if (err instanceof StateError) return fail(`${err.message}\n  ${remedyFor(err.problem)}`);
    throw err;
  }
  if (!run) {
    // A queue planning its first goal has started no run yet.
    if (queue) {
      write(opts.json ? `${JSON.stringify({ queue }, null, 2)}\n` : renderQueueStatus(queue));
      return 0;
    }
    return fail('no run state found — nothing has been run in this repository yet');
  }

  // A finished run is not live whatever holds the lock; an unfinished one is
  // live only while its own process holds it.
  const live =
    !run.finishedAt &&
    isRunLive(cwd, run.runId, { stateDir, ...(opts.isAlive ? { isAlive: opts.isAlive } : {}) });

  // Only a follow-up run has a chain worth showing (SPEC W6).
  const ancestors = run.parentRunId ? ancestorCost(cwd, run.parentRunId, stateDir) : undefined;
  const chainState = readChains(cwd, stateDir).find((candidate) =>
    candidate.runs.some((round) => round.runId === run.runId));
  const roundIndex = chainState?.runs.findIndex((round) => round.runId === run.runId);
  const autopilot = chainState && roundIndex !== undefined ? {
    chainId: chainState.chainId,
    round: roundIndex,
    maxRounds: chainState.settings.max_rounds,
    phase: chainState.phase,
    ...(chainState.endReason ? { endReason: chainState.endReason } : {}),
    ...(chainState.lastStop ? { lastStop: chainState.lastStop } : {}),
  } : undefined;

  if (opts.json) {
    const chain = ancestors ? { chainCostUsd: recordCostUsd(run) + ancestors.costUsd } : {};
    write(`${JSON.stringify({ ...run, live, ...chain, ...(autopilot ? { autopilot } : {}), ...(queue ? { queue } : {}) }, null, 2)}\n`);
    return 0;
  }

  let plan: Plan;
  const round = autopilot ? chainState?.runs[autopilot.round] : undefined;
  try {
    // A replanned run is reported against the plan it is following, which
    // is not necessarily the plan file on whatever branch is checked out.
    plan = run.activePlan ? loadRevision(cwd, run.activePlan.path)
      : round?.parentRunId ? PlanSchema.parse(JSON.parse(showHeadAt(cwd, round.startPoint, PLAN_FILE)))
      : loadPlan(cwd, chainState?.planPath ?? opts.planPath).plan;
  } catch {
    return fail(`run ${run.runId} exists but ${opts.planPath} could not be read — pass --plan`);
  }

  write(renderStatus(plan, run, live, ancestors, autopilot && !autopilot.endReason ? 'kalfa auto --resume' : undefined));
  if (autopilot) {
    write(`autopilot ${autopilot.chainId} · round ${autopilot.round} of at most ${autopilot.maxRounds} · ${autopilot.phase}\n`);
  }
  if (queue) write(renderQueueStatus(queue));
  return 0;
}

/** The human-readable report, for a run whose liveness is already known. */
export function renderStatus(
  plan: Plan, run: RunRecord, live: boolean, ancestors?: AncestorCost, resume = `kalfa run --run-id ${run.runId}`,
): string {
  const out: string[] = [];
  const write = (text: string): void => void out.push(text);

  const counts = { done: 0, blocked: 0, skipped: 0, running: 0, pending: 0 };
  // A replan takes the task that blocked out of the plan; it still counts.
  const shown = [...plan.tasks, ...retiredWithHistory(plan, run)];
  for (const task of shown) {
    counts[run.tasks[task.id]?.status ?? 'pending'] += 1;
  }
  const cost = recordCostUsd(run);

  // `running` means running only while something is: after the run ended, or
  // after its process died, those tasks are interrupted and a resume restarts them.
  const interrupted = !live;
  const state = run.finishedAt ? 'finished' : live ? 'in progress' : 'interrupted';

  write(`run ${run.runId}`);
  if (run.branch) write(`  branch ${run.branch}`);
  write(`  ${state}\n`);
  write(`${plan.goal}\n\n`);
  write(`${renderBoardPlain(plan, run, { interrupted })}\n\n`);
  write(
    `${counts.done}/${shown.length} done` +
      (counts.blocked > 0 ? `, ${counts.blocked} blocked` : '') +
      (counts.skipped > 0 ? `, ${counts.skipped} skipped` : '') +
      (counts.running > 0
        ? `, ${counts.running} ${interrupted ? 'interrupted (a resume restarts them)' : 'running'}`
        : '') +
      `  ·  ${costLabel(cost, run, usd)}\n`,
  );
  if (run.parentRunId && ancestors) {
    write(
      `chain total ${usd(cost + ancestors.costUsd)} over ${1 + ancestors.found.length} run(s), ` +
        `following up ${run.parentRunId}` +
        (ancestors.missing.length > 0
          ? ` — no readable state for ${ancestors.missing.join(', ')}, counted as $0`
          : '') +
        '\n',
    );
  }
  const caveat = costCaveat(run);
  if (caveat) write(`${caveat}\n`);
  if (run.stoppedEarly) write(`stopped early: ${run.stoppedEarly}\n`);

  if (!run.finishedAt && !live) {
    const stuck = shown.filter((t) => run.tasks[t.id]?.status === 'running').map((t) => t.id);
    write(`\nno live process holds this run's lock — it was stopped, killed or crashed.\n`);
    if (stuck.length > 0) write(`interrupted: ${stuck.join(', ')}\n`);
  }

  const withTests = plan.tasks.filter((t) => (run.tasks[t.id]?.protectedPaths ?? []).length > 0);
  if (withTests.length > 0) {
    write(`\n${withTests.length} task(s) modified tests or checks — read those diffs first:\n`);
    for (const task of withTests) {
      write(`  ${task.id}  ${(run.tasks[task.id]?.protectedPaths ?? []).join(', ')}\n`);
    }
  }
  const hints = reviewHints(run);
  if (hints.length > 0) write(`\n${hints.join('\n')}\n`);
  if (run.runDir) {
    write(`\nfull evidence per attempt in ${run.runDir}/artifacts/\n`);
  }
  if (live) {
    write(`follow it with: kalfa status --watch\n`);
  }
  const resumable = counts.blocked + counts.skipped + counts.pending + (interrupted ? counts.running : 0);
  if (resumable > 0 || (!run.finishedAt && !live)) {
    write(`\nresume with: ${resume}\n`);
    write(`details in TASKS.md and BLOCKED.md${run.worktree ? ' in the worktree' : ''}\n`);
  }
  return out.join('');
}
