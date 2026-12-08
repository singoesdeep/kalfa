import { execFileSync } from 'node:child_process';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

/**
 * Git is Kalfa's undo button. Every guarantee the runner makes — "a failed
 * task never poisons the next one", "you can read what it did in the morning",
 * "nothing is lost" — is really a git guarantee.
 *
 * Nothing here touches a remote, and nothing here deletes, force-moves or
 * rewrites the run branch, the user's branches or the run's worktree — with
 * two narrow exceptions that lose no work. With `isolation.keep: false`, a run
 * that ended on its own has its worktree removed with `worktree remove`, never
 * forced (git refuses a dirty tree, and the directory stays). And in a
 * sequential run, the worker's own commit is undone with `reset --soft`
 * straight to the SHA the attempt started from, which returns the run branch
 * to its pre-attempt tip however many commits the worker made, and keeps
 * every change in the tree for the gates and the reviewer. Otherwise the run branch only moves forward, and the worst done to the
 * user's work is a stash, which is recoverable.
 *
 * The other exception is Kalfa's own scratch for parallel lanes. A lane
 * scratch branch (`<run-branch>--<task>`) is rebased onto the run branch as
 * part of landing, and deleted with `branch -D`; a lane is cut and re-cut with
 * `worktree add -B`, which resets its branch to the run tip; a lane worktree
 * is removed with `worktree remove --force --force`; and the lane branch that
 * parks a blocked or interrupted lane's work (`<run-branch>--<task>-blocked` /
 * `-interrupted`) is set with `branch -f`. Most cleanup happens after the lane
 * has landed or been parked, so its work is committed elsewhere. Two cases
 * discard a lane whose commit was neither landed nor parked: a retry after a
 * failed landing (a conflicting rebase; the scratch branch is discarded
 * without its commit being landed or parked, and with artifacts enabled the
 * attempt's evidence, its pre-gate `diff.patch` and `landing.conflict.txt`
 * among it, stays in the run's artifacts), and a resume that discards a lane on purpose and records it in
 * the journal.
 */

export class GitError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'GitError';
  }
}

function git(args: string[], cwd: string): string {
  return gitRaw(args, cwd).trim();
}

/** `git` without the trim, for output whose leading whitespace means something. */
function gitRaw(args: string[], cwd: string): string {
  try {
    return execFileSync('git', args, {
      cwd,
      encoding: 'utf8',
      maxBuffer: 32 * 1024 * 1024,
      // Capture stderr instead of letting it reach the terminal.
      //
      // execFileSync forwards a child's stderr to the parent's by default, and
      // several of these calls are expected to fail or to complain: probing for
      // a branch that does not exist prints "fatal: Needed a single revision",
      // and on Windows every staging operation emits a CRLF warning per file.
      // Unfiltered, Kalfa's own progress output drowns in git chatter, and a
      // "fatal:" line in the middle of a successful run reads as a crash.
      // Failures still surface — the catch below reads stderr off the error.
      stdio: ['ignore', 'pipe', 'pipe'],
    });
  } catch (err) {
    const e = err as { stderr?: string; message: string };
    throw new GitError(`git ${args.join(' ')} failed: ${(e.stderr ?? e.message).trim()}`);
  }
}

export function isRepo(cwd: string): boolean {
  try {
    return git(['rev-parse', '--is-inside-work-tree'], cwd) === 'true';
  } catch {
    return false;
  }
}

export function currentBranch(cwd: string): string {
  return git(['rev-parse', '--abbrev-ref', 'HEAD'], cwd);
}

export function headSha(cwd: string): string {
  return git(['rev-parse', 'HEAD'], cwd);
}

/**
 * One entry of `git status --porcelain`: the two-character status column
 * (`" M"`, `"??"`, `"R "`, ...), the path as it is on disk relative to the
 * top of the tree, and for a rename or copy the path it came from.
 */
export interface StatusEntry {
  code: string;
  path: string;
  origPath?: string;
}

/**
 * The working tree's status, parsed. Empty means a clean tree, untracked
 * files included.
 *
 * Read with `-z` and never trimmed: the first column is significant even when
 * it is a space, and `-z` prints paths verbatim — no C-string quoting of
 * spaces or non-ASCII bytes — so a path here is the file's real name.
 */
export function statusEntries(cwd: string, opts: { optionalLocks?: boolean } = {}): StatusEntry[] {
  const args = ['status', '--porcelain', '-z', '--untracked-files=all'];
  if (opts.optionalLocks === false) args.unshift('--no-optional-locks');
  const fields = gitRaw(args, cwd).split('\0');
  const entries: StatusEntry[] = [];
  for (let i = 0; i < fields.length; i++) {
    const field = fields[i]!;
    if (field.length < 4) continue;
    const entry: StatusEntry = { code: field.slice(0, 2), path: field.slice(3) };
    // A rename or copy is followed by its original path as a field of its own.
    if (/[RC]/.test(entry.code)) {
      const orig = fields[++i];
      if (orig) entry.origPath = orig;
    }
    entries.push(entry);
  }
  return entries;
}

/** Characters that would let one formatted path run into the next line or field. */
const UNSAFE_IN_LINE = /[\x00-\x1f\x7f"\\]/g;

/**
 * A path as it appears in a status line: verbatim when that is unambiguous,
 * otherwise as a double-quoted C string the way git itself quotes paths
 * (`\n`, `\t`, `\"`, `\\`, other control bytes as `\ooo`).
 *
 * Quoted when the path holds a control character, a `"` or a `\` — so a raw
 * path can never contain a line break, nor start like a quoted one — or a
 * ` ->` or `-> `, so the ` -> ` of a rename line can neither sit inside a raw
 * path nor straddle the boundary between a raw path and the separator.
 */
function quoteStatusPath(path: string): string {
  UNSAFE_IN_LINE.lastIndex = 0;
  if (!UNSAFE_IN_LINE.test(path) && !path.includes(' ->') && !path.includes('-> ')) return path;
  const escaped = path.replace(UNSAFE_IN_LINE, (c) => {
    switch (c) {
      case '\n':
        return '\\n';
      case '\t':
        return '\\t';
      case '\r':
        return '\\r';
      case '"':
        return '\\"';
      case '\\':
        return '\\\\';
      default:
        return `\\${c.charCodeAt(0).toString(8).padStart(3, '0')}`;
    }
  });
  return `"${escaped}"`;
}

/**
 * An entry as one human-readable line: `XY path`, or `XY orig -> path`.
 *
 * Distinct statuses always give distinct sequences of lines, even joined
 * with `\n`: a path that could blur a line or rename boundary is quoted (see
 * `quoteStatusPath`). Ordinary paths, spaces and non-ASCII included, are
 * printed as they are. `StatusEntry` itself keeps every path verbatim.
 */
export function formatStatusLine(entry: StatusEntry): string {
  const orig = entry.origPath !== undefined ? `${quoteStatusPath(entry.origPath)} -> ` : '';
  return `${entry.code} ${orig}${quoteStatusPath(entry.path)}`;
}

/**
 * Porcelain status lines, for comparing before and after and for printing.
 * The two-character status column is always intact, and no line contains a
 * line break, so `statusLines(cwd).join('\n')` is an exact fingerprint of the
 * status. Empty means a clean tree.
 */
export function statusLines(cwd: string): string[] {
  return statusEntries(cwd).map(formatStatusLine);
}

export function isClean(cwd: string): boolean {
  return statusEntries(cwd).length === 0;
}

export function hasCommits(cwd: string): boolean {
  try {
    git(['rev-parse', 'HEAD'], cwd);
    return true;
  } catch {
    return false;
  }
}

/**
 * A content hash of the working tree, including untracked files.
 *
 * This is how Kalfa answers "did the worker actually change anything?".
 * `isClean` cannot answer it: Kalfa's own report files, and the accumulated
 * work of earlier tasks when commit_per_task is off, both leave the tree
 * legitimately dirty. Comparing a tree hash before and after an attempt is
 * exact and independent of both.
 *
 * Staging as a side effect is harmless — every commit path here stages
 * everything anyway.
 */
export function treeHash(cwd: string): string {
  git(['add', '--all'], cwd);
  return git(['write-tree'], cwd);
}

/** The tree of the last commit — the baseline a task's work is measured against. */
export function headTreeHash(cwd: string): string {
  return git(['rev-parse', 'HEAD^{tree}'], cwd);
}

/**
 * Undo a commit the worker made itself, keeping every change in the tree.
 *
 * Builders sometimes commit their own work despite not being asked to. That
 * quietly breaks the invariant the whole pipeline rests on — the task's work
 * is uncommitted when the gates and the reviewer look at it — and the damage
 * is not cosmetic: the reviewer reads `git diff HEAD`, so it would be handed
 * an empty diff and approve nothing at all.
 *
 * A soft reset puts the content back in the index without touching a single
 * byte of it, and everything downstream then works as designed.
 */
export function softResetTo(cwd: string, sha: string): void {
  git(['reset', '--soft', sha], cwd);
}

export function createBranch(cwd: string, name: string): void {
  git(['checkout', '-b', name], cwd);
}

export function branchExists(cwd: string, name: string): boolean {
  try {
    git(['rev-parse', '--verify', `refs/heads/${name}`], cwd);
    return true;
  } catch {
    return false;
  }
}

/**
 * Stage everything and commit. Returns the new sha, or undefined when the
 * agent produced no change at all — which is a task failure, not a success,
 * and the caller treats it that way.
 */
export function commitAll(cwd: string, message: string): string | undefined {
  git(['add', '--all'], cwd);
  const staged = git(['diff', '--cached', '--name-only'], cwd);
  if (staged.length === 0) return undefined;
  // --no-verify is deliberate: hooks are the user's gates, and Kalfa runs its
  // own configured gates before ever reaching this point. A hook that prompts
  // would hang an unattended run.
  git(['commit', '--no-verify', '-m', message], cwd);
  return headSha(cwd);
}

/** Commit the named generated files without sweeping in other work. */
export function commitFiles(cwd: string, files: string[], message: string): string {
  git(['add', '--force', '--', ...files], cwd);
  git([...NO_HOOKS, 'commit', '--only', '-m', message, '--', ...files], cwd);
  return headSha(cwd);
}

export function commitSubject(cwd: string, rev: string): string {
  return git(['show', '-s', '--format=%s', rev, '--'], cwd);
}

/**
 * Park abandoned work so the next task starts from a known-good tree.
 * Returns the stash ref for the report; the work is fully recoverable.
 */
export function stashAll(cwd: string, message: string): string | undefined {
  if (isClean(cwd)) return undefined;
  git(['stash', 'push', '--include-untracked', '-m', message], cwd);
  try {
    return git(['rev-parse', 'stash@{0}'], cwd);
  } catch {
    return undefined;
  }
}

/** Names of files changed since a given commit, for the run report. */
export function changedFiles(cwd: string, sinceSha: string): string[] {
  return git(['diff', '--name-only', `${sinceSha}..HEAD`], cwd)
    .split('\n')
    .filter((line) => line.trim().length > 0);
}

/**
 * Files the working tree adds or changes relative to a given commit: tracked
 * changes, committed or not, plus untracked files git does not ignore. Paths
 * are as git prints them (forward slashes), deletions included.
 */
export function filesChangedSince(cwd: string, sinceSha: string): string[] {
  const split = (out: string): string[] => out.split('\0').filter((p) => p.length > 0);
  const tracked = split(git(['diff', '--name-only', '-z', sinceSha], cwd));
  const untracked = split(git(['ls-files', '--others', '--exclude-standard', '-z'], cwd));
  return [...new Set([...tracked, ...untracked])];
}

/**
 * Files the working tree changes relative to HEAD, untracked included.
 *
 * This is what the reviewer is about to look at, so it is what protected-path
 * detection has to run against — the committed diff is too late.
 */
export function pendingFiles(cwd: string): string[] {
  // For a rename, the new path is what was written.
  return statusEntries(cwd).map((entry) => entry.path);
}

/**
 * The uncommitted diff — exactly what the reviewer is handed.
 *
 * Kept as an artifact so a blocking finding can be read against the code it
 * was made about, months later, after the work has been stashed or amended.
 * Untracked files show up because everything upstream of this has already run
 * `git add --all` (see treeHash), which is what makes `git diff HEAD` complete.
 */
export function pendingDiff(cwd: string, maxChars = 2_000_000): string {
  const diff = git(['diff', 'HEAD'], cwd);
  return diff.length > maxChars
    ? `${diff.slice(0, maxChars)}\n[... ${diff.length - maxChars} characters truncated ...]`
    : diff;
}

export function pendingDiffStat(cwd: string): string {
  return git(['diff', 'HEAD', '--stat'], cwd);
}

export function diffStat(cwd: string, sinceSha: string): string {
  return git(['diff', '--stat', `${sinceSha}..HEAD`], cwd);
}

/**
 * Worktrees: a second checkout of the same repository, on its own branch.
 *
 * This is how a run stays out of the user's checkout. None of these rewrite
 * history: `add` creates a directory and (optionally) a branch at a commit
 * that already exists, `remove` refuses a dirty worktree unless forced — and
 * Kalfa never forces it — and `prune` only drops git's bookkeeping for
 * worktree directories that no longer exist on disk.
 *
 * `core.longpaths` is set per command, not in the user's config: a worktree
 * nested a few directories deep on Windows reaches MAX_PATH sooner than the
 * checkout it was made from.
 */
const LONGPATHS = ['-c', 'core.longpaths=true'];

/** Create a worktree at `path` on a NEW branch `branch`, starting at `startPoint`. */
export function addWorktree(cwd: string, path: string, branch: string, startPoint: string): void {
  git([...LONGPATHS, 'worktree', 'add', '-b', branch, path, startPoint], cwd);
}

/** Create a worktree at `path` with a detached HEAD at `startPoint`; no branch is created or moved. */
export function addWorktreeDetached(cwd: string, path: string, startPoint: string): void {
  git([...LONGPATHS, 'worktree', 'add', '--detach', path, startPoint], cwd);
}

/** The absolute path of the git directory of the checkout at `cwd` (a linked worktree's own admin dir). */
export function absoluteGitDir(cwd: string): string {
  return git(['rev-parse', '--absolute-git-dir'], cwd);
}

/** Create a worktree at `path` checking out an EXISTING branch. */
export function addWorktreeForBranch(cwd: string, path: string, branch: string): void {
  git([...LONGPATHS, 'worktree', 'add', path, branch], cwd);
}

/** Remove a worktree. Refuses (throws) when it has uncommitted changes. */
export function removeWorktree(cwd: string, path: string): void {
  git(['worktree', 'remove', path], cwd);
}

/** Forget worktrees whose directories were deleted by hand. Metadata only. */
export function pruneWorktrees(cwd: string): void {
  git(['worktree', 'prune'], cwd);
}

export interface WorktreeEntry {
  path: string;
  head?: string;
  /** Short branch name, absent for a detached worktree. */
  branch?: string;
}

/** `git worktree list --porcelain`, parsed. The first entry is the main checkout. */
export function worktreeList(cwd: string): WorktreeEntry[] {
  const entries: WorktreeEntry[] = [];
  let current: WorktreeEntry | undefined;
  for (const line of git(['worktree', 'list', '--porcelain'], cwd).split('\n')) {
    if (line.startsWith('worktree ')) {
      current = { path: line.slice('worktree '.length).trim() };
      entries.push(current);
    } else if (current && line.startsWith('HEAD ')) {
      current.head = line.slice('HEAD '.length).trim();
    } else if (current && line.startsWith('branch ')) {
      current.branch = line.slice('branch '.length).trim().replace(/^refs\/heads\//, '');
    }
  }
  return entries;
}

/**
 * Parallel lanes (src/runner/lanes.ts).
 *
 * Each lane works on a scratch branch of Kalfa's own, in a worktree of its
 * own. These helpers may reset, rebase and delete THOSE branches; nothing
 * here rewrites the run branch, which they only ever move forward — by a
 * fast-forward to a commit that already sits on top of it, or by a revert.
 */

/**
 * A worktree at `path` on branch `branch`, (re)set to `startPoint`. `-B`
 * because a retry reuses the lane's branch name: whatever an abandoned
 * attempt left on it was parked first or, after a failed landing, is
 * discarded without being landed or parked; with artifacts enabled, the
 * attempt's evidence (its pre-gate diff, and the conflict or failed gates)
 * stays in the run's artifacts.
 */
export function addWorktreeReset(cwd: string, path: string, branch: string, startPoint: string): void {
  git([...LONGPATHS, 'worktree', 'add', '-B', branch, path, startPoint], cwd);
}

/**
 * Remove a lane's worktree even when it is dirty. Called on a worktree whose
 * work has already been landed or parked, on one a retry after a failed
 * landing is re-cutting, or on one a resume is discarding on purpose and has
 * recorded in the journal.
 */
export function removeWorktreeForce(cwd: string, path: string): void {
  git(['worktree', 'remove', '--force', '--force', path], cwd);
}

export function deleteBranch(cwd: string, name: string): void {
  git(['branch', '-D', name], cwd);
}

/** Point `name` at `sha`, creating it if need be. */
export function setBranch(cwd: string, name: string, sha: string): void {
  git(['branch', '-f', name, sha], cwd);
}

export function revParse(cwd: string, rev: string): string {
  return git(['rev-parse', rev], cwd);
}

/** The full sha of the commit `rev` names (`git rev-parse --verify <rev>^{commit}`); throws when there is none. */
export function verifyCommit(cwd: string, rev: string): string {
  return git(['rev-parse', '--verify', '--quiet', `${rev}^{commit}`], cwd);
}

/** Is `ancestor` reachable from `descendant`? */
export function isAncestor(cwd: string, ancestor: string, descendant: string): boolean {
  try {
    git(['merge-base', '--is-ancestor', ancestor, descendant], cwd);
    return true;
  } catch {
    return false;
  }
}

/** Does HEAD have a file at `path`? */
export function inHead(cwd: string, path: string): boolean {
  try {
    git(['cat-file', '-e', `HEAD:${path.replace(/\\/g, '/')}`], cwd);
    return true;
  } catch {
    return false;
  }
}

/** Put `path` back as HEAD has it, staged and on disk. */
export function restoreFromHead(cwd: string, path: string): void {
  git(['checkout', 'HEAD', '--', path.replace(/\\/g, '/')], cwd);
}

/** A file's content as HEAD has it. */
export function showHead(cwd: string, path: string): string {
  return showHeadAt(cwd, 'HEAD', path);
}

export function showHeadAt(cwd: string, rev: string, path: string): string {
  return git(['show', `${rev}:${path.replace(/\\/g, '/')}`], cwd);
}

/**
 * No hooks for Kalfa's own landing operations, for the reason `commitAll`
 * passes --no-verify: hooks are the user's gates, Kalfa runs its own, and a
 * hook that prompts would hang an unattended run. A rebase and a fast-forward
 * have hooks --no-verify does not reach (post-rewrite, post-merge,
 * post-checkout), so they are pointed at a directory that does not exist.
 */
const NO_HOOKS = ['-c', `core.hooksPath=${join(tmpdir(), 'kalfa-no-hooks', String(process.pid))}`];

export type RebaseResult =
  | { ok: true }
  | { ok: false; files: string[]; conflict: string };

/**
 * Replay the current branch's commits onto `onto`. On a conflict, says which
 * files and what the markers look like — then aborts, leaving the branch
 * exactly as it was.
 */
export function rebaseOnto(cwd: string, onto: string): RebaseResult {
  try {
    git([...NO_HOOKS, '-c', 'core.editor=true', 'rebase', '--no-verify', onto], cwd);
    return { ok: true };
  } catch (err) {
    let files: string[] = [];
    let conflict = (err as Error).message;
    try {
      files = git(['diff', '--name-only', '--diff-filter=U'], cwd).split('\n').filter(Boolean);
      if (files.length > 0) conflict = git(['diff'], cwd);
    } catch {
      // Not mid-rebase after all; the message is what there is.
    }
    try {
      git(['rebase', '--abort'], cwd);
    } catch {
      // Nothing to abort.
    }
    return { ok: false, files, conflict };
  }
}

/** Move the checked-out branch forward to `rev`; refuses anything but a fast-forward. */
export function mergeFastForward(cwd: string, rev: string): void {
  git([...NO_HOOKS, 'merge', '--ff-only', '-q', rev], cwd);
}

/** Undo `sha` with a new commit. History keeps both. */
export function revertCommit(cwd: string, sha: string, message: string): string {
  git([...NO_HOOKS, 'revert', '--no-commit', sha], cwd);
  git(['commit', '--no-verify', '-m', message], cwd);
  return headSha(cwd);
}

/** Files committed in `sha`, as paths. */
export function filesIn(cwd: string, sha: string): string[] {
  return git(['show', '--name-only', '--format=', sha], cwd).split('\n').filter(Boolean);
}

/**
 * The top of the working tree `cwd` is in. For a linked worktree this is the
 * worktree's own root, not the main checkout's.
 */
export function topLevel(cwd: string): string {
  return git(['rev-parse', '--show-toplevel'], cwd);
}
