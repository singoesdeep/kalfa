import { readdirSync, realpathSync, statSync } from 'node:fs';
import { extname, join } from 'node:path';
import { safe } from '../../state/artifacts.js';
import { readStateFile } from '../../state/schema.js';
import { readRunRecord } from '../../state/store.js';
import { recordCostUsd } from '../../state/chain.js';
import type { AttemptRecord, RunRecord, TaskRecord, TaskStatus } from '../../types.js';
import { attempt, isProblem, problem, type Field } from './field.js';
import { goalsByRun, readJournal } from './journal.js';
import { confine, isDir, notFound, posixRel, readTextCapped, type TextFile } from './paths.js';

/**
 * Run history: `.kalfa/runs/<run-id>/` and what each run's own state says.
 *
 * A run's state is in one of two places (ADR 0014): `.kalfa/state.json` while
 * it is the current run, and `.kalfa/runs/<id>/state.json` once a later run
 * replaced it. The current file wins when it names the run.
 */

/** Artifact files are served whole up to this size; past it, the first this-many bytes. */
export const ARTIFACT_LIMIT = 2 * 1024 * 1024;

export type ArtifactKind = 'diff' | 'markdown' | 'jsonl' | 'findings' | 'decision' | 'gate' | 'json' | 'text';

export interface ArtifactFile {
  /** Relative to the run directory, `/`-separated: what the artifact route takes. */
  path: string;
  size: number;
  kind: ArtifactKind;
}

export const runsRoot = (cwd: string, stateDir: string): string => join(cwd, stateDir, 'runs');

/** Every run directory's name, newest first (run ids are clock-derived and sort by time). */
export function listRunIds(cwd: string, stateDir: string): string[] {
  const root = runsRoot(cwd, stateDir);
  if (!isDir(root)) return [];
  return readdirSync(root, { withFileTypes: true })
    .filter((d) => d.isDirectory())
    .map((d) => d.name)
    .sort()
    .reverse();
}

/**
 * The run id as the client sent it, if — and only if — it is the name of a
 * directory under `.kalfa/runs/`. Membership, not a stat: `..`, `a/b` and
 * anything else that is not literally one of those names is a 404.
 */
export function requireRunId(cwd: string, stateDir: string, runId: string | null | undefined): string {
  if (runId && listRunIds(cwd, stateDir).includes(runId)) return runId;
  throw notFound(`no run directory named ${JSON.stringify(runId ?? '')} under ${stateDir}/runs`);
}

/** The current run, from `.kalfa/state.json`. */
export function currentRun(cwd: string, stateDir: string): Field<RunRecord> {
  return attempt(() => readRunRecord(cwd, stateDir) ?? null);
}

/** One run's state, wherever it is kept. */
export function runState(cwd: string, stateDir: string, runId: string, current?: Field<RunRecord>): Field<RunRecord> {
  const now = current ?? currentRun(cwd, stateDir);
  if (now && !isProblem(now) && now.runId === runId) return now;
  const kept = attempt(() => readStateFile(join(runsRoot(cwd, stateDir), runId, 'state.json'))?.record ?? null);
  if (kept && !isProblem(kept) && kept.runId !== runId) {
    return problem(`${stateDir}/runs/${runId}/state.json belongs to run ${kept.runId}`);
  }
  if (kept === null && isProblem(now)) {
    // The current state file is unreadable and might be this run's.
    return now;
  }
  return kept;
}

export function countTasks(tasks: Iterable<{ status: TaskStatus } | undefined>): Record<TaskStatus, number> {
  const counts: Record<TaskStatus, number> = { pending: 0, running: 0, done: 0, blocked: 0, skipped: 0 };
  for (const t of tasks) counts[t?.status ?? 'pending'] += 1;
  return counts;
}

export interface RunSummary {
  counts: Record<TaskStatus, number>;
  costUsd: number;
  costEstimated: boolean;
  costIncomplete: boolean;
  startedAt: string;
  finishedAt: string | null;
  branch: string | null;
  parentRunId: string | null;
}

function summarise(run: RunRecord): RunSummary {
  return {
    counts: countTasks(Object.values(run.tasks)),
    costUsd: recordCostUsd(run),
    costEstimated: run.costEstimated === true,
    costIncomplete: run.costIncomplete === true,
    startedAt: run.startedAt,
    finishedAt: run.finishedAt ?? null,
    branch: run.branch ?? null,
    parentRunId: run.parentRunId ?? null,
  };
}

export interface RunListEntry {
  runId: string;
  /** True for the run `.kalfa/state.json` holds. */
  current: boolean;
  /** From the run's latest `run_start` journal event; null when the journal has none. */
  goal: string | null;
  state: Field<RunSummary>;
}

export function listRuns(cwd: string, stateDir: string): RunListEntry[] {
  const current = currentRun(cwd, stateDir);
  const goals = goalsByRun(readJournal(cwd, stateDir).events);
  return listRunIds(cwd, stateDir).map((runId) => {
    const state = runState(cwd, stateDir, runId, current);
    return {
      runId,
      current: !!current && !isProblem(current) && current.runId === runId,
      goal: goals.get(runId) ?? null,
      state: state && !isProblem(state) ? summarise(state) : state,
    };
  });
}

function kindOf(pathInAttempt: string): ArtifactKind {
  const first = pathInAttempt.split('/')[0];
  const name = pathInAttempt.split('/').at(-1) ?? '';
  if (first === 'gates' || first === 'landing-gates' || first === 'setup') return 'gate';
  if (name === 'review.findings.json') return 'findings';
  if (name === 'decision.json') return 'decision';
  const ext = extname(name).toLowerCase();
  if (ext === '.patch' || ext === '.diff') return 'diff';
  if (ext === '.md') return 'markdown';
  if (ext === '.jsonl') return 'jsonl';
  if (ext === '.json') return 'json';
  return 'text';
}

/**
 * Which files of a run directory the panel lists and serves (ADR 0040, which
 * supersedes ADR 0032).
 *
 * Only the names and layouts Kalfa's own writers produce there:
 *
 *   artifacts/<task>/<attempt>/<file>   `ArtifactStore`, redacted on the way to disk:
 *     builder.{stdout.log,stderr.log,tools.jsonl,prompt.md,report.md}
 *     review[.second].{stdout.log,stderr.log,raw.txt,findings.json,request.json}
 *     diff.patch  diff.stat.txt  decision.json  landing.conflict.txt
 *     {gates,landing-gates}/.../<name>.{stdout,stderr}.log
 *     setup/setup-<positive integer>.{stdout,stderr}.log
 *   setup/<name>.log                    `ArtifactStore.runSink`, redacted the same way
 *   plan.rev-<n>.json / plan.rev-<n>.md plan revisions and their rationale
 *
 * `<task>` is any name `ArtifactStore` can give a task directory — `safe` of a
 * task id, which may start with a dot. Every other segment is refused when it
 * starts with a dot, so no `.env` or anything like it is served at any depth.
 * Not the run's `state.json` (the runs routes already serve what it says),
 * and not a file an agent or a person dropped beside the real ones.
 *
 * The test is applied to the path the client asked for and again to the
 * canonical path after `realpath`, so a symlink inside the allowed area cannot
 * point at a disallowed file of the same run.
 */
export function isServableArtifact(rel: string): boolean {
  const segments = rel.split('/');
  if (segments.some((s) => s === '' || s === '.' || s === '..')) return false;
  const [first] = segments;
  if (first === 'artifacts') {
    // artifacts/<task>/<attempt>/<file...>
    const [, task = '', attempt = '', ...file] = segments;
    return isTaskDirName(task) && /^\d+$/.test(attempt) && isAttemptFile(file);
  }
  if (segments.some((s) => s.startsWith('.'))) return false;
  if (first === 'setup') return segments.length === 2 && /\.log$/i.test(segments[1] ?? '');
  return segments.length === 1 && /^plan\.rev-\d+\.(json|md)$/.test(first ?? '');
}

/** A name `ArtifactStore` could have given a task's directory: `safe` leaves it as it is. */
function isTaskDirName(name: string): boolean {
  return name !== '' && name !== '.' && safe(name) === name;
}

const ATTEMPT_FILE =
  /^(?:builder\.(?:stdout\.log|stderr\.log|tools\.jsonl|prompt\.md|report\.md)|review(?:\.second)?\.(?:stdout\.log|stderr\.log|raw\.txt|findings\.json|request\.json)|diff\.patch|diff\.stat\.txt|decision\.json|landing\.conflict\.txt)$/;

/** The part of an artifact path below `artifacts/<task>/<attempt>/`. */
function isAttemptFile(file: readonly string[]): boolean {
  if (file.length === 0 || file.some((s) => s.startsWith('.') || safe(s) !== s)) return false;
  if (file.length === 1) return ATTEMPT_FILE.test(file[0]!);
  const [folder, ...rest] = file;
  if (folder === 'setup') {
    return rest.length === 1 && /^setup-[1-9]\d*\.(?:stdout|stderr)\.log$/.test(rest[0]!);
  }
  // gates/<name>.stdout.log; a gate name with a `/` in it nests, as the store writes it.
  return (
    (folder === 'gates' || folder === 'landing-gates') &&
    /^.+\.(?:stdout|stderr)\.log$/.test(rest.at(-1) ?? '')
  );
}

/** Regular files under `dir`, recursively. Symlinks are not followed or listed. */
function walk(dir: string, skip?: (abs: string) => boolean): string[] {
  const out: string[] = [];
  let entries;
  try {
    entries = readdirSync(dir, { withFileTypes: true });
  } catch {
    return out;
  }
  for (const entry of entries) {
    const abs = join(dir, entry.name);
    if (skip?.(abs)) continue;
    if (entry.isDirectory()) out.push(...walk(abs, skip));
    else if (entry.isFile()) out.push(abs);
  }
  return out.sort();
}

function fileEntry(runDir: string, abs: string, kindFrom: string): ArtifactFile {
  let size = 0;
  try {
    size = statSync(abs).size;
  } catch {
    // Gone between the listing and the stat: listed with no size.
  }
  return { path: posixRel(runDir, abs), size, kind: kindOf(kindFrom) };
}

export interface AttemptDetail {
  attempt: number;
  /** What the state file recorded for this attempt; null when it recorded nothing. */
  record: AttemptRecord | null;
  files: ArtifactFile[];
}

export interface TaskDetail {
  id: string;
  record: TaskRecord | null;
  attempts: AttemptDetail[];
}

export interface RunDetail {
  runId: string;
  goal: string | null;
  state: Field<RunRecord>;
  tasks: TaskDetail[];
  /** Files of the run that belong to no task attempt (setup logs, plan revisions, state). */
  files: ArtifactFile[];
}

export function runDetail(cwd: string, stateDir: string, runId: string): RunDetail {
  const dir = join(runsRoot(cwd, stateDir), runId);
  const artifacts = join(dir, 'artifacts');
  const state = runState(cwd, stateDir, runId);
  const record = state && !isProblem(state) ? state : undefined;

  const taskDirs = isDir(artifacts)
    ? readdirSync(artifacts, { withFileTypes: true })
        .filter((d) => d.isDirectory())
        .map((d) => d.name)
    : [];

  // Tasks the state knows, in its order, then artifact directories it does not.
  const ids = Object.keys(record?.tasks ?? {});
  const claimed = new Set(ids.map(safe));
  for (const name of taskDirs.sort()) if (!claimed.has(name)) ids.push(name);

  const tasks = ids.map((id): TaskDetail => {
    const taskRecord = record?.tasks[id] ?? null;
    const taskDir = join(artifacts, safe(id));
    const attempts = new Map<number, AttemptDetail>();
    for (const a of taskRecord?.attempts ?? []) attempts.set(a.attempt, { attempt: a.attempt, record: a, files: [] });
    if (isDir(taskDir)) {
      for (const d of readdirSync(taskDir, { withFileTypes: true })) {
        if (!d.isDirectory() || !/^\d+$/.test(d.name)) continue;
        const n = Number(d.name);
        const slot = attempts.get(n) ?? { attempt: n, record: null, files: [] };
        const attemptDir = join(taskDir, d.name);
        slot.files = walk(attemptDir)
          .filter((abs) => isServableArtifact(posixRel(dir, abs)))
          .map((abs) => fileEntry(dir, abs, posixRel(attemptDir, abs)));
        attempts.set(n, slot);
      }
    }
    return { id, record: taskRecord, attempts: [...attempts.values()].sort((a, b) => a.attempt - b.attempt) };
  });

  const files = walk(dir, (abs) => abs === artifacts)
    .filter((abs) => isServableArtifact(posixRel(dir, abs)))
    .map((abs) => fileEntry(dir, abs, posixRel(dir, abs)));
  const goal = goalsByRun(readJournal(cwd, stateDir).events).get(runId) ?? null;
  return { runId, goal, state, tasks, files };
}

export interface ArtifactBody extends TextFile {
  path: string;
}

/**
 * One artifact file of a run: allowed by `isServableArtifact` as asked,
 * confined to the run's directory after `realpath`, and allowed again as the
 * file it really is.
 */
export function readArtifact(cwd: string, stateDir: string, runId: string, rel: string | null): ArtifactBody {
  const dir = join(runsRoot(cwd, stateDir), runId);
  const missing = notFound(`no such artifact in run ${runId}`);
  if (!rel || !isServableArtifact(rel)) throw missing;
  const file = confine(dir, rel);
  if (!file) throw missing;
  let canonical: string;
  try {
    canonical = posixRel(realpathSync(dir), file);
  } catch {
    throw missing;
  }
  if (!isServableArtifact(canonical)) throw missing;
  return { path: rel, ...readTextCapped(file, ARTIFACT_LIMIT) };
}
