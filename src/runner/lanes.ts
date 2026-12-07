import { existsSync, lstatSync, mkdirSync, readFileSync, readdirSync, realpathSync, rmSync, unlinkSync, writeFileSync } from 'node:fs';
import { basename, dirname, isAbsolute, join, relative } from 'node:path';
import { ADR_DIR, applyAdrRenumbering, readAdrs, type AdrRenumbering } from '../adr/adr.js';
import { topoOrder, type Plan } from '../plan/schema.js';
import * as git from '../git/git.js';
import { checkedTreePath } from '../git/tree-path.js';

/**
 * Parallel lanes: the machinery that lets `policy.parallel` tasks run at once.
 *
 * The shape, end to end:
 *
 *   run worktree   on the run branch. Only ever moves forward, one landing at
 *                  a time. TASKS.md, BLOCKED.md and the ADR index live here.
 *   lane worktree  one per running task, beside the run worktree (never inside
 *                  it — `git add --all` there would pick up a nested checkout),
 *                  on a scratch branch cut from the run branch tip when the
 *                  task starts. The builder, gates, reviewer and diff run here.
 *
 *   landing        under the lock: commit in the lane, rebase onto the run
 *                  tip, fast-forward the run branch to it. If other tasks
 *                  landed since the lane was cut, run the task's required
 *                  gates again on the run branch, and revert on failure.
 *
 * Git calls are synchronous, so the only interleaving is across awaits; the
 * lock exists for the sections that await while touching the run worktree —
 * landing (its gates) and replanning (the planner).
 */

/** One holder at a time, in arrival order. */
export class Mutex {
  private tail: Promise<void> = Promise.resolve();
  private held = false;

  /** True while some section holds the lock. */
  get busy(): boolean {
    return this.held;
  }

  async run<T>(fn: () => Promise<T> | T): Promise<T> {
    const previous = this.tail;
    let release!: () => void;
    this.tail = new Promise<void>((resolve) => (release = resolve));
    await previous;
    this.held = true;
    try {
      return await fn();
    } finally {
      this.held = false;
      release();
    }
  }
}

/** What every lane shares. One per parallel run. */
export interface LaneHost {
  parallel: number;
  lock: Mutex;
  runBranch: string;
  /** The run worktree. */
  runDir: string;
  /** Where lane worktrees go: beside the run worktree. */
  tasksRoot: string;
  /**
   * Every change to the run branch's code, in order: a task landing, or a
   * landing reverted. A lane compares its length now with its length when the
   * lane was cut to learn who landed while it worked.
   */
  landings: Array<{ taskId: string; sha: string; kind: 'landed' | 'reverted' }>;
  /**
   * Money handed to in-flight invocations, plus what their attempt has spent
   * and not yet recorded, by task. See runShare.
   */
  grants: Map<string, number>;
  /** Tasks in flight right now. */
  running: Set<string>;
}

/** One running task's lane. */
export interface LaneState {
  worktree: string;
  branch: string;
  /** The run branch tip the lane was cut from. */
  base: string;
  /** `landings.length` when the lane was cut. */
  landedSeq: number;
  /** Set after a failed landing: the next attempt starts from a new cut. */
  fresh: boolean;
  /** How many times this task's lane has been cut in this invocation. */
  cut: number;
  /** Decision records already in the lane when it was cut. */
  adrsBefore: number;
  /** Set when a block committed the lane's work to a branch of its own. */
  parkedBranch?: string;
}

export function newLaneHost(opts: { parallel: number; runBranch: string; runDir: string }): LaneHost {
  return {
    parallel: opts.parallel,
    lock: new Mutex(),
    runBranch: opts.runBranch,
    runDir: opts.runDir,
    tasksRoot: tasksRootFor(opts.runDir),
    landings: [],
    grants: new Map(),
    running: new Set(),
  };
}

/** `<root>/<run-id>.tasks`: beside the run worktree, outside the repository. */
export function tasksRootFor(runDir: string): string {
  return join(dirname(runDir), `${basename(runDir)}.tasks`);
}

/**
 * A task id as a ref component. Ids are filename-safe already; refs further
 * forbid `..`, a leading `.` and a trailing `.lock`.
 */
function refSafe(id: string): string {
  return id.replace(/\.\./g, '_').replace(/^\./, '_').replace(/\.lock$/, '_lock');
}

/**
 * Branch names hang off the run branch with `--`, not `/`: git cannot have a
 * branch `kalfa/r1` and a branch `kalfa/r1/T1` at once — a ref cannot also be
 * a directory of refs.
 */
export function laneBranch(runBranch: string, taskId: string): string {
  return `${runBranch}--${refSafe(taskId)}`;
}

export function blockedBranchFor(runBranch: string, taskId: string): string {
  return `${runBranch}--${refSafe(taskId)}-blocked`;
}

export function interruptedBranchFor(runBranch: string, taskId: string): string {
  return `${runBranch}--${refSafe(taskId)}-interrupted`;
}

/**
 * Cut a fresh lane for a task from the run branch's tip.
 *
 * The directory is per cut (`T3-2`), so a removal that failed on Windows — a
 * file held open by a dying process — never blocks the next one.
 */
export function cutLane(host: LaneHost, taskId: string, cut: number): LaneState {
  const worktree = checkedTreePath(dirname(host.runDir), join(host.tasksRoot, `${taskId}-${cut}`), 'directory');
  const branch = laneBranch(host.runBranch, taskId);
  if (existsSync(worktree)) removeDir(host.runDir, worktree);
  git.pruneWorktrees(host.runDir);
  mkdirSync(host.tasksRoot, { recursive: true });
  const base = git.headSha(host.runDir);
  git.addWorktreeReset(host.runDir, worktree, branch, base);
  return {
    worktree,
    branch,
    base,
    landedSeq: host.landings.length,
    fresh: false,
    cut,
    adrsBefore: readAdrs(worktree).length,
  };
}

/** Remove a lane's worktree and scratch branch. Its work is elsewhere by now, or deliberately discarded. */
export function discardLane(host: LaneHost | { runDir: string }, lane: Pick<LaneState, 'worktree' | 'branch'>): void {
  checkLanePath(host.runDir, lane.worktree);
  removeDir(host.runDir, lane.worktree);
  try {
    git.deleteBranch(host.runDir, lane.branch);
  } catch {
    // Never created, or already gone.
  }
}

export function checkLanePath(runDir: string, worktree: string): void {
  const root = checkedTreePath(dirname(runDir), tasksRootFor(runDir), 'directory');
  checkedTreePath(root, worktree, 'directory');
}

function removeDir(runDir: string, path: string): void {
  try {
    git.removeWorktreeForce(runDir, path);
  } catch {
    // Not a registered worktree, or git could not delete every file.
    try {
      rmSync(path, { recursive: true, force: true });
    } catch {
      // Left on disk; the per-cut directory name keeps it out of the way.
    }
  }
  try {
    git.pruneWorktrees(runDir);
  } catch {
    // Metadata only.
  }
}

/**
 * Commit whatever the lane holds onto a branch of its own, by name, and say
 * which. Undefined when the lane never got past its base: nothing to keep.
 */
export function parkLaneWork(
  runDir: string,
  lane: Pick<LaneState, 'worktree' | 'base'>,
  branch: string,
  message: string,
): string | undefined {
  if (!existsSync(lane.worktree)) return undefined;
  try {
    if (!git.isClean(lane.worktree)) git.commitAll(lane.worktree, message);
    const head = git.headSha(lane.worktree);
    if (head === lane.base) return undefined;
    git.setBranch(runDir, branch, head);
    return branch;
  } catch {
    return undefined;
  }
}

/** parkLaneWork for a blocked task. */
export function parkTaskWork(lane: LaneState, host: LaneHost, taskId: string, message: string): string | undefined {
  return parkLaneWork(host.runDir, lane, blockedBranchFor(host.runBranch, taskId), message);
}

/**
 * A lane's share of what is left of the run budget.
 *
 * `left` is the ceiling minus everything recorded minus this attempt's own
 * unrecorded spend. Grants other lanes hold are subtracted — that money is
 * promised — and what remains is split evenly between this task and every
 * running task that holds no grant yet, so the first lane to ask cannot take
 * it all. The sum of all grants never exceeds what is left, which bounds the
 * run's overshoot by what each invocation can overrun its own budget by.
 */
export function runShare(host: LaneHost, taskId: string, left: number): number {
  let held = 0;
  for (const [id, amount] of host.grants) if (id !== taskId) held += amount;
  const free = Math.max(0, left - held);
  const waiting = [...host.running].filter((id) => id !== taskId && !host.grants.has(id)).length;
  return free / (waiting + 1);
}

/** Kalfa's own files: written in the run worktree only, never part of a task's commit. */
export const BOOKKEEPING_FILES = ['TASKS.md', 'BLOCKED.md', join(ADR_DIR, 'README.md')];

/**
 * Take Kalfa's own files out of a lane's work before it is committed.
 *
 * The ADR index is regenerated in the run worktree after landing; two lanes
 * that both rewrote it would otherwise conflict on every rebase. BLOCKED.md is
 * the one a worker may legitimately append to — what it appended is returned,
 * to be appended to the run's copy.
 */
export function restoreBookkeeping(dir: string): { blockedNote?: string } {
  let blockedNote: string | undefined;
  for (const rel of BOOKKEEPING_FILES) {
    // Checked before it is read, restored or removed: a linked directory on
    // the way would point the unlink below at a file outside the lane.
    const path = checkedTreePath(dir, rel);
    const tracked = git.inHead(dir, rel);
    if (rel === 'BLOCKED.md' && existsSync(path)) {
      const now = readFileSync(path, 'utf8');
      const before = tracked ? git.showHead(dir, rel) : '';
      if (now.trim() !== before.trim()) {
        blockedNote = now.startsWith(before.trimEnd()) ? now.slice(before.trimEnd().length) : now;
      }
    }
    if (tracked) git.restoreFromHead(dir, rel);
    else if (existsSync(path)) unlinkSync(path);
  }
  return blockedNote && blockedNote.trim() ? { blockedNote } : {};
}

const ADR_NAME = /^(\d{4})-(.+)\.md$/;

/**
 * Give a lane's new decision records numbers nobody on the run branch has.
 *
 * Two lanes cut from the same tip are both told the same next number. Files
 * `0007-a.md` and `0007-b.md` rebase without a conflict and then collide in
 * the index; files both called `0007-x.md` conflict. So at landing, under the
 * lock, a lane's new records are checked against the run branch and, if any
 * number is taken, all of them are renumbered from the next free one —
 * filename, heading, and the lane's own references to the old numbers.
 */
export function renumberAdrs(laneDir: string, runDir: string): AdrRenumbering[] {
  const dir = checkedTreePath(laneDir, ADR_DIR, 'directory');
  if (!existsSync(dir)) return [];
  const added = readdirSync(dir)
    .filter((name) => ADR_NAME.test(name) && !git.inHead(laneDir, join(ADR_DIR, name)))
    .sort();
  if (added.length === 0) return [];

  const taken = new Set([
    ...readAdrs(runDir).map((a) => a.number),
    ...readAdrs(laneDir)
      .filter((a) => !added.includes(a.file))
      .map((a) => a.number),
  ]);
  const numbers = added.map((name) => Number(ADR_NAME.exec(name)![1]));
  const clash = numbers.some((n, i) => taken.has(n) || numbers.indexOf(n) !== i);
  if (!clash) return [];

  // All of them, from above everything taken, in the order the lane wrote them.
  let next = Math.max(0, ...taken) + 1;
  const pad = (n: number): string => String(n).padStart(4, '0');
  const plan = added.map((name) => {
    const [, num, slug] = ADR_NAME.exec(name)!;
    const to = pad(next++);
    const source = checkedTreePath(laneDir, join(dir, name));
    const output = checkedTreePath(laneDir, join(dir, `${to}-${slug}.md`));
    return { source, output, from: num!, to, slug: slug!, content: readFileSync(source, 'utf8') };
  });
  // One pass over every four-digit number, through a map: replacing number by
  // number would chain (0001 -> 0002, then that 0002 -> 0003).
  const map = new Map(plan.map((p) => [p.from, p.to]));
  // A two-step rename: 0007 -> 0009 while 0008 -> 0010 must not overwrite.
  for (const entry of plan) unlinkSync(checkedTreePath(laneDir, entry.source));
  for (const entry of plan) {
    // Only the lane's own new records are rewritten, and only their numbers
    // in the padded form a record is referred to by.
    const content = entry.content.replace(/\b\d{4}\b/g, (n) => map.get(n) ?? n);
    writeFileSync(checkedTreePath(laneDir, entry.output), content, 'utf8');
  }
  return plan.map((p) => ({ from: `${p.from}-${p.slug}.md`, to: `${p.to}-${p.slug}.md` }));
}

/**
 * After `renumberAdrs`: rewrite references to the old numbers in every text
 * file the lane added or modified since `base` — source comments, tests, docs.
 *
 * Only reference-shaped occurrences change (see `applyAdrRenumbering`); a bare
 * four-digit number in code is left alone. The renumbered records themselves
 * are skipped: `renumberAdrs` already rewrote them, and a second pass would
 * chain (0001 -> 0002, then that 0002 -> 0003). Files outside the lane's
 * change set are never touched. Returns the paths rewritten, as git prints them.
 */
export function rewriteAdrReferences(laneDir: string, base: string, renumbered: AdrRenumbering[]): string[] {
  if (renumbered.length === 0) return [];
  const adrDir = ADR_DIR.split(/[\\/]/).join('/');
  const records = new Set(renumbered.flatMap((r) => [`${adrDir}/${r.from}`, `${adrDir}/${r.to}`]));
  const rootReal = realpathSync(laneDir);
  const rewritten: string[] = [];
  for (const rel of git.filesChangedSince(laneDir, base).sort()) {
    if (records.has(rel)) continue;
    const path = join(laneDir, rel);
    let bytes: Buffer;
    try {
      // lstat, not stat: a symlink the lane added must not be followed, or
      // the rewrite would land on its target — possibly outside the lane, and
      // in any case a file git does not report as changed.
      if (!lstatSync(path).isFile()) continue;
      // A parent directory may itself be a symlink; refuse anything whose
      // real location is not inside the lane worktree.
      const inside = relative(rootReal, realpathSync(path));
      if (inside === '' || inside.startsWith('..') || isAbsolute(inside)) continue;
      bytes = readFileSync(path);
    } catch (err) {
      // The lane deleted it (or replaced a parent directory with a file):
      // nothing left to cite the old number. Anything else — permissions,
      // I/O — would leave a stale reference behind, so it stops the landing.
      if (isMissing(err)) continue;
      throw new Error(`rewriting ADR references: cannot read ${rel}: ${(err as Error).message}`, { cause: err });
    }
    // Binary: a NUL byte near the start, as git itself decides.
    if (bytes.subarray(0, 8000).includes(0)) continue;
    const before = bytes.toString('utf8');
    // Not UTF-8: rewriting would mangle the bytes around the reference.
    if (!Buffer.from(before, 'utf8').equals(bytes)) continue;
    const after = applyAdrRenumbering(before, renumbered);
    if (after !== before) {
      try {
        writeFileSync(checkedTreePath(laneDir, rel), after, 'utf8');
      } catch (err) {
        throw new Error(`rewriting ADR references: cannot write ${rel}: ${(err as Error).message}`, { cause: err });
      }
      rewritten.push(rel);
    }
  }
  return rewritten;
}

/** A path that no longer exists, as opposed to one that could not be read. */
function isMissing(err: unknown): boolean {
  const code = (err as NodeJS.ErrnoException | null)?.code;
  return code === 'ENOENT' || code === 'ENOTDIR';
}

/**
 * Put back whatever a command left in the run worktree: tracked files it
 * changed, and files it created that git does not ignore. Used after gates run
 * there, so their output never rides into a bookkeeping commit. `before` is
 * `git.statusLines(dir)` taken before the command ran.
 */
export function restoreTree(dir: string, before: Set<string>): void {
  for (const entry of git.statusEntries(dir)) {
    if (before.has(git.formatStatusLine(entry))) continue;
    const target = entry.path;
    try {
      if (git.inHead(dir, target)) git.restoreFromHead(dir, target);
      else rmSync(join(dir, target), { recursive: true, force: true });
    } catch {
      // Best effort; the next bookkeeping commit would show it.
    }
  }
}

/**
 * The plan in waves: wave 1 has no dependencies, wave n depends only on
 * earlier waves. It is how much the plan allows to run at once — the real
 * schedule is greedy, starting a task the moment its dependencies land.
 */
export function waves(plan: Plan): string[][] {
  const level = new Map<string, number>();
  for (const task of topoOrder(plan)) {
    const deps = task.deps.map((d) => level.get(d) ?? 0);
    level.set(task.id, deps.length > 0 ? Math.max(...deps) + 1 : 0);
  }
  const out: string[][] = [];
  for (const task of topoOrder(plan)) {
    const n = level.get(task.id)!;
    (out[n] ??= []).push(task.id);
  }
  return out;
}

/** The lines `validate` and `run --dry-run` print for a plan's waves. */
export function formatWaves(plan: Plan, parallel: number, indent = '  '): string[] {
  const list = waves(plan);
  const widest = Math.max(0, ...list.map((w) => w.length));
  const lines = list.map((wave, i) => `${indent}wave ${i + 1}: ${wave.join(', ')}`);
  const head =
    parallel > 1
      ? `parallel schedule (policy.parallel: ${parallel}) — up to ${Math.min(parallel, widest)} at once:`
      : widest > 1
        ? `parallel schedule — policy.parallel is 1, so these run one at a time; up to ${widest} could run at once:`
        : `parallel schedule — every task depends on the one before; nothing could run at once:`;
  return [head, ...lines];
}
