# 0209. The runner's containment check resolves real paths with `GetFinalPathNameByHandleW` on Windows and `filepath.EvalSymlinks` elsewhere

- **Status:** accepted
- **Task:** T5
- **Reversal cost:** trivial

## Context
`src/runner/workspace.ts` decides whether a worktree path contains the
repository (`isInside`) and whether a directory is the root of a checkout by
comparing canonical paths: `realpathSync.native` on the nearest existing
ancestor, the missing components appended, lowercased on Windows (ADR 0054).
On Windows `realpathSync.native` is libuv's `uv_fs_realpath`: it opens the path
and calls `GetFinalPathNameByHandleW`, so it expands 8.3 short names and
resolves symbolic links and junctions alike.

Go's `filepath.EvalSymlinks` expands short names, but since Go 1.23 it no
longer follows mount points (junctions) on Windows. A test confirmed it:
with `EvalSymlinks`, a junction pointing at the repository passed the
containment check, which is exactly the redirection ADR 0054 exists to catch.
The task pointed at `internal/state/dir.go` for Windows handling, but that file
does no realpath or case handling, so it gave no precedent.

## Decision
`internal/runner` has a `realpath` function with one file per platform:

- `realpath_windows.go` opens the path with `CreateFile`
  (`FILE_FLAG_BACKUP_SEMANTICS`, following links), calls
  `GetFinalPathNameByHandleW` with `VOLUME_NAME_DOS` through
  `syscall.NewLazyDLL("kernel32.dll")`, and removes the `\\?\` prefix, or
  turns `\\?\UNC\` into `\\`, as libuv does.
- `realpath_other.go` uses `filepath.EvalSymlinks`, which is `realpath(3)`
  apart from the error text.

`canonical` walks up to the parent where the TypeScript sees `ENOENT`, both
from realpath and from `lstat`. A per-platform `notExist(err)` makes that
check. On POSIX it is `errors.Is(err, fs.ErrNotExist)`. On Windows it also
accepts the errors libuv translates to `ENOENT`: `ERROR_FILE_NOT_FOUND`,
`ERROR_PATH_NOT_FOUND`, `ERROR_INVALID_DRIVE`, `ERROR_INVALID_NAME`,
`ERROR_MOD_NOT_FOUND`, `ERROR_BAD_PATHNAME`, `ERROR_ENVVAR_NOT_FOUND`,
`ERROR_DIRECTORY` and `ERROR_INVALID_REPARSE_DATA`. Without this, a component
Windows rejects, such as `a?b`, made Go return an error where Node walks up and
answers. A probe on this machine confirmed Node's behaviour. `canonical` lowercases with
`strings.ToLower` when `runtime.GOOS == "windows"`.

`IsInside` and `PrepareWorktree` return the errors `canonical` meets
(unreadable paths, dangling links), where the TypeScript throws them.

## Consequences
The containment check sees through junctions on Windows, the same as the
TypeScript, and this is pinned by a Go-only test (`TestIsInsideFollowsLinks`).
The cost is a small Windows-only `syscall` file that calls a kernel32 procedure
by name, because the standard library does not wrap it and `x/sys/windows` is
not an allowed dependency.

`strings.ToLower` uses simple case mapping, where JavaScript's `toLowerCase`
uses full mapping. The two differ only for a few characters, such as U+0130.
Both sides of every comparison go through the same function, so containment
still agrees with itself. A path could only compare differently from the
TypeScript if it holds one of those characters.

## Alternatives considered
- **`filepath.EvalSymlinks` on every platform.** Simpler, but it passes a
  junction into the repository on Windows, which breaks ADR 0054.
- **Following junctions by hand with `os.Readlink` and walking components.**
  This reimplements what the kernel already answers in one call, and it would
  still differ from libuv for mapped and `subst` drives, which
  `GetFinalPathNameByHandleW` resolves.
