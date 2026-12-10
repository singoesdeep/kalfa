# 0271. The panel server serves its UI from an `fs.FS` through `ResolveInsideFS`, and takes its version from the caller

- **Status:** accepted
- **Task:** T12
- **Reversal cost:** moderate

## Context
`server.ts` serves static files from a directory (`uiDir`), confined by `resolveInside`, which
checks the path lexically, then follows symlinks with `realpath` and checks the target is still
inside. The Go server's UI is the embedded `fs.FS` (ADR 0268), and `ResolveInside` from T11 works
only on a disk path. The security tests also need a server on a fixture UI on disk. Separately,
`createPanelServer` defaults `version` to `VERSION`. The Go constant is `cli.Version` in
`internal/cli`, and `internal/cli` will import `internal/panel` for `kalfa panel`, so the panel
cannot import it without a cycle.

## Decision
- `ServerOptions.UI` is an `fs.FS`, `panelui.FS()` when nil. Static paths go through a new
  `ResolveInsideFS(fsys, rawPath)`. It shares `ResolveInside`'s lexical half (`requestSegments`:
  a leading `/`; no raw backslash; JavaScript `decodeURIComponent`; no decoded backslash, NUL or
  colon; no empty, `.` or `..` segment; `index.html` for a directory). It then requires
  `fs.ValidPath` and a regular file via `fs.Stat`, and returns the slash name read with
  `fs.ReadFile`. `ResolveInside`'s behaviour is unchanged.
- An `fs.FS` has no realpath, so link confinement is the file system's job. `embed.FS` has no
  links. A UI on disk must be given as `(*os.Root).FS()`, which refuses links that leave the root.
  The tests do this.
- `ServerOptions.Version` has no default: empty stays empty, and the caller (the `kalfa panel`
  command) passes `cli.Version`.

## Consequences
One resolver handles the embedded UI and a test UI, and the lexical guard is shared rather than
copied. A caller passing `os.DirFS` for a directory would lose the symlink check that
`ResolveInside` gives; the option's doc comment says so. A server built without `Version` answers
ping with `"version": ""`, unlike the TypeScript, until the panel command passes it.

## Alternatives considered
Keeping a `UIDir string` and extracting the embedded files to a temporary directory: disk writes
and cleanup on every launch. Moving `Version` into a new shared package so the panel could default
it: a refactor of `internal/cli` outside this task, which a later task can still make.
