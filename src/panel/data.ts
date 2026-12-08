import { existsSync, readFileSync } from 'node:fs';
import { basename, join, relative, resolve } from 'node:path';
import { retiredWithHistory } from '../board/board.js';
import { findConfigPath, loadConfig, loadPlan } from '../config/load.js';
import { runDoctor, type ProbeResult } from '../doctor/doctor.js';
import { PLAN_FILE, roundTrend } from '../followup/followup.js';
import { ledgerPath, readLedger } from '../followup/ledger.js';
import * as git from '../git/git.js';
import { analyseDeps, formatDepWarnings } from '../plan/deps.js';
import { loadRevision } from '../plan/replan.js';
import { topoOrder, type Plan } from '../plan/schema.js';
import { AUTONOMY_CONTRACT } from '../prompts/contract.js';
import { formatWaves, waves } from '../runner/lanes.js';
import { ancestorCost, recordCostUsd } from '../state/chain.js';
import { isRunLive, readLockStrict } from '../state/lock.js';
import type { RunRecord } from '../types.js';
import { attempt, isProblem, optional, type Field } from './data/field.js';
import { autoReport, autopilotForRun, latestChain } from './data/auto.js';
import { listDocs, readDoc } from './data/docs.js';
import { latestQueue, queueFile } from './data/queue.js';
import { followJournal, readJournal } from './data/journal.js';
import { confine, inside } from './data/paths.js';
import { countTasks, currentRun, listRunIds, listRuns, readArtifact, requireRunId, runDetail, runsRoot } from './data/runs.js';
import { HttpError, json, sse, type PanelContext, type Route } from './route.js';

/**
 * The read-only API: run state, plan, config, history, journal, findings and
 * documents (docs/PANEL.md, P2). Everything here is GET, reads local files,
 * calls no agent and spends nothing; the doctor route spawns only the version
 * probes `kalfa doctor` itself runs.
 *
 * Every field read from a file is the value, `null` when the file is missing,
 * or `{ problem }` when it exists and does not parse (ADR 0030).
 */

/** Seams for tests. Production uses the defaults. */
export interface DataDeps {
  /** The doctor's CLI version probe; `probeCli` (which spawns claude/codex) by default. */
  probe?: (binary: string) => Promise<ProbeResult>;
  /** Is this pid running? The real check by default. */
  isAlive?: (pid: number) => boolean;
  /** How often the journal stream looks for appended events. */
  pollMs?: number;
  /** How often the journal stream sends a keep-alive comment. */
  keepAliveMs?: number;
}

export const JOURNAL_POLL_MS = 500;
export const KEEP_ALIVE_MS = 15_000;

export function routes(ctx: PanelContext): Route[] {
  return createDataRoutes(ctx);
}

export function createDataRoutes(ctx: PanelContext, deps: DataDeps = {}): Route[] {
  const { cwd, stateDir } = ctx;
  const liveOpts = { stateDir, ...(deps.isAlive ? { isAlive: deps.isAlive } : {}) };

  /**
   * A run id the client named for filtering: only the name of a run directory,
   * the current run included. Omitted, it is `undefined` and the route picks
   * its own default.
   */
  const knownRunId = (value: string | null): string | undefined => {
    if (value === null) return undefined;
    return requireRunId(cwd, stateDir, value);
  };

  return [
    { method: 'GET', path: '/api/overview', handle: () => json(overview(ctx, liveOpts)) },
    { method: 'GET', path: '/api/auto', handle: () => json(latestChain(ctx)) },
    {
      method: 'GET',
      path: '/api/auto/:chainId/report',
      handle: (req) => json(autoReport(ctx, req.params['chainId'] ?? '')),
    },
    { method: 'GET', path: '/api/queue', handle: () => json({ queue: latestQueue(ctx), file: queueFile(ctx) }) },
    { method: 'GET', path: '/api/plan', handle: () => json(planReport(cwd)) },
    {
      method: 'GET',
      path: '/api/config',
      handle: () => {
        const path = findConfigPath(cwd);
        if (!existsSync(path)) return json({ path, config: null, raw: null });
        return json({
          path,
          config: attempt(() => loadConfig(cwd).config),
          raw: attempt(() => readFileSync(path, 'utf8')),
        });
      },
    },
    {
      method: 'GET',
      path: '/api/doctor',
      handle: async () => json(await runDoctor({ cwd, ...(deps.probe ? { probe: deps.probe } : {}) })),
    },
    { method: 'GET', path: '/api/contract', handle: () => json({ text: AUTONOMY_CONTRACT }) },
    { method: 'GET', path: '/api/runs', handle: () => json({ runs: listRuns(cwd, stateDir) }) },
    {
      method: 'GET',
      path: '/api/runs/:runId',
      handle: (req) => json(runDetail(cwd, stateDir, requireRunId(cwd, stateDir, req.params['runId']))),
    },
    {
      method: 'GET',
      path: '/api/runs/:runId/artifact',
      handle: (req) => {
        const runId = requireRunId(cwd, stateDir, req.params['runId']);
        return json(readArtifact(cwd, stateDir, runId, req.query.get('path')));
      },
    },
    {
      method: 'GET',
      path: '/api/journal',
      handle: (req) => {
        const afterRaw = req.query.get('after');
        let after = 0;
        if (afterRaw !== null && afterRaw !== '') {
          if (!/^\d+$/.test(afterRaw)) throw new HttpError(400, 'bad_request', '`after` must be a whole number');
          after = Number(afterRaw);
        }
        const asked = knownRunId(req.query.get('runId'));
        const current = currentRun(cwd, stateDir);
        // No run named: the current run's events, or every event when there is no readable current run.
        const runId = asked ?? (current && !isProblem(current) ? current.runId : null);
        const journal = readJournal(cwd, stateDir);
        const events = journal.events.filter((e) => e.seq > after && (runId === null || e.event.runId === runId));
        return json({ runId, events, problem: journal.problem });
      },
    },
    {
      method: 'GET',
      path: '/api/journal/stream',
      stream: true,
      handle: (req) => {
        const runId = knownRunId(req.query.get('runId'));
        return sse((stream) =>
          followJournal(stream, {
            cwd,
            stateDir,
            ...(runId !== undefined ? { runId } : {}),
            pollMs: deps.pollMs ?? JOURNAL_POLL_MS,
            keepAliveMs: deps.keepAliveMs ?? KEEP_ALIVE_MS,
          }),
        );
      },
    },
    {
      method: 'GET',
      path: '/api/findings',
      handle: () => {
        const ledger = existsSync(ledgerPath(cwd)) ? attempt(() => readLedger(cwd)) : null;
        const trend =
          ledger && !isProblem(ledger) ? attempt(() => roundTrend(cwd, stateDir, ledger.findings)) : [];
        const reviews = listDocs(cwd, null).filter((d) => d.kind === 'review');
        return json({ ledger, trend, reviews });
      },
    },
    { method: 'GET', path: '/api/docs', handle: () => json({ docs: listDocs(cwd, currentRun(cwd, stateDir)) }) },
    {
      method: 'GET',
      path: '/api/docs/file',
      handle: (req) =>
        json(readDoc(cwd, currentRun(cwd, stateDir), req.query.get('root'), req.query.get('path'))),
    },
  ];
}

/** The plan the current run follows: its active revision, else the plan file. */
function planFor(cwd: string, stateDir: string, run: Field<RunRecord>): Field<{ path: string; plan: Plan }> {
  if (run && !isProblem(run) && run.activePlan) {
    const path = run.activePlan.path;
    const file = revisionFile(cwd, stateDir, run.runId, path);
    if (file === null || isProblem(file)) return file;
    return attempt(() => ({ path, plan: loadRevision(cwd, file) }));
  }
  if (!existsSync(resolve(cwd, PLAN_FILE))) return null;
  return attempt(() => loadPlan(cwd, PLAN_FILE));
}

/**
 * Where the state says the run's active revision is, confined to the run's
 * own directory (ADR 0041): the absolute path of a `plan.rev-<n>.json` that
 * is a regular file directly in `<stateDir>/runs/<runId>/`, also after
 * `realpath`; `null` when there is none there; a problem when the state names
 * a file anywhere else, which is never read.
 */
function revisionFile(cwd: string, stateDir: string, runId: string, path: string): Field<string> {
  const refused = { problem: `the run's active plan ${path} is not a plan revision in ${stateDir}/runs/${runId}/` };
  const dir = join(runsRoot(cwd, stateDir), runId);
  const abs = resolve(cwd, path);
  if (!inside(dir, abs)) return refused;
  const rel = relative(dir, abs);
  if (!/^plan\.rev-\d+\.json$/.test(rel)) return refused;
  // Where a revision belongs, and not there: missing, as when the run's directory is gone.
  if (!existsSync(abs)) return null;
  if (!listRunIds(cwd, stateDir).includes(runId)) return refused;
  return confine(dir, rel) ?? refused;
}

function overview(ctx: PanelContext, liveOpts: { stateDir: string; isAlive?: (pid: number) => boolean }) {
  const { cwd, stateDir } = ctx;
  const run = currentRun(cwd, stateDir);
  const record = run && !isProblem(run) ? run : undefined;

  // The lock's contents beyond pid and start time are not served. A lock
  // that exists but is not one is a problem, not the same null as no lock.
  const held = attempt(() => readLockStrict(cwd, stateDir) ?? null);
  const lock = held && !isProblem(held) ? { pid: held.pid, startedAt: held.startedAt } : held;
  const live = !!record && !record.finishedAt && isRunLive(cwd, record.runId, liveOpts);

  const loaded = planFor(cwd, stateDir, run);
  const plan = loaded && !isProblem(loaded) ? loaded.plan : undefined;
  const shown = plan ? [...topoOrder(plan), ...(record ? retiredWithHistory(plan, record) : [])] : [];
  const tasks = shown.map((task) => ({ ...task, record: record?.tasks[task.id] ?? null }));

  const counts = plan
    ? countTasks(shown.map((t) => record?.tasks[t.id]))
    : countTasks(Object.values(record?.tasks ?? {}));
  const costUsd = record ? recordCostUsd(record) : null;
  const ancestors = record?.parentRunId ? ancestorCost(cwd, record.parentRunId, stateDir) : undefined;

  const isRepo = git.isRepo(cwd);
  return {
    run,
    live,
    lock,
    plan:
      loaded && !isProblem(loaded)
        ? { path: loaded.path, goal: loaded.plan.goal, tasks }
        : loaded,
    counts,
    costUsd,
    costEstimated: record?.costEstimated === true,
    costIncomplete: record?.costIncomplete === true,
    autopilot: record ? autopilotForRun(ctx, record.runId) : null,
    chain:
      record && ancestors
        ? {
            costUsd: (costUsd ?? 0) + ancestors.costUsd,
            parentRunId: record.parentRunId,
            runs: 1 + ancestors.found.length,
            missing: ancestors.missing,
          }
        : null,
    worktree: record?.worktree ?? null,
    branch: record?.branch ?? null,
    repo: {
      name: basename(optional(() => git.topLevel(cwd)) ?? cwd),
      branch: isRepo ? optional(() => git.currentBranch(cwd)) : null,
      head: isRepo ? optional(() => git.headSha(cwd)) : null,
    },
  };
}

function planReport(cwd: string) {
  const path = resolve(cwd, PLAN_FILE);
  const loaded = existsSync(path) ? attempt(() => loadPlan(cwd, PLAN_FILE).plan) : null;
  if (!loaded || isProblem(loaded)) {
    return { path, plan: loaded, order: null, blastRadius: null, deps: null, warnings: null, waves: null };
  }
  const plan = loaded;
  const analysis = analyseDeps(plan);
  // The schedule header depends on policy.parallel; without a readable config it is 1, as `run` would default.
  const config = optional(() => loadConfig(cwd).config);
  const parallel = config?.policy.parallel ?? 1;
  return {
    path,
    plan,
    order: topoOrder(plan).map((t) => t.id),
    blastRadius: Object.fromEntries(analysis.cascade),
    deps: {
      isChain: analysis.isChain,
      worst: analysis.worst ?? null,
      unshared: analysis.unshared,
    },
    warnings: formatDepWarnings(plan, ''),
    waves: { parallel, waves: waves(plan), lines: formatWaves(plan, parallel, '') },
  };
}
