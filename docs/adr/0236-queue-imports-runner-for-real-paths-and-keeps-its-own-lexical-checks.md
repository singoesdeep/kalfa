# 0236. `internal/queue` imports `internal/runner` for `RealPath`, and keeps its own lexical `isInside` and `resolveFrom`

- **Status:** accepted
- **Task:** T9
- **Reversal cost:** trivial

## Context
`readGoalSpec` in `src/queue/plan-goal.ts` decides containment twice: first
lexically, with its own `isInside` (`path.relative`) on `path.resolve(cwd, spec)`,
then on `realpathSync.native` of both the spec and the worktree. The task says
to port `isInside` as a private function and not to use `runner.IsInside`.
It does not say where the real path and `path.resolve` come from. Go's
`filepath.EvalSymlinks` does not resolve junctions on Windows, so a junction
`docs` leading outside the worktree would report "does not exist" instead of
"is outside the repository". `filepath.Join` puts a rooted spec like `/x`
or `\x` inside the root on Windows, where Node puts it on the root's drive.

## Decision
- `internal/queue` imports `internal/runner` and uses `runner.RealPath`
  (ADR 0209, exported for gc by ADR 0220) for both real paths. This mirrors
  `src/queue` already depending on the runner in the TypeScript.
  `internal/runner` must never import `internal/queue`.
- `isInside` is private to `internal/queue`. It uses `filepath.Rel`, where
  `"."` stands for Node's `''`. A `Rel` error, which happens when the paths
  are on different volumes, counts as not inside, because Node then returns
  an absolute path.
- `resolveFrom` and `absolute` are copied from `internal/runner/workspace.go`
  as private functions, rather than exported from the runner, to keep the
  diff in this package.

## Consequences
- The Windows real-path syscall has one implementation, as with gc.
- There are now two copies of `resolveFrom`, in `internal/runner` and in
  `internal/queue`, and a third variant in `internal/git`. A fix to the
  `path.win32` handling has to be made in each copy.

## Alternatives considered
- **`filepath.EvalSymlinks`.** On Windows it gets junctions wrong (ADR 0209).
- **Exporting `runner.ResolveFrom`.** That would add one more thin wrapper to
  the runner's API for a single caller. It remains a trivial follow-up if a
  third package needs it.
