# 0296. Reject finding 20261209-233834 T13: the panel's run listings need no link-mode guard beside `IsDir`

- **Status:** accepted
- **Task:** T6
- **Reversal cost:** trivial

## Context
The finding points out that `internal/panel/runs.go` decides directory entries with
a bare `DirEntry.IsDir()`, while `internal/gc/gc.go` adds
`e.Type()&(fs.ModeSymlink|fs.ModeIrregular) == 0`. It suspected that Go on Windows
might report a junction as a directory, which Node's `Dirent.isDirectory()` does
not. The affected listings are `listRunIds`, `runDetail`'s task and attempt
directories, and `walk`. The finding left the suspicion unverified.

It was checked here with Go 1.27.3 on Windows 11, with the module's `go 1.25` line:
- `os.ReadDir` reports a junction as `ModeIrregular` (`?---------`), so `IsDir()`
  is false. For the same directory, Node reports
  `isDirectory() === false, isSymbolicLink() === true`.
- On POSIX, the new test's symlinks are listed with type `ModeSymlink`, never as
  directories.

So with this toolchain, `IsDir()` alone already gives Node's answer.

## Decision
- No code change to `runs.go`.
- `TestPanelRunListingsSkipLinkedDirectories` in `internal/panel/runs_test.go`
  pins the behaviour. It puts a junction (a symlink on POSIX) at each of four
  places: a run directory, a task directory, an attempt directory and an ordinary
  directory under the run. It asserts that none of them is listed and that no file
  behind them is served.
- `gc.go`'s extra check stays as it is. It is harmless and documents the intent.

## Consequences
Go's Windows reparse-point reporting depends on the toolchain and on the `go` line
in `go.mod` (the `winsymlink` GODEBUG setting). If a toolchain or `go.mod` change
ever made a junction a directory entry, the new test would fail on Windows, and
that change would then have to add the guard. Until then, the two packages spell
the same check differently.

## Alternatives considered
- **Add the guard anyway for symmetry with gc.** Rejected: the task asks for fixes
  only where there is a real divergence, and the test protects the behaviour
  without the guard.
