# 0260. `internal/cli`'s test stand-ins for `claude` and the notify hook are the test binary, chosen by the name it runs as

- **Status:** accepted
- **Task:** T8
- **Reversal cost:** trivial

## Context
The ported `kalfa run` tests need two stand-ins, as the TypeScript tests
do:
- a provider CLI (`claude`) that writes a file and prints a result;
- a notify hook that saves its stdin.

The TypeScript writes Node scripts behind shims on PATH. The Go runner
tests use the re-executed test binary instead, and ADR 0217 picks the fake
by an environment variable. Here both stand-ins are child processes of the
same run and inherit the same environment. An environment switch alone
therefore cannot say which of the two a re-executed binary should be.

## Decision
- `internal/cli`'s `TestMain` dispatches on the base name of `os.Args[0]`,
  without `.exe`:
  - `claude` runs the fake provider. Its stdout, exit code and an optional
    file write or append, relative to its working directory, are scripted
    by `KALFA_CLI_FAKE_CLAUDE_*` variables.
  - `notify-hook` copies stdin to the file named by its one argument.
  - Any other name runs the tests.
- The stand-ins are hard links to the test binary, or copies where a hard
  link is not possible.
  - `claude` goes in a temp dir put first on PATH with `t.Setenv`.
  - `notify-hook` is named in `notify.command` as
    `"<hook>" "<payload file>"`.
- Tests that script the fake use `t.Setenv` and so are not parallel, as in
  ADR 0228.

## Consequences
- No Node is needed to run the CLI tests, and the stand-ins work the same
  on Windows and POSIX.
- A future stand-in needs a new name in `TestMain`'s switch.
- The scripting is limited to what the variables express: one write and one
  fixed output per run.

## Alternatives considered
- **Choose the stand-in by environment variable, as the runner tests do.**
  The hook and the fake `claude` share one environment, so both would
  become the same stand-in.
- **Node scripts behind `.cmd` and `sh` shims, as the TypeScript has.** This
  makes the Go tests depend on Node and on per-platform shim quoting.
