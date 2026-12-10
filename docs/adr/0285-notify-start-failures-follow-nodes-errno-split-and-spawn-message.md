# 0285. A notify hook that does not start is reported with Node's prefix and `spawn …` text for the errors libuv names

- **Status:** accepted
- **Task:** T1
- **Reversal cost:** trivial

## Context
This record supersedes the start-failure part of ADR 0218: "A failure in
`exec.Cmd.StdinPipe` or `Start` returns `notify command could not be
started: <err.Error()>`". The rest of ADR 0218 stands.

In `src/cli/notify.ts` the "could not be started" prefix comes only from a
synchronous `spawn` throw. Node throws for argument validation (a NUL byte
in the command or cwd), and for libuv errors outside its run-time list.
It defers ENOENT, EACCES, EAGAIN, EMFILE and ENFILE to the `'error'`
event. That event gives `notify command failed: spawn <spawnfile> <CODE>`.
`<spawnfile>` is `/bin/sh`, or on Windows `%ComSpec%` (`cmd.exe` when
unset). A thrown libuv error has no file in its message: `spawn <CODE>`.
Measured with Node 26 on Windows:
- a missing cwd, a cwd that is a regular file, and a missing `%ComSpec%`
  all give `notify command failed: spawn <shell> ENOENT`;
- `spawn('x.bat')` throws `spawn EINVAL`, which shows the thrown shape.

The Go port returned `could not be started:` with
Go's error text, which is localized on Windows (Turkish on the build
machine). So the prefix differed as well as the text, and the text could
not be asserted.

## Decision
`Notify` sends every `StdinPipe` or `Start` error through `startFailure`.
That function asks a per-platform `nodeSpawnCode` (`spawnerr_windows.go`,
`spawnerr_other.go`) which libuv code Node would carry:
- Windows: `ERROR_DIRECTORY` (267, the error CreateProcess gives for a bad
  cwd), `fs.ErrNotExist` and `exec.ErrNotFound` map to ENOENT, deferred.
  These are the measured cases. Nothing else is mapped on Windows.
  `ERROR_ACCESS_DENIED` is left out: libuv translates it to EPERM, which
  Node throws, and that case was not measured.
- POSIX: ENOENT (and `exec.ErrNotFound`), EACCES, EAGAIN, EMFILE and ENFILE
  are deferred. ENOTDIR (a cwd that is a file: the child's chdir fails) is
  thrown. These rows follow Node's `ChildProcess.spawn` source. They were
  not run here, because the build machine is Windows.

A deferred code gives `notify command failed: spawn ` + `cmd.Args[0]` +
` ` + code. `cmd.Args[0]` is what `process.ShellCommand` was given, not
the LookPath result. A thrown code gives `notify command could not be
started: spawn ` + code. Any other error, such as a NUL
byte, keeps `notify command could not be started: <err.Error()>` under a
`// TODO(port):` naming this record. A `Wait` error is unchanged: it is
`failed:` with Go's text (ADR 0218).

## Consequences
- The common failures (missing cwd, missing shell) now match the
  TypeScript byte for byte, and tests can assert them on any locale.
- The mapping is only as good as the list. A Windows error that libuv
  translates to one of the deferred codes, but that is not listed here,
  still gets the `could not be started:` prefix with Go's text.
- Node's argument-validation messages
  (`The argument 'file' must be a string without null bytes. Received …`)
  are not reproduced. They depend on `util.inspect` formatting.
- `internal/gates` (ADR 0168) still maps every start error to its
  could-not-be-started text. The two packages now differ on purpose. If
  gates moves to the same rule, `nodeSpawnCode` should move to
  `internal/process`.

## Alternatives considered
- **Keep ADR 0218's mapping and only fix the TODO comments.** Rejected:
  the task asks for the TypeScript's message, and the prefix is
  user-visible.
- **Switch the prefix but keep Go's error text.** Rejected: it is
  localized and cannot be tested, and Node's text is easy to rebuild for
  exactly the cases where the prefix changes.
- **Treat every `Start` error as `failed:`.** Rejected: NUL bytes and
  ENOTDIR really are synchronous throws in Node.
