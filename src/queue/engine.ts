import { randomUUID } from 'node:crypto';
import { existsSync, lstatSync, readFileSync, writeFileSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { isDeepStrictEqual } from 'node:util';
import { runAutopilot, type AutopilotOptions, type AutoSummary, type ChainState } from '../auto/index.js';
import { readChains, writeAtomic } from '../auto/state.js';
import { loadConfig, loadPlan } from '../config/load.js';
import type { AutopilotConfig, KalfaConfig } from '../config/schema.js';
import { PLAN_FILE } from '../followup/followup.js';
import * as git from '../git/git.js';
import { notify } from '../cli/notify.js';
import { collectGarbage, formatBytes, gcDefaults } from '../gc/gc.js';
import { Journal, type JournalEvent } from '../journal/journal.js';
import { STATE_DIR, repoRelative } from '../state/dir.js';
import { Redactor } from '../state/redact.js';
import { isInside, worktreeRoot } from '../runner/workspace.js';
import { readQueue } from './file.js';
import { planGoal } from './plan-goal.js';
import { goalCounts, queueFinalBranch, startedGoals as queueStartedGoals, writeQueueReport } from './report.js';
import { QUEUE_FILE, QueueSchema, type Goal } from './schema.js';
import { newQueueId, readQueues, saveQueueState, type QueueEndReason, type QueueState, type QueueStopReason } from './state.js';

/**
 * `kalfa auto --queue` (docs/QUEUE.md Q2): plan each pending goal in a
 * detached worktree of the branch it stacks on, commit the plan there, and run
 * it as an autopilot chain from that commit. The user's checkout, its
 * kalfa.queue.json and its branches are never edited.
 */

export type QueueEventType = 'queue_start' | 'queue_goal' | 'queue_end' | 'queue_stop';

export interface QueueOptions {
  cwd: string;
  config: KalfaConfig;
  configPath?: string;
  resume?: boolean;
  maxGoals?: number;
  maxCostUsd?: number;
  /** Per-chain settings (`--max-rounds`, `--fix-severity`). */
  settings?: Partial<AutopilotConfig>;
  signal?: AbortSignal;
  write?: (text: string) => void;
  /**
   * Every queue event. All but `queue_stop` and a goal's return to `pending` are
   * also journaled; `queue_end` carries a stop's reason.
   */
  onQueueEvent?: (type: QueueEventType, fields: Record<string, unknown>) => void;
  /** Test seam. */
  runChain?: typeof runAutopilot;
  /** Test seam. */
  planGoal?: typeof planGoal;
  /** Test seam: the queue-end collection of `isolation.gc.auto`. */
  collectGarbage?: typeof collectGarbage;
}

export interface QueueSummary {
  queueId: string;
  reason: QueueEndReason | QueueStopReason;
  /** True when the queue stopped and `kalfa auto --queue --resume` continues it. */
  resumable: boolean;
  costUsd: number;
  finalBranch?: string;
  detail?: string;
}

/** Chain end reasons that count as a done goal; anything else fails it. */
/** The marker in a planning worktree's git admin dir that proves the queue created it. */
const OWNER_FILE = 'kalfa-queue-owner';
const DONE_REASONS = new Set(['converged', 'max_rounds', 'stalled', 'cost']);
const errorMessage = (err: unknown): string => err instanceof Error ? err.message : String(err);
const normalized = (value: unknown): unknown => JSON.parse(JSON.stringify(value));

/** True when kalfa.plan.json holds a plan no saved chain started with. */
function hasUnrunPlan(cwd: string): boolean {
  if (!existsSync(join(cwd, PLAN_FILE))) return false;
  const plan = normalized(loadPlan(cwd, PLAN_FILE).plan);
  return !readChains(cwd).some((chain) => chain.plan !== undefined && isDeepStrictEqual(normalized(chain.plan), plan));
}

/** What a saved chain amounts to, for a chain that ended while no queue was watching. */
function chainSummary(cwd: string, chain: ChainState): Pick<AutoSummary, 'chainId' | 'reason' | 'costUsd' | 'finalBranch'> {
  const final = chain.runs.findLast((run) => git.branchExists(cwd, run.branch));
  return {
    chainId: chain.chainId,
    reason: chain.endReason ?? 'interrupted',
    costUsd: chain.runs.reduce((sum, run) => sum + run.costUsd, 0),
    ...(final ? { finalBranch: final.branch } : {}),
  };
}

export async function runQueue(opts: QueueOptions): Promise<QueueSummary> {
  const cwd = resolve(opts.cwd);
  const write = opts.write ?? ((text: string): void => { process.stdout.write(text); });
  const runChain = opts.runChain ?? runAutopilot;
  const plan = opts.planGoal ?? planGoal;
  let journal: Journal | undefined;
  const emit = (type: QueueEventType, fields: Record<string, unknown>): void => {
    // A goal sent back to pending (a fatal planner outage) is not a journal phase:
    // the queue's own queue_end, with reason provider_unavailable, says why it stopped.
    if (type !== 'queue_stop' && fields['phase'] !== 'pending') journal?.event(type, fields);
    opts.onQueueEvent?.(type, fields);
  };
  const { signal } = opts;
  const withSignal = signal ? { signal } : {};
  let config = opts.config;
  if (!git.hasCommits(cwd)) throw new Error('kalfa auto --queue requires a git repository with an initial commit');

  const queues = readQueues(cwd);
  const unfinished = queues.find((queue) => !queue.endReason);
  let state: QueueState;
  let runInitialPlan: boolean;
  if (opts.resume) {
    if (!unfinished) {
      const latest = queues[0];
      throw new Error(latest ? `queue ${latest.queueId} already ended (${latest.endReason})` : 'no queue to resume');
    }
    state = unfinished;
    const stop = state.lastStop;
    write(`resuming queue ${state.queueId}${stop ? `, last stopped: ${stop.reason}` : ''}\n`);
    delete state.lastStop;
    runInitialPlan = false;
  } else {
    if (unfinished) {
      throw new Error(`queue ${unfinished.queueId} is unfinished; continue it with kalfa auto --queue --resume`);
    }
    const queue = readQueue(cwd);
    // Read before anything is saved, so a broken plan file leaves no queue behind.
    runInitialPlan = hasUnrunPlan(cwd);
    state = {
      version: 1, queueId: newQueueId(cwd), startedAt: new Date().toISOString(),
      baseSha: git.headSha(cwd), baseBranch: git.currentBranch(cwd), goals: queue.goals, costUsd: 0,
      ...(opts.maxGoals !== undefined ? { maxGoals: opts.maxGoals } : {}),
      ...(opts.maxCostUsd !== undefined ? { maxCostUsd: opts.maxCostUsd } : {}),
    };
  }
  const save = (): void => saveQueueState(cwd, state);
  save();
  journal = new Journal(cwd, state.queueId, STATE_DIR, new Redactor(config.observability.redact_patterns));
  if (!opts.resume) {
    const pending = state.goals.filter((goal) => goal.status === 'pending').length;
    emit('queue_start', { queueId: state.queueId, baseSha: state.baseSha, goals: pending });
  }

  const checkout = git.topLevel(cwd);
  const planWorktree = (goalId: string): string => {
    const path = join(worktreeRoot(cwd, config.isolation), `${state.queueId}-${goalId}-plan`);
    if (isInside(checkout, path) || isInside(path, checkout)) {
      throw new Error('kalfa auto --queue requires an isolation.dir outside the user checkout');
    }
    return path;
  };
  /** Is `path` a worktree git has registered for this repository? */
  const isRegisteredWorktree = (path: string): boolean => git.worktreeList(cwd)
    .some((entry) => isInside(entry.path, path) && isInside(path, entry.path));
  /**
   * Is the worktree at `path` the planning worktree this queue created for the
   * current goal? Git must list it, it must be the path recorded in
   * `current.planWorktree`, and its git admin dir must carry the recorded
   * token. A user's own worktree at the same path, even one git names the
   * same way, carries no token and is never removed or reused.
   */
  const ownsPlanWorktree = (path: string): boolean => {
    const recorded = state.current?.planWorktree;
    if (!recorded || !isInside(recorded.path, path) || !isInside(path, recorded.path)) return false;
    if (!isRegisteredWorktree(path)) return false;
    try {
      const marker = join(git.absoluteGitDir(path), OWNER_FILE);
      return readFileSync(marker, 'utf8').trim() === recorded.token;
    } catch {
      return false;
    }
  };
  const prune = (): void => {
    try {
      git.pruneWorktrees(cwd);
    } catch (err) {
      write(`kalfa: git worktree prune failed: ${errorMessage(err)}\n`);
    }
  };
  /**
   * Removes the planning worktree this queue created. Anything else at that
   * path, including a linked worktree of this repository the queue did not
   * create, is left alone.
   */
  const removePlanWorktree = (path: string): void => {
    prune();
    if (ownsPlanWorktree(path)) {
      try {
        git.removeWorktreeForce(cwd, path);
      } catch (err) {
        write(`kalfa: kept the planning worktree at ${path}: ${errorMessage(err)}\n`);
      }
      prune();
    } else if (lstatSync(path, { throwIfNoEntry: false })) {
      write(`kalfa: left ${path} alone: it is not a planning worktree this queue created\n`);
    }
    if (state.current?.planWorktree && !lstatSync(path, { throwIfNoEntry: false })) delete state.current.planWorktree;
  };
  /** Creates a fresh detached planning worktree, refusing a path something else occupies. */
  const addPlanWorktree = (path: string, startPoint: string): void => {
    removePlanWorktree(path);
    if (lstatSync(path, { throwIfNoEntry: false })) {
      throw new Error(`refusing to create the planning worktree at ${path}: the path is occupied by something ` +
        'that is not a worktree this queue created; move it away and run kalfa auto --queue --resume');
    }
    // The token is saved before the worktree exists, so a crash can never leave
    // a worktree whose token the queue has forgotten.
    const token = `${state.queueId}-${randomUUID()}`;
    state.current!.planWorktree = { path, token };
    save();
    git.addWorktreeDetached(cwd, path, startPoint);
    writeFileSync(join(git.absoluteGitDir(path), OWNER_FILE), `${token}\n`, { flag: 'wx' });
  };
  /** Goals this queue moved out of pending, in the order it started them. */
  const startedGoals = (): Goal[] => queueStartedGoals(state);
  const existingBranch = (branch?: string): string | undefined =>
    branch && git.branchExists(cwd, branch) ? branch : undefined;
  const base = (goal: Goal): { sha: string; branch: string } => {
    const earlier = startedGoals().filter((other) => other.id !== goal.id && other.startedAt! <= goal.startedAt!);
    const branch = earlier.reverse().map((other) => existingBranch(other.finalBranch)).find(Boolean)
      ?? existingBranch(state.initialPlan?.finalBranch);
    return branch ? { sha: branch, branch } : { sha: state.baseSha, branch: state.baseBranch };
  };
  const chainSettings = (): Partial<AutopilotConfig> => {
    const settings: Partial<AutopilotConfig> = { ...opts.settings };
    if (state.maxCostUsd !== undefined) {
      const remaining = Math.max(0, state.maxCostUsd - state.costUsd);
      const limit = settings.max_cost_usd ?? config.autopilot.max_cost_usd ?? config.policy.max_chain_cost_usd ?? null;
      settings.max_cost_usd = limit === null ? remaining : Math.min(limit, remaining);
    }
    return settings;
  };
  const summary = (reason: QueueSummary['reason'], resumable: boolean, detail?: string): QueueSummary => ({
    queueId: state.queueId, reason, resumable, costUsd: state.costUsd,
    ...(state.finalBranch ? { finalBranch: state.finalBranch } : {}),
    ...(detail ? { detail } : {}),
  });
  const stopResumable = (reason: QueueStopReason, detail: string): QueueSummary => {
    state.lastStop = { reason, detail };
    save();
    emit('queue_stop', { queueId: state.queueId, reason, detail });
    write(`queue ${state.queueId} stopped (${reason}): ${detail}; continue it with kalfa auto --queue --resume\n`);
    return summary(reason, true, detail);
  };
  const finish = (reason: QueueEndReason): QueueSummary => {
    const final = queueFinalBranch(cwd, state);
    state.endReason = reason;
    state.finishedAt = new Date().toISOString();
    if (final) state.finalBranch = final;
    delete state.current;
    save();
    const counts = goalCounts(state);
    if (reason === 'no_pending') write('queue: no pending goals\n');
    write(`queue ${state.queueId} ended · ${reason} · ${counts.done} done, ${counts.failed} failed` +
      `${final ? ` · final branch ${final}` : ''}\n`);
    return summary(reason, false);
  };
  const reloadConfig = (): void => {
    try {
      config = loadConfig(cwd, opts.configPath).config;
    } catch (err) {
      write(`kalfa.yaml no longer loads: ${errorMessage(err)}; keeping the configuration the chain started with\n`);
    }
  };
  /** Records a chain's id on the queue as soon as the chain exists, so a resume can find it. */
  const watchChainStart = (record: (chainId: string) => void) => (event: JournalEvent): void => {
    if (event.type === 'auto_start' && typeof event.chainId === 'string') record(event.chainId);
  };

  // The hand-made plan in kalfa.plan.json, run as an ordinary chain before the goals.
  const settleInitialPlan = (result: Pick<AutoSummary, 'chainId' | 'reason' | 'costUsd' | 'finalBranch'>): QueueSummary | undefined => {
    state.costUsd += result.costUsd - (state.initialPlan?.costUsd ?? 0);
    state.initialPlan = {
      chainId: result.chainId, endReason: result.reason, costUsd: result.costUsd,
      ...(result.finalBranch ? { finalBranch: result.finalBranch } : {}),
    };
    save();
    if (result.reason === 'interrupted' || result.reason === 'provider_unavailable') {
      return stopResumable(result.reason, `the initial plan's chain ${result.chainId} ended ${result.reason}`);
    }
    return undefined;
  };
  const runInitial = async (resume: boolean): Promise<QueueSummary | undefined> => {
    if (resume) {
      const chain = readChains(cwd).find((candidate) => candidate.chainId === state.initialPlan!.chainId);
      if (chain?.endReason) return settleInitialPlan(chainSummary(cwd, chain));
    }
    write(`queue ${state.queueId} · ${resume ? 'resuming' : 'running'} the plan in ${PLAN_FILE} first\n`);
    const result = await runChain({
      cwd, config, ...withSignal, settings: chainSettings(),
      ...(resume ? { resume: true } : {}),
      onChainEvent: watchChainStart((chainId) => {
        if (state.initialPlan) return;
        state.initialPlan = { chainId, endReason: 'interrupted', costUsd: 0 };
        save();
      }),
    });
    return settleInitialPlan(result);
  };

  // One goal's chain, and what its end means for the goal and the queue.
  const settleGoal = (
    goal: Goal, result: Pick<AutoSummary, 'chainId' | 'reason' | 'costUsd' | 'finalBranch'>,
  ): QueueSummary | undefined => {
    const current = state.current!;
    const planCost = current.planCostUsd ?? 0;
    state.costUsd += result.costUsd - ((goal.costUsd ?? planCost) - planCost);
    goal.chainId = result.chainId;
    goal.costUsd = planCost + result.costUsd;
    goal.endReason = result.reason;
    if (result.finalBranch) goal.finalBranch = result.finalBranch;
    else delete goal.finalBranch;
    current.chainId = result.chainId;
    if (result.reason === 'interrupted') {
      // The chain itself is resumable; the goal stays running with it.
      save();
      return stopResumable('interrupted', `goal ${goal.id}'s chain ${result.chainId} was interrupted`);
    }
    goal.status = DONE_REASONS.has(result.reason) ? 'done' : 'failed';
    if (goal.status === 'failed') goal.reason = `chain ended ${result.reason}`;
    goal.finishedAt = new Date().toISOString();
    save();
    emit('queue_goal', { queueId: state.queueId, goalId: goal.id, phase: goal.status, chainId: result.chainId });
    write(`goal ${goal.id} ${goal.status} · chain ${result.chainId} ended ${result.reason}` +
      `${result.finalBranch ? ` · ${result.finalBranch}` : ''}\n`);
    removePlanWorktree(planWorktree(goal.id));
    if (result.reason === 'provider_unavailable') {
      return stopResumable('provider_unavailable', `goal ${goal.id}'s chain ${result.chainId} ended provider_unavailable`);
    }
    delete state.current;
    save();
    return undefined;
  };
  const runGoalChain = async (goal: Goal, resume: boolean): Promise<QueueSummary | undefined> => {
    const current = state.current!;
    const worktree = planWorktree(goal.id);
    const onChainEvent = watchChainStart((chainId) => {
      if (state.current?.chainId === chainId) return;
      state.current!.chainId = chainId;
      goal.chainId = chainId;
      save();
    });
    let result: AutoSummary;
    if (resume) {
      // `kalfa auto --resume` continues the newest unfinished chain; it must be this goal's.
      const next = readChains(cwd).find((chain) => !chain.endReason);
      if (next?.chainId !== current.chainId) {
        throw new Error(`goal ${goal.id} runs chain ${current.chainId}, but the chain a resume would continue is ` +
          `${next ? next.chainId : 'none'}`);
      }
      result = await runChain({ cwd, config, resume: true, ...withSignal, onChainEvent });
    } else {
      if (!ownsPlanWorktree(worktree) || !existsSync(join(worktree, PLAN_FILE))) {
        addPlanWorktree(worktree, current.planCommit!);
      }
      const chainOptions: AutopilotOptions = {
        cwd, config, planPath: join(worktree, PLAN_FILE),
        startPoint: { sha: current.planCommit!, baseBranch: base(goal).branch },
        settings: chainSettings(), ...withSignal, onChainEvent,
      };
      result = await runChain(chainOptions);
    }
    return settleGoal(goal, result);
  };
  const planAndRun = async (goal: Goal): Promise<QueueSummary | undefined> => {
    const current = state.current!;
    const worktree = planWorktree(goal.id);
    const from = base(goal);
    write(`queue ${state.queueId} · goal ${goal.id} · planning on ${from.branch}\n`);
    addPlanWorktree(worktree, from.sha);
    // The commit the plan must sit on directly; the planner is read-only.
    const baseCommit = git.headSha(worktree);
    const interrupted = (): QueueSummary => {
      removePlanWorktree(worktree);
      save();
      return stopResumable('interrupted', `planning goal ${goal.id} was interrupted`);
    };
    let outcome: Awaited<ReturnType<typeof planGoal>>;
    try {
      outcome = await plan({ goal, cwd: worktree, config, ...withSignal });
    } catch (err) {
      if (signal?.aborted) return interrupted();
      throw err;
    }
    state.costUsd += outcome.costUsd;
    current.planCostUsd = (current.planCostUsd ?? 0) + outcome.costUsd;
    goal.costUsd = current.planCostUsd;
    // An abort mid-planning leaves the goal in planning, so a resume plans it again.
    if (signal?.aborted) return interrupted();

    if (outcome.kind === 'unavailable' && outcome.fatal) {
      goal.status = 'pending';
      delete goal.startedAt;
      removePlanWorktree(worktree);
      delete state.current;
      save();
      emit('queue_goal', { queueId: state.queueId, goalId: goal.id, phase: 'pending' });
      return stopResumable('provider_unavailable', outcome.reason);
    }
    let refused: string | undefined;
    const plannedOnCommit = outcome.kind === 'planned' ? git.headSha(worktree) : baseCommit;
    const plannedOnBranch = outcome.kind === 'planned' ? git.currentBranch(worktree) : 'HEAD';
    if (plannedOnCommit !== baseCommit) {
      // A commit the planner made would land under the plan commit and break
      // the stack: the goal's chain must start from its base plus the plan only.
      refused = `the planner moved HEAD of the planning worktree from ${baseCommit} to ${plannedOnCommit}; ` +
        'the plan was not committed';
    } else if (plannedOnBranch !== 'HEAD') {
      // HEAD must still be detached: committing on a branch the planner checked
      // out would advance that branch, which may be the user's.
      refused = `the planner checked out ${plannedOnBranch} in the planning worktree instead of leaving HEAD ` +
        `detached at ${baseCommit}; the plan was not committed`;
    } else if (outcome.kind === 'planned') {
      // The planner worked in this tree, so either path may now be a link that
      // leads elsewhere, even into the user's checkout. writeAtomic refuses a
      // link (or a hard-linked file) on the path and otherwise writes a new
      // sibling file and renames it into place, so nothing is written through.
      try {
        writeAtomic(worktree, join(worktree, PLAN_FILE), `${JSON.stringify(outcome.plan, null, 2)}\n`);
        writeAtomic(worktree, join(worktree, QUEUE_FILE),
          `${JSON.stringify(QueueSchema.parse({ version: 1, goals: state.goals }), null, 2)}\n`);
      } catch (err) {
        refused = `could not write the plan into the planning worktree: ${errorMessage(err)}`;
      }
    }
    if (outcome.kind !== 'planned' || refused !== undefined) {
      const reason = refused ?? (outcome as { reason: string }).reason;
      goal.status = 'failed';
      goal.reason = reason;
      goal.finishedAt = new Date().toISOString();
      removePlanWorktree(worktree);
      delete state.current;
      save();
      emit('queue_goal', { queueId: state.queueId, goalId: goal.id, phase: 'failed', reason });
      write(`goal ${goal.id} failed: ${reason}\n`);
      return undefined;
    }

    current.planCommit = git.commitFiles(worktree, [PLAN_FILE, QUEUE_FILE], `kalfa: plan goal ${goal.id}`);
    current.phase = 'running';
    save();
    emit('queue_goal', { queueId: state.queueId, goalId: goal.id, phase: 'running', planCommit: current.planCommit });
    return runGoalChain(goal, false);
  };
  /** Continues the goal a previous invocation left in `current`. */
  const continueCurrent = async (): Promise<QueueSummary | undefined> => {
    const current = state.current!;
    const goal = state.goals.find((candidate) => candidate.id === current.goalId);
    if (!goal) throw new Error(`queue ${state.queueId} has no goal ${current.goalId}`);
    if (current.phase === 'planning') {
      reloadConfig();
      return planAndRun(goal);
    }
    if (goal.status !== 'running') {
      // Already settled (a chain that ended provider_unavailable); move on.
      removePlanWorktree(planWorktree(goal.id));
      delete state.current;
      save();
      return undefined;
    }
    const chain = readChains(cwd).find((candidate) => current.chainId
      ? candidate.chainId === current.chainId : candidate.baseCommit === current.planCommit);
    if (chain?.endReason) {
      current.chainId = chain.chainId;
      return settleGoal(goal, chainSummary(cwd, chain));
    }
    if (chain && current.chainId !== chain.chainId) {
      // Found by plan commit: a resumed chain emits no auto_start, so save the id
      // now, or chain-end gc (which reads the state from disk) would not see it.
      current.chainId = chain.chainId;
      goal.chainId = chain.chainId;
      save();
    }
    return runGoalChain(goal, chain !== undefined);
  };

  /**
   * Once per invocation, when the queue ends or stops resumably: the report,
   * `queue_end` in the journal, then `notify.command` with event `queue_end`.
   */
  let concluded = false;
  const conclude = async (reason: QueueSummary['reason']): Promise<void> => {
    if (concluded) return;
    concluded = true;
    const reportPath = writeQueueReport(cwd, state);
    const finalBranch = state.finalBranch ?? queueFinalBranch(cwd, state);
    const counts = goalCounts(state);
    emit('queue_end', { queueId: state.queueId, reason, ...counts, costUsd: state.costUsd, finalBranch });
    const warning = await notify(config.notify, {
      event: 'queue_end', runId: state.queueId, queueId: state.queueId, reason, ...counts,
      costUsd: state.costUsd, reportPath,
      ...(finalBranch ? { finalBranch, branch: finalBranch } : {}),
      paths: {
        tasks: finalBranch ? `${finalBranch}:TASKS.md` : 'TASKS.md',
        blocked: finalBranch ? `${finalBranch}:BLOCKED.md` : 'BLOCKED.md',
        adrs: finalBranch ? `${finalBranch}:docs/adr/README.md` : 'docs/adr/README.md',
        journal: repoRelative(cwd, journal!.path),
      },
    }, cwd);
    if (warning) write(`kalfa: ${warning}\n`);
    // isolation.gc.auto: once the queue has really ended (not a resumable stop),
    // collect as `kalfa gc --yes` would. Its runs and planning worktrees are no
    // longer protected now. A failure is a warning only, as at chain end.
    if (state.endReason && config.isolation.gc?.auto) {
      try {
        const collect = opts.collectGarbage ?? collectGarbage;
        const totals = collect(cwd, config, gcDefaults(config.isolation.gc));
        write(`gc: removed ${totals.worktrees} worktrees, freed ${formatBytes(totals.freedBytes)}\n`);
      } catch (err) {
        write(`kalfa: warning: gc failed: ${errorMessage(err)}\n`);
      }
    }
    write(`Queue report: ${reportPath}\n`);
  };

  const drive = async (): Promise<QueueSummary> => {
    // A resumed queue whose initial chain never started still runs it before any goal.
    if (opts.resume && !state.initialPlan && startedGoals().length === 0) runInitialPlan = hasUnrunPlan(cwd);
    if (runInitialPlan) {
      const stopped = await runInitial(false);
      if (stopped) return stopped;
    } else if (opts.resume && state.initialPlan?.endReason === 'interrupted') {
      const stopped = await runInitial(true);
      if (stopped) return stopped;
    }
    for (;;) {
      if (signal?.aborted) return stopResumable('interrupted', 'interrupted before the next goal');
      if (state.current) {
        const stopped = await continueCurrent();
        if (stopped) return stopped;
        continue;
      }
      const goal = state.goals.find((candidate) => candidate.status === 'pending');
      if (!goal) return finish('no_pending');
      if (state.maxGoals !== undefined && startedGoals().length >= state.maxGoals) return finish('max_goals');
      if (state.maxCostUsd !== undefined && state.costUsd >= state.maxCostUsd) return finish('cost');
      reloadConfig();
      goal.status = 'running';
      goal.startedAt = new Date().toISOString();
      state.current = { goalId: goal.id, phase: 'planning' };
      save();
      emit('queue_goal', { queueId: state.queueId, goalId: goal.id, phase: 'planning' });
      const stopped = await planAndRun(goal);
      if (stopped) return stopped;
    }
  };

  let result: QueueSummary;
  try {
    result = await drive();
  } catch (err) {
    // Whatever refused or broke mid-goal, the queue stays resumable from where it was.
    if (!state.endReason) {
      state.lastStop = { reason: 'interrupted', detail: errorMessage(err) };
      save();
    }
    try {
      await conclude(state.endReason ?? 'interrupted');
    } catch (reportErr) {
      write(`kalfa: could not report the queue's stop: ${errorMessage(reportErr)}\n`);
    }
    throw err;
  }
  await conclude(result.reason);
  return result;
}
