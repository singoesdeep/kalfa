import { existsSync, rmdirSync } from 'node:fs';
import { dirname, join, relative } from 'node:path';
import type { KalfaConfig } from '../config/schema.js';
import {
  checkLanePath,
  cutLane,
  discardLane,
  interruptedBranchFor,
  laneBranch,
  newLaneHost,
  parkTaskWork,
  renumberAdrs,
  restoreBookkeeping,
  rewriteAdrReferences,
  restoreTree,
  runShare,
  type LaneHost,
  type LaneState,
} from './lanes.js';
import type { Plan, Task } from '../plan/schema.js';
import { topoOrder } from '../plan/schema.js';
import { loadRevision, replanAfterBlock, replanAgent } from '../plan/replan.js';
import { AgentInvoker } from '../agents/provider.js';
import { ProviderPaused, ProviderWait, type ProviderClock, type ProviderEvent } from './provider-wait.js';
import {
  blockingFailures,
  gatesForTask,
  runGate,
  runGates,
  type GateObserver,
  type GateSinks,
} from '../gates/gates.js';
import { protectedAmong, protectedPathsCallout } from '../gates/protected.js';
import { formatFindings, reviewTask } from '../review/review.js';
import { formatDiscarded } from '../review/claims.js';
import { detectNonConvergence, type NonConvergence } from '../review/convergence.js';
import {
  AUTONOMY_CONTRACT,
  retryPrompt,
  taskPrompt,
  type PriorAttempt,
} from '../prompts/contract.js';
import { Journal } from '../journal/journal.js';
import { StateStore } from '../state/store.js';
import { Redactor } from '../state/redact.js';
import { ancestorCost } from '../state/chain.js';
import { ArtifactStore, safe } from '../state/artifacts.js';
import { writeBoard } from '../board/board.js';
import { adrInstructions, nextAdrNumber, readAdrs, refreshAdrIndex, type AdrRenumbering } from '../adr/adr.js';
import * as git from '../git/git.js';
import { checkedTreePath } from '../git/tree-path.js';
import type {
  AgentRun,
  AttemptRecord,
  Feedback,
  GateResult,
  Phase,
  ReplanChange,
  ReviewFinding,
  ReviewResult,
  TaskRecord,
  TaskStatus,
  ToolEvent,
} from '../types.js';
import { costQualityOf, type CostQuality } from '../types.js';

export interface RunnerOptions {
  /**
   * The user's checkout. Kalfa's own state — `.kalfa/` — lives here, through
   * the store, journal and artifacts handed in below; the Runner itself only
   * uses it to say where those paths are relative to.
   */
  cwd: string;
  /**
   * Where the work happens: every git command, gate, agent, TASKS.md,
   * BLOCKED.md and docs/adr. Defaults to `cwd` (isolation mode `none`). With
   * worktree isolation it is the run's worktree, already on the run branch.
   */
  workDir?: string;
  /**
   * Commands to run once in `workDir` before the first task, e.g. `npm ci`.
   * A failure throws SetupError before any agent is spent.
   */
  setup?: string[];
  /** Per-command ceiling for `setup`. */
  setupTimeoutMs?: number;
  config: KalfaConfig;
  plan: Plan;
  planPath: string;
  runId: string;
  store: StateStore;
  journal: Journal;
  signal?: AbortSignal;
  /**
   * Where per-attempt evidence is written. Omitted — as tests do — the runner
   * still runs and simply cites nothing.
   */
  artifacts?: ArtifactStore;
  /** Progress reporting. The CLI renders these; tests ignore them. */
  onEvent?: (event: RunnerEvent) => void;
  /** Injection seam for tests. Defaults to the real subprocess invoker. */
  makeInvoker?: (role: 'builder' | 'reviewer') => AgentInvoker;
  /** Clock used only for provider retry deadlines and sleeps. */
  providerClock?: ProviderClock;
  /**
   * Injection seam for the replanner (src/plan/replan.ts). Defaults to a
   * read-only planner subprocess - unless `makeInvoker` is injected, in which
   * case there is no planner without this too. A stubbed run must never fall
   * through to a real CLI.
   */
  makePlanner?: () => AgentInvoker;
}

/**
 * Everything a live observer is entitled to know.
 *
 * These are emitted as they happen, not summarised at the end, and each one
 * that names a process names the command too. The same stream reaches the
 * terminal, `.kalfa/journal.jsonl`, and through it `kalfa status --watch`.
 */
export type RunnerEvent =
  | ProviderEvent
  | { type: 'run_start'; total: number; branch?: string; runDir?: string; workDir?: string; parallel?: number }
  /**
   * One `isolation.setup` command, before it runs (no `ok`) and after. With a
   * `taskId`, in that task's own worktree (parallel lanes).
   */
  | {
      type: 'setup';
      taskId?: string;
      command: string;
      index: number;
      total: number;
      ok?: boolean;
      exitCode?: number;
      durationMs?: number;
      stdoutPath?: string;
    }
  | { type: 'task_start'; task: Task; index: number; total: number }
  | { type: 'attempt_start'; taskId: string; attempt: number; max: number; artifactsDir?: string }
  /** The active stage of the current attempt. */
  | { type: 'phase'; taskId: string; attempt: number; phase: Phase; detail?: string }
  /** A child process was spawned: which, as what, with what pid. */
  | {
      type: 'command_start';
      taskId: string;
      attempt: number;
      phase: Phase;
      name: string;
      command: string;
      pid?: number;
      stdoutPath?: string;
      stderrPath?: string;
    }
  | {
      type: 'command_end';
      taskId: string;
      attempt: number;
      phase: Phase;
      name: string;
      exitCode?: number;
      ok: boolean;
      durationMs: number;
      stdoutPath?: string;
      stderrPath?: string;
    }
  /** One tool call the builder made, when its CLI reports them. */
  | { type: 'tool_event'; taskId: string; attempt: number; tool: ToolEvent }
  /** Live subprocess output, only emitted under --verbose. */
  | {
      type: 'output';
      taskId: string;
      attempt: number;
      phase: Phase;
      name: string;
      stream: 'stdout' | 'stderr';
      chunk: string;
    }
  | {
      type: 'agent_done';
      taskId: string;
      attempt: number;
      ok: boolean;
      costUsd: number;
      durationMs: number;
      toolCalls: number;
      toolEventsSupported: boolean;
      stdoutPath?: string;
      error?: string;
    }
  | { type: 'gates_done'; taskId: string; attempt: number; results: GateResult[] }
  | {
      type: 'review_done';
      taskId: string;
      attempt: number;
      findings: number;
      blocking: number;
      error?: string;
      findingsPath?: string;
      rawPath?: string;
      details?: ReviewFinding[];
    }
  | { type: 'second_opinion'; taskId: string; attempt: number }
  /** Something went wrong that the attempt survived — see AgentRun.note. */
  | { type: 'agent_note'; taskId: string; attempt: number; name: string; note: string }
  /** Findings git refuted, so they never reached the blocking decision. */
  | {
      type: 'claims_discarded';
      taskId: string;
      attempt: number;
      second: boolean;
      findings: ReviewFinding[];
    }
  | { type: 'protected_touched'; taskId: string; files: string[] }
  | { type: 'worker_committed'; taskId: string }
  /** Why the next attempt is happening, and where the evidence for it is. */
  | {
      type: 'retrying';
      taskId: string;
      attempt: number;
      reason: string;
      causedBy?: string;
      artifactsDir?: string;
      evidence?: string[];
    }
  | {
      type: 'task_done';
      taskId: string;
      status: TaskStatus;
      commit?: string;
      reason?: string;
      artifactsDir?: string;
    }
  /**
   * Parallel lanes: a passed task's commit reached the run branch. `over`
   * names the tasks that landed while it worked — non-empty means it was
   * rebased onto them and its gates ran again on the result.
   */
  | { type: 'landed'; taskId: string; attempt: number; commit: string; over: string[]; gatesRerun: boolean }
  /**
   * Parallel lanes: a passed task did not land. `conflict`: its commit did not
   * rebase onto work that landed meanwhile. `reverted`: it landed, its gates
   * failed on the combined tree, and it was reverted. Either way, a failed
   * attempt — retried from the new tip while attempts remain.
   */
  | {
      type: 'landing_failed';
      taskId: string;
      attempt: number;
      kind: 'conflict' | 'reverted';
      with: string[];
      files?: string[];
      revert?: string;
    }
  /** Resume: a task an interrupted run left in flight is restarted from the tip. */
  | { type: 'task_restarted'; taskId: string; parkedBranch?: string }
  /** The planner revised the remaining plan after a block; the order changed. */
  | {
      type: 'plan_revised';
      after: string;
      revision: number;
      total: number;
      summary?: string;
      changes: ReplanChange[];
      warnings: string[];
    }
  /** The planner was consulted and produced nothing usable; dependents are skipped. */
  | { type: 'replan_failed'; after: string; error: string }
  /** An ancestor named by `parentRunId` whose state cannot be read; it counts as $0 toward the chain cap. */
  | { type: 'chain_ancestor_missing'; runId: string }
  | { type: 'run_end'; counts: Record<TaskStatus, number>; costUsd: number };

/**
 * Everything one task carries through its attempts.
 *
 * Kept off the Runner itself so two tasks can be in flight at once without
 * reading each other's feedback, evidence or cost stop. On the one-at-a-time
 * path there is exactly one of these at a time and `dir` is the run's work dir.
 */
export interface TaskContext {
  /** Where this task's builder, gates, reviewer and diff run. */
  dir: string;
  /** Baseline for parking unfinished serial work on a provider stop. */
  attemptHead?: string;
  /** Carried out of the attempt loop so a blocked task can explain itself. */
  lastFeedback: Feedback[];
  lastReport: string;
  lastGateResults: GateResult[];
  lastStashRef: string | undefined;
  /** The final attempt's artifact directory, cited by the block report. */
  lastArtifactsDir: string | undefined;
  lastEvidence: string[];
  /** The attempt before the current one, so a retry can cite what caused it. */
  previousEvidence: string[];
  /** Sinks handed to the running gate, so its start event can name their paths. */
  gateSinks: Map<string, GateSinks>;
  /**
   * Set when a cost ceiling stopped this task mid-way. A `run` ceiling also
   * stops the run once the task has been blocked; a `task` ceiling stops only
   * that task.
   */
  costStop: { scope: 'run' | 'task'; reason: string } | undefined;
  /** What the block reported, handed to the planner if it replans. */
  blockDetail: string | undefined;
  /**
   * The blocking findings of each attempt the reviewer blocked, in order. When
   * every attempt ended there with nothing repeated, the block says the review
   * did not converge rather than that the work failed.
   */
  reviewRounds: ReviewFinding[][];
  /** Set by the block when the review did not converge. */
  nonConvergence?: NonConvergence | undefined;
  /** Parallel lanes only: the task's own worktree and landing state. */
  lane?: LaneState;
}

export function newTaskContext(dir: string): TaskContext {
  return {
    dir,
    lastFeedback: [],
    lastReport: '',
    lastGateResults: [],
    lastStashRef: undefined,
    lastArtifactsDir: undefined,
    lastEvidence: [],
    previousEvidence: [],
    gateSinks: new Map(),
    costStop: undefined,
    blockDetail: undefined,
    reviewRounds: [],
  };
}

/** Which limit set an invocation's budget; `share` is a parallel lane's slice of the run's. */
type Binding = 'run' | 'chain' | 'task' | 'share';

export interface RunSummary {
  counts: Record<TaskStatus, number>;
  costUsd: number;
  branch?: string;
  baseCommit?: string;
  stoppedEarly?: string;
}

/** A setup command failed; nothing was spent on agents. */
export class SetupError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'SetupError';
  }
}

/**
 * The unattended loop.
 *
 *   for each task in topological order:
 *     for attempt in 1..max_attempts:
 *       builder writes  ->  gates run  ->  reviewer reads the diff
 *       all green? commit and move on
 *       otherwise feed the failure back verbatim and try again
 *     attempts exhausted -> stash the work, log it, keep going
 *
 * Every branch of this loop ends in "keep going". Stopping the run is
 * reserved for conditions where continuing would be destructive or pointless:
 * a dependency that never landed, a cost ceiling, repeated blocks.
 */
export class Runner {
  private readonly providerWait: ProviderWait;
  private readonly builder: AgentInvoker;
  private readonly reviewer?: AgentInvoker;
  /**
   * The plan being executed. Starts as `opts.plan`; replaced by a replan, or
   * on resume by the revision the run's state says is active.
   */
  private plan: Plan;

  /** See RunnerOptions.workDir. Every git, gate, agent and report call uses this. */
  private readonly workDir: string;

  /**
   * Set while tasks run in parallel lanes (src/runner/parallel.ts); undefined
   * on the one-at-a-time path, which never touches it.
   */
  private lanes: LaneHost | undefined;
  /**
   * What this run's ancestors spent, read once when the run starts: they
   * are earlier runs, and their state does not move under this one. Counted
   * against `policy.max_chain_cost_usd` together with this run's own spend.
   */
  private ancestorsUsd = 0;

  constructor(private readonly opts: RunnerOptions) {
    this.plan = opts.plan;
    this.workDir = opts.workDir ?? opts.cwd;
    this.providerWait = new ProviderWait(opts.config.policy.provider_wait_minutes, (event) => {
      const { type, ...fields } = event;
      opts.journal.event(type, fields);
      this.emit(event);
    }, new Redactor(opts.config.observability.redact_patterns), opts.providerClock, opts.signal);
    const make =
      opts.makeInvoker ??
      ((role: 'builder' | 'reviewer') => {
        const agent = role === 'builder' ? opts.config.agents.builder : opts.config.agents.reviewer;
        if (!agent) throw new Error(`agent "${role}" is not configured`);
        return new AgentInvoker(agent, opts.config.pricing);
      });

    this.builder = make('builder');
    if (opts.config.policy.review && opts.config.agents.reviewer) this.reviewer = make('reviewer');
  }

  private emit(event: RunnerEvent): void {
    this.opts.onEvent?.(event);
  }

  private providerInvoker(agent: AgentInvoker, taskId: string) {
    return this.providerWait.wrap(agent, taskId, (run) => {
      this.noteCost(costQualityOf(run));
      this.opts.store.addTaskCost(taskId, run.costUsd);
      const grants = this.lanes?.grants;
      const grant = grants?.get(taskId);
      if (grant !== undefined) grants?.set(taskId, Math.max(0, grant - run.costUsd));
    });
  }

  /**
   * Announce the active stage.
   *
   * Emitted and journalled together on purpose: a phase that reached the
   * terminal but not the event log would be invisible to `status --watch`, and
   * one that reached only the log would leave a live terminal silent. They are
   * the same fact and there is no reason for them to diverge.
   */
  private phase(taskId: string, attempt: number, phase: Phase, detail?: string): void {
    this.emit({ type: 'phase', taskId, attempt, phase, ...(detail ? { detail } : {}) });
    this.opts.journal.event('phase', { taskId, attempt, phase, detail });
  }

  private commandStart(event: Extract<RunnerEvent, { type: 'command_start' }>): void {
    this.emit(event);
    const { type: _type, ...fields } = event;
    this.opts.journal.event('command_started', fields);
  }

  private commandEnd(event: Extract<RunnerEvent, { type: 'command_end' }>): void {
    this.emit(event);
    const { type: _type, ...fields } = event;
    this.opts.journal.event('command_finished', fields);
  }

  /** Repo-relative artifact directory for an attempt, or undefined if disabled. */
  private artifactsDir(taskId: string, attempt: number): string | undefined {
    const store = this.opts.artifacts;
    return store ? store.rel(store.attemptDir(taskId, attempt)) : undefined;
  }

  /**
   * Watch the gates: the command before it runs, both streams as they arrive,
   * the exit code and where the full output landed.
   *
   * "gate project-check FAIL" with the output summarised into the terminal and
   * the rest in a JSON blob was the shape of the problem. A named command and
   * two file paths make the same line actionable.
   */
  private gateObserver(ctx: TaskContext, taskId: string, attempt: number, folder = 'gates'): GateObserver {
    const artifacts = this.opts.artifacts;
    const started = new Map<string, number>();

    return {
      onStart: (gate) => {
        started.set(gate.name, Date.now());
        const sinks = ctx.gateSinks.get(gate.name);
        this.commandStart({
          type: 'command_start',
          taskId,
          attempt,
          phase: 'gate',
          name: gate.name,
          command: gate.run,
          ...(sinks ? { stdoutPath: sinks.stdout.path, stderrPath: sinks.stderr.path } : {}),
        });
      },
      onOutput: (gate, stream, chunk) => {
        this.emit({
          type: 'output',
          taskId,
          attempt,
          phase: 'gate',
          name: gate.name,
          stream,
          chunk,
        });
      },
      sinks: (gate) => {
        if (!artifacts) return undefined;
        const sinks = {
          stdout: artifacts.sink(taskId, attempt, `${folder}/${gate.name}.stdout.log`),
          stderr: artifacts.sink(taskId, attempt, `${folder}/${gate.name}.stderr.log`),
        };
        ctx.gateSinks.set(gate.name, sinks);
        return sinks;
      },
      onFinish: (result) => {
        this.commandEnd({
          type: 'command_end',
          taskId,
          attempt,
          phase: 'gate',
          name: result.name,
          exitCode: result.exitCode,
          ok: result.ok,
          durationMs: Date.now() - (started.get(result.name) ?? Date.now()),
          ...(result.stdoutPath ? { stdoutPath: result.stdoutPath } : {}),
          ...(result.stderrPath ? { stderrPath: result.stderrPath } : {}),
        });
      },
    };
  }

  /**
   * What this attempt concluded and what happens next, beside the evidence.
   *
   * The missing link in a retry chain: the log said `retry 2/3` and a
   * shortened cause, and nothing on disk connected that decision to the gate
   * output or the review that produced it. `decision.json` lists both, in the
   * attempt directory the retry line cites.
   */
  private recordDecision(
    taskId: string,
    attempt: number,
    decision: {
      outcome: AttemptRecord['outcome'];
      next: 'retry' | 'block' | 'commit';
      reason?: string;
      blocking?: ReviewFinding[];
      gates?: unknown[];
      evidence: string[];
      /** Set at landing when the lane's decision records were renumbered: old file -> new file. */
      adrsRenumbered?: AdrRenumbering[];
    },
  ): void {
    this.opts.artifacts?.writeJson(taskId, attempt, 'decision.json', {
      taskId,
      attempt,
      at: new Date().toISOString(),
      ...decision,
      // Deduplicated: a gate that both streams to disk and appears in the
      // evidence list would otherwise be cited twice.
      evidence: [...new Set(decision.evidence)],
    });
  }

  /**
   * Run the reviewer, keeping its complete response on disk.
   *
   * The run log can show one line per finding and BLOCKED.md a paragraph;
   * neither is the reviewer's actual answer. Both artifacts here have earned
   * their place from real runs: `review.findings.json` because a shortened
   * blocker is unfalsifiable, and `review.raw.txt` because the one case where
   * the summary is worthless — "reviewer returned unparseable output" — is
   * exactly the case where you need to see what it really said.
   */
  private async invokeReview(opts: {
    ctx: TaskContext;
    task: Task;
    attempt: number;
    gateCommands: string[];
    callout?: string | undefined;
    evidence: string[];
    /** What the diff actually touches, for checking findings against. */
    changedFiles: string[];
    second?: boolean;
    /** What this review may spend; undefined when no ceiling is set. */
    maxBudgetUsd?: number;
    spentUsd: number;
  }): Promise<ReviewResult> {
    const { task, attempt, gateCommands, callout, evidence, changedFiles } = opts;
    const second = opts.second ?? false;
    const reviewer = this.reviewer!;
    const prefix = second ? 'review.second' : 'review';
    const started = Date.now();

    /**
     * The reviewer's streams, persisted as they arrive — the same treatment
     * the builder already got.
     *
     * The asymmetry was not harmless. When a reviewer hung, its artifact
     * directory held the request and nothing else, so "is it working or is it
     * stuck?" had no answer anywhere in the repository. Diagnosing one meant
     * reading the vendor's own session logs, outside Kalfa entirely.
     */
    const stdout = this.opts.artifacts?.sink(task.id, attempt, `${prefix}.stdout.log`);
    const stderr = this.opts.artifacts?.sink(task.id, attempt, `${prefix}.stderr.log`);

    const reviewerSystemPrompt = this.reviewerSystemPrompt();
    const result = await reviewTask({
      reviewer: this.providerInvoker(reviewer, task.id),
      task,
      cwd: opts.ctx.dir,
      gateCommands,
      policy: this.opts.config.policy,
      ...(reviewerSystemPrompt ? { systemPrompt: reviewerSystemPrompt } : {}),
      ...(opts.maxBudgetUsd !== undefined ? { maxBudgetUsd: opts.maxBudgetUsd } : {}),
      ...(this.opts.signal ? { signal: this.opts.signal } : {}),
      ...(callout ? { protectedCallout: callout } : {}),
      ...(this.opts.config.policy.verify_review_claims ? { changedFiles } : {}),
      upcoming: this.remainingAfter(task),
      ...(this.opts.artifacts
        ? {
            capture: (kind, content): string => {
              const name =
                kind === 'raw'
                  ? `${prefix}.raw.txt`
                  : kind === 'findings'
                    ? `${prefix}.findings.json`
                    : `${prefix}.request.json`;
              const ref = this.opts.artifacts!.write(task.id, attempt, name, content);
              evidence.push(ref.path);
              return ref.path;
            },
          }
        : {}),
      observe: {
        onSpawn: ({ commandLine, pid }) => {
          this.commandStart({
            type: 'command_start',
            taskId: task.id,
            attempt,
            phase: second ? 'second_opinion' : 'review',
            name: reviewer.label,
            command: commandLine,
            ...(pid !== undefined ? { pid } : {}),
            ...(stdout ? { stdoutPath: stdout.path } : {}),
            ...(stderr ? { stderrPath: stderr.path } : {}),
          });
        },
        onOutput: (stream, chunk) => {
          (stream === 'stdout' ? stdout : stderr)?.write(chunk);
        },
      },
    }).catch((error: unknown) => {
      stdout?.close();
      stderr?.close();
      if (error instanceof ProviderPaused) this.opts.store.addTaskCost(task.id, opts.spentUsd);
      throw error;
    });

    // Sinks create their file on first write, as the builder's do, so a
    // silent reviewer still leaves none — but a stuck one now leaves whatever
    // it managed to say.
    for (const ref of [stdout?.close(), stderr?.close()]) {
      if (ref) evidence.push(ref.path);
    }

    this.commandEnd({
      type: 'command_end',
      taskId: task.id,
      attempt,
      phase: second ? 'second_opinion' : 'review',
      name: reviewer.label,
      ok: !result.error,
      durationMs: Date.now() - started,
      ...(stdout ? { stdoutPath: stdout.path } : {}),
      ...(stderr ? { stderrPath: stderr.path } : {}),
    });

    // A review that only arrived because Kalfa went and took it must say so.
    if (result.note) {
      this.emit({ type: 'agent_note', taskId: task.id, attempt, name: reviewer.label, note: result.note });
      this.opts.journal.event('agent_note', {
        taskId: task.id,
        attempt,
        phase: (second ? 'second_opinion' : 'review') satisfies Phase,
        name: reviewer.label,
        note: result.note,
      });
    }

    // Announced whatever the task goes on to do. The case that most needs
    // saying is the quiet one: a task that passes because the only blocker
    // against it was a claim about a file the diff never touched.
    if (result.discarded.length > 0) {
      this.emit({
        type: 'claims_discarded',
        taskId: task.id,
        attempt,
        second,
        findings: result.discarded,
      });
      this.opts.journal.event('review_claims_discarded', {
        taskId: task.id,
        attempt,
        phase: (second ? 'second_opinion' : 'review') satisfies Phase,
        findings: result.discarded,
      });
      const record = this.opts.store.task(task.id);
      this.opts.store.setStatus(task.id, record.status, {
        discardedFindings: [...(record.discardedFindings ?? []), ...formatDiscarded(result.discarded)],
      });
      this.refreshBoard();
    }
    return result;
  }

  /**
   * The diff as the reviewer will see it, kept beside the finding it produces.
   *
   * A blocking finding is a claim about a diff, and the diff is the first
   * thing that stops existing: blocked work gets stashed, passed work gets
   * committed and amended. Adjudicating "the reviewer said the test file was
   * modified" in the morning means having the diff it was actually looking at.
   */
  private captureDiff(ctx: TaskContext, taskId: string, attempt: number, evidence: string[]): void {
    if (!this.opts.artifacts) return;
    try {
      const diff = this.opts.artifacts.write(taskId, attempt, 'diff.patch', git.pendingDiff(ctx.dir));
      const stat = this.opts.artifacts.write(
        taskId,
        attempt,
        'diff.stat.txt',
        `${git.pendingDiffStat(ctx.dir)}\n`,
      );
      evidence.push(diff.path, stat.path);
    } catch (err) {
      // Evidence is worth a lot and not worth the run. A repository state git
      // cannot diff is a problem the gates and the reviewer will find anyway.
      this.opts.journal.event('artifact_failed', {
        taskId,
        attempt,
        artifact: 'diff',
        error: (err as Error).message,
      });
    }
  }

  /**
   * Run the builder with everything it does written down as it happens.
   *
   * The builder is the longest and least visible part of a task — a single
   * subprocess that can run for half an hour. Three things come out of it here
   * that did not before: the command line and pid the moment it exists, its
   * streams persisted while they arrive rather than after it exits, and its
   * tool calls as individual events. The middle one is what survives a crash.
   */
  private async invokeBuilder(
    ctx: TaskContext,
    taskId: string,
    attempt: number,
    prompt: string,
    evidence: string[],
    /** What this invocation may spend; undefined when no ceiling is set. */
    maxBudgetUsd?: number,
  ): Promise<
    AgentRun & { toolCalls: number; toolEventsPath?: string; stdoutPath?: string; stderrPath?: string }
  > {
    const artifacts = this.opts.artifacts;
    const stdout = artifacts?.sink(taskId, attempt, 'builder.stdout.log');
    const stderr = artifacts?.sink(taskId, attempt, 'builder.stderr.log');
    const tools = artifacts?.sink(taskId, attempt, 'builder.tools.jsonl');
    const started = Date.now();
    let toolCalls = 0;

    try {
      const run = await this.providerInvoker(this.builder, taskId).invoke(prompt, {
        cwd: ctx.dir,
        systemPrompt: this.systemPrompt('builder'),
        // Mechanical, not a request: these hold even under bypassPermissions.
        denyCommands: this.opts.config.policy.deny_commands,
        ...(maxBudgetUsd !== undefined ? { maxBudgetUsd } : {}),
        ...(this.opts.signal ? { signal: this.opts.signal } : {}),
        onSpawn: ({ commandLine, pid }) => {
          this.commandStart({
            type: 'command_start',
            taskId,
            attempt,
            phase: 'builder',
            name: this.builder.label,
            command: commandLine,
            ...(pid !== undefined ? { pid } : {}),
            ...(stdout ? { stdoutPath: stdout.path } : {}),
            ...(stderr ? { stderrPath: stderr.path } : {}),
          });
        },
        onOutput: (stream, chunk) => {
          (stream === 'stdout' ? stdout : stderr)?.write(chunk);
          // The builder's stdout is a JSONL transcript, not something a human
          // reads; --verbose surfaces its tool calls instead, and only stderr
          // is worth echoing raw.
          if (stream === 'stderr') {
            this.emit({
              type: 'output',
              taskId,
              attempt,
              phase: 'builder',
              name: this.builder.label,
              stream,
              chunk,
            });
          }
        },
        onToolEvent: (tool) => {
          toolCalls += 1;
          tools?.write(`${JSON.stringify({ ...tool, taskId, attempt })}\n`);
          this.emit({ type: 'tool_event', taskId, attempt, tool });
        },
      });

      this.commandEnd({
        type: 'command_end',
        taskId,
        attempt,
        phase: 'builder',
        name: this.builder.label,
        ok: run.ok,
        durationMs: Date.now() - started,
        ...(stdout ? { stdoutPath: stdout.path } : {}),
        ...(stderr ? { stderrPath: stderr.path } : {}),
      });

      for (const ref of [stdout?.close(), stderr?.close(), toolCalls > 0 ? tools?.close() : undefined]) {
        if (ref) evidence.push(ref.path);
      }

      return {
        ...run,
        toolCalls,
        ...(tools && toolCalls > 0 ? { toolEventsPath: tools.path } : {}),
        ...(stdout ? { stdoutPath: stdout.path } : {}),
        ...(stderr ? { stderrPath: stderr.path } : {}),
      };
    } catch (err) {
      // A builder that could not be spawned at all still leaves a trace, and
      // the run continues to treat it as a failed attempt rather than dying.
      stdout?.close();
      stderr?.close();
      tools?.close();
      const message = (err as Error).message;
      this.commandEnd({
        type: 'command_end',
        taskId,
        attempt,
        phase: 'builder',
        name: this.builder.label,
        ok: false,
        durationMs: Date.now() - started,
      });
      if (err instanceof ProviderPaused) throw err;
      return {
        text: '',
        ok: false,
        costUsd: 0,
        costKnown: true,
        durationMs: Date.now() - started,
        toolEventsSupported: false,
        error: `the worker could not be started: ${message}`,
        toolCalls,
      };
    }
  }

  private systemPrompt(role: 'builder'): string {
    const extra = this.opts.config.agents[role].system_prompt_append;
    return extra ? `${AUTONOMY_CONTRACT}\n\n## Project-specific instructions\n\n${extra}` : AUTONOMY_CONTRACT;
  }

  /**
   * The reviewer's own system prompt: only what the project added. The
   * autonomy contract is the builder's; the reviewer's instructions are its
   * review prompt, so with nothing configured there is nothing to send.
   */
  private reviewerSystemPrompt(): string | undefined {
    const extra = this.opts.config.agents.reviewer?.system_prompt_append;
    return extra ? `## Project-specific instructions\n\n${extra}` : undefined;
  }

  async run(): Promise<RunSummary> {
    const { config, store, journal } = this.opts;
    const cwd = this.workDir;
    const isolated = this.workDir !== this.opts.cwd;
    // A resume of a run that finished (blocked, skipped or stopped early) is
    // running again: say so before any watcher reads the old end marker.
    store.reopen();
    // A replanned run resumes on its revision. The plan it was started with
    // still names the task that revision retired.
    const active = store.run.activePlan;
    if (active) {
      this.plan = loadRevision(this.opts.cwd, active.path);
      journal.event('plan_resumed', {
        revision: active.revision,
        path: active.path,
        // Said out loud: a plan file edited since the replan is not followed.
        planFileIgnored: JSON.stringify(this.opts.plan) !== JSON.stringify(this.plan),
      });
    }
    const plan = this.plan;
    let tasks = topoOrder(plan);

    // Copied once: a resume keeps the parent the run started with.
    if (!store.run.parentRunId && plan.parentRunId) store.setRunMeta({ parentRunId: plan.parentRunId });
    if (config.policy.max_chain_cost_usd !== undefined) {
      const ancestors = ancestorCost(this.opts.cwd, store.run.parentRunId);
      this.ancestorsUsd = ancestors.costUsd;
      for (const missing of ancestors.missing) {
        journal.event('chain_ancestor_missing', { ancestor: missing });
        this.emit({ type: 'chain_ancestor_missing', runId: missing });
      }
    }

    // Where the run STARTED, kept across resumes: in a worktree, HEAD on
    // resume is the run branch's tip, and a base that moved with it would make
    // every `git diff <base>...` hint show nothing.
    const baseCommit = store.run.baseCommit ?? git.headSha(cwd);
    // The branch the run is based on: in place, the one checked out before the
    // run's own is cut; with a worktree, the one the user's checkout is on.
    const startBranch = git.currentBranch(isolated ? this.opts.cwd : cwd);
    const branch = this.setupBranch();
    const runDir = this.opts.artifacts ? this.opts.artifacts.rel(this.opts.artifacts.dir) : undefined;
    store.setRunMeta({
      baseCommit,
      ...(branch ? { branch } : {}),
      ...(runDir ? { runDir } : {}),
      // Recorded once. On an in-place resume the checkout is already on the
      // run branch, which the last condition keeps from being taken as base.
      ...(!store.run.baseBranch && startBranch !== 'HEAD' && startBranch !== branch
        ? { baseBranch: startBranch }
        : {}),
      ...(isolated ? { isolation: 'worktree' as const, worktree: cwd } : { isolation: 'none' as const }),
    });

    // Tasks an interrupted run left in flight in their own worktrees. Before
    // setup and before anything is committed, whatever `parallel` is now.
    if (isolated && branch) this.recoverInterruptedLanes(branch);

    const parallel = this.effectiveParallel(isolated);
    if (parallel > 1 && branch) {
      this.lanes = newLaneHost({ parallel, runBranch: branch, runDir: cwd });
      store.setRunMeta({ parallel });
    }

    // Before anything is committed: a setup that leaves files git does not
    // ignore would otherwise have them swept into the first commit.
    if (this.opts.setup && this.opts.setup.length > 0) await this.runSetup(this.opts.setup);

    // Scaffold the decision record directory and its index before any task
    // runs, so the first worker has somewhere to write and something to read.
    refreshAdrIndex(cwd);
    this.refreshBoard(true);
    // Land Kalfa's own bookkeeping in its own commit, so the first task starts
    // from a clean tree and no worker's diff is polluted by it.
    this.commitBookkeeping(`kalfa: begin run ${this.opts.runId}`);
    journal.event('run_start', {
      total: tasks.length,
      branch,
      baseCommit,
      goal: plan.goal,
      runDir,
      worktree: isolated ? cwd : undefined,
      order: tasks.map((t) => t.id),
      ...(parallel > 1 ? { parallel } : {}),
    });
    this.emit({
      type: 'run_start',
      total: tasks.length,
      ...(branch ? { branch } : {}),
      ...(runDir ? { runDir } : {}),
      ...(isolated ? { workDir: cwd } : {}),
      ...(parallel > 1 ? { parallel } : {}),
    });

    const stop = this.lanes ? await this.runLanes() : await this.runInOrder(tasks);
    // A signal during the final task can arrive after the scheduler's last
    // stop check. Persist the interruption so its caller can resume this run.
    const stoppedEarly =
      this.providerWait.reason ?? (this.opts.signal?.aborted ? 'aborted by user' : stop);
    if (this.providerWait.reason) {
      for (const task of this.plan.tasks) {
        if (!store.run.tasks[task.id]) store.setStatus(task.id, 'pending');
      }
    }

    const counts = store.counts();
    const costUsd = store.totalCostUsd();
    store.setRunMeta({
      finishedAt: new Date().toISOString(),
      ...(stoppedEarly ? { stoppedEarly } : {}),
    });
    this.refreshBoard(true);
    // Without this the final board is left uncommitted, and the NEXT run
    // refuses to start on a dirty tree.
    this.commitBookkeeping(`kalfa: finish run ${this.opts.runId}`);
    journal.event('run_end', { counts, costUsd, stoppedEarly });
    this.emit({ type: 'run_end', counts, costUsd });

    return {
      counts,
      costUsd,
      ...(branch ? { branch } : {}),
      baseCommit,
      ...(stoppedEarly ? { stoppedEarly } : {}),
    };
  }

  /**
   * One task at a time, in topological order — `policy.parallel: 1`, and
   * every run that is not in a worktree. Returns why the run stopped early.
   */
  private async runInOrder(initial: Task[]): Promise<string | undefined> {
    const { config, store, journal } = this.opts;
    const cwd = this.workDir;
    let tasks = initial;

    // A replan does NOT reset this. It counts tasks that blocked in a row,
    // and a rewritten task blocking again is one more: the replan spent money
    // and did not fix what was wrong, which is exactly the signal this exists
    // to stop on. Only a task that lands resets it.
    let consecutiveBlocks = 0;
    let stoppedEarly: string | undefined;
    // Tasks already dealt with in this invocation. After a replan the order is
    // recomputed and walked from the top; these are passed over, everything
    // else - new tasks, edited ones - is taken in the new order.
    const handled = new Set<string>();

    for (let index = 0; index < tasks.length; index += 1) {
      const task = tasks[index]!;
      if (handled.has(task.id)) continue;
      handled.add(task.id);

      if (this.opts.signal?.aborted) {
        stoppedEarly = 'aborted by user';
        break;
      }

      const ceilingHit = this.runCeilingHit();
      if (ceilingHit) {
        stoppedEarly = ceilingHit;
        break;
      }

      // Resume: a task committed by an earlier attempt at this run id is done.
      if (store.isDone(task.id)) {
        this.emit({ type: 'task_done', taskId: task.id, status: 'done' });
        continue;
      }

      const unmet = task.deps.filter((dep) => !store.isDone(dep));
      if (unmet.length > 0) {
        const reason = `dependencies not satisfied: ${unmet.join(', ')}`;
        store.setStatus(task.id, 'skipped', { reason });
        this.refreshBoard();
        journal.event('task_skipped', { taskId: task.id, reason });
        journal.recordBlocked(task.id, task.title, reason, undefined, cwd);
        this.commitBookkeeping(`kalfa: skipped ${task.id}`);
        this.emit({ type: 'task_done', taskId: task.id, status: 'skipped', reason });
        continue;
      }

      this.emit({ type: 'task_start', task, index, total: tasks.length });
      const ctx = newTaskContext(this.workDir);
      const status = await this.runTask(task, ctx);
      if (status === 'pending') return this.providerWait.reason ?? 'aborted by user';

      // Checked here, not only at the top of the loop: a ceiling hit on the
      // last task would otherwise never be reported, and the consecutive-block
      // abort below would claim a task the ceiling stopped.
      if (ctx.costStop?.scope === 'run') {
        stoppedEarly = ctx.costStop.reason;
        break;
      }

      if (status === 'done') {
        consecutiveBlocks = 0;
      } else {
        consecutiveBlocks += 1;
        if (consecutiveBlocks >= config.policy.abort_after_consecutive_blocks) {
          stoppedEarly = `${consecutiveBlocks} consecutive tasks blocked — stopping rather than burning budget`;
          break;
        }
        if (await this.replan(task, handled, ctx.blockDetail)) {
          tasks = topoOrder(this.plan);
          index = -1;
        }
        if (this.providerWait.reason || this.opts.signal?.aborted) {
          return this.providerWait.reason ?? 'aborted by user';
        }
      }
    }
    return stoppedEarly;
  }

  /**
   * Record once that a total is a floor, not a bill.
   *
   * The codex CLI does not report per-run cost, so a run with a codex reviewer
   * spends more than it reports. Under-reporting would be bad on its own; it
   * also means `max_run_cost_usd` is enforced against builder spend alone, and
   * anyone who set a ceiling deserves to be told that.
   */
  private noteCostIncomplete(): void {
    if (this.opts.store.run.costIncomplete) return;
    this.opts.store.setRunMeta({ costIncomplete: true });
  }

  /**
   * Record how far a cost can be trusted: an unknown makes the total a floor,
   * an estimate makes it approximate. Both are said wherever totals are shown.
   */
  private noteCost(quality: CostQuality): void {
    if (quality === 'unknown') this.noteCostIncomplete();
    else if (quality === 'estimated' && !this.opts.store.run.costEstimated) {
      this.opts.store.setRunMeta({ costEstimated: true });
    }
  }

  /**
   * What the next invocation may spend, or which ceiling has already been hit.
   *
   * `pendingUsd` is spend from the current attempt that is not in the store
   * yet — the builder's cost, when asking on behalf of the reviewer. The
   * remainder is the smaller of what is left of the run and of the task, and
   * it becomes the invocation's own hard limit.
   */
  private budget(
    taskId: string,
    pendingUsd = 0,
  ): { remaining?: number; binding?: Binding; hit?: { scope: 'run' | 'task'; reason: string } } {
    const { max_run_cost_usd: runCap, max_chain_cost_usd: chainCap, max_task_cost_usd: taskCap } =
      this.opts.config.policy;
    // A cent's hundredth of slack: claude stops itself at the budget it is
    // given, and float arithmetic must not read "at" as "just under".
    const EPSILON = 0.0001;
    let remaining: number | undefined;
    let binding: Binding | undefined;

    // The run cap and the chain cap both stop the run; whichever leaves less
    // sets the run-level remainder. The run cap is checked first, so where
    // both are hit it is the one named.
    let runLevel: { left: number; binding: 'run' | 'chain'; cap: number } | undefined;
    if (runCap !== undefined) {
      const left = runCap - this.opts.store.totalCostUsd() - pendingUsd;
      if (left <= EPSILON) {
        return { hit: { scope: 'run', reason: `run cost ceiling $${runCap.toFixed(2)} reached` } };
      }
      runLevel = { left, binding: 'run', cap: runCap };
    }
    if (chainCap !== undefined) {
      const left = chainCap - this.ancestorsUsd - this.opts.store.totalCostUsd() - pendingUsd;
      if (left <= EPSILON) {
        return { hit: { scope: 'run', reason: `chain cost ceiling $${chainCap.toFixed(2)} reached` } };
      }
      if (!runLevel || left < runLevel.left) runLevel = { left, binding: 'chain', cap: chainCap };
    }
    if (runLevel) {
      const { left } = runLevel;
      remaining = left;
      binding = runLevel.binding;
      // Parallel lanes share what is left. See lanes.ts `runShare`: grants
      // other lanes hold are not theirs to spend twice, and what is not
      // granted is split between this task and the lanes still to ask.
      if (this.lanes) {
        const share = runShare(this.lanes, taskId, left);
        // Everything left is promised to invocations in other lanes. Starting
        // an agent with a budget of nothing would only stop it at once.
        if (share <= EPSILON) {
          return {
            hit: {
              scope: 'task',
              reason: `no share of the run budget left — what remains under the $${runLevel.cap.toFixed(2)} ${runLevel.binding === 'chain' ? 'chain ' : ''}ceiling is held by tasks running in parallel`,
            },
          };
        }
        if (share < left) {
          remaining = share;
          binding = 'share';
        }
      }
    }
    if (taskCap !== undefined) {
      const left = taskCap - this.opts.store.task(taskId).costUsd - pendingUsd;
      if (left <= EPSILON) {
        return { hit: { scope: 'task', reason: `task cost ceiling $${taskCap.toFixed(2)} reached` } };
      }
      if (remaining === undefined || left < remaining) {
        remaining = left;
        binding = 'task';
      }
    }
    return remaining === undefined ? {} : { remaining, ...(binding ? { binding } : {}) };
  }

  /**
   * Parallel lanes: record what an invocation may spend, on top of what this
   * attempt has already spent but not yet recorded, so other lanes asking in
   * the meantime see it as taken. Cleared when the next attempt starts, by
   * which time the spend is in the store.
   */
  private grant(taskId: string, pendingUsd: number, remaining: number | undefined): void {
    const { max_run_cost_usd: runCap, max_chain_cost_usd: chainCap } = this.opts.config.policy;
    if (!this.lanes || (runCap === undefined && chainCap === undefined)) return;
    this.lanes.grants.set(taskId, pendingUsd + (remaining ?? 0));
  }

  /**
   * The ceiling an invocation that stopped at its budget ran into.
   *
   * Normally the arithmetic says so outright. When it does not — the agent
   * stopped a hair under its limit — the ceiling that set the limit is the
   * one that was reached.
   */
  private exhausted(
    taskId: string,
    pendingUsd: number,
    binding: Binding | undefined,
  ): { scope: 'run' | 'task'; reason: string } {
    const hit = this.budget(taskId, pendingUsd).hit;
    if (hit) return hit;
    // Stopped at its slice of a run budget other lanes are also drawing on:
    // this task is done for, the run is not — the rest is still there.
    if (binding === 'share') {
      const cap = this.opts.config.policy.max_run_cost_usd;
      return {
        scope: 'task',
        reason: `its share of the run budget ran out${cap !== undefined ? ` ($${cap.toFixed(2)} ceiling, shared by parallel tasks)` : ''}`,
      };
    }
    const { max_run_cost_usd: runCap, max_chain_cost_usd: chainCap, max_task_cost_usd: taskCap } =
      this.opts.config.policy;
    const which = binding ?? 'run';
    const cap = which === 'chain' ? chainCap : which === 'task' ? taskCap : runCap;
    return {
      // A chain ceiling stops the run, exactly as the run ceiling does.
      scope: which === 'task' ? 'task' : 'run',
      reason: `${which} cost ceiling${cap !== undefined ? ` $${cap.toFixed(2)}` : ''} reached`,
    };
  }

  /**
   * Between tasks: the run ceiling, then the chain ceiling (this run's spend
   * plus its ancestors'), as a `stoppedEarly` reason when either is reached.
   */
  private runCeilingHit(): string | undefined {
    const { max_run_cost_usd: runCap, max_chain_cost_usd: chainCap } = this.opts.config.policy;
    const spent = this.opts.store.totalCostUsd();
    if (runCap !== undefined && spent >= runCap) return `run cost ceiling $${runCap.toFixed(2)} reached`;
    if (chainCap !== undefined && this.ancestorsUsd + spent >= chainCap) {
      return `chain cost ceiling $${chainCap.toFixed(2)} reached`;
    }
    return undefined;
  }

  /**
   * Re-render TASKS.md. Called after every status change so a run killed
   * mid-task still leaves an accurate board on disk.
   */
  private refreshBoard(now = false): void {
    // In parallel lanes the run worktree may be mid-landing or mid-replan, and
    // a board written under either would be swept into the wrong commit or
    // read as the planner changing the tree. So there the board is written
    // only right before a bookkeeping commit (`now`), inside the serialized
    // section — landing, blocking, skipping, replanning, finishing — and the
    // run worktree is clean everywhere else. State is still written at once;
    // `kalfa status` reads that.
    if (this.lanes && !now) return;
    writeBoard(this.workDir, this.plan, this.opts.store.run);
  }

  /**
   * Tasks already committed in this run, in plan order. Titles only — the
   * code itself is in the repository, and re-summarizing it into the prompt
   * would be both expensive and a worse source than reading it.
   */
  /**
   * Tasks still to come, so the reviewer can spot a change that paints one of
   * them into a corner. It sees a diff and nothing else otherwise.
   */
  private remainingAfter(current: Task): Array<{ id: string; title: string }> {
    const ordered = topoOrder(this.plan);
    const index = ordered.findIndex((t) => t.id === current.id);
    return ordered
      .slice(index + 1)
      .filter((task) => !this.opts.store.isDone(task.id))
      .map((task) => ({ id: task.id, title: task.title }));
  }

  private completedSoFar(): Array<{ id: string; title: string }> {
    return topoOrder(this.plan)
      .filter((task) => this.opts.store.isDone(task.id))
      .map((task) => ({ id: task.id, title: task.title }));
  }

  /**
   * After a block: ask the planner to revise what has not run yet. True when
   * the plan changed and the loop must recompute its order.
   *
   * Everything about it - guards, prompt, validation, the files and commit it
   * leaves - lives in src/plan/replan.ts. This only lends it the run.
   */
  private async replan(
    task: Task,
    handled: Set<string>,
    blockDetail: string | undefined,
    /** Tasks still in flight in other lanes: immutable, but may be depended on. */
    running: string[] = [],
  ): Promise<boolean> {
    const { cwd, config, store, journal, runId, planPath } = this.opts;
    const outcome = await replanAfterBlock({
      cwd: this.workDir,
      stateDir: cwd,
      runId,
      config,
      planPath,
      plan: this.plan,
      store,
      journal,
      ...(this.opts.signal ? { signal: this.opts.signal } : {}),
      planner: () => {
        const planner = this.opts.makePlanner?.() ??
          (this.opts.makeInvoker ? undefined : new AgentInvoker(replanAgent(config)));
        return planner && this.providerInvoker(planner, task.id);
      },
      trigger: task,
      reason: store.task(task.id).reason ?? 'blocked',
      ...(blockDetail ? { detail: blockDetail } : {}),
      settled: [...handled].filter((id) => !store.isDone(id) && !running.includes(id)),
      ...(running.length > 0 ? { running } : {}),
      adopt: (plan) => {
        this.plan = plan;
        this.refreshBoard(true);
      },
      commitBookkeeping: (message) => this.commitBookkeeping(message),
    });

    if (outcome.kind === 'failed') {
      this.refreshBoard(true);
      this.commitBookkeeping(`kalfa: replan after ${task.id} failed`);
      this.emit({ type: 'replan_failed', after: task.id, error: outcome.record.error ?? 'unknown' });
      return false;
    }
    if (outcome.kind !== 'revised') return false;
    this.emit({
      type: 'plan_revised',
      after: task.id,
      revision: outcome.record.revision,
      total: outcome.plan.tasks.length,
      ...(outcome.record.summary ? { summary: outcome.record.summary } : {}),
      changes: outcome.record.changes,
      warnings: outcome.record.warnings ?? [],
    });
    return true;
  }

  /**
   * Commit Kalfa's own artifacts (TASKS.md, the ADR index, BLOCKED.md) apart from
   * any task. Keeps the report in history and the tree clean between tasks.
   */
  private commitBookkeeping(message: string): void {
    if (!this.opts.config.policy.commit_per_task) return;
    if (git.isClean(this.workDir)) return;
    git.commitAll(this.workDir, message);
  }

  /** Cut the run's branch, unless configured to work in place. */
  private setupBranch(): string | undefined {
    const { config, runId } = this.opts;
    const cwd = this.workDir;
    if (config.policy.use_current_branch) return git.currentBranch(cwd);

    const name = config.policy.branch.replace('{run_id}', runId);
    if (git.branchExists(cwd, name)) return git.currentBranch(cwd);
    git.createBranch(cwd, name);
    return name;
  }

  /**
   * `isolation.setup`, once, in the work dir, before any agent is spent.
   *
   * A fresh worktree has no node_modules and no build output. Without an
   * install every gate fails for a reason that has nothing to do with the
   * work, and each task burns all its attempts discovering that. So a setup
   * failure stops the run here, with the full output on disk, at the cost of
   * nothing but the setup itself.
   */
  private async runSetup(commands: string[]): Promise<void> {
    const { journal, store, artifacts } = this.opts;
    const cwd = this.workDir;
    // Before any task has run, the tree should be exactly the branch, so
    // anything at all is setup's doing — including what a failed setup left
    // behind in a worktree that is now being reused. Afterwards, only what is
    // new counts.
    const tasksStarted = Object.keys(store.run.tasks).length > 0;
    const before = new Set(tasksStarted ? git.statusLines(cwd) : []);

    for (const [index, command] of commands.entries()) {
      const name = `setup-${index + 1}`;
      const sinks = artifacts
        ? { stdout: artifacts.runSink(`setup/${name}.stdout.log`), stderr: artifacts.runSink(`setup/${name}.stderr.log`) }
        : undefined;
      sinks?.stdout.write(`# ${new Date().toISOString()}  $ ${command}\n`);
      this.emit({ type: 'setup', command, index, total: commands.length });
      journal.event('setup_started', { command, index, stdoutPath: sinks?.stdout.path });

      const result = await runGate(
        {
          name,
          run: command,
          required: true,
          timeout_ms: this.opts.setupTimeoutMs ?? 30 * 60 * 1000,
          max_output_chars: 4000,
        },
        cwd,
        this.opts.signal,
        sinks ? { sinks: () => sinks } : undefined,
      );

      this.emit({
        type: 'setup',
        command,
        index,
        total: commands.length,
        ok: result.ok,
        exitCode: result.exitCode,
        durationMs: result.durationMs,
        ...(sinks ? { stdoutPath: sinks.stdout.path } : {}),
      });
      journal.event('setup_finished', {
        command,
        index,
        ok: result.ok,
        exitCode: result.exitCode,
        durationMs: result.durationMs,
        stdoutPath: sinks?.stdout.path,
        stderrPath: sinks?.stderr.path,
      });

      if (!result.ok) {
        this.failSetup(
          `setup command \`${command}\` exited ${result.exitCode} in ${cwd} — no agent was started.\n` +
            (sinks ? `  full output: ${sinks.stdout.path}, ${sinks.stderr.path}\n` : '') +
            (result.output ? `${result.output.split('\n').slice(-15).map((l) => `  | ${l}`).join('\n')}\n` : ''),
          // A resume reuses this worktree, which is right for a fix to
          // kalfa.yaml or the machine and wrong for one committed to the
          // repository: the worktree's branch was cut before that commit.
          `If the fix is in kalfa.yaml or on this machine, resume — setup runs again in the same worktree:\n` +
            `  kalfa run --run-id ${this.opts.runId}\n` +
            `If the fix is a commit to the repository, start a new run so the worktree includes it:\n` +
            `  kalfa run --new`,
        );
      }
    }

    // Anything setup left that git does not ignore would be committed by the
    // first `git add --all`, into the user's history, as Kalfa bookkeeping.
    const left = git.statusLines(cwd).filter((line) => !before.has(line));
    if (left.length > 0) {
      this.failSetup(
        `setup left files git does not ignore in ${cwd}:\n` +
          left.slice(0, 10).map((l) => `  ${l}`).join('\n') +
          `\n  They would be committed into the run branch.\n`,
        `Add them to .gitignore, commit that, and start a new run — this run's worktree was\n` +
          `cut before that commit and would never see it:\n` +
          `  kalfa run --new`,
      );
    }

    store.setRunMeta({ setupCompletedAt: new Date().toISOString() });
  }

  private failSetup(message: string, remedy: string): never {
    this.opts.journal.event('setup_failed', { error: message });
    throw new SetupError(`${message}${remedy}`);
  }

  // ---------------------------------------------------------------------------
  // Parallel lanes. See src/runner/lanes.ts for the shape; these are the parts
  // that need the Runner's events, journal, gates and state.
  // ---------------------------------------------------------------------------

  /** `policy.parallel`, or 1 when this run cannot have lanes — said in the journal. */
  private effectiveParallel(isolated: boolean): number {
    const wanted = this.opts.config.policy.parallel;
    if (wanted <= 1) return 1;
    if (!isolated) {
      // Config validation refuses this for a new run; a resumed in-place run
      // from before parallel existed can still get here.
      this.opts.journal.event('parallel_unavailable', {
        wanted,
        reason: 'this run works in place (isolation none), so tasks run one at a time',
      });
      return 1;
    }
    return wanted;
  }

  /** The one section that may touch the run worktree, its branch, or the board. */
  private serialized<T>(fn: () => Promise<T> | T): Promise<T> {
    return this.lanes!.lock.run(fn);
  }

  /**
   * Resume: tasks an interrupted run left in their own worktrees.
   *
   * Restarted from the run tip rather than continued — what a half-finished
   * builder left is not something to build on unexamined, and its lane was
   * cut from a tip that has since moved. Nothing is thrown away silently: any
   * work in the lane is committed to `<run-branch>--<task>-interrupted`
   * first, and the journal says so.
   */
  private recoverInterruptedLanes(runBranch: string): void {
    const { store, journal } = this.opts;
    for (const record of Object.values(store.run.tasks)) {
      if (!record.worktree || record.status === 'done') continue;
      const worktree = record.worktree;
      checkLanePath(this.workDir, worktree);
      let parkedBranch: string | undefined;
      if (existsSync(worktree)) {
        try {
          if (!git.isClean(worktree)) {
            git.commitAll(worktree, `kalfa: work of ${record.id} interrupted mid-task\n\nkalfa-run: ${this.opts.runId}`);
          }
          const head = git.headSha(worktree);
          if (!git.isAncestor(this.workDir, head, 'HEAD')) {
            parkedBranch = interruptedBranchFor(runBranch, record.id);
            git.setBranch(this.workDir, parkedBranch, head);
          }
        } catch {
          // A lane git cannot read has nothing recoverable in it.
        }
      }
      discardLane({ runDir: this.workDir }, { worktree, branch: laneBranch(runBranch, record.id) });
      store.setStatus(record.id, 'pending');
      store.unset(record.id, 'worktree');
      journal.event('task_restarted', {
        taskId: record.id,
        worktree,
        reason: 'interrupted while running in its own worktree — discarded, restarted from the run branch tip',
        ...(parkedBranch ? { parkedBranch } : {}),
      });
      this.emit({ type: 'task_restarted', taskId: record.id, ...(parkedBranch ? { parkedBranch } : {}) });
    }
  }

  /**
   * The scheduler. Up to `parallel` ready tasks run at once, started in
   * topological order; a task is ready when all its dependencies are done.
   * Returns why the run stopped early.
   *
   * Completions are handled one at a time, in the order they finish, and
   * nothing new starts while one is being handled — so a replan after a
   * block always sees a still world, and the dependents of a blocked task are
   * judged only after the planner has had its say. The tasks already running
   * carry on meanwhile; a replan may not change them, and may depend on them.
   *
   * `abort_after_consecutive_blocks` counts in completion order: a task that
   * lands resets it, a block adds one. Stopping lets the tasks already running
   * finish — they have been paid for — and starts nothing new.
   */
  private async runLanes(): Promise<string | undefined> {
    const { config, store, journal } = this.opts;
    const lanes = this.lanes!;
    type Finished = { task: Task; ctx: TaskContext; status: TaskStatus | 'error'; error?: unknown };
    const inFlight = new Map<string, Promise<Finished>>();
    const handled = new Set<string>();
    let consecutiveBlocks = 0;
    let stoppedEarly: string | undefined;
    let failure: unknown;
    let started = 0;

    for (;;) {
      stoppedEarly ??= this.providerWait.reason;
      if (!stoppedEarly && this.opts.signal?.aborted) stoppedEarly = 'aborted by user';

      if (!stoppedEarly && !this.providerWait.isWaiting) {
        const order = topoOrder(this.plan);
        for (const task of order) {
          if (this.providerWait.reason || this.providerWait.isWaiting) break;
          if (inFlight.size >= lanes.parallel) break;
          if (handled.has(task.id)) continue;

          // Resume: a task committed by an earlier attempt at this run id is done.
          if (store.isDone(task.id)) {
            handled.add(task.id);
            this.emit({ type: 'task_done', taskId: task.id, status: 'done' });
            continue;
          }

          const unmet = task.deps.filter((dep) => !store.isDone(dep));
          // A dependency this invocation already dealt with, that did not
          // land and is not running: it never will. Same rule as one at a time.
          if (unmet.some((dep) => handled.has(dep) && !inFlight.has(dep))) {
            handled.add(task.id);
            await this.serialized(() => this.skipTask(task, unmet));
            continue;
          }
          if (unmet.length > 0) continue; // waits for a dependency in flight or still to come

          const ceilingHit = this.runCeilingHit();
          if (ceilingHit) {
            stoppedEarly = ceilingHit;
            break;
          }

          handled.add(task.id);
          lanes.running.add(task.id);
          this.emit({ type: 'task_start', task, index: started, total: order.length });
          started += 1;
          const ctx = newTaskContext(this.workDir);
          inFlight.set(
            task.id,
            this.runTask(task, ctx).then(
              (status): Finished => ({ task, ctx, status }),
              (error: unknown): Finished => ({ task, ctx, status: 'error', error }),
            ),
          );
        }
      }

      if (inFlight.size === 0) break;
      const done = await Promise.race(inFlight.values());
      inFlight.delete(done.task.id);
      lanes.running.delete(done.task.id);
      lanes.grants.delete(done.task.id);

      if (done.status === 'error') {
        // A lane that threw has left the run in a state nothing here
        // understands. Stop starting work, let the others finish, then fail.
        failure ??= done.error;
        stoppedEarly ??= `kalfa failed in ${done.task.id}: ${(done.error as Error)?.message ?? String(done.error)}`;
        journal.event('lane_failed', { taskId: done.task.id, error: (done.error as Error)?.message ?? String(done.error) });
        continue;
      }
      // Interrupted: left running, for a resume. Nothing to count.
      if (done.status === 'running' || done.status === 'pending') continue;
      if (done.ctx.costStop?.scope === 'run') {
        stoppedEarly ??= done.ctx.costStop.reason;
        continue;
      }
      if (stoppedEarly || this.providerWait.reason) continue;

      if (done.status === 'done') {
        consecutiveBlocks = 0;
        continue;
      }
      consecutiveBlocks += 1;
      if (consecutiveBlocks >= config.policy.abort_after_consecutive_blocks) {
        stoppedEarly = `${consecutiveBlocks} consecutive tasks blocked — stopping rather than burning budget`;
        continue;
      }
      // Holds the lock for the planner's whole run: a landing meanwhile would
      // read, to the tamper check, as the planner changing the repository.
      await this.serialized(() =>
        this.replan(done.task, handled, done.ctx.blockDetail, [...inFlight.keys()]),
      );
    }

    try {
      rmdirSync(lanes.tasksRoot);
    } catch {
      // Not empty (an interrupted lane, kept for resume) or never made.
    }
    if (failure) throw failure;
    return stoppedEarly;
  }

  /** A task whose dependency did not land, under the lock, with its report. */
  private skipTask(task: Task, unmet: string[]): void {
    const { store, journal } = this.opts;
    const reason = `dependencies not satisfied: ${unmet.join(', ')}`;
    store.setStatus(task.id, 'skipped', { reason });
    this.refreshBoard(true);
    journal.event('task_skipped', { taskId: task.id, reason });
    journal.recordBlocked(task.id, task.title, reason, undefined, this.workDir);
    this.commitBookkeeping(`kalfa: skipped ${task.id}`);
    this.emit({ type: 'task_done', taskId: task.id, status: 'skipped', reason });
  }

  /**
   * Cut the task's lane from the run tip — again, after a failed landing —
   * and run `isolation.setup` in it. Returns a status only when the task
   * cannot go on: setup failed (blocked) or the run was interrupted.
   */
  private async laneCut(task: Task, ctx: TaskContext, attempt: number): Promise<TaskStatus | undefined> {
    const lanes = this.lanes!;
    const { store, journal, config } = this.opts;
    this.phase(task.id, attempt, 'worktree');
    const lane = await this.serialized(() => {
      if (ctx.lane) discardLane(lanes, ctx.lane);
      const next = cutLane(lanes, task.id, (ctx.lane?.cut ?? 0) + 1);
      store.setStatus(task.id, 'running', { worktree: next.worktree });
      return next;
    });
    ctx.lane = lane;
    ctx.dir = lane.worktree;
    journal.event('task_worktree', {
      taskId: task.id,
      attempt,
      worktree: lane.worktree,
      branch: lane.branch,
      base: lane.base,
      cut: lane.cut,
    });

    // Every lane is a bare checkout. Copying or linking node_modules from the
    // run worktree would share mutable state between tasks running at once;
    // installing again is slower and honest.
    const setup = config.isolation.setup;
    for (const [index, command] of setup.entries()) {
      const name = `setup-${index + 1}`;
      const artifacts = this.opts.artifacts;
      const sinks = artifacts
        ? {
            stdout: artifacts.sink(task.id, attempt, `setup/${name}.stdout.log`),
            stderr: artifacts.sink(task.id, attempt, `setup/${name}.stderr.log`),
          }
        : undefined;
      sinks?.stdout.write(`# ${new Date().toISOString()}  $ ${command}  (in ${lane.worktree})\n`);
      this.emit({ type: 'setup', taskId: task.id, command, index, total: setup.length });
      journal.event('setup_started', { taskId: task.id, command, index, stdoutPath: sinks?.stdout.path });
      const result = await runGate(
        { name, run: command, required: true, timeout_ms: config.isolation.setup_timeout_ms, max_output_chars: 4000 },
        lane.worktree,
        this.opts.signal,
        sinks ? { sinks: () => sinks } : undefined,
      );
      this.emit({
        type: 'setup',
        taskId: task.id,
        command,
        index,
        total: setup.length,
        ok: result.ok,
        exitCode: result.exitCode,
        durationMs: result.durationMs,
        ...(sinks ? { stdoutPath: sinks.stdout.path } : {}),
      });
      journal.event('setup_finished', {
        taskId: task.id,
        command,
        index,
        ok: result.ok,
        exitCode: result.exitCode,
        durationMs: result.durationMs,
        stdoutPath: sinks?.stdout.path,
        stderrPath: sinks?.stderr.path,
      });
      if (this.opts.signal?.aborted) return 'running';
      if (!result.ok) {
        ctx.lastFeedback = [
          {
            kind: 'gate',
            source: name,
            detail: `setup \`${command}\` exited ${result.exitCode} in the task's worktree ${lane.worktree}\n${result.output}`,
          },
        ];
        return this.blockTask(
          task,
          `setup \`${command}\` failed in its worktree (exit ${result.exitCode}) — no agent was started`,
          lane.adrsBefore,
          ctx,
        );
      }
    }
    return undefined;
  }

  /** After a block: the lane's worktree and scratch branch go; its work was parked first. */
  private laneDiscard(task: Task, ctx: TaskContext): void {
    if (ctx.lane && this.lanes) discardLane(this.lanes, ctx.lane);
    this.opts.store.unset(task.id, 'worktree');
  }

  /**
   * Land a passed attempt on the run branch, one landing at a time.
   *
   *   1. take Kalfa's own files out of the lane's work, renumber its decision
   *      records against the run branch, and commit it in the lane;
   *   2. rebase that commit onto the run branch tip — a conflict aborts the
   *      rebase and fails the attempt;
   *   3. fast-forward the run branch to it: linear, one commit per task;
   *   4. if other tasks landed since the lane was cut, run this task's
   *      required gates again on the run branch — each change passed alone,
   *      the combination never ran — and revert the landing if they fail.
   *
   * The run branch is never reset: a bad landing is undone by a revert, and
   * both commits stay in history.
   */
  private async laneLand(
    task: Task,
    attempt: number,
    ctx: TaskContext,
    adrsBefore: number,
    evidence: string[],
    record: (outcome: AttemptRecord['outcome'], extra?: Partial<AttemptRecord>) => void,
    landedOverReview?: TaskRecord['landedOverReview'],
  ): Promise<{ landed: true } | { landed: false; feedback: Feedback[] }> {
    const lanes = this.lanes!;
    const lane = ctx.lane!;
    const { config, store, journal } = this.opts;
    this.phase(task.id, attempt, 'landing');

    return this.serialized(async () => {
      const adrsWritten = Math.max(0, readAdrs(lane.worktree).length - adrsBefore);
      const carried = restoreBookkeeping(lane.worktree);
      const renumbered = renumberAdrs(lane.worktree, this.workDir);
      if (renumbered.length > 0) {
        // The lane's own source comments, tests and docs still cite the old
        // numbers; the reviewer's findings do too, hence the map on record.
        const rewritten = rewriteAdrReferences(lane.worktree, lane.base, renumbered);
        journal.event('adrs_renumbered', { taskId: task.id, attempt, renumbered, rewritten });
      }
      const own = git.commitAll(lane.worktree, this.commitMessage(task, attempt));

      const tip = git.headSha(this.workDir);
      const over = [...new Set(lanes.landings.slice(lane.landedSeq).map((l) => l.taskId))].filter(
        (id) => id !== task.id,
      );

      let commit: string | undefined;
      if (own) {
        if (!git.isAncestor(lane.worktree, tip, 'HEAD')) {
          const rebased = git.rebaseOnto(lane.worktree, tip);
          if (!rebased.ok) {
            return this.landingFailed(task, attempt, ctx, evidence, record, {
              kind: 'conflict',
              over,
              files: rebased.files,
              conflict: rebased.conflict,
            });
          }
        }
        git.mergeFastForward(this.workDir, git.headSha(lane.worktree));
        commit = git.headSha(this.workDir);
        lanes.landings.push({ taskId: task.id, sha: commit, kind: 'landed' });
      }

      let gatesRerun = false;
      if (commit && over.length > 0) {
        const required = gatesForTask(config.gates, task.gates).filter((g) => g.required);
        if (required.length > 0) {
          gatesRerun = true;
          const before = new Set(git.statusLines(this.workDir));
          const results = await runGates(
            required,
            this.workDir,
            this.opts.signal,
            this.gateObserver(ctx, task.id, attempt, 'landing-gates'),
          );
          // Whatever the gates wrote stays out of the next bookkeeping commit.
          restoreTree(this.workDir, before);
          for (const gate of results) {
            if (gate.stdoutPath) evidence.push(gate.stdoutPath);
            if (gate.stderrPath) evidence.push(gate.stderrPath);
          }
          this.emit({ type: 'gates_done', taskId: task.id, attempt, results });
          journal.event('landing_gates', {
            taskId: task.id,
            attempt,
            over,
            commit,
            results: results.map((g) => ({ name: g.name, ok: g.ok, exitCode: g.exitCode, command: g.command })),
          });
          const failed = blockingFailures(results, required);
          // Ctrl-C while those gates ran: the combination was never verified.
          // Reverted all the same — an unverified landing does not stay on the
          // run branch — but said for what it is, and the task is left for a
          // resume to restart rather than charged with a failure.
          const interrupted = Boolean(this.opts.signal?.aborted);
          if (failed.length > 0 || interrupted) {
            const revert = git.revertCommit(
              this.workDir,
              commit,
              [
                interrupted
                  ? `kalfa: revert ${task.id} — interrupted before its gates finished on the run branch`
                  : `kalfa: revert ${task.id} — its gates failed on the run branch after it landed`,
                '',
                `${task.id} passed on its own and landed on top of ${over.join(', ')}.`,
                interrupted
                  ? `The run was stopped while its gates re-ran on the combination. It restarts on resume.`
                  : `On the combination, ${failed.map((g) => g.name).join(', ')} failed. It will be retried from here.`,
                '',
                `kalfa-run: ${this.opts.runId}`,
              ].join('\n'),
            );
            lanes.landings.push({ taskId: task.id, sha: revert, kind: 'reverted' });
            return this.landingFailed(task, attempt, ctx, evidence, record, {
              kind: 'reverted',
              over,
              gates: results,
              failed,
              revert,
              commit,
              interrupted,
            });
          }
        }
      }

      const outcome = landedOverReview ? 'review_failed' : 'passed';
      record(outcome);
      this.recordDecision(task.id, attempt, {
        outcome,
        next: 'commit',
        ...(landedOverReview ? { blocking: ctx.reviewRounds.at(-1)! } : {}),
        evidence,
        ...(renumbered.length > 0 ? { adrsRenumbered: renumbered } : {}),
      });
      if (carried.blockedNote) journal.appendBlocked(carried.blockedNote, this.workDir);
      refreshAdrIndex(this.workDir);
      this.markTaskDone(task.id, { adrsWritten, ...(commit ? { commit } : {}) }, landedOverReview);
      store.unset(task.id, 'worktree');
      this.refreshBoard(true);
      const artifactsDir = this.artifactsDir(task.id, attempt);
      journal.event('task_landed', { taskId: task.id, attempt, commit, over, gatesRerun, renumbered });
      journal.event('task_done', { taskId: task.id, attempt, commit, artifactsDir });
      this.commitBookkeeping(`kalfa: landed ${task.id}`);
      if (commit) {
        this.emit({ type: 'landed', taskId: task.id, attempt, commit, over, gatesRerun });
      }
      this.emit({
        type: 'task_done',
        taskId: task.id,
        status: 'done',
        ...(commit ? { commit } : {}),
        ...(artifactsDir ? { artifactsDir } : {}),
      });
      discardLane(lanes, lane);
      return { landed: true as const };
    });
  }

  /** A landing that did not stick: recorded as a failed attempt, the lane re-cut next time. */
  private landingFailed(
    task: Task,
    attempt: number,
    ctx: TaskContext,
    evidence: string[],
    record: (outcome: AttemptRecord['outcome'], extra?: Partial<AttemptRecord>) => void,
    f: {
      kind: 'conflict' | 'reverted';
      over: string[];
      files?: string[];
      conflict?: string;
      gates?: GateResult[];
      failed?: GateResult[];
      revert?: string;
      commit?: string;
      /** The run was stopped while the gates re-ran: not the task's failure. */
      interrupted?: boolean;
    },
  ): { landed: false; feedback: Feedback[] } {
    const { config, journal } = this.opts;
    const others = f.over.length > 0 ? f.over.join(', ') : 'other work';
    if (f.interrupted) {
      record('gate_failed', { landing: 'reverted', ...(f.gates ? { gates: f.gates } : {}) });
      journal.event('landing_reverted', {
        taskId: task.id,
        attempt,
        with: f.over,
        ...(f.revert ? { revert: f.revert } : {}),
        ...(f.commit ? { commit: f.commit } : {}),
        reason: 'interrupted before its gates finished on the combined tree',
      });
      ctx.lane!.fresh = true;
      return { landed: false, feedback: [] };
    }
    const again =
      `Your worktree has been reset to the new tip of the run branch, which includes ` +
      `their work. Redo this task on top of it.`;
    const detail =
      f.kind === 'conflict'
        ? `Your change conflicts with ${others} that landed while you worked; here is the conflict.\n` +
          `${again}\n\n` +
          (f.files && f.files.length > 0 ? `Conflicting files: ${f.files.join(', ')}\n\n` : '') +
          (f.conflict ?? '').slice(0, 6000)
        : `Your change passed on its own, then landed on top of ${others}, which landed while you ` +
          `worked — and on the combination these gates failed, so it was reverted ` +
          `(${(f.revert ?? '').slice(0, 8)}).\n${again}\n\n` +
          (f.failed ?? [])
            .map((g) => `${g.name} (exit ${g.exitCode}):\n${g.output || '(no output)'}`)
            .join('\n\n');

    if (f.conflict) {
      const ref = this.opts.artifacts?.write(task.id, attempt, 'landing.conflict.txt', f.conflict);
      if (ref) evidence.push(ref.path);
    }
    const feedback: Feedback[] = [{ kind: 'gate', source: 'landing', detail }];
    record('gate_failed', { landing: f.kind, ...(f.gates ? { gates: f.gates } : {}) });
    ctx.lastFeedback = feedback;
    if (f.gates) ctx.lastGateResults = f.gates;
    const reason =
      f.kind === 'conflict'
        ? `conflicts with ${others}${f.files && f.files.length > 0 ? ` in ${f.files.join(', ')}` : ''}`
        : `gates failed after landing on top of ${others}: ${(f.failed ?? []).map((g) => g.name).join(', ')}; reverted`;
    this.recordDecision(task.id, attempt, {
      outcome: 'gate_failed',
      next: attempt < config.policy.max_attempts ? 'retry' : 'block',
      reason,
      ...(f.failed
        ? { gates: f.failed.map((g) => ({ name: g.name, command: g.command, exitCode: g.exitCode, stdoutPath: g.stdoutPath })) }
        : {}),
      evidence,
    });
    journal.event(f.kind === 'conflict' ? 'landing_conflict' : 'landing_reverted', {
      taskId: task.id,
      attempt,
      with: f.over,
      ...(f.files ? { files: f.files } : {}),
      ...(f.revert ? { revert: f.revert } : {}),
      ...(f.commit ? { commit: f.commit } : {}),
      reason,
    });
    this.emit({
      type: 'landing_failed',
      taskId: task.id,
      attempt,
      kind: f.kind,
      with: f.over,
      ...(f.files ? { files: f.files } : {}),
      ...(f.revert ? { revert: f.revert } : {}),
    });
    ctx.lane!.fresh = true;
    return { landed: false, feedback };
  }

  private async runTask(task: Task, ctx: TaskContext): Promise<TaskStatus> {
    try {
      return await this.runTaskAttempts(task, ctx);
    } catch (error) {
      if (!(error instanceof ProviderPaused)) throw error;
      const { config, journal, store, runId } = this.opts;
      let stashRef: string | undefined;
      if (!ctx.lane && config.policy.commit_per_task) {
        if (ctx.attemptHead && git.headSha(ctx.dir) !== ctx.attemptHead) git.softResetTo(ctx.dir, ctx.attemptHead);
        stashRef = git.stashAll(ctx.dir, `kalfa ${runId} paused ${task.id}`);
      }
      store.setStatus(task.id, 'pending', stashRef ? { stashRef } : {});
      journal.event('task_interrupted', { taskId: task.id, worktree: ctx.lane?.worktree, stashRef });
      return 'pending';
    }
  }

  private async runTaskAttempts(task: Task, ctx: TaskContext): Promise<TaskStatus> {
    const { config, store, journal } = this.opts;
    const gates = gatesForTask(config.gates, task.gates);
    const gateCommands = gates.map((g) => g.run);
    const wantsReview = task.review ?? config.policy.review;

    let adrsBefore: number;
    if (this.lanes) {
      // Its own worktree, cut from the run branch tip, set up from scratch.
      store.setStatus(task.id, 'running');
      journal.event('task_start', { taskId: task.id, title: task.title, lane: true });
      const started = await this.laneCut(task, ctx, 1);
      if (started !== undefined) return started;
      adrsBefore = ctx.lane?.adrsBefore ?? 0;
    } else {
      store.setStatus(task.id, 'running');
      adrsBefore = readAdrs(ctx.dir).length;
      this.refreshBoard();
      // Land the board BEFORE the builder starts.
      //
      // Found by the reviewer on the first run where it worked: the board is
      // rewritten when a task starts, `git add --all` swept it into the task
      // commit, and the reviewer — which reads the uncommitted diff — spent its
      // only finding complaining about Kalfa bookkeeping instead of the code.
      // Committing it up front leaves the builder and the reviewer looking at
      // nothing but the task's own work.
      this.commitBookkeeping(`kalfa: start ${task.id}`);
      journal.event('task_start', { taskId: task.id, title: task.title });
    }

    let feedback: Feedback[] = [];
    // Every attempt's failure, not just the last, so a worker can recognise
    // when it is going round in circles.
    const prior: PriorAttempt[] = [];
    let allGatesPassed = true;
    const reviewsWithoutArtifacts: Array<{ attempt: number; findings: ReviewFinding[] }> = [];

    for (let attempt = 1; attempt <= config.policy.max_attempts; attempt += 1) {
      this.providerWait.check();
      if (this.opts.signal?.aborted) break;
      // A grant from the previous attempt is in the store by now.
      this.lanes?.grants.delete(task.id);

      // A landing that conflicted or was reverted: start again from the tip.
      // Before the budget check, because it spends nothing and can take a
      // while (setup), during which other lanes' grants change.
      if (ctx.lane?.fresh && !ctx.costStop) {
        const recut = await this.laneCut(task, ctx, attempt);
        if (recut !== undefined) return recut;
        adrsBefore = ctx.lane.adrsBefore;
        if (this.opts.signal?.aborted) break;
      }

      // Before every attempt, not only between tasks: one task's retries can
      // spend what was left of the whole run.
      const allowance = this.budget(task.id);
      const stop = ctx.costStop ?? allowance.hit;
      if (stop) {
        ctx.costStop = stop;
        break;
      }
      const cwd = ctx.dir;

      const attemptStart = Date.now();
      const headBefore = git.headSha(cwd);
      ctx.attemptHead = headBefore;
      const artifactsDir = this.artifactsDir(task.id, attempt);
      const evidence: string[] = [];
      ctx.previousEvidence = ctx.lastEvidence;
      ctx.lastArtifactsDir = artifactsDir;
      ctx.lastEvidence = evidence;
      if (attempt > 1 && feedback.length > 0) {
        prior.push({ attempt: attempt - 1, feedback: [...feedback] });
      }
      this.emit({
        type: 'attempt_start',
        taskId: task.id,
        attempt,
        max: config.policy.max_attempts,
        ...(artifactsDir ? { artifactsDir } : {}),
      });
      // Journalled on entry, not on completion. An attempt is only added to
      // the task record once it finishes, so a run killed mid-builder used to
      // leave no trace of it at all — the board showed a task with one fewer
      // attempt than it had really made, and the interrupted work looked
      // like it came from nowhere.
      journal.event('attempt_start', { taskId: task.id, attempt, headBefore, artifactsDir });

      if (attempt > 1 && feedback.length > 0) {
        // Without this a retry can appear in the log with no explanation at
        // all — a builder line, then a bare `retry 2/3`. The reason existed
        // internally and never reached the operator.
        //
        // The cause now cites the previous attempt's directory as well: a
        // one-line summary of a failure is a pointer, and a pointer to nowhere
        // is what made the old line unfalsifiable.
        const causedBy = this.artifactsDir(task.id, attempt - 1);
        const retryEvent = {
          type: 'retrying' as const,
          taskId: task.id,
          attempt,
          reason: feedback
            .map((f) => {
              const firstLine = f.detail.split('\n').find((l) => l.trim()) ?? '';
              return `${f.source}: ${firstLine}`;
            })
            .join('; ')
            .slice(0, 200),
          ...(causedBy ? { causedBy } : {}),
          ...(ctx.previousEvidence.length > 0 ? { evidence: [...ctx.previousEvidence] } : {}),
        };
        this.emit(retryEvent);
        journal.event('retry_decision', {
          taskId: task.id,
          attempt,
          causedBy,
          evidence: ctx.previousEvidence,
          feedback: feedback.map((f) => ({ kind: f.kind, source: f.source, detail: f.detail })),
        });
      }

      this.phase(task.id, attempt, 'preparing');
      const prompt =
        attempt === 1
          ? taskPrompt(
              task,
              gateCommands,
              this.completedSoFar(),
              adrInstructions(nextAdrNumber(cwd), task.id),
            )
          : retryPrompt(
              task,
              attempt,
              feedback,
              prior,
              gateCommands,
              adrInstructions(nextAdrNumber(cwd), task.id),
            );
      if (this.opts.config.observability.capture_prompts) {
        const ref = this.opts.artifacts?.write(task.id, attempt, 'builder.prompt.md', prompt);
        if (ref) evidence.push(ref.path);
      }

      this.phase(task.id, attempt, 'builder', this.builder.label);
      this.grant(task.id, 0, allowance.remaining);
      const run = await this.invokeBuilder(ctx, task.id, attempt, prompt, evidence, allowance.remaining);

      ctx.lastReport = run.text;
      this.noteCost(costQualityOf(run));
      const reportRef = this.opts.artifacts?.write(
        task.id,
        attempt,
        'builder.report.md',
        run.text || '(the worker produced no final message)\n',
      );
      if (reportRef) evidence.push(reportRef.path);

      this.emit({
        type: 'agent_done',
        taskId: task.id,
        attempt,
        ok: run.ok,
        costUsd: run.costUsd,
        durationMs: run.durationMs,
        toolCalls: run.toolCalls,
        toolEventsSupported: run.toolEventsSupported,
        ...(run.stdoutPath ? { stdoutPath: run.stdoutPath } : {}),
        ...(run.error ? { error: run.error } : {}),
      });
      journal.event('agent_done', {
        taskId: task.id,
        attempt,
        phase: 'builder' satisfies Phase,
        ok: run.ok,
        costUsd: run.costUsd,
        durationMs: run.durationMs,
        toolCalls: run.toolCalls,
        toolEventsSupported: run.toolEventsSupported,
        stdoutPath: run.stdoutPath,
        stderrPath: run.stderrPath,
        toolEventsPath: run.toolEventsPath,
        reportPath: reportRef?.path,
        error: run.error,
        summary: run.text.slice(0, 2000),
      });

      const record = (outcome: AttemptRecord['outcome'], extra: Partial<AttemptRecord> = {}): void =>
        store.addAttempt(task.id, {
          attempt,
          agentCostUsd: run.costUsd,
          reviewCostUsd: 0,
          durationMs: Date.now() - attemptStart,
          gates: [],
          reviewFindings: 0,
          blockingFindings: 0,
          outcome,
          ...(artifactsDir ? { artifactsDir } : {}),
          ...extra,
        });

      if (!run.ok) {
        record('agent_failed');
        // Stopped at its own --max-budget-usd: that is the ceiling, not a
        // code failure, and another attempt would only be stopped again.
        if (run.budgetExceeded) ctx.costStop = this.exhausted(task.id, 0, allowance.binding);
        feedback = ctx.lastFeedback = [
          { kind: 'agent', source: this.builder.label, detail: run.error ?? 'worker failed' },
        ];
        this.recordDecision(task.id, attempt, {
          outcome: 'agent_failed',
          next: attempt < config.policy.max_attempts && !ctx.costStop ? 'retry' : 'block',
          reason: run.error ?? 'worker failed',
          evidence,
        });
        continue;
      }

      // A worker that committed its own work has broken the invariant the rest
      // of the pipeline depends on: the gates and the reviewer expect the
      // task's changes to be uncommitted, and the reviewer literally reads
      // `git diff HEAD`. Left alone this reads as "produced nothing" — a live
      // run burned two retries and blocked a task whose finished
      // implementation was sitting at HEAD, ungated and unreviewed.
      //
      // Soft-resetting puts the content back in the tree byte for byte.
      if (git.headSha(cwd) !== headBefore) {
        git.softResetTo(cwd, headBefore);
        journal.event('worker_commit_undone', { taskId: task.id, attempt, headBefore });
        this.emit({ type: 'worker_committed', taskId: task.id });
      }

      // "Has this task produced any work at all?" — measured against the last
      // commit, NOT against the start of this attempt.
      //
      // Measuring per-attempt was wrong and cost real work: a retry that
      // correctly concluded the earlier attempt was already right, and
      // changed nothing, was scored as having done nothing. The task then
      // exhausted its attempts and its perfectly good fix was stashed.
      if (git.treeHash(cwd) === git.headTreeHash(cwd)) {
        record('agent_failed');
        feedback = ctx.lastFeedback = [
          {
            kind: 'agent',
            source: this.builder.label,
            detail:
              'Your previous attempt left the working tree unchanged. No files were ' +
              'created or modified. Implement the task by editing files on disk.',
          },
        ];
        this.recordDecision(task.id, attempt, {
          outcome: 'agent_failed',
          next: attempt < config.policy.max_attempts ? 'retry' : 'block',
          reason: 'the working tree was unchanged relative to the last commit',
          evidence,
        });
        continue;
      }

      // The worker may have written decision records. Re-index before the
      // gates run, so a stale index never reaches the next task.
      refreshAdrIndex(cwd);

      // Captured before the gates, because a gate is allowed to write files
      // (a formatter, a snapshot update) and the diff the reviewer will be
      // shown is the one that matters for the finding it makes.
      this.phase(task.id, attempt, 'collecting_diff');
      this.captureDiff(ctx, task.id, attempt, evidence);

      const gateResults =
        gates.length > 0
          ? await runGates(gates, cwd, this.opts.signal, this.gateObserver(ctx, task.id, attempt))
          : [];
      ctx.lastGateResults = gateResults;
      for (const gate of gateResults) {
        if (gate.stdoutPath) evidence.push(gate.stdoutPath);
        if (gate.stderrPath) evidence.push(gate.stderrPath);
      }
      this.emit({ type: 'gates_done', taskId: task.id, attempt, results: gateResults });
      journal.event('gates_done', {
        taskId: task.id,
        attempt,
        phase: 'gate' satisfies Phase,
        results: gateResults.map((g) => ({
          name: g.name,
          ok: g.ok,
          exitCode: g.exitCode,
          command: g.command,
          durationMs: g.durationMs,
          skipped: g.skipped,
          stdoutPath: g.stdoutPath,
          stderrPath: g.stderrPath,
        })),
      });

      const failed = blockingFailures(gateResults, gates);
      allGatesPassed &&= gateResults.every((gate) => gate.ok || gate.skipped);
      if (failed.length > 0) {
        record('gate_failed', { gates: gateResults });
        feedback = ctx.lastFeedback = failed.map((g) => ({
          kind: 'gate' as const,
          source: g.name,
          detail: g.output || `exited ${g.exitCode} with no output`,
        }));
        this.recordDecision(task.id, attempt, {
          outcome: 'gate_failed',
          next: attempt < config.policy.max_attempts ? 'retry' : 'block',
          reason: failed.map((g) => `${g.name} exited ${g.exitCode}`).join(', '),
          gates: failed.map((g) => ({
            name: g.name,
            command: g.command,
            exitCode: g.exitCode,
            stdoutPath: g.stdoutPath,
            stderrPath: g.stderrPath,
          })),
          evidence,
        });
        continue;
      }

      // Detected before the review, because it changes what the review is
      // told to do: a test that moves with the implementation is the one thing
      // a reviewer must not take on trust.
      // Read once and used twice: the files this diff touches decide both what
      // the reviewer is warned about and, afterwards, which of its findings
      // survive. Both have to be looking at the same tree the reviewer will.
      const pendingFiles = git.pendingFiles(cwd);
      const touchedProtected = protectedAmong(pendingFiles, config.policy.protected_paths);
      if (touchedProtected.length > 0) {
        store.setStatus(task.id, 'running', { protectedPaths: touchedProtected });
        this.refreshBoard();
        journal.event('protected_paths_touched', {
          taskId: task.id,
          attempt,
          files: touchedProtected,
        });
        this.emit({ type: 'protected_touched', taskId: task.id, files: touchedProtected });
      }
      const callout =
        touchedProtected.length > 0 ? protectedPathsCallout(touchedProtected) : undefined;

      let passed: Partial<AttemptRecord>;
      let landedOverReview: TaskRecord['landedOverReview'];
      if (wantsReview && this.reviewer) {
        // The builder's spend this attempt is real but not yet in the store.
        const reviewAllowance = this.budget(task.id, run.costUsd);
        if (reviewAllowance.hit) {
          // Recorded, so the builder's cost lands in the totals; then the task
          // stops the way an interrupted one does — stashed and reported.
          record('review_failed', { gates: gateResults, stoppedBy: 'cost_ceiling' });
          this.recordDecision(task.id, attempt, {
            outcome: 'review_failed',
            next: 'block',
            reason: `${reviewAllowance.hit.reason} before review — the work is unreviewed`,
            evidence,
          });
          ctx.costStop = reviewAllowance.hit;
          break;
        }
        this.phase(task.id, attempt, 'review', this.reviewer.label);
        this.grant(task.id, run.costUsd, reviewAllowance.remaining);
        const review = await this.invokeReview({
          ctx,
          task,
          attempt,
          gateCommands,
          callout,
          evidence,
          changedFiles: pendingFiles,
          spentUsd: run.costUsd,
          ...(reviewAllowance.remaining !== undefined ? { maxBudgetUsd: reviewAllowance.remaining } : {}),
        });
        if (review.budgetExceeded) {
          ctx.costStop = this.exhausted(task.id, run.costUsd + review.costUsd, reviewAllowance.binding);
        }
        this.emit({
          type: 'review_done',
          taskId: task.id,
          attempt,
          findings: review.findings.length,
          blocking: review.blocking.length,
          details: review.findings,
          ...(review.error ? { error: review.error } : {}),
          ...(review.findingsPath ? { findingsPath: review.findingsPath } : {}),
          ...(review.rawPath ? { rawPath: review.rawPath } : {}),
        });
        this.noteCost(costQualityOf(review));
        journal.event('review_done', {
          taskId: task.id,
          attempt,
          phase: 'review' satisfies Phase,
          findings: review.findings,
          blocking: review.blocking.length,
          error: review.error,
          findingsPath: review.findingsPath,
          rawPath: review.rawPath,
        });

        if (review.error) {
          // Another lane stopped the run for an unavailable provider while
          // this review was in flight. The task pauses for the resume like
          // every other lane does, with this attempt's spend kept, instead of
          // being blocked on an error that came after the stop.
          if (this.providerWait.reason) {
            store.addTaskCost(task.id, run.costUsd + review.costUsd);
            this.providerWait.check();
          }
          // A reviewer that cannot run must not be a silent pass. It is also
          // not the builder's fault, so it does not consume a retry as a code
          // failure — it is surfaced and the task is blocked.
          store.addAttempt(task.id, {
            attempt,
            agentCostUsd: run.costUsd,
            reviewCostUsd: review.costUsd,
            durationMs: Date.now() - attemptStart,
            gates: gateResults,
            reviewFindings: 0,
            blockingFindings: 0,
            outcome: 'review_failed',
            ...(artifactsDir ? { artifactsDir } : {}),
          });
          this.recordDecision(task.id, attempt, {
            outcome: 'review_failed',
            next: 'block',
            reason: `reviewer could not run: ${review.error}`,
            evidence,
          });
          return this.blockTask(task, `reviewer could not run: ${review.error}`, adrsBefore, ctx);
        }

        let blocking = review.blocking;
        let reviewCostUsd = review.costUsd;

        // Second opinion, but only where it changes the outcome.
        //
        // On the last attempt a blocking finding does not cost a retry, it
        // costs the work: everything gets stashed. And a reviewer is not an
        // oracle — one was observed inventing a blocker ("the test file was
        // modified" when git showed it untouched), then withdrawing it when
        // asked again with nothing changed. Re-asking once, when the gates
        // are green and the alternative is throwing the work away, is worth
        // one extra review call.
        const lastChance = attempt === config.policy.max_attempts;
        const wantsSecond = blocking.length > 0 && lastChance && config.policy.review_second_opinion;
        // A second opinion is a review like any other and gets the same check.
        // Without the budget for it the first finding stands.
        const secondAllowance = this.budget(task.id, run.costUsd + reviewCostUsd);
        if (wantsSecond && secondAllowance.hit) {
          journal.event('second_opinion_skipped', {
            taskId: task.id,
            attempt,
            reason: secondAllowance.hit.reason,
          });
          if (secondAllowance.hit.scope === 'run') ctx.costStop = secondAllowance.hit;
        }
        if (wantsSecond && !secondAllowance.hit) {
          this.emit({ type: 'second_opinion', taskId: task.id, attempt });
          this.phase(task.id, attempt, 'second_opinion', this.reviewer.label);
          this.grant(task.id, run.costUsd + reviewCostUsd, secondAllowance.remaining);
          const second = await this.invokeReview({
            ctx,
            task,
            attempt,
            gateCommands,
            callout,
            evidence,
            changedFiles: pendingFiles,
            second: true,
            spentUsd: run.costUsd + reviewCostUsd,
            ...(secondAllowance.remaining !== undefined ? { maxBudgetUsd: secondAllowance.remaining } : {}),
          });
          this.noteCost(costQualityOf(second));
          if (second.budgetExceeded) {
            ctx.costStop = this.exhausted(
              task.id,
              run.costUsd + reviewCostUsd + second.costUsd,
              secondAllowance.binding,
            );
          }
          reviewCostUsd += second.costUsd;
          journal.event('second_opinion', {
            taskId: task.id,
            attempt,
            phase: 'second_opinion' satisfies Phase,
            firstFindings: review.blocking,
            secondFindings: second.blocking,
            error: second.error,
            findingsPath: second.findingsPath,
            rawPath: second.rawPath,
            withdrawn: !second.error && second.blocking.length === 0,
          });
          // Only a clean second read overturns the block. An unreadable one
          // is not evidence of anything, so the original finding stands.
          if (!second.error && second.blocking.length === 0) {
            blocking = [];
            this.emit({
              type: 'review_done',
              taskId: task.id,
              attempt,
              findings: second.findings.length,
              blocking: 0,
              details: second.findings,
              ...(second.findingsPath ? { findingsPath: second.findingsPath } : {}),
            });
          }
        }

        passed = {
          gates: gateResults,
          reviewCostUsd,
          reviewFindings: review.findings.length,
          blockingFindings: blocking.length,
        };
        if (blocking.length > 0) {
          ctx.reviewRounds.push(blocking);
          if (config.policy.on_review_churn === 'land') {
            if (!review.findingsPath) reviewsWithoutArtifacts.push({ attempt, findings: review.findings });
            if (lastChance && allGatesPassed && !ctx.costStop && !this.opts.signal?.aborted &&
                ctx.reviewRounds.length === attempt) {
              const churn = detectNonConvergence(ctx.reviewRounds);
              if (churn) {
                this.providerWait.check();
                this.recordNonConvergence(task.id, churn);
                landedOverReview = this.reviewLanding(task.id, churn, ctx.reviewRounds, reviewsWithoutArtifacts);
              }
            }
          }
          if (!landedOverReview) {
            record('review_failed', passed);
            feedback = ctx.lastFeedback = [
              {
                kind: 'review',
                source: this.reviewer.label,
                detail: formatFindings(blocking),
              },
            ];
            this.recordDecision(task.id, attempt, {
              outcome: 'review_failed',
              next: lastChance ? 'block' : 'retry',
              reason: formatFindings(blocking),
              blocking,
              evidence,
            });
            continue;
          }
        }
      } else {
        passed = { gates: gateResults };
      }

      if (ctx.lane) {
        // Landing is part of the attempt: a conflict with work that landed
        // meanwhile, or gates that fail on the combination, is a failed
        // attempt like any other — fed back, and retried from the new tip.
        const landing = await this.laneLand(
          task, attempt, ctx, adrsBefore, evidence,
          (outcome, extra) => record(outcome, { ...passed, ...extra }),
          landedOverReview,
        );
        if (landing.landed) return 'done';
        feedback = ctx.lastFeedback = landing.feedback;
        // A conflict or failed combined-tree gate is now the final failure.
        if (landedOverReview) ctx.reviewRounds = [];
        continue;
      }

      const outcome = landedOverReview ? 'review_failed' : 'passed';
      record(outcome, passed);
      this.recordDecision(task.id, attempt, {
        outcome,
        next: 'commit',
        ...(landedOverReview ? { blocking: ctx.reviewRounds.at(-1)! } : {}),
        evidence,
      });
      return this.completeTask(task, attempt, adrsBefore, ctx, landedOverReview);
    }

    this.providerWait.check();
    // Interrupted, in a lane: left running, with its worktree, for a resume
    // to discard and restart. Blocking it would park half a builder's work as
    // if it had failed on its merits, and spend a replan on it.
    if (ctx.lane && this.opts.signal?.aborted && !ctx.costStop) {
      this.lanes?.grants.delete(task.id);
      journal.event('task_interrupted', { taskId: task.id, worktree: ctx.lane.worktree });
      return 'running';
    }

    // Every attempt reached review and blocked there, each time on something
    // new: the work kept passing its gates while the bar kept moving.
    if (!ctx.costStop && ctx.reviewRounds.length === config.policy.max_attempts) {
      ctx.nonConvergence = detectNonConvergence(ctx.reviewRounds);
    }
    if (ctx.nonConvergence) this.recordNonConvergence(task.id, ctx.nonConvergence);

    return this.blockTask(
      task,
      ctx.costStop
        ? `${ctx.costStop.reason} — stopped after ${store.task(task.id).attempts.length} attempt(s), before the task passed`
        : ctx.nonConvergence
          ? `reviewer not converging: gates passed on all ${ctx.nonConvergence.attempts} attempts, ` +
            `and each review blocked on new findings (${ctx.nonConvergence.blockingPerAttempt.join(', ')}), ` +
            `none repeated from an earlier attempt`
          : `no attempt passed verification in ${config.policy.max_attempts} attempts`,
      adrsBefore,
      ctx,
    );
  }

  private recordNonConvergence(taskId: string, churn: NonConvergence): void {
    this.opts.journal.event('review_not_converging', {
      taskId,
      attempts: churn.attempts,
      blockingPerAttempt: churn.blockingPerAttempt,
      blockingSeverity: this.opts.config.policy.blocking_severity,
    });
  }

  private reviewLanding(
    taskId: string,
    churn: NonConvergence,
    rounds: ReviewFinding[][],
    reviewsWithoutArtifacts: Array<{ attempt: number; findings: ReviewFinding[] }>,
  ): NonNullable<TaskRecord['landedOverReview']> {
    const { cwd, runId, journal, config } = this.opts;
    const redactor = new Redactor(config.observability.redact_patterns);
    // Keep the parsed reviews required by followup even with general artifacts off.
    // The fallback store creates its run directory when constructed, so its
    // destinations are checked first: a linked `.kalfa/runs` must not get one.
    let artifacts = this.opts.artifacts;
    const runDirectory = artifacts?.dir ?? join(cwd, relative(cwd, dirname(journal.path)), 'runs', runId);
    const evidenceDir = join(runDirectory, 'artifacts', safe(taskId));
    checkedTreePath(cwd, evidenceDir, 'directory');
    for (const { attempt } of reviewsWithoutArtifacts) {
      checkedTreePath(cwd, join(evidenceDir, String(attempt), 'review.findings.json'));
    }
    artifacts ??= new ArtifactStore(cwd, runId, redactor, relative(cwd, dirname(journal.path)));
    for (const { attempt, findings } of reviewsWithoutArtifacts) {
      artifacts.writeJson(taskId, attempt, 'review.findings.json', { findings });
    }
    return {
      attempts: churn.attempts,
      blockingSeverity: config.policy.blocking_severity,
      findings: rounds.flatMap((round) => round.map((finding) =>
        redactor.redact(formatFindings([{ ...finding, suggestion: '' }])).text.replace(/\s+/g, ' '))),
      evidenceDir: artifacts.rel(evidenceDir),
    };
  }

  private markTaskDone(
    taskId: string,
    extra: Partial<TaskRecord>,
    landedOverReview?: TaskRecord['landedOverReview'],
  ): void {
    this.opts.store.setStatus(taskId, 'done', { ...extra, ...(landedOverReview ? { landedOverReview } : {}) });
    if (landedOverReview) {
      const { attempts, findings } = landedOverReview;
      this.opts.journal.event('task_landed_over_review', { taskId, attempts, findings });
    }
  }

  /** The commit message a passed task lands with. */
  private commitMessage(task: Task, attempt: number): string {
    return [
      `${task.id}: ${task.title}`,
      '',
      task.details.trim().slice(0, 500),
      '',
      `kalfa-run: ${this.opts.runId}`,
      `kalfa-attempts: ${attempt}`,
    ]
      .join('\n')
      .trim();
  }

  private completeTask(
    task: Task,
    attempt: number,
    adrsBefore: number,
    ctx: TaskContext,
    landedOverReview?: TaskRecord['landedOverReview'],
  ): TaskStatus {
    const { config, journal } = this.opts;
    const cwd = ctx.dir;
    const adrsWritten = Math.max(0, readAdrs(cwd).length - adrsBefore);
    const artifactsDir = this.artifactsDir(task.id, attempt);

    if (!config.policy.commit_per_task) {
      this.markTaskDone(task.id, { adrsWritten }, landedOverReview);
      this.refreshBoard();
      journal.event('task_done', { taskId: task.id, attempt, artifactsDir });
      this.emit({
        type: 'task_done',
        taskId: task.id,
        status: 'done',
        ...(artifactsDir ? { artifactsDir } : {}),
      });
      return 'done';
    }

    this.phase(task.id, attempt, 'commit');

    const commit = git.commitAll(cwd, this.commitMessage(task, attempt));
    this.markTaskDone(task.id, { adrsWritten, ...(commit ? { commit } : {}) }, landedOverReview);
    this.refreshBoard();
    journal.event('task_done', { taskId: task.id, attempt, commit, artifactsDir });
    this.emit({
      type: 'task_done',
      taskId: task.id,
      status: 'done',
      ...(commit ? { commit } : {}),
      ...(artifactsDir ? { artifactsDir } : {}),
    });
    return 'done';
  }

  /**
   * What the human needs in order to adjudicate, in the morning, in a minute.
   *
   * A live run produced a reviewer blocker that was simply false — it claimed
   * a test file had been modified when git showed it untouched. The builder
   * rebutted it correctly, and Kalfa threw the rebuttal away: BLOCKED.md said
   * only "no attempt passed verification". Whoever read that had no way to
   * know the work was fine and the reviewer was wrong.
   *
   * So the last thing that stopped it, and the worker's answer to it, are
   * both recorded. Gate status is called out separately because "gates green,
   * review blocked" is the shape of a disputed finding.
   */
  private blockedDetail(ctx: TaskContext): string | undefined {
    const parts: string[] = [];

    if (ctx.lastGateResults.length > 0) {
      const failed = ctx.lastGateResults.filter((g) => !g.ok && !g.skipped).map((g) => g.name);
      parts.push(
        failed.length === 0
          ? 'GATES: all passed on the final attempt.'
          : `GATES: failed — ${failed.join(', ')}`,
      );
    }

    for (const item of ctx.lastFeedback) {
      parts.push(`${item.kind.toUpperCase()} (${item.source}):\n${item.detail.slice(0, 1500)}`);
    }

    // Where the untruncated version of everything above lives. Each section of
    // this report is a summary of a file, and the operator adjudicating a
    // disputed blocker at 9am needs the file, not the summary.
    if (ctx.lastArtifactsDir) {
      parts.push(
        [
          `FULL EVIDENCE: ${ctx.lastArtifactsDir}/`,
          // This report is committed in the worktree; the evidence is not.
          ...(this.workDir !== this.opts.cwd ? [`  (paths are under ${this.opts.cwd})`] : []),
          ...[...new Set(ctx.lastEvidence)].map((path) => `  ${path}`),
        ].join('\n'),
      );
    }

    if (ctx.lastReport) {
      parts.push(
        `WORKER'S FINAL REPORT:\n${ctx.lastReport.slice(0, 1500)}\n\n` +
          `If the worker is right and the blocker above is wrong, ` +
          // The recovery hint has to match reality. It once told a tired
          // operator the work was in the stash when the stash was empty,
          // sending them to look in the wrong place at the worst moment.
          (ctx.lastStashRef
            ? `the work is in the stash below and only needs committing.`
            : ctx.lane?.parkedBranch
              ? `the work is on the branch below and only needs bringing over.`
              : `check \`git log\` and \`git status\` for where the work ended up — ` +
                `nothing was stashed for this task.`),
      );
    }

    return parts.length > 0 ? parts.join('\n\n') : undefined;
  }

  private blockTask(
    task: Task,
    reason: string,
    adrsBefore: number,
    ctx: TaskContext,
  ): TaskStatus | Promise<TaskStatus> {
    // In a lane the report and the board go to the run worktree, which other
    // lanes are landing into: serialized like every other write there.
    if (ctx.lane && this.lanes) {
      const lanes = this.lanes;
      return lanes.lock.run(async () => {
        const status = this.blockTaskNow(task, reason, adrsBefore, ctx);
        this.laneDiscard(task, ctx);
        return status;
      });
    }
    return this.blockTaskNow(task, reason, adrsBefore, ctx);
  }

  /**
   * What to do about a review that did not converge. The findings may all be
   * real; what the report must not do is read like the work was broken.
   */
  private nonConvergenceDetail(nc: NonConvergence): string {
    const severity = this.opts.config.policy.blocking_severity;
    const lines = [
      `REVIEW NOT CONVERGING: the gates passed on all ${nc.attempts} attempts and every review blocked, ` +
        `each time on findings no earlier attempt had (${nc.blockingPerAttempt.join(', ')} blocking).`,
      `  The work may be sound and the reviewer finding ever more edge cases. Read the findings below`,
      `  and the evidence before deciding which it is.`,
    ];
    if (severity !== 'blocker') {
      lines.push(
        `  If findings at '${severity}' are not worth blocking on, set in kalfa.yaml:`,
        `    policy:`,
        `      blocking_severity: blocker`,
        `  then resume: kalfa run --run-id ${this.opts.runId}`,
      );
    } else {
      lines.push(
        `  It is already blocking only on 'blocker' findings. Consider narrowing the review with`,
        `  agents.reviewer.system_prompt_append, or tightening the task's details, then resume:`,
        `  kalfa run --run-id ${this.opts.runId}`,
      );
    }
    return lines.join('\n');
  }

  private blockTaskNow(task: Task, reason: string, adrsBefore: number, ctx: TaskContext): TaskStatus {
    const { config, store, journal } = this.opts;
    // Where the report, the board and the bookkeeping commit go. The work
    // itself is in ctx.dir — the same directory, except in a parallel lane.
    const cwd = this.workDir;

    const attempt = store.task(task.id).attempts.length;

    /**
     * Counted here, before the stash, because the stash takes them with it.
     *
     * Only completed tasks used to have their decision records counted, which
     * got the accounting exactly backwards: a task that blocked is the one
     * whose reasoning matters most, and it is also the one whose reasoning is
     * about to be parked in a stash where nobody will look for it. Observed on
     * a benchmark run — the builder hit a plan it could not satisfy, wrote two
     * records totalling 180 lines arguing its way to a decision, and the board
     * reported that the run had produced none.
     */
    const adrsWritten = Math.max(0, readAdrs(ctx.dir).length - adrsBefore);

    let stashRef: string | undefined;
    let blockedBranch: string | undefined;
    if (ctx.lane && this.lanes) {
      // No shared tree to keep clean, and no shared stash stack to put it on:
      // the work is committed onto a branch of its own, by name, where
      // `git log` finds it.
      this.phase(task.id, attempt, 'stash', 'committing the abandoned work to a branch');
      blockedBranch = parkTaskWork(
        ctx.lane,
        this.lanes,
        task.id,
        `kalfa: abandoned work of blocked ${task.id}\n\n${reason}\n\nkalfa-run: ${this.opts.runId}`,
      );
      if (blockedBranch) ctx.lane.parkedBranch = blockedBranch;
    } else if (config.policy.stash_failed_work && !git.isClean(cwd)) {
      this.phase(task.id, attempt, 'stash');
      stashRef = git.stashAll(cwd, `kalfa ${this.opts.runId} blocked ${task.id}`);
    }
    this.phase(task.id, attempt, 'blocked', reason);
    ctx.lastStashRef = stashRef;

    store.setStatus(task.id, 'blocked', {
      reason,
      ...(adrsWritten > 0 ? { adrsWritten } : {}),
      ...(stashRef ? { stashRef } : {}),
      ...(blockedBranch ? { blockedBranch } : {}),
    });
    // After the stash, never before: `git stash push -u` would sweep the
    // board away with the abandoned work, losing the record of the failure.
    this.refreshBoard(true);
    journal.event('task_blocked', {
      taskId: task.id,
      attempt,
      reason,
      adrsWritten,
      stashRef,
      ...(blockedBranch ? { blockedBranch } : {}),
      artifactsDir: ctx.lastArtifactsDir,
      evidence: [...new Set(ctx.lastEvidence)],
    });
    const detail = [
      ctx.nonConvergence ? this.nonConvergenceDetail(ctx.nonConvergence) : undefined,
      this.blockedDetail(ctx),
      // The records are the worker's own account of why it did what it did,
      // and on a blocked task they are inside the stash rather than the tree.
      // A report that points at the stash without saying they are in it sends
      // the reader straight past the reasoning.
      adrsWritten > 0
        ? `DECISIONS RECORDED: ${adrsWritten} — the worker's own account of its choices.\n` +
          (stashRef
            ? `  In the stash below, under docs/adr/. They are not in your tree.`
            : blockedBranch
              ? `  On the branch below, under docs/adr/. They are not on the run branch.`
              : `  See docs/adr/.`)
        : undefined,
      blockedBranch
        ? [
            `ABANDONED WORK: committed to branch ${blockedBranch}`,
            `  git log -p ${this.lanes?.runBranch ?? 'HEAD'}..${blockedBranch}`,
            `                          see it`,
            `  git cherry-pick ${this.lanes?.runBranch ?? 'HEAD'}..${blockedBranch}`,
            `                          bring it onto the branch you are on`,
          ].join('\n')
        : undefined,
      stashRef
        ? [
            `ABANDONED WORK: parked in stash ${stashRef}`,
            `  git stash list          find it`,
            // By sha, not `stash@{0}` and never `pop`: the stash stack is
            // shared by every worktree of the repository, and the top entry
            // may by now be someone else's.
            `  git stash apply ${stashRef}`,
            `                          bring it back into the working tree`,
          ].join('\n')
        : undefined,
    ]
      .filter(Boolean)
      .join('\n\n');
    journal.recordBlocked(task.id, task.title, reason, detail || undefined, cwd);
    ctx.blockDetail = detail || undefined;
    // BLOCKED.md is written after the stash on purpose: the report must survive
    // even though the work it describes was parked.
    this.commitBookkeeping(`kalfa: blocked ${task.id}`);
    this.emit({
      type: 'task_done',
      taskId: task.id,
      status: 'blocked',
      reason,
      ...(ctx.lastArtifactsDir ? { artifactsDir: ctx.lastArtifactsDir } : {}),
    });
    return 'blocked';
  }
}
