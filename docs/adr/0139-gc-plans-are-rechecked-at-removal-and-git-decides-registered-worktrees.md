# 0139. A gc plan carries its roots and is re-checked at removal; git decides what is a registered worktree

- **Status:** accepted
- **Task:** T9
- **Reversal cost:** moderate

## Context
The task fixes `applyGc(plan)` with no `cwd` argument, so the plan must carry
what removal needs. It says to remove with `git worktree remove --force` and
to use `rmSync` for an unregistered directory. It does not say:
- whether containment is checked only at planning time;
- how to tell a registered worktree from a plain directory;
- which root applies when there is no `kalfa.yaml`;
- where the forced git call should live.

`git.ts` already has `removeWorktreeForce`, which passes `--force` twice and so
also removes locked worktrees. The header of `git.ts` promises that nothing in
it removes the run's worktree, and operator-docs tests assert that promise.

## Decision
- **Plan contents:** a `GcPlan` holds `cwd` and `roots`: the real paths, which
  are lowercased on Windows, of `worktreeRoot(cwd, isolation)` and of
  `<cwd>/.kalfa`, for the roots that exist.
- **Containment:** a path qualifies only if its real path is *strictly*
  inside a root, never the root itself. A dangling link or an unreadable path
  fails the check. The check runs while planning, before any size walk or git
  status, and again in `applyGc` right before each removal.
- **Registered worktrees:** a path is a registered worktree when its real path
  equals one of `git worktree list --porcelain` for `cwd`, after both are
  realpathed. Only a registered *run* worktree is checked for uncommitted
  changes, with `git.statusEntries`, and the check runs again at removal.
- **Removing a registered worktree:** gc runs `git -c core.longpaths=true
  worktree remove --force <path>`, passing `--force` only once, so a locked
  worktree is reported as `skipped: <git message>`. When git fails, gc never
  falls back to `rmSync`.
- **Removing anything else:** an unregistered directory, and the artifacts
  directory, are removed with `rmSync({ recursive, force, maxRetries: 3 })`.
- **After removal:** an emptied `<run>.tasks/` directory is removed with
  `rmdir`. `git worktree prune` runs once at the end, if anything was removed.
- **Where the git call lives:** the forced `git worktree remove` is in
  `src/gc/gc.ts`, not in `git.ts`, so the header of `git.ts` stays true.
- **Root without a `kalfa.yaml`:** the CLI uses the default worktree root. A
  `kalfa.yaml` that exists but does not load fails the command.

## Consequences
- A plan serialized with `--json` and applied later is still safe, because
  every path is checked again.
- When the worktree root does not exist, nothing can qualify under it, and
  such paths are reported as outside the roots.
- A locked worktree is never collected. The user has to unlock it first.
- The README Safety section still says the run's worktree is never
  force-removed. Q4, the documentation task, has to qualify that for gc.

## Alternatives considered
- **Reuse `removeWorktreeForce`:** it passes `--force` twice, which overrides
  a lock someone set on purpose, and putting gc's call in `git.ts` would break
  that file's documented promise.
- **Check containment only at plan time:** a link swapped in between planning
  and removal would then be followed.
- **Treat any directory with a `.git` file as a worktree:** a planted `.git`
  file would decide how the directory is removed. Git's own list is the
  authority.
