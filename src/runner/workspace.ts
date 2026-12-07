import { existsSync, lstatSync, mkdirSync, readdirSync, realpathSync } from 'node:fs';
import { basename, dirname, isAbsolute, join, relative, resolve, sep } from 'node:path';
import type { IsolationConfig, PolicyConfig } from '../config/schema.js';
import type { RunRecord } from '../types.js';
import { isStateEntry } from '../state/dir.js';
import * as git from '../git/git.js';

/**
 * Where a run does its work.
 *
 * Two directories, two jobs:
 *
 *   repo     the user's checkout. Holds `.kalfa/` — state, journal, artifacts,
 *            lock — so `kalfa status`, `status --watch` and `doctor` keep
 *            working from where the user is. Never switched, never edited.
 *   workDir  where the agents, gates, commits, TASKS.md, BLOCKED.md and
 *            docs/adr happen. With worktree isolation, a git worktree outside
 *            the repository on the run's own branch.
 *
 * The worktree lives outside the repository on purpose. Nested under it, the
 * user's own vitest, jest, tsc or eslint would discover a second copy of the
 * whole project — tests included — the next time they ran it.
 */

export class WorkspaceError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'WorkspaceError';
  }
}

export interface Workspace {
  mode: 'worktree' | 'none';
  /** The user's checkout. `.kalfa/` lives here. */
  repo: string;
  /** Where the run works. Equal to `repo` in mode `none`. */
  workDir: string;
  /** The run branch; undefined in mode `none`, where the Runner cuts it. */
  branch?: string;
  /**
   * What happened to the worktree. `created` and `recreated` are fresh
   * checkouts that need `isolation.setup`; `reused` already had it.
   */
  action: 'created' | 'recreated' | 'attached' | 'reused' | 'in-place';
}

/** Default: `<repo-parent>/.kalfa-worktrees/<repo-name>`. */
export function worktreeRoot(repo: string, isolation: Pick<IsolationConfig, 'dir'>): string {
  const abs = resolve(repo);
  if (isolation.dir) return resolve(abs, isolation.dir);
  return join(dirname(abs), '.kalfa-worktrees', basename(abs));
}

export function worktreePathFor(
  repo: string,
  isolation: Pick<IsolationConfig, 'dir'>,
  runId: string,
): string {
  return join(worktreeRoot(repo, isolation), runId);
}

export function runBranch(policy: Pick<PolicyConfig, 'branch'>, runId: string): string {
  return policy.branch.replace('{run_id}', runId);
}

/** Resolve the existing prefix even when the worktree directory is still missing. */
function canonical(path: string): string {
  let ancestor = resolve(path);
  const missing: string[] = [];
  for (;;) {
    try {
      // .native expands Windows 8.3 short names, which tmpdir() can return.
      const real = join(realpathSync.native(ancestor), ...missing);
      return process.platform === 'win32' ? real.toLowerCase() : real;
    } catch (err) {
      const parent = dirname(ancestor);
      // A dangling link can report ENOENT through realpath but still occupies
      // this path. Its destination is unknown, so fail the containment check.
      if ((err as NodeJS.ErrnoException).code !== 'ENOENT' || parent === ancestor ||
          lstatSync(ancestor, { throwIfNoEntry: false })) throw err;
      missing.unshift(basename(ancestor));
      ancestor = parent;
    }
  }
}

/** Is `child` the same as or inside `parent`? */
export function isInside(parent: string, child: string): boolean {
  const rel = relative(canonical(parent), canonical(child));
  return rel !== '..' && !rel.startsWith(`..${sep}`) && !isAbsolute(rel);
}

/** Is there a git checkout rooted exactly at `path`? */
function isCheckoutRoot(path: string): boolean {
  if (!existsSync(join(path, '.git'))) return false;
  try {
    return canonical(git.topLevel(path)) === canonical(path);
  } catch {
    return false;
  }
}

/**
 * Create, reuse or recreate the run's worktree.
 *
 *   new run                     -> `git worktree add -b <branch> <path> HEAD`
 *   resume, directory present   -> reuse it, after checking it is on the branch
 *   resume, directory deleted   -> prune git's stale entry, re-add from the branch
 *
 * Throws WorkspaceError with something actionable rather than letting a raw
 * git error be the last line of an unattended run's log.
 */
export function prepareWorktree(opts: {
  repo: string;
  runId: string;
  policy: Pick<PolicyConfig, 'branch'>;
  isolation: Pick<IsolationConfig, 'dir'>;
  /** The path an earlier attempt at this run id recorded, if any. */
  recordedPath?: string;
  /** Start point for a new branch. Defaults to HEAD of `repo`. */
  startPoint?: string;
}): Workspace {
  const repo = resolve(opts.repo);
  const branch = runBranch(opts.policy, opts.runId);
  const path = resolve(opts.recordedPath ?? worktreePathFor(repo, opts.isolation, opts.runId));

  if (isInside(path, repo)) {
    throw new WorkspaceError(
      `the worktree path ${path} contains the repository itself — set isolation.dir to somewhere else`,
    );
  }

  if (isCheckoutRoot(path)) {
    const onBranch = git.currentBranch(path);
    if (onBranch !== branch) {
      throw new WorkspaceError(
        `${path} is a checkout of ${onBranch}, not of the run branch ${branch}.\n` +
          `  Move it aside, or check out ${branch} in it, then resume.`,
      );
    }
    return { mode: 'worktree', repo, workDir: path, branch, action: 'reused' };
  }

  if (existsSync(path) && readdirSync(path).length > 0) {
    throw new WorkspaceError(
      `${path} exists and is not a git checkout — kalfa will not write a worktree over it.\n` +
        `  Move it aside, or point isolation.dir somewhere else.`,
    );
  }

  // A worktree directory deleted by hand is still registered with git, and
  // git refuses to check its branch out anywhere else until that record is
  // dropped. Pruning only removes records of directories that are gone.
  git.pruneWorktrees(repo);
  mkdirSync(dirname(path), { recursive: true });

  try {
    if (git.branchExists(repo, branch)) {
      git.addWorktreeForBranch(repo, path, branch);
      return {
        mode: 'worktree',
        repo,
        workDir: path,
        branch,
        action: opts.recordedPath ? 'recreated' : 'attached',
      };
    }
    git.addWorktree(repo, path, branch, opts.startPoint ?? 'HEAD');
    return { mode: 'worktree', repo, workDir: path, branch, action: 'created' };
  } catch (err) {
    if (!(err instanceof git.GitError)) throw err;
    const checkedOut = /already (checked out|used by worktree)/i.test(err.message);
    throw new WorkspaceError(
      `could not create the run worktree at ${path}:\n  ${err.message}` +
        (checkedOut
          ? `\n  ${branch} is checked out somewhere else — probably your own checkout. ` +
            `Switch that checkout to another branch, then resume.`
          : ''),
    );
  }
}

/**
 * Remove a finished run's worktree, for `isolation.keep: false`.
 *
 * Never forced: `git worktree remove` refuses a tree with uncommitted changes,
 * and that refusal is the right answer — it is returned as a warning and the
 * directory stays. The branch is never touched.
 */
export function removeRunWorktree(repo: string, path: string): string | undefined {
  try {
    git.removeWorktree(repo, path);
    return undefined;
  } catch (err) {
    return `kept the worktree at ${path}: ${(err as Error).message}`;
  }
}

/**
 * What the user has not committed, minus Kalfa's own state directory.
 *
 * In worktree mode these are simply not part of the run — the worktree starts
 * from HEAD — and the user needs telling, because the common case is a
 * just-written docs/SPEC.md or plan the agents will then never see.
 */
export function uncommittedChanges(repo: string): git.StatusEntry[] {
  return git.statusEntries(repo).filter((entry) => !isStateEntry(entry));
}

/** The lines worth saying about uncommitted changes a worktree run leaves out. */
export function uncommittedWarning(entries: git.StatusEntry[]): string {
  const lines = entries.map(git.formatStatusLine);
  const files = entries.map((entry) => entry.path);
  const docs = files.filter((f) => /^docs\//.test(f) || /^kalfa\./.test(f));
  return (
    `warning: uncommitted changes in your checkout are NOT part of this run — the\n` +
    `worktree starts from your last commit (HEAD):\n` +
    lines.slice(0, 10).map((l) => `  ${l}\n`).join('') +
    (lines.length > 10 ? `  ... and ${lines.length - 10} more\n` : '') +
    (docs.length > 0
      ? `The agents will not see ${docs.slice(0, 3).join(', ')}${docs.length > 3 ? ', ...' : ''}.\n` +
        `If they should, stop now (Ctrl-C), commit, and start again.\n`
      : '') +
    `\n`
  );
}

/**
 * Where the result is and how to look at it.
 *
 * With worktree isolation the morning review no longer happens in the user's
 * checkout, and `cat TASKS.md` in the wrong directory prints the previous
 * run's board — or nothing. So the location is said every time, with commands
 * that read the result from anywhere in the repository.
 */
/**
 * `kept: false` says the caller is about to remove the worktree (autopilot's
 * cleanup), so it is described as removed even while it still exists.
 */
export function reviewHints(run: RunRecord, options: { kept?: boolean } = {}): string[] {
  const lines: string[] = [];
  if (!run.branch) return lines;
  const base = run.baseBranch ?? run.baseCommit?.slice(0, 8);
  const differs = base !== undefined && base !== run.branch;
  const present = run.worktree && options.kept !== false ? existsSync(run.worktree) : false;

  if (run.worktree) {
    lines.push(
      `worktree  ${run.worktree}${present ? '' : '  (removed — the branch still has everything)'}`,
    );
  }
  lines.push(`branch    ${run.branch}${differs ? `  (from ${base})` : ''}`);
  if (differs) {
    lines.push(`  git log --oneline ${base}..${run.branch}    what it committed`);
    lines.push(`  git diff ${base}...${run.branch}    everything it changed`);
  }
  if (run.worktree && present) {
    lines.push(`  cd "${run.worktree}"    TASKS.md, BLOCKED.md and docs/adr are there`);
  }
  return lines;
}

/** Lockfiles that mean a worktree needs an install before any gate can pass. */
export const LOCKFILE_SETUP: ReadonlyArray<readonly [string, string]> = [
  ['package-lock.json', 'npm ci'],
  ['pnpm-lock.yaml', 'pnpm install --frozen-lockfile'],
  ['yarn.lock', 'yarn install --frozen-lockfile'],
  ['bun.lockb', 'bun install'],
  ['bun.lock', 'bun install'],
];

/** The install command for the first lockfile found in `dir`, if any. */
export function detectSetup(dir: string): string[] {
  for (const [file, command] of LOCKFILE_SETUP) {
    if (existsSync(join(dir, file))) return [command];
  }
  return [];
}

/**
 * The trap worktree isolation sets for an existing config: a bare checkout
 * with no installed dependencies, and gates that fail on every attempt of
 * every task for a reason that has nothing to do with the work.
 */
export function setupWarning(setup: readonly string[], workDir: string): string | undefined {
  const suggested = detectSetup(workDir);
  if (setup.length > 0 || suggested.length === 0) return undefined;
  return (
    `warning: isolation.setup is empty, but this project has a lockfile. The worktree is a
` +
    `bare checkout with no installed dependencies, so gates that need them will fail on
` +
    `every attempt. Add to kalfa.yaml:
` +
    `  isolation:
    setup: ["${suggested[0]}"]

`
  );
}
