import { existsSync, realpathSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { notify, type NotifyEvent } from '../cli/notify.js';
import { findConfigPath, loadConfig, loadPlan } from '../config/load.js';
import { AutopilotSchema, SEVERITY_RANK, type AutopilotConfig, type KalfaConfig } from '../config/schema.js';
import {
  followup, mergeRunFindings, PLAN_FILE, readRunFindings, severityCounts,
} from '../followup/followup.js';
import { LEDGER_FILE, readLedger, type LedgerEntry } from '../followup/ledger.js';
import * as git from '../git/git.js';
import { checkedTreePath } from '../git/tree-path.js';
import { collectGarbage, formatBytes, gcDefaults } from '../gc/gc.js';
import { Journal, type JournalEvent } from '../journal/journal.js';
import { loadRevision, revisionPaths } from '../plan/replan.js';
import { PlanSchema, type Plan } from '../plan/schema.js';
import { Runner, type RunnerOptions, type RunSummary } from '../runner/runner.js';
import { isInside, prepareWorktree, removeRunWorktree, runBranch, worktreePathFor, type Workspace } from '../runner/workspace.js';
import { ArtifactStore } from '../state/artifacts.js';
import { readAncestorState, recordCostUsd } from '../state/chain.js';
import { STATE_DIR, repoRelative } from '../state/dir.js';
import { acquireLock } from '../state/lock.js';
import { Redactor } from '../state/redact.js';
import { makeRunId, readRunRecord, StateStore } from '../state/store.js';
import type { RunRecord } from '../types.js';
import { writeReport, type AutoSummary } from './report.js';
import { autoDir, readChains, saveChain, type AutoRound, type ChainState, type EndReason } from './state.js';
import { watchAutoStop } from './stop.js';

export type { AutoSummary } from './report.js';
export type { ChainState, EndReason } from './state.js';

export interface AutopilotOptions {
  cwd: string;
  config: KalfaConfig;
  /**
   * The explicit `-c` config path, or undefined for the default kalfa.yaml.
   * When it is set, or a default config file exists in `cwd` when the
   * invocation starts, every round reloads the config from it (ADR 0142).
   */
  configPath?: string;
  planPath?: string;
  settings?: Partial<AutopilotConfig>;
  resume?: boolean;
  /**
   * Where a new chain's round zero starts, instead of the user's HEAD and
   * current branch. The user's checkout is never switched. Ignored on resume:
   * the saved chain state wins.
   */
  startPoint?: { sha: string; baseBranch: string };
  signal?: AbortSignal;
  write?: (text: string) => void;
  onEvent?: RunnerOptions['onEvent'];
  onChainEvent?: (event: JournalEvent) => void;
  onRoundStart?: (options: RunnerOptions, workspace: Workspace) => void;
  /**
   * Called once a round's worktree is final for this invocation: after cleanup
   * tried to remove it, or when the chain ends without cleaning it. `kept` is
   * whether the worktree still exists.
   */
  onWorktreeSettled?: (runId: string, kept: boolean) => void;
  run?: (options: RunnerOptions) => Promise<RunSummary>;
  followup?: typeof followup;
  /** Test seam: the collection `isolation.gc.auto` runs when a chain ends. */
  collectGarbage?: typeof collectGarbage;
}

/** A run stop that autopilot records as an interruption; its worktree is kept for resume. */
export const interruptedStop = (reason?: string): boolean => /^(aborted by user|interrupted)\b/i.test(reason ?? '');
const filesFor = (runId: string): string[] => [LEDGER_FILE, `docs/review/findings-${runId}.md`, PLAN_FILE];
const errorMessage = (err: unknown): string => err instanceof Error ? err.message : String(err);
const AUTOPILOT_REQUIREMENT = 'autopilot requires worktree isolation and commits on separate run branches';
const meetsAutopilotRequirements = (config: KalfaConfig): boolean =>
  config.isolation.mode === 'worktree' && !config.policy.use_current_branch && config.policy.commit_per_task;

/** The full commit sha `sha` names, or a clear error when it does not resolve to a commit. */
function verifyStartPoint(cwd: string, sha: string): string {
  try {
    if (!sha || sha.startsWith('-')) throw new Error('not a revision');
    return git.verifyCommit(cwd, sha);
  } catch {
    throw new Error(`autopilot start point ${JSON.stringify(sha)} does not resolve to a commit`);
  }
}

function nextRound(
  cwd: string, config: KalfaConfig, branchTemplate: string, startPoint: string, parentRunId?: string,
): AutoRound {
  // Normal ids have one-second precision. Fast rounds can finish in the same second.
  const now = Date.now();
  const checkout = git.topLevel(cwd);
  for (let offset = 0; ; offset += 1000) {
    const runId = makeRunId(new Date(now + offset));
    const branch = runBranch({ branch: branchTemplate }, runId);
    const worktree = worktreePathFor(cwd, config.isolation, runId);
    if (isInside(checkout, worktree) || isInside(worktree, checkout)) {
      throw new Error('autopilot requires an isolation.dir outside the user checkout');
    }
    if (git.branchExists(cwd, branch) || existsSync(worktree) ||
        existsSync(join(cwd, STATE_DIR, 'runs', runId)) || existsSync(join(autoDir(cwd), `${runId}.json`))) continue;
    return {
      runId, branch, startPoint, worktree, ...(parentRunId ? { parentRunId } : {}),
      status: 'pending', costUsd: 0, done: 0, blocked: [], protected: [],
      raised: 0, fixed: 0, rejected: 0, open: severityCounts([]), openAtThreshold: 0, openIds: [],
    };
  }
}

function assertIsolated(checkout: string, worktree: string): void {
  if (isInside(checkout, worktree) || isInside(worktree, checkout)) {
    throw new Error('autopilot requires a worktree outside the user checkout');
  }
}

function runWorktree(cwd: string, round: AutoRound): Workspace {
  const checkout = git.topLevel(cwd);
  assertIsolated(checkout, round.worktree);
  const workspace = prepareWorktree({
    repo: cwd, runId: round.runId, policy: { branch: round.branch }, isolation: { dir: null },
    recordedPath: round.worktree, startPoint: round.startPoint,
  });
  const workDir = realpathSync.native(workspace.workDir);
  assertIsolated(checkout, workDir);
  return { ...workspace, workDir };
}

function captureTasks(round: AutoRound, record?: RunRecord, summary?: RunSummary): void {
  if (summary) round.costUsd = summary.costUsd;
  else if (record) round.costUsd = recordCostUsd(record);
  if (!record) return;
  const tasks = Object.values(record.tasks);
  round.done = summary?.counts.done ?? tasks.filter((task) => task.status === 'done').length;
  round.blocked = tasks.filter((task) => task.status === 'blocked').map((task) => {
    const parked = task.blockedBranch ?? task.stashRef ?? task.worktree;
    return { taskId: task.id, ...(task.reason ? { reason: task.reason } : {}), ...(parked ? { parked } : {}) };
  });
  round.protected = tasks.filter((task) => task.protectedPaths?.length)
    .map((task) => ({ taskId: task.id, paths: task.protectedPaths! }));
}

function collectFindings(
  cwd: string, chain: ChainState, round: AutoRound, index: number, selected: (entry: LedgerEntry) => boolean,
): void {
  checkedTreePath(round.worktree, LEDGER_FILE);
  const ledger = readLedger(round.worktree);
  const collected = readRunFindings(cwd, round.runId);
  const previous = new Set(chain.runs[index - 1]?.openIds);
  const merged = mergeRunFindings(ledger, collected, index + 1).ledger.findings;
  round.raised = collected.findings.length;
  round.fixed = merged.filter((entry) => previous.has(entry.id) && entry.status === 'fixed').length;
  round.rejected = merged.filter((entry) => previous.has(entry.id) && entry.status === 'rejected').length;
  const runIds = new Set(chain.runs.map((run) => run.runId));
  chain.residual = merged.filter((entry) => entry.status === 'open' && runIds.has(entry.runId));
  round.open = severityCounts(chain.residual);
  round.openIds = chain.residual.map((entry) => entry.id);
  round.openAtThreshold = chain.residual.filter(selected).length;
}

function chainLimit(chain: ChainState, index: number, findingsKnown: boolean): EndReason | undefined {
  if (findingsKnown && chain.runs[index]!.openAtThreshold === 0) return 'converged';
  if (index >= chain.settings.max_rounds) return 'max_rounds';
  const threshold = chain.settings.stall_rounds;
  if (findingsKnown && index >= threshold && chain.runs.slice(-threshold).every(
    (run, offset) => run.openAtThreshold >= chain.runs[index - threshold + offset]!.openAtThreshold,
  )) return 'stalled';
  if (chain.settings.max_cost_usd !== null && totalCost(chain) >= chain.settings.max_cost_usd) return 'cost';
  return undefined;
}

const totalCost = (chain: ChainState): number => chain.runs.reduce((sum, run) => sum + run.costUsd, 0);

/**
 * Round zero's plan (ADR 0099): the snapshot saved when the chain started. The
 * file at `planPath` may since hold another run's plan. A chain saved before
 * snapshots recovers the plan from the round's `plan.rev-0.json` when a replan
 * wrote one (the runner then restores the active revision itself), and
 * otherwise may only load the file while round zero has no saved run state,
 * because nothing then shows which plan the round started with. A recovered
 * plan is saved to the chain before any run state exists, so the next resume
 * does not depend on the file again.
 */
function initialPlan(cwd: string, chain: ChainState, round: AutoRound): Plan {
  if (chain.plan) return PlanSchema.parse(chain.plan);
  const current = readRunRecord(cwd);
  const isCurrent = current?.runId === round.runId;
  let plan: Plan;
  if (isCurrent || readAncestorState(cwd, round.runId)) {
    const zero = revisionPaths(join(cwd, STATE_DIR, 'runs', round.runId), 0).plan;
    if (!existsSync(zero)) throw new Error(missingPlanMessage(cwd, chain, round, isCurrent));
    plan = loadRevision(cwd, zero);
  } else {
    plan = loadPlan(cwd, chain.planPath).plan;
  }
  chain.plan = plan;
  saveChain(cwd, chain);
  return plan;
}

/** How to continue a legacy chain whose round zero started from a plan nothing kept. */
function missingPlanMessage(cwd: string, chain: ChainState, round: AutoRound, isCurrent: boolean): string {
  const problem = `autopilot chain ${chain.chainId} has no saved copy of its initial plan, and ${chain.planPath} ` +
    `may no longer be the plan run ${round.runId} started with`;
  const file = join(autoDir(cwd), `${chain.chainId}.json`);
  const snapshot = `put that plan in the "plan" field of ${file}, then run kalfa auto --resume`;
  if (isCurrent) {
    // `kalfa run` reads its plan from --plan, which defaults to kalfa.plan.json.
    const arg = resolve(cwd, PLAN_FILE) === resolve(cwd, chain.planPath) ? '' : shellArg(chain.planPath);
    // A path no Windows shell can take literally gets the snapshot edit instead (ADR 0112).
    if (arg === undefined) return `${problem}; ${snapshot}`;
    const plan = arg ? ` --plan ${arg}` : '';
    return `${problem}; once that plan is restored there, resume the run with kalfa run --run-id ${round.runId}${plan}`;
  }
  // The run's state is archived, and only an autopilot resume restores an archive.
  return `${problem}, and its task state is archived where only kalfa auto --resume restores it; ${snapshot}`;
}

/**
 * One argument of a command printed for the operator to paste (ADRs 0106, 0112, 0115):
 * POSIX single quotes outside Windows. On Windows, double quotes, which cmd.exe
 * and PowerShell both honour and filenames cannot contain; but inside them
 * PowerShell still expands `$` and backquotes (and treats typographic quotes
 * as quotes) and cmd.exe expands `%` and, with delayed expansion, `!`. An
 * argument holding one of those has no literal rendering for both shells, and
 * the result is undefined. So is one without whitespace that holds a cmd.exe
 * metacharacter (ADR 0115): PowerShell drops the quotes from a whitespace-free
 * argument when it runs npm's `kalfa.cmd` shim, and cmd.exe then consumes `^`
 * or acts on `&`, `|`, `<`, `>` or a parenthesis. Only a space or a tab counts as
 * whitespace there (ADR 0118): JavaScript's `\s` also matches characters such as
 * U+FEFF that PowerShell does not quote around.
 */
function shellArg(arg: string): string | undefined {
  if (process.platform === 'win32') {
    if (/^[A-Za-z0-9_.:\\/-]+$/.test(arg)) return arg;
    if (/[$`%!"\u2018-\u201E]/.test(arg)) return undefined;
    return !/[ \t]/.test(arg) && /[\^&|<>()]/.test(arg) ? undefined : `"${arg}"`;
  }
  return /^[A-Za-z0-9_@%+=:,./-]+$/.test(arg) ? arg : `'${arg.replace(/'/g, `'\\''`)}'`;
}

async function executeRound(
  opts: AutopilotOptions, cwd: string, chain: ChainState, round: AutoRound, index: number, redactor: Redactor,
): Promise<RunSummary> {
  const workspace = runWorktree(cwd, round);
  const { config } = opts;
  const journal = new Journal(cwd, round.runId, STATE_DIR, redactor);
  const planPath = index === 0 ? chain.planPath : join(workspace.workDir, PLAN_FILE);
  const plan = index === 0
    ? initialPlan(cwd, chain, round)
    : PlanSchema.parse(JSON.parse(git.showHeadAt(cwd, round.startPoint, PLAN_FILE)));
  const store = new StateStore(cwd, round.runId, planPath, STATE_DIR, { restoreArchived: true });
  const artifacts = new ArtifactStore(cwd, round.runId, redactor);
  const setup = workspace.action !== 'reused' || !store.run.setupCompletedAt ? config.isolation.setup : [];
  const baseBranch = chain.runs[index - 1]?.branch ?? chain.baseBranch;
  store.setRunMeta({
    isolation: 'worktree', worktree: workspace.workDir, branch: round.branch, baseCommit: round.startPoint,
    ...(baseBranch ? { baseBranch } : {}),
    ...(round.parentRunId ? { parentRunId: round.parentRunId } : {}),
  });
  journal.event('worktree_ready', { action: workspace.action, worktree: workspace.workDir, branch: round.branch });
  const run = opts.run ?? ((options: RunnerOptions) => new Runner(options).run());
  const announce = async (event: NotifyEvent, error?: string): Promise<void> => {
    const warning = await notify(config.notify, {
      event, ...(error ? { error } : {}), runId: round.runId, branch: round.branch, goal: plan.goal,
      worktree: workspace.workDir, costUsd: store.totalCostUsd(), counts: store.counts(),
      ...(store.run.stoppedEarly ? { stoppedEarly: store.run.stoppedEarly } : {}),
      paths: {
        tasks: join(workspace.workDir, 'TASKS.md'), blocked: join(workspace.workDir, 'BLOCKED.md'),
        adrs: join(workspace.workDir, 'docs/adr/README.md'),
        journal: repoRelative(cwd, journal.path), runDir: artifacts.rel(artifacts.dir),
      },
    }, cwd);
    if (warning) opts.write?.(`kalfa: ${warning}\n`);
  };
  let summary: RunSummary;
  try {
    const options: RunnerOptions = {
      cwd, workDir: workspace.workDir, config: { ...config, policy: { ...config.policy, branch: round.branch } },
      plan, planPath, runId: round.runId, store, journal, artifacts,
      ...(setup.length ? { setup, setupTimeoutMs: config.isolation.setup_timeout_ms } : {}),
      ...(opts.signal ? { signal: opts.signal } : {}),
      ...(opts.onEvent ? { onEvent: opts.onEvent } : {}),
    };
    opts.onRoundStart?.(options, workspace);
    summary = await run(options);
  } catch (err) {
    await announce('failed', errorMessage(err));
    throw err;
  }
  await announce(summary.stoppedEarly || opts.signal?.aborted ? 'failed' :
    summary.counts.blocked || summary.counts.skipped || summary.counts.running ? 'blocked' : 'completed');
  return summary;
}

function commitFollowup(
  opts: AutopilotOptions, cwd: string, chain: ChainState, round: AutoRound, index: number,
  selected: (entry: LedgerEntry) => boolean,
): { tip: string; tasks: number } | undefined {
  const { workDir } = runWorktree(cwd, round);
  const message = `kalfa: follow up review findings of run ${round.runId}`;
  const files = filesFor(round.runId);
  const head = git.headSha(workDir);
  if (round.followupCommit && head !== round.followupCommit) {
    throw new Error(`${round.branch} moved after its follow-up commit`);
  }
  if (head !== round.followupBase) {
    // The branch can have the commit even when the process died before saving the next round.
    if (git.commitSubject(workDir, head) !== message || git.revParse(workDir, `${head}^`) !== round.followupBase) {
      throw new Error(`${round.branch} moved while its follow-up was pending`);
    }
    const plan = PlanSchema.parse(JSON.parse(git.showHeadAt(workDir, head, PLAN_FILE)));
    if (plan.parentRunId !== round.runId || !plan.tasks.length) throw new Error('invalid committed follow-up plan');
    return { tip: head, tasks: plan.tasks.length };
  }

  for (const file of files) checkedTreePath(workDir, file);
  let output = '';
  const code = (opts.followup ?? followup)({
    cwd: workDir, stateCwd: cwd, runId: round.runId, round: index + 1, force: true,
    maxFollowupRounds: chain.settings.max_rounds, maxFindingsPerTask: chain.maxFindingsPerTask,
    selectOpen: selected, write: (line) => { output += line; },
  });
  if (opts.signal?.aborted) return undefined;
  if (code !== 0) throw new Error(output.trim() || `follow-up exited with code ${code}`);
  for (const file of files) checkedTreePath(workDir, file);
  const plan = loadPlan(workDir, PLAN_FILE).plan;
  if (plan.parentRunId !== round.runId || !plan.tasks.length) throw new Error('follow-up did not produce a child plan');
  return { tip: git.commitFiles(workDir, files, message), tasks: plan.tasks.length };
}

/** Run or resume an isolated, locally stacked chain. Refusals before a chain starts throw. */
export async function runAutopilot(opts: AutopilotOptions): Promise<AutoSummary> {
  const write = opts.write ?? ((message: string): void => { process.stdout.write(message); });
  const cwd = resolve(opts.cwd);
  // The configuration this round uses. Rounds reload it from the checkout's
  // kalfa.yaml when the invocation has a file to reload from (ADR 0142).
  let config = opts.config;
  const reloadsConfig = opts.configPath !== undefined || existsSync(findConfigPath(cwd));
  if (!git.hasCommits(cwd)) throw new Error('autopilot requires a git repository with an initial commit');
  if (!meetsAutopilotRequirements(config)) throw new Error(AUTOPILOT_REQUIREMENT);
  const release = acquireLock(cwd, { runId: makeRunId(), command: 'kalfa auto' });
  const stopRequest = watchAutoStop(cwd, STATE_DIR, release.info, opts.signal);
  // Whether end() saved a resumable interruption. end() runs once, when this
  // invocation stops; an inherited interruption is not an end (ADR 0143).
  let interruptionSaved = false;
  try {
    const previous = readRunRecord(cwd);
    let chain: ChainState;
    if (opts.resume) {
      const chains = readChains(cwd);
      const unfinished = chains.find((candidate) => !candidate.endReason);
      if (!unfinished) {
        const latest = chains[0];
        throw new Error(latest ? `autopilot chain ${latest.chainId} already ended (${latest.endReason})` : 'no autopilot chain to resume');
      }
      chain = unfinished;
    } else {
      if (previous && !previous.finishedAt) throw new Error(`run ${previous.runId} is unfinished; resume it before starting a chain`);
      if (!config.policy.branch.includes('{run_id}')) throw new Error('autopilot requires {run_id} in policy.branch');
      const { path: planPath, plan } = loadPlan(cwd, opts.planPath ?? PLAN_FILE);
      const settings = AutopilotSchema.parse({ ...config.autopilot, ...opts.settings });
      settings.max_cost_usd ??= config.policy.max_chain_cost_usd ?? null;
      const baseCommit = opts.startPoint ? verifyStartPoint(cwd, opts.startPoint.sha) : git.headSha(cwd);
      // A given baseBranch is recorded as given (ADR 0128); only the branch
      // inferred from a detached checkout, "HEAD", is left out.
      const checkoutBranch = opts.startPoint ? undefined : git.currentBranch(cwd);
      const baseBranch = opts.startPoint ? opts.startPoint.baseBranch : checkoutBranch !== 'HEAD' ? checkoutBranch : undefined;
      const round = nextRound(cwd, config, config.policy.branch, baseCommit);
      chain = {
        chainId: round.runId, startedAt: new Date().toISOString(), settings,
        maxFindingsPerTask: config.policy.followup_max_findings_per_task, branchTemplate: config.policy.branch,
        baseCommit, ...(baseBranch !== undefined ? { baseBranch } : {}), planPath, plan,
        runs: [round], residual: [], phase: 'run',
      };
      saveChain(cwd, chain);
    }
    const active = chain.runs.at(-1)!;
    if (previous && !previous.finishedAt && previous.runId !== active.runId) {
      throw new Error(`run ${previous.runId} is unfinished; resume it before resuming autopilot`);
    }
    const redactor = new Redactor(config.observability.redact_patterns);
    const journal = new Journal(cwd, chain.chainId, STATE_DIR, redactor, opts.onChainEvent);
    if (!opts.resume) journal.event('auto_start', { chainId: chain.chainId, settings: chain.settings });
    const save = (): void => saveChain(cwd, chain);
    const selected = (entry: LedgerEntry): boolean =>
      (entry.landedOverReview || SEVERITY_RANK[entry.severity] >= SEVERITY_RANK[chain.settings.fix_severity]) &&
      chain.runs.some((run) => run.runId === entry.runId);
    // A round settles at most once per invocation (ADR 0107, kept by ADR 0143): a stop raised by the
    // settlement callback itself must not make end() report the same round again.
    const settledRuns = new Set<string>();
    const settled = (round: AutoRound): void => {
      if (settledRuns.has(round.runId)) return;
      settledRuns.add(round.runId);
      opts.onWorktreeSettled?.(round.runId, existsSync(round.worktree));
    };
    const clean = (round: AutoRound): void => {
      if (!config.isolation.keep && existsSync(round.worktree)) {
        let warning: string | undefined;
        try {
          assertIsolated(git.topLevel(cwd), round.worktree);
          warning = removeRunWorktree(cwd, round.worktree);
        } catch (err) {
          warning = `kept the worktree at ${round.worktree}: ${errorMessage(err)}`;
        }
        if (warning) write(`kalfa: ${warning}\n`);
      }
      settled(round);
    };
    // Only the end that stops this invocation calls this: an inherited
    // interruption is recorded on resume without an end (ADR 0143).
    const end = async (reason: EndReason, detail?: string): Promise<AutoSummary> => {
      interruptionSaved = false;
      const final = chain.runs.findLast((run) => git.branchExists(cwd, run.branch));
      const reportPath = join(autoDir(cwd), chain.chainId, 'REPORT.md');
      const result: AutoSummary = {
        chainId: chain.chainId, reason,
        rounds: chain.runs.slice(1).filter((run) => run.status !== 'pending').length,
        costUsd: totalCost(chain), reportPath,
        ...(final ? { finalBranch: final.branch } : {}),
        ...(detail ? { detail: redactor.redact(detail).text } : {}),
      };
      if (reason === 'interrupted') chain.lastStop = reason;
      else {
        delete chain.lastStop;
        chain.endReason = reason;
        chain.phase = 'ended';
      }
      writeReport(cwd, chain, result);
      save();
      interruptionSaved = reason === 'interrupted';
      const last = chain.runs.at(-1)!;
      const endJournal = new Journal(cwd, last.runId, STATE_DIR, redactor, opts.onChainEvent);
      const { chainId, rounds, costUsd, finalBranch } = result;
      endJournal.event('auto_end', { chainId, reason, rounds, costUsd, finalBranch });
      const warning = await notify(config.notify, {
        ...result, event: 'auto_end', runId: last.runId,
        ...(final ? { branch: final.branch, worktree: final.worktree } : {}),
        paths: {
          tasks: final ? `${final.branch}:TASKS.md` : 'TASKS.md',
          blocked: final ? `${final.branch}:BLOCKED.md` : 'BLOCKED.md',
          adrs: final ? `${final.branch}:docs/adr/README.md` : 'docs/adr/README.md',
          journal: repoRelative(cwd, journal.path),
        },
      }, cwd);
      if (warning) write(`kalfa: ${warning}\n`);
      if (final) {
        if (reason !== 'interrupted') clean(final);
        else settled(final);
      }
      // isolation.gc.auto: collect what finished runs left, as `kalfa gc --yes`
      // would, once the chain has really ended. A failure is a warning only;
      // the chain's result is already decided.
      if (reason !== 'interrupted' && config.isolation.gc?.auto) {
        try {
          const collect = opts.collectGarbage ?? collectGarbage;
          const totals = collect(cwd, config, gcDefaults(config.isolation.gc));
          write(`gc: removed ${totals.worktrees} worktrees, freed ${formatBytes(totals.freedBytes)}
`);
        } catch (err) {
          write(`kalfa: warning: gc failed: ${errorMessage(err)}
`);
        }
      }
      if (result.detail) write(`${result.detail}\n`);
      write(`Autopilot report: ${reportPath}\n`);
      return result;
    };

    if (opts.resume) {
      // The previous invocation's stop. One that exited without recording it
      // left a running round or a follow-up behind: record that interruption
      // in chain state only. Its auto_end, report and notification belonged
      // to that invocation, so none is emitted here (ADR 0143).
      const lastStop = chain.lastStop ?? 'the previous invocation exited before recording a stop';
      if (!chain.lastStop && (chain.phase === 'followup' || active.status === 'running')) {
        chain.lastStop = 'interrupted';
        save();
      }
      write(`resuming chain ${chain.chainId} at round ${chain.runs.length - 1} (${chain.phase}), last stopped: ${lastStop}
`);
    }
    if (chain.lastStop && !stopRequest.signal.aborted) {
      delete chain.lastStop;
      save();
    }

    const advance = async (): Promise<{ reason: EndReason; detail?: string }> => {
      for (;;) {
        const index = chain.runs.length - 1;
        const round = chain.runs[index]!;
        const roundJournal = new Journal(cwd, round.runId, STATE_DIR, redactor, opts.onChainEvent);
        if (reloadsConfig) {
          // Autopilot settings stay those saved in chain state: they are never recomputed from the file.
          try {
            const reloaded = loadConfig(cwd, opts.configPath).config;
            if (!meetsAutopilotRequirements(reloaded)) throw new Error(AUTOPILOT_REQUIREMENT);
            config = reloaded;
          } catch (err) {
            const problem = errorMessage(err);
            write(`kalfa.yaml no longer loads: ${problem}; keeping the configuration the chain started with\n`);
            roundJournal.event('config_reload_failed', { path: findConfigPath(cwd, opts.configPath), problem });
          }
        }
        release.setRunId(round.runId);
        stopRequest.check();
        if (stopRequest.signal.aborted) return { reason: 'interrupted' };
        if (round.status === 'pending') {
          round.status = 'running';
          delete chain.lastStop;
          save();
        }
        const events = roundJournal.read();
        if (!events.some((event) => event.type === 'auto_round' &&
            event.chainId === chain.chainId && event.runId === round.runId)) {
          roundJournal.event('auto_round', {
            chainId: chain.chainId, round: index, runId: round.runId, branch: round.branch,
            parentRunId: round.parentRunId,
          });
        }
        if (chain.phase === 'run') {
          let summary: RunSummary | undefined;
          let record = readRunRecord(cwd);
          if (record?.runId !== round.runId) record = readAncestorState(cwd, round.runId);
          const runEnded = record?.finishedAt && !interruptedStop(record.stoppedEarly) &&
            events.some((event) => event.runId === round.runId && event.type === 'run_end' &&
              event.at >= record!.finishedAt!);
          if (!runEnded) {
            write(`round ${index} · run ${round.runId} · from ${chain.runs[index - 1]?.branch ?? chain.baseCommit}\n`);
            try {
              summary = await executeRound({ ...opts, config, write, signal: stopRequest.signal }, cwd, chain, round, index, redactor);
            } catch (err) {
              const latest = readRunRecord(cwd);
              captureTasks(round, latest?.runId === round.runId ? latest : undefined);
              try {
                if (latest?.runId === round.runId && existsSync(round.worktree)) {
                  collectFindings(cwd, chain, round, index, selected);
                }
              } catch {
                // Keep the last readable findings snapshot when a crashed run left incomplete evidence.
              }
              round.status = 'interrupted';
              return { reason: 'interrupted', detail: errorMessage(err) };
            }
            record = readRunRecord(cwd);
          }
          captureTasks(round, record?.runId === round.runId ? record : undefined, summary);
          const stopped = summary?.stoppedEarly ?? record?.stoppedEarly;
          stopRequest.check();
          const stopReason = stopRequest.signal.aborted || interruptedStop(stopped) ? 'interrupted'
            : /^provider unavailable:/i.test(stopped ?? '') ? 'provider_unavailable'
            : stopped ? 'run_stopped' : undefined;
          round.status = stopReason === 'interrupted' ? 'interrupted' : stopReason ? 'stopped' : 'finished';
          let evidenceError: string | undefined;
          try {
            // A finished worktree may have been removed before recovery.
            if (!existsSync(round.worktree) && git.branchExists(cwd, round.branch)) runWorktree(cwd, round);
            collectFindings(cwd, chain, round, index, selected);
          } catch (err) {
            evidenceError = errorMessage(err);
          }
          if (stopReason) {
            const detail = stopped ?? evidenceError;
            return { reason: stopReason, ...(detail !== undefined ? { detail } : {}) };
          }
          const limit = chainLimit(chain, index, evidenceError === undefined);
          if (limit || evidenceError !== undefined) {
            return {
              reason: limit ?? 'followup_failed',
              ...(evidenceError !== undefined ? { detail: evidenceError } : {}),
            };
          }
          round.followupBase = git.revParse(cwd, `refs/heads/${round.branch}`);
          chain.phase = 'followup';
          delete chain.lastStop;
          save();
        }

        stopRequest.check();
        if (stopRequest.signal.aborted) return { reason: 'interrupted' };
        const follow = commitFollowup({ ...opts, signal: stopRequest.signal }, cwd, chain, round, index, selected);
        if (!follow) return { reason: 'interrupted' };
        round.followupCommit = follow.tip;
        save();
        if (!roundJournal.read().some((event) => event.type === 'auto_followup' &&
            event.chainId === chain.chainId && event.runId === round.runId && event.commit === follow.tip)) {
          roundJournal.event('auto_followup', {
            chainId: chain.chainId, runId: round.runId, open: round.open, tasksPlanned: follow.tasks, commit: follow.tip,
          });
        }
        stopRequest.check();
        if (stopRequest.signal.aborted) return { reason: 'interrupted' };
        const next = nextRound(cwd, config, chain.branchTemplate, follow.tip, round.runId);
        chain.runs.push(next);
        chain.phase = 'run';
        delete chain.lastStop;
        save();
        clean(round);
      }
    };
    const stop = await advance().catch((err: unknown) => ({
      reason: chain.phase === 'run' ? 'interrupted' as const : 'followup_failed' as const,
      detail: errorMessage(err),
    }));
    stopRequest.check();
    return await end(stopRequest.signal.aborted ? 'interrupted' : stop.reason, stop.detail);
  } finally {
    stopRequest.close(interruptionSaved);
    release();
  }
}
