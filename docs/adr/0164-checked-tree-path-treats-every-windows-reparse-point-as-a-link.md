# 0164. `CheckedTreePath` treats every Windows reparse point as a symbolic link and reads the link count with a syscall per platform

- **Status:** accepted
- **Task:** T2
- **Reversal cost:** trivial

## Context
`src/git/tree-path.ts` refuses a generated path when a component is a
symbolic link (`lstat().isSymbolicLink()`) or when the final file has
`nlink !== 1`. Node gets both from libuv, which on Windows reports a
symbolic link and a mount point (junction) as a link, any other reparse
point as a regular file, and `nlink` from `NumberOfLinks`.

Go differs on both points. `os.FileInfo` has no portable link count, and
since Go 1.23 `os.Lstat` on Windows reports a junction as `ModeIrregular`,
not `ModeSymlink`, so a plain `ModeSymlink` test would let a junction
through. Telling a junction from other reparse points needs the reparse
tag, which `os.Lstat` does not expose.

## Decision
- A component is a link when its mode has `os.ModeSymlink`, or, on Windows,
  when its attributes carry `FILE_ATTRIBUTE_REPARSE_POINT` (falling back to
  `ModeIrregular` if the attributes are unavailable). Every reparse point,
  junctions included, gets `generated path contains a symbolic link: <rel>`.
- The link count is read only for a component that is a regular file, as the
  TypeScript's `!isFile() || nlink !== 1` short-circuits: `Stat_t.Nlink`
  in `nlink_other.go` (`!windows`), and on Windows `NumberOfLinks` from
  `GetFileInformationByHandle` on a handle opened with
  `FILE_FLAG_OPEN_REPARSE_POINT | FILE_FLAG_BACKUP_SEMANTICS` and no access
  rights, in `nlink_windows.go`.
- `lstat` failing with "does not exist" ends the walk, as
  `throwIfNoEntry: false` does; any other error is returned as Go's error.
- Paths are resolved with `filepath.Abs`/`filepath.Join` and made relative
  with `filepath.Rel` (case-insensitive on Windows, like Node's
  `path.win32.relative`). Rel's `.` counts as Node's empty string, and a Rel
  failure (another volume) counts as an absolute result: both are outside.
  On Windows a rooted path without a drive (`\x`, `/x`) resolves on root's
  drive, and a drive-relative `C:x` against root when the drive is root's,
  as `path.win32.resolve` does; `filepath.Join` would put both under root.

## Consequences
- A junction can never smuggle a write outside the worktree on Windows.
- Stricter than Node for reparse points that are not links (for example
  cloud-file placeholders such as OneDrive's, or dedup files): Go refuses
  them as links where Node treated them as regular files. A worktree with
  such files inside the generated paths fails the check with the
  symbolic-link message.
- Reading `nlink` on Windows opens a handle per checked file; the cost is one
  syscall pair, only for the final component.

## Alternatives considered
- **Only `os.ModeSymlink`.** Rejected: since Go 1.23 it misses junctions,
  which Node reports as links.
- **Read the reparse tag with `DeviceIoControl(FSCTL_GET_REPARSE_POINT)` to
  match libuv exactly.** Rejected for now: it needs hand-rolled structures
  outside the standard library's `syscall` surface for a case (non-link
  reparse points inside a generated path) that has no known use; refusing is
  the safe side.
