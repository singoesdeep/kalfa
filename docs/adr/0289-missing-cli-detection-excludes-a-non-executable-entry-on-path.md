# 0289. A provider CLI that is on PATH but not executable is not a missing CLI: `Invoke` returns the error

- **Status:** accepted
- **Task:** T3
- **Reversal cost:** trivial

## Context
Review finding 20261208-172111 T8. `AgentInvoker.invoke` in the TypeScript
turns a spawn error into a fatal "missing CLI" provider failure only when
`code === 'ENOENT'` and `path` is the provider. Node's spawn on POSIX
uses libuv's `execvp`-like search. A PATH entry that exists but cannot be
executed (no execute bit, or a directory) makes `execve` fail with
EACCES. The search goes on, and if nothing runs, it reports EACCES rather
than ENOENT. The TypeScript then rethrows.

On POSIX, Go's `exec.LookPath` skips such an entry and returns
`exec.ErrNotFound`. The Go `Invoke` mapped that to `spawn claude ENOENT`
and a fatal provider failure, which is a wider rule than the TypeScript's.
On Windows the CLI runs through `cmd.exe`, so this path does not arise.

## Decision
After the existing ErrNotFound, name and cwd checks, `Invoke` asks
`onPathButNotExecutable(provider)`. That function walks
`filepath.SplitList($PATH)` the way LookPath does, treating an empty entry
as `.`. If some `dir/<provider>` can be stat'ed, or the stat fails with
`fs.ErrPermission`, LookPath must have rejected it as not executable, so
Node would have seen EACCES. `Invoke` then returns the original
`*exec.Error`, as the TypeScript rethrows.

The returned error keeps Go's text (`exec: "claude": executable file not
found in $PATH`), not Node's `spawn claude EACCES`. `Invoke` already
returns Go's error for every other start failure it rethrows, and ADR 0168
makes the same choice for gate start errors.

## Consequences
- A mis-installed CLI (copied without its execute bit) now fails the run
  with an error, as it does in the TypeScript. It is no longer recorded as
  a missing CLI that the provider-failure path handles.
- The check stats PATH a second time, and only on the missing-CLI path.
- The case where PATH is unset differs as before: libuv falls back to a
  default search path, and LookPath searches nothing. This record does not
  change that.
- The regression test is POSIX only. On the Windows build machine it was
  compiled and vetted for linux, but not run.

## Alternatives considered
- **Search PATH ourselves and exec the full path.** Rejected: it would
  change the error for every start failure, and `exec.Error` is what the
  name check already relies on.
- **Rebuild Node's `spawn claude EACCES` message.** Rejected: nothing
  branches on the rethrown text, and every other rethrown start error in
  `Invoke` already carries Go's text.
