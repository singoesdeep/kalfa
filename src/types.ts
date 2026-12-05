/** Shared runtime types. Config/plan shapes live with their zod schemas. */

import type { ProviderFailure } from './agents/provider-failure.js';

export type TaskStatus = 'pending' | 'running' | 'done' | 'blocked' | 'skipped';

/**
 * What the run is doing right now.
 *
 * A live run used to be legible only in retrospect: `builder ok`, `gate pass`,
 * `review 2 blocking`, and between those lines minutes of silence in which the
 * operator could not tell working from stalled. Naming the phase is what makes
 * "which process is running, on what" answerable at any instant.
 */
export type Phase =
  | 'preparing'
  | 'builder'
  | 'collecting_diff'
  | 'gate'
  | 'review'
  | 'second_opinion'
  | 'retry'
  | 'commit'
  | 'stash'
  | 'blocked'
  /** Parallel lanes: cutting the task's own worktree and running setup in it. */
  | 'worktree'
  /** Parallel lanes: rebasing onto the run branch, landing, re-running gates. */
  | 'landing';

export const PHASE_LABEL: Record<Phase, string> = {
  worktree: 'preparing its worktree',
  landing: 'landing on the run branch',
  preparing: 'preparing prompt',
  builder: 'builder running',
  collecting_diff: 'collecting diff',
  gate: 'running gate',
  review: 'reviewer running',
  second_opinion: 'reviewer running (second opinion)',
  retry: 'persisting retry',
  commit: 'committing',
  stash: 'stashing abandoned work',
  blocked: 'writing block report',
};

/** Why an attempt failed, fed back verbatim into the next attempt's prompt. */
export interface Feedback {
  kind: 'gate' | 'review' | 'agent';
  /** Human/agent-readable label, e.g. "typecheck" or "reviewer". */
  source: string;
  detail: string;
}

/**
 * How much a cost figure can be trusted.
 *
 * - `reported`: the vendor's CLI said what it charged (claude).
 * - `estimated`: the CLI reported tokens, and Kalfa multiplied them by a price
 *   table (codex). Right order of magnitude, not a bill.
 * - `unknown`: nothing usable was reported; the figure is 0 and any total it
 *   joins is a floor.
 */
export type CostQuality = 'reported' | 'estimated' | 'unknown';

/**
 * The quality of a run's cost, from whichever field it carries.
 *
 * `costKnown` predates the three states and is still accepted, so a stub or a
 * caller written against it keeps meaning what it meant: known is reported,
 * not known is unknown.
 */
export function costQualityOf(run: { costQuality?: CostQuality | undefined; costKnown?: boolean | undefined }): CostQuality {
  if (run.costQuality) return run.costQuality;
  return run.costKnown === false ? 'unknown' : 'reported';
}

export interface AgentRun {
  /** A diagnosis from the provider's error output. */
  providerFailure?: ProviderFailure;
  /** Final assistant message. */
  text: string;
  ok: boolean;
  costUsd: number;
  /** See CostQuality. Preferred over costKnown; absent means derive from it. */
  costQuality?: CostQuality;
  /**
   * Whether costUsd is real or a placeholder. Superseded by costQuality and
   * kept so existing callers and stubs still type-check; an estimate counts
   * as known. Read both through costQualityOf.
   */
  costKnown?: boolean;
  /**
   * True when the invocation stopped because it reached the budget it was
   * given — `--max-budget-usd` for claude, the estimate ceiling for codex.
   * The runner treats that as the ceiling being hit, not as a code failure.
   */
  budgetExceeded?: boolean;
  durationMs: number;
  /** Provider session id, when the provider reports one. */
  sessionId?: string;
  /** Non-zero exit or transport failure, as opposed to a task-level failure. */
  error?: string;
  /**
   * Something went wrong that the run survived anyway.
   *
   * Distinct from `error`, which means the run did not get what it needed. A
   * note means it did, by a route worth knowing about — an agent that had to
   * be killed after producing its answer costs the full timeout on every task
   * it does that on, which is a thing to fix rather than to absorb quietly.
   */
  note?: string;
  /** The command line Kalfa actually spawned, for the operator to reproduce. */
  commandLine?: string;
  /** OS process id, so a live run can be inspected with the usual tools. */
  pid?: number;
  /** Repo-relative artifact paths holding the untruncated transcript. */
  stdoutPath?: string;
  stderrPath?: string;
  /** Tool/command activity, when the vendor CLI reports any. */
  toolEventsPath?: string;
  /**
   * False when the provider gives no tool-level visibility at all.
   *
   * Recorded rather than glossed over: an operator watching a codex reviewer
   * sit silent for four minutes deserves to know that the silence is the CLI's
   * limitation and not a hang.
   */
  toolEventsSupported: boolean;
  /** Wall-clock of the last byte the child produced — a liveness heartbeat. */
  lastOutputAt?: string;
}

/** One tool call or shell command a builder made, as far as the CLI reports it. */
export interface ToolEvent {
  at: string;
  /** 'Bash', 'Edit', 'Read', ... — the vendor's own tool name. */
  name: string;
  /** A one-line rendering of the arguments: the command, the file path. */
  detail?: string;
}

export interface GateResult {
  name: string;
  ok: boolean;
  exitCode: number;
  /** Trimmed combined output — what the next attempt gets to read. */
  output: string;
  durationMs: number;
  /** True when the gate never ran because an earlier required gate failed. */
  skipped?: boolean;
  /** The exact shell command, so the operator can run it themselves. */
  command?: string;
  /** Repo-relative artifact paths holding the full, untrimmed streams. */
  stdoutPath?: string;
  stderrPath?: string;
  /** True when `output` above is a tail of something longer. */
  truncated?: boolean;
}

/**
 * What kind of claim a finding is making, as the reviewer classifies it.
 *
 * `file_changed` means "this diff did something to `file`" — the one class of
 * claim git can settle on its own, and the class a fabricated blocker falls
 * into. Everything else is `other`: a change that is missing, a caller that
 * should have been updated, a concern about behaviour. Those are checked by no
 * one but you.
 */
export type ReviewClaim = 'file_changed' | 'other';

/** What git had to say about a finding's claim. See src/review/claims.ts. */
export interface ClaimCheck {
  status: 'supported' | 'unsupported' | 'unverifiable';
  /** One line of why, so a discarded finding is never merely asserted away. */
  reason?: string;
}

export interface ReviewFinding {
  severity: 'blocker' | 'major' | 'minor';
  summary: string;
  // Explicitly `| undefined`: these arrive from a parsed JSON payload where an
  // absent key and a present-but-undefined key are the same thing.
  file?: string | undefined;
  line?: number | undefined;
  suggestion?: string | undefined;
  /** How the reviewer classified its own claim. Absent means unclassified. */
  claim?: ReviewClaim | undefined;
  /** Kalfa's mechanical verdict on it. Attached after parsing, never by the model. */
  check?: ClaimCheck | undefined;
}

export interface ReviewResult {
  findings: ReviewFinding[];
  /**
   * Findings at or above the configured blocking severity.
   *
   * Never includes a finding git refuted — see `discarded`.
   */
  blocking: ReviewFinding[];
  /**
   * Findings dropped because the diff does not contain what they claim it does.
   *
   * Reported everywhere and enforced nowhere. A reviewer that invents a change
   * is worth knowing about even on a task that then passes.
   */
  discarded: ReviewFinding[];
  costUsd: number;
  /** See AgentRun.costQuality. */
  costQuality?: CostQuality;
  /** Legacy form of costQuality — see AgentRun.costKnown. */
  costKnown?: boolean;
  /** The reviewer stopped because it reached its budget — see AgentRun.budgetExceeded. */
  budgetExceeded?: boolean;
  durationMs: number;
  /** Set when the reviewer itself failed to run or returned unparseable output. */
  error?: string;
  /** Set when the review succeeded by a route worth reporting — see AgentRun.note. */
  note?: string;
  /** Repo-relative path to the reviewer's untruncated response. */
  rawPath?: string;
  /** Repo-relative path to the parsed findings, every severity included. */
  findingsPath?: string;
}

export interface AttemptRecord {
  attempt: number;
  agentCostUsd: number;
  reviewCostUsd: number;
  durationMs: number;
  gates: GateResult[];
  reviewFindings: number;
  blockingFindings: number;
  outcome: 'passed' | 'gate_failed' | 'review_failed' | 'agent_failed';
  /**
   * Set when a cost ceiling ended the attempt before its review ran. The
   * outcome stays one of the four above, so older readers still parse it;
   * this says why there were no findings.
   */
  stoppedBy?: 'cost_ceiling';
  /**
   * Parallel lanes: the attempt passed its own gates and review, then failed
   * to land. `conflict` — it did not rebase onto work that landed meanwhile;
   * `reverted` — it landed, the gates failed on the combined tree, and it was
   * reverted. The outcome is `gate_failed` either way, so older readers parse it.
   */
  landing?: 'conflict' | 'reverted';
  /**
   * Where this attempt's complete evidence lives, repo-relative.
   *
   * Recorded on the attempt rather than derived by the reader, so a retry
   * cause in the log, a line in BLOCKED.md and a state file entry all cite the
   * same directory instead of three descriptions of it.
   */
  artifactsDir?: string;
}

export interface TaskRecord {
  id: string;
  status: TaskStatus;
  attempts: AttemptRecord[];
  commit?: string;
  /** Set when status is 'blocked' or 'skipped'. */
  reason?: string;
  /** Stash ref holding the abandoned work, when a blocked task was stashed. */
  stashRef?: string;
  /**
   * Parallel lanes: the branch a blocked task's abandoned work was committed
   * to, instead of a stash. Also used for a resumed task's interrupted work.
   */
  blockedBranch?: string;
  /** Parallel lanes: the task's own worktree, while it is running. */
  worktree?: string;
  /** Test or check files this task modified. Surfaced for human review. */
  protectedPaths?: string[];
  /**
   * Review findings git refuted, one line each.
   *
   * Kept on the task rather than only in the journal because the interesting
   * case is a task that then *passed*: nothing else in the morning would say
   * that the reviewer made a claim about a file it never looked at.
   */
  discardedFindings?: string[];
  landedOverReview?: {
    attempts: number;
    blockingSeverity: ReviewFinding['severity'];
    findings: string[];
    evidenceDir: string;
  };
  /**
   * Decision records this task produced.
   *
   * Kalfa cannot tell whether a task *should* have recorded a decision. It can
   * count, and a run that resolved a dozen tasks without writing one is worth
   * noticing: either the spec left nothing to assume, or assumptions were made
   * silently. Both readings matter, and only the reader can tell them apart.
   */
  adrsWritten?: number;
  costUsd: number;
  durationMs: number;
}

export interface RunRecord {
  /**
   * The shape this record was written in — see src/state/schema.ts.
   *
   * Present so a later CLI can tell an old run it can migrate from one it must
   * refuse. State written before versioning existed is treated as v0 and
   * stamped on first read.
   */
  schemaVersion: number;
  runId: string;
  /** True when some agent could not report its cost, so totals are a floor. */
  costIncomplete?: boolean;
  /**
   * True when some cost in the totals is an estimate from token counts rather
   * than a figure the vendor reported. Additive and optional: state written
   * before it existed simply has no estimates in it.
   */
  costEstimated?: boolean;
  startedAt: string;
  finishedAt?: string;
  planPath: string;
  branch?: string;
  baseCommit?: string;
  /** Repo-relative run directory holding this run's artifacts. */
  runDir?: string;
  /** Set when the run stopped before finishing the plan, with the reason. */
  stoppedEarly?: string;
  /**
   * Where the run worked. Absent means `none` — in the main checkout — which
   * is what every run before worktree isolation did, so an interrupted run
   * from an older Kalfa is resumed the way it was started.
   */
  isolation?: 'worktree' | 'none';
  /** Absolute path of the run's worktree, when `isolation` is `worktree`. */
  worktree?: string;
  /** The branch the run started from, for `git log <base>..<branch>` hints. */
  baseBranch?: string;
  /** When `isolation.setup` last completed in the current worktree. */
  setupCompletedAt?: string;
  /** `policy.parallel` as this run used it, when more than one. */
  parallel?: number;
  /**
   * The run this one follows up, copied from the plan when the run starts.
   * Its chain — itself plus every ancestor by `parentRunId` — is what
   * `policy.max_chain_cost_usd` caps.
   */
  parentRunId?: string;
  tasks: Record<string, TaskRecord>;
  /**
   * The plan this run is executing, when a replan has replaced the one it
   * started with. Absent means `planPath` as loaded at start (revision 0).
   *
   * A resume reads the plan from here, not from the plan file, because the
   * original plan still names the task the replan retired.
   */
  activePlan?: { path: string; revision: number };
  /** Every time the planner was consulted mid-run, in order. */
  replans?: ReplanRecord[];
}

/** One line of a revision: what the planner changed and its stated reason. */
export interface ReplanChange {
  kind: 'rewrite' | 'split' | 'drop' | 'edit' | 'remove_dep' | 'add';
  /** The task the change is about, as it was named before the revision. */
  task: string;
  /** For rewrite/split/add: the ids that replace or are added. */
  into?: string[];
  /** For remove_dep: the dependency edge that was removed. */
  dep?: string;
  why: string;
}

/** The planner being consulted after a task blocked. */
export interface ReplanRecord {
  /** 1-based; the plan file written is `plan.rev-<revision>.json`. */
  revision: number;
  at: string;
  /** The task whose block caused this replan. */
  trigger: { id: string; title: string; reason?: string };
  outcome: 'revised' | 'failed';
  /** One sentence from the planner on what it decided. */
  summary?: string;
  changes: ReplanChange[];
  /** Tasks taken out of the plan by this revision, with titles for the board. */
  retired?: Array<{ id: string; title: string }>;
  /** Dependency-shape warnings on the revised plan (src/plan/deps.ts). */
  warnings?: string[];
  /** Repo-relative path of the revised plan in the run's state directory. */
  planFile?: string;
  /** Repo-relative path of the human-readable rationale beside it. */
  rationaleFile?: string;
  /** Why the replan failed, when it did. Dependents were skipped as before. */
  error?: string;
  /** Planner tries, including the repair rounds. */
  tries: number;
  costUsd: number;
}
