import { execFileSync } from 'node:child_process';
import { lstatSync, readdirSync, readFileSync, realpathSync, rmdirSync, rmSync } from 'node:fs';
import { dirname, isAbsolute, join, relative, resolve, sep } from 'node:path';
import type { IsolationConfig } from '../config/schema.js';
import { readChains } from '../auto/state.js';
import { readQueues } from '../queue/state.js';
import * as git from '../git/git.js';
import { worktreePathFor, worktreeRoot } from '../runner/workspace.js';
import { tasksRootFor } from '../runner/lanes.js';
import { STATE_DIR } from '../state/dir.js';
import { isProcessAlive, readLockStrict } from '../state/lock.js';
import { readStateFile } from '../state/schema.js';
import { readRunRecord } from '../state/store.js';
import type { RunRecord } from '../types.js';

/**
 * `kalfa gc`: what finished runs left on disk, and its removal (QUEUE.md Q3).
 *
 * Planning reads and never writes. Applying removes only what the plan named,
 * re-checking each path's containment immediately before it goes. Branches
 * are never touched: `git worktree remove` leaves them, and nothing here
 * calls `git branch`.
 */

export type GcPathKind = 'worktree' | 'task-worktree' | 'artifacts';

export interface GcPath {
  kind: GcPathKind;
  path: string;
  bytes: number;
  /** Set when the path stays: why. */
  skip?: string;
}

export interface GcCandidate {
  /** The finished run whose paths these are; absent for an ended queue's planning worktree. */
  runId?: string;
  /** Set for an ended queue's leftover planning worktree (QUEUE.md Q3). */
  queueId?: string;
  finishedAt: string;
  paths: GcPath[];
}

export interface GcPlan {
  cwd: string;
  /** Real paths of the worktree root and the state directory, when they exist. */
  roots: string[];
  candidates: GcCandidate[];
  kept: { runId: string; why: string }[];
}

export interface GcResult {
  runId?: string;
  queueId?: string;
  kind: GcPathKind;
  path: string;
  /** `removed`, or `skipped: <why>`. */
  result: string;
}

export interface GcOptions {
  keep?: number;
  olderThanDays?: number | undefined;
  artifacts?: boolean;
  now?: Date;
  /** Runs a caller knows must stay, beyond those gc protects itself. */
  protectedRunIds?: Set<string>;
  /** Injection seam for tests: is the lock's pid alive. */
  isAlive?: (pid: number) => boolean;
}

export const OUTSIDE_ROOTS = 'resolves outside the worktree root and state directory';
export const UNCOMMITTED = 'uncommitted changes';
export const NOT_QUEUE_OWNED = 'not a planning worktree its queue created';
export const THROUGH_LINK = 'reached through a link';
/** The marker a queue writes into a planning worktree's git admin dir (ADR 0132). */
const QUEUE_OWNER_FILE = 'kalfa-queue-owner';

const DAY_MS = 24 * 60 * 60 * 1000;

export function planGc(cwd: string, config: { isolation: Pick<IsolationConfig, 'dir'> }, options: GcOptions = {}): GcPlan {
  const repo = resolve(cwd);
  const keep = options.keep ?? 3;
  const now = options.now ?? new Date();
  const isAlive = options.isAlive ?? isProcessAlive;

  // Protection is fail-closed: an unreadable current state, chain file or
  // run lock throws here, before anything is chosen (ADR 0138).
  const current = readRunRecord(repo, STATE_DIR);
  const chains = readChains(repo, STATE_DIR);
  const lock = readLockStrict(repo, STATE_DIR);
  const liveLockRun = lock && isAlive(lock.pid) ? lock.runId : undefined;
  const chainOf = new Map<string, string>();
  for (const chain of chains) {
    if (chain.endReason !== undefined) continue;
    for (const round of chain.runs) chainOf.set(round.runId, chain.chainId);
  }
  // Every run of an unfinished queue stays, its finished goals' chains included:
  // later goals stack on their branches and the queue's report reads them.
  // An unreadable queue file throws, like a chain file (fail-closed).
  const queues = readQueues(repo);
  const queueOf = new Map<string, string>();
  for (const queue of queues) {
    if (queue.endReason !== undefined) continue;
    const chainIds = new Set<string>();
    if (queue.initialPlan) chainIds.add(queue.initialPlan.chainId);
    if (queue.current?.chainId) chainIds.add(queue.current.chainId);
    for (const goal of queue.goals) if (goal.chainId) chainIds.add(goal.chainId);
    for (const chain of chains) {
      if (!chainIds.has(chain.chainId)) continue;
      for (const round of chain.runs) if (!queueOf.has(round.runId)) queueOf.set(round.runId, queue.queueId);
    }
  }

  const kept: GcPlan['kept'] = [];
  const records = new Map<string, RunRecord>();
  if (current) records.set(current.runId, current);
  for (const runId of archivedRunIds(repo)) {
    if (records.has(runId)) continue;
    try {
      const record = readStateFile(join(repo, STATE_DIR, 'runs', runId, 'state.json'))?.record;
      if (record && record.runId === runId) records.set(runId, record);
      else if (record) kept.push({ runId, why: `state names run ${record.runId}` });
    } catch (err) {
      kept.push({ runId, why: `state unreadable: ${(err as Error).message}` });
    }
  }

  const finished: RunRecord[] = [];
  for (const record of records.values()) {
    if (record.finishedAt === undefined) kept.push({ runId: record.runId, why: 'not finished' });
    else finished.push(record);
  }
  finished.sort(
    (a, b) => finishedTime(b) - finishedTime(a) || b.runId.localeCompare(a.runId),
  );

  const cutoff = options.olderThanDays !== undefined ? now.getTime() - options.olderThanDays * DAY_MS : undefined;
  const roots = existingRealPaths([worktreeRoot(repo, config.isolation), join(repo, STATE_DIR)]);
  const registered = registeredWorktrees(repo);
  const candidates: GcCandidate[] = [];

  finished.forEach((record, index) => {
    const runId = record.runId;
    let why: string | undefined;
    if (current && runId === current.runId) why = 'current run';
    else if (runId === liveLockRun) why = 'held by a live lock';
    else if (chainOf.has(runId)) why = `in unfinished chain ${chainOf.get(runId)}`;
    else if (queueOf.has(runId)) why = `in unfinished queue ${queueOf.get(runId)}`;
    else if (options.protectedRunIds?.has(runId)) why = 'protected';
    else if (index < keep) why = `among the newest ${keep} finished runs`;
    else if (cutoff !== undefined && !(finishedTime(record) < cutoff)) why = `finished within ${options.olderThanDays} days`;
    if (why) {
      kept.push({ runId, why });
      return;
    }
    candidates.push({
      runId,
      finishedAt: record.finishedAt!,
      paths: runPaths(repo, config, record, roots, registered, options.artifacts ?? false),
    });
  });

  // Planning worktrees (`<root>/<queueId>-<goalId>-plan`) stay while their
  // queue is unfinished; once it has ended, any left behind are candidates,
  // whatever `keep` and `--older-than` say: they belong to no run.
  const root = worktreeRoot(repo, config.isolation);
  for (const queue of queues) {
    if (queue.endReason === undefined) continue;
    const paths: GcPath[] = [];
    for (const goal of queue.goals) {
      const path = join(root, `${queue.queueId}-${goal.id}-plan`);
      if (!lstatSync(path, { throwIfNoEntry: false })) continue;
      const entry = describe('worktree', path, roots, registered);
      // ADRs 0131/0132: only a worktree the queue proved it created is removed.
      if (!entry.skip && !ownedPlanWorktree(path, queue.queueId, registered)) entry.skip = NOT_QUEUE_OWNED;
      paths.push(entry);
    }
    if (paths.length > 0) {
      candidates.push({ queueId: queue.queueId, finishedAt: queue.finishedAt ?? queue.startedAt, paths });
    }
  }

  return { cwd: repo, roots, candidates, kept };
}

export function applyGc(plan: GcPlan): GcResult[] {
  const results: GcResult[] = [];
  let touched = false;
  for (const candidate of plan.candidates) {
    const tasksRoots = new Set<string>();
    for (const entry of candidate.paths) {
      const result = (r: string): void => {
        results.push({
          ...(candidate.runId !== undefined ? { runId: candidate.runId } : {}),
          ...(candidate.queueId !== undefined ? { queueId: candidate.queueId } : {}),
          kind: entry.kind, path: entry.path, result: r,
        });
      };
      if (entry.skip) {
        result(`skipped: ${entry.skip}`);
        continue;
      }
      if (!lstatSync(entry.path, { throwIfNoEntry: false })) {
        result('skipped: already gone');
        continue;
      }
      // Checked again: the plan may be old, and a link may have appeared.
      if (!strictlyInsideRoots(plan.roots, entry.path)) {
        result(`skipped: ${OUTSIDE_ROOTS}`);
        continue;
      }
      if (!reachedWithoutLinks(plan.roots, entry.path)) {
        result(`skipped: ${THROUGH_LINK}`);
        continue;
      }
      try {
        const registeredNow = entry.kind !== 'artifacts' && isRegistered(registeredWorktrees(plan.cwd), entry.path);
        // A planning worktree goes only through git, never by a recursive delete (ADR 0131).
        if (candidate.queueId !== undefined && !registeredNow) {
          result(`skipped: ${NOT_QUEUE_OWNED}`);
          continue;
        }
        if (registeredNow) {
          if (entry.kind === 'worktree' && dirty(entry.path)) {
            result(`skipped: ${UNCOMMITTED}`);
            continue;
          }
          execFileSync('git', ['-c', 'core.longpaths=true', 'worktree', 'remove', '--force', entry.path], {
            cwd: plan.cwd,
            stdio: ['ignore', 'pipe', 'pipe'],
          });
        } else {
          rmSync(entry.path, { recursive: true, force: true, maxRetries: 3 });
        }
        touched = true;
        result('removed');
        if (entry.kind === 'task-worktree') tasksRoots.add(resolve(entry.path, '..'));
      } catch (err) {
        result(`skipped: ${failure(err)}`);
      }
    }
    for (const dir of tasksRoots) {
      try {
        rmdirSync(dir); // Only when empty: anything left in it stays.
      } catch {
        // Not empty, or already gone.
      }
    }
  }
  if (touched) {
    try {
      git.pruneWorktrees(plan.cwd);
    } catch {
      // Metadata only; the next prune catches up.
    }
  }
  return results;
}

/** `isolation.gc` as the options it supplies defaults for. */
export function gcDefaults(
  gc: Pick<NonNullable<IsolationConfig['gc']>, 'keep' | 'older_than_days' | 'artifacts'> | undefined,
): Pick<GcOptions, 'keep' | 'olderThanDays' | 'artifacts'> {
  return {
    ...(gc?.keep !== undefined ? { keep: gc.keep } : {}),
    ...(gc?.older_than_days !== undefined ? { olderThanDays: gc.older_than_days } : {}),
    ...(gc?.artifacts !== undefined ? { artifacts: gc.artifacts } : {}),
  };
}

export interface GcTotals {
  /** Run and task worktrees removed. */
  worktrees: number;
  /** Bytes the plan measured for every path that was removed. */
  freedBytes: number;
  results: GcResult[];
}

/** Plan and apply in one step, as `kalfa gc --yes` does, with the totals of what went. */
export function collectGarbage(
  cwd: string,
  config: { isolation: Pick<IsolationConfig, 'dir'> },
  options: GcOptions = {},
): GcTotals {
  const plan = planGc(cwd, config, options);
  const results = applyGc(plan);
  const bytes = new Map<string, number>();
  const key = (owner: { runId?: string; queueId?: string }, kind: GcPathKind, path: string): string =>
    JSON.stringify([owner.runId ?? null, owner.queueId ?? null, kind, path]);
  for (const c of plan.candidates) for (const p of c.paths) bytes.set(key(c, p.kind, p.path), p.bytes);
  let worktrees = 0;
  let freedBytes = 0;
  for (const r of results) {
    if (r.result !== 'removed') continue;
    if (r.kind !== 'artifacts') worktrees++;
    freedBytes += bytes.get(key(r, r.kind, r.path)) ?? 0;
  }
  return { worktrees, freedBytes, results };
}

/** Bytes under `path`, by lstat: links are counted as themselves and never followed. */
export function pathBytes(path: string): number {
  const stat = lstatSync(path, { throwIfNoEntry: false });
  if (!stat) return 0;
  if (!stat.isDirectory()) return stat.size;
  let total = 0;
  let names: string[];
  try {
    names = readdirSync(path);
  } catch {
    return 0;
  }
  for (const name of names) total += pathBytes(join(path, name));
  return total;
}

/** `1.2 GB`, `340.0 MB`, `12 B`. */
export function formatBytes(bytes: number): string {
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let value = bytes;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit++;
  }
  return unit === 0 ? `${value} B` : `${value.toFixed(1)} ${units[unit]}`;
}

function runPaths(
  repo: string,
  config: { isolation: Pick<IsolationConfig, 'dir'> },
  record: RunRecord,
  roots: string[],
  registered: string[],
  artifacts: boolean,
): GcPath[] {
  const paths: GcPath[] = [];
  if (record.isolation !== 'none' && (record.isolation === 'worktree' || record.worktree !== undefined)) {
    const worktree = resolve(record.worktree ?? worktreePathFor(repo, config.isolation, record.runId));
    // Task worktrees first: they sit beside the run worktree and go even when it stays.
    const tasksRoot = tasksRootFor(worktree);
    if (lstatSync(tasksRoot, { throwIfNoEntry: false })?.isDirectory()) {
      for (const name of readdirSync(tasksRoot).sort()) {
        paths.push(describe('task-worktree', join(tasksRoot, name), roots, registered));
      }
    }
    if (lstatSync(worktree, { throwIfNoEntry: false })) paths.push(describe('worktree', worktree, roots, registered));
  }
  if (artifacts) {
    const dir = join(repo, STATE_DIR, 'runs', record.runId, 'artifacts');
    if (lstatSync(dir, { throwIfNoEntry: false })) paths.push(describe('artifacts', dir, roots, registered));
  }
  return paths;
}

/**
 * One path, checked in order: containment first, and only then anything
 * that looks inside it (git status, the size walk), so nothing is read
 * through a link that leads elsewhere.
 */
function describe(kind: GcPathKind, path: string, roots: string[], registered: string[]): GcPath {
  if (!strictlyInsideRoots(roots, path)) return { kind, path, bytes: 0, skip: OUTSIDE_ROOTS };
  if (!reachedWithoutLinks(roots, path)) return { kind, path, bytes: 0, skip: THROUGH_LINK };
  if (kind === 'worktree' && isRegistered(registered, path)) {
    try {
      // Planning writes nothing: no index refresh in the worktree.
      if (dirty(path, false)) return { kind, path, bytes: pathBytes(path), skip: UNCOMMITTED };
    } catch (err) {
      return { kind, path, bytes: pathBytes(path), skip: `cannot read git status: ${failure(err)}` };
    }
  }
  return { kind, path, bytes: pathBytes(path) };
}

/**
 * Is `path` a planning worktree that queue `queueId` created? Git must list it,
 * and its admin dir must hold the queue's owner token, `<queueId>-<uuid>`.
 * Called only after `path` was found inside the roots.
 */
function ownedPlanWorktree(path: string, queueId: string, registered: string[]): boolean {
  if (!isRegistered(registered, path)) return false;
  try {
    const token = readFileSync(join(git.absoluteGitDir(path), QUEUE_OWNER_FILE), 'utf8').trim();
    return token.startsWith(`${queueId}-`) && token.length > queueId.length + 1;
  } catch {
    return false;
  }
}

function dirty(path: string, optionalLocks = true): boolean {
  return git.statusEntries(path, { optionalLocks }).length > 0;
}

function finishedTime(record: RunRecord): number {
  const t = Date.parse(record.finishedAt ?? '');
  return Number.isNaN(t) ? 0 : t;
}

function archivedRunIds(repo: string): string[] {
  try {
    return readdirSync(join(repo, STATE_DIR, 'runs'), { withFileTypes: true })
      .filter((d) => d.isDirectory())
      .map((d) => d.name);
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code === 'ENOENT') return [];
    throw err;
  }
}

/** A real path compared the way the filesystem does: case-insensitively on Windows. */
function real(path: string): string {
  const r = realpathSync.native(path);
  return process.platform === 'win32' ? r.toLowerCase() : r;
}

function existingRealPaths(paths: string[]): string[] {
  const out: string[] = [];
  for (const p of paths) {
    try {
      out.push(real(p));
    } catch {
      // A root that does not exist holds nothing to remove.
    }
  }
  return out;
}

/** Is `path`, after resolving every link, strictly inside one of `roots` (never a root itself)? */
function strictlyInsideRoots(roots: string[], path: string): boolean {
  let target: string;
  try {
    target = real(path);
  } catch {
    // Dangling link or unreadable: its destination is unknown.
    return false;
  }
  return roots.some((root) => {
    const rel = relative(root, target);
    return rel !== '' && rel !== '..' && !rel.startsWith(`..${sep}`) && !isAbsolute(rel);
  });
}

/**
 * Is `path` reached from its root without passing through a link or junction?
 * Containment alone would let `<root>/<a>` lead to `<root>/<b>`, another run's
 * worktree, and gc would hand that to `git worktree remove --force`.
 *
 * Walks up from `path`: every component below the root must not be a link.
 * The root itself may be one (a configured `isolation.dir` can be), unless the
 * link sits inside a root, as a link from `<root>/x` back to `<root>` does.
 */
function reachedWithoutLinks(roots: string[], path: string): boolean {
  const start = resolve(path);
  let cur = start;
  for (;;) {
    let target: string;
    let isLink: boolean;
    try {
      target = real(cur);
      isLink = lstatSync(cur).isSymbolicLink();
    } catch {
      return false;
    }
    if (cur !== start && roots.includes(target)) {
      if (!isLink) return true;
      try {
        const parent = real(dirname(cur));
        return !roots.some((root) => parent === root || strictlyInsideRoots([root], parent));
      } catch {
        return false;
      }
    }
    if (isLink) return false;
    const parent = dirname(cur);
    if (parent === cur) return false;
    cur = parent;
  }
}

function registeredWorktrees(repo: string): string[] {
  const out: string[] = [];
  for (const entry of git.worktreeList(repo)) {
    try {
      out.push(real(entry.path));
    } catch {
      // A registered worktree whose directory is gone: prune's business.
    }
  }
  return out;
}

function isRegistered(registered: string[], path: string): boolean {
  try {
    return registered.includes(real(path));
  } catch {
    return false;
  }
}

function failure(err: unknown): string {
  const e = err as { stderr?: Buffer | string; message?: string };
  const stderr = e.stderr ? String(e.stderr).trim() : '';
  return (stderr || e.message || String(err)).split('\n')[0]!;
}
