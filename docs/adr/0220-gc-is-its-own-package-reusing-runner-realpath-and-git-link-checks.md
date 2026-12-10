# 0220. `internal/gc` imports `internal/runner`, and reuses the runner's real path and git's link check through thin exported wrappers

- **Status:** accepted
- **Task:** T2
- **Reversal cost:** moderate

## Context
`src/gc/gc.ts` compares real paths (`realpathSync.native`, lowercased on
Windows) and refuses any path component that `lstat` reports as a symbolic
link. On Windows, Node reports a junction as a symbolic link and resolves it
in `realpathSync.native`. Go does neither: `filepath.EvalSymlinks` leaves
junctions alone since Go 1.23, and `os.Lstat` reports a junction as
`ModeIrregular`. If the port used them naively, a junction from
`<root>/<runA>` to a kept `<root>/<runB>` would pass the link check, and
`git worktree remove --force` would then remove run B.

The repository already solves both problems. `runner.realpath` uses
`GetFinalPathNameByHandleW` (ADR 0209). `git.isLink` treats every reparse
point as a link (ADR 0164). Both are unexported. The task fixes the gc API
and leaves open where these helpers come from. It also leaves open the Go
types of two `GcOptions` fields: `protectedRunIds` (a `Set<string>`) and
`artifacts` (fixed as `bool`).

## Decision
- Add `runner.RealPath(path)`, a one-line exported wrapper around the
  unexported `realpath`. gc lowercases the result on Windows, as `real()` in
  gc.ts does.
- Add `git.IsLink(info)`, a one-line exported wrapper around `isLink`. gc uses
  it everywhere gc.ts calls `isSymbolicLink()` or relies on `isDirectory()`
  being false for a link:
  - `reachedWithoutLinks`;
  - the `<run>.tasks` check;
  - the `pathBytes` walk;
  - the empty-tasks-root `rmdir`.
  On Windows this refuses every reparse point, not only symlinks and
  junctions. That is stricter than Node, and it errs on the side of keeping.
- `internal/gc` imports `internal/runner` for `WorktreeRoot`,
  `WorktreePathFor`, `TasksRootFor` and `RealPath`, the way gc.ts imports
  `runner/workspace` and `runner/lanes`. `internal/runner` must therefore
  never import `internal/gc`. The TypeScript runner does not import gc
  either; only `auto` and `queue` do.
- `Options.ProtectedRunIDs` is a `map[string]bool`, where a missing or false
  entry means not protected. `Options.Artifacts` is a plain `bool`, as the
  task fixes it. `Defaults` therefore cannot tell `artifacts: false` from an
  absent key. That makes no difference here, since absent means `false` in
  `planGc`. A caller that layers CLI flags over `Defaults` has to track
  whether the flag was given on its own.
- Optional TS fields become `omitempty` strings (`skip`, `runId`, `queueId`),
  because gc.ts never sets any of them to `""`. The slices that marshal as
  arrays are always non-nil, so they print `[]`, as `JSON.stringify` does.

## Consequences
- There is one implementation of the Windows real-path syscall and one of the
  reparse-point check. A fix to either one fixes gc too.
- A reparse point other than a symlink or junction under a gc root, such as a
  cloud-files placeholder, is reported as `reached through a link` and kept.
  Node would collect it.
- A cycle appears if the runner ever needs gc, for example for chain-end
  collection. That call then belongs in the caller (`auto`, `queue`), as it
  does in the TypeScript.

## Alternatives considered
- **Copy the two helpers into `internal/gc` with build tags.** This
  duplicates Windows syscall code that has its own ADRs and tests, so a later
  fix could miss one copy.
- **Move them into a shared low-level package.** That is a larger refactor of
  code outside this task's scope.
- **`map[string]struct{}` for the protected set.** It is equivalent, but
  clumsier for callers to build.
