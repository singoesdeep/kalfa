# 0366. A batch-file browser is refused arguments cmd.exe would interpret

- **Status:** accepted
- **Task:** T4
- **Reversal cost:** trivial

## Context
The task has the browser run directly, not through a shell, and sends whoever
needs an extra flag to a wrapper script in `KALFA_BROWSER`. On Windows such a
wrapper is a `.cmd` or `.bat` file, and Windows runs those through `cmd.exe`
whatever the caller does. `os/exec` does not quote for `cmd.exe`, so the `&` in
`http://127.0.0.1:3000/?a=1&b=2` would end the browser's command and run `b=2`.

## Decision
On Windows, when the browser's file ends in `.cmd` or `.bat`, `browser.Shoot`
returns an error, and starts nothing, if any argument holds one of
`" % ^ & | < >`. The error names the argument and asks for an `.exe`. Any other
argument is passed as usual.

## Consequences
- A URL never runs as a command.
- A batch wrapper cannot photograph a URL with two query parameters or a
  percent-escape, nor write to a path holding such a character.
- `capability.probeCommand` refuses words for the same reason, so the two places
  that can reach `cmd.exe` with a caller's words agree.

## Alternatives considered
- **Escaping for `cmd.exe`:** the wrapper's own `%*` is parsed a second time, so
  the right escaping depends on what the wrapper does with it.
- **Refusing every batch file:** safe, but it takes away the wrapper on Windows,
  where most URLs of a dev server pass unharmed.
- **Only documenting it:** the failure is silent, a truncated URL and a stray
  command.
