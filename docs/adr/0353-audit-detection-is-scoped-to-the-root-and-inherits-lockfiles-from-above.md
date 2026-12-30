# 0353. Audit detection takes tasks and configs from the root only, and a package's manager from the nearest lockfile above it

- **Status:** accepted
- **Task:** T1
- **Reversal cost:** trivial

## Context
`internal/audit` detects a project from its files. The task fixes most rules
but leaves some scopes open: whether a child directory's Makefile counts when
candidates fall back to child directories, whether the "has" lists look below
the root, which manager a workspace member without a lockfile has, and what a
`go.work` that uses a directory outside the repository means.

## Decision
- The fallback to child directories reads language manifests only:
  `package.json` scripts and language defaults. Makefiles and justfiles are
  read at the root only, whatever language manifests exist.
- `Project.Has` looks at the root and the fixed CI paths. `Languages` and
  `Workspaces` cover the whole walk: the root and three directories below it.
- A `package.json` or Python manifest takes its manager from the nearest
  lockfile in its directory or above, up to the root. The default (npm, pip)
  applies when there is none. With several lockfiles in one directory the
  order is that of `runner.LockfileSetup`, so it agrees with `Install`.
- `PackageManager` is set for javascript, python and java only.
- `go.work` directories that are absolute or lead outside the repository are
  left out of the Go defaults. The others are sorted.

## Consequences
- Members of a pnpm or uv workspace are reported with the manager they use.
- A repository whose only checks are in `api/Makefile` yields no `make`
  candidates. Its CI files are then the evidence.
- A linter config or README in a subdirectory is not reported.
- An unrelated package nested below a locked one is credited with that
  lockfile's manager.

## Alternatives considered
- **Reading child Makefiles too.** The task says the fallback takes candidates
  from the children's manifests, and a root Makefile usually wraps them.
- **Defaulting every package without its own lockfile to npm.** Wrong for
  every workspace member.
- **Keeping `../` directories of a go.work.** The audit runs in a worktree
  elsewhere on disk, where they do not exist.
