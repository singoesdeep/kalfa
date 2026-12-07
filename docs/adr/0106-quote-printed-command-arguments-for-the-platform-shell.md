# 0106. Quote a path in a printed recovery command for the platform's shell

- **Status:** superseded by 0112
- **Task:** F3.2
- **Reversal cost:** trivial

## Context
`missingPlanMessage` in `src/auto/index.ts` prints `kalfa run --run-id <id> --plan <path>`
for the operator to paste. The path was inserted bare, so a valid path with a space
(`C:\My Repo\plans\custom.json`) split into several arguments. The same message is shown
on Windows (cmd.exe or PowerShell) and on POSIX shells, and no single quoting style works in
all of them: cmd.exe does not understand single quotes, and POSIX double quotes expand `$`
and backquotes. The repository already has two narrow quoters (`quoteForCmd` in
`src/agents/provider.ts` for spawning, `quoteArg` in the panel UI for POSIX display), neither
meant for text an operator pastes into the local terminal.

## Decision
A local `shellArg` helper in `src/auto/index.ts` leaves an argument made only of
`[A-Za-z0-9_@%+=:,./-]` (plus `\` on Windows) unchanged. Otherwise, on `win32`, it wraps the
argument in double quotes, which cmd.exe and PowerShell both honour and which Windows forbids
in filenames. Elsewhere it uses POSIX single quotes and writes an embedded `'` as `'\''`.
The `--plan` argument of the current-checkpoint recovery command goes through it. Paths that
need no quoting print exactly as before.

## Consequences
The suggested command can be pasted as-is on the platform that printed it, spaces included.
The output depends on `process.platform`, so a test asserts the quoting expected on its host.
Inside double quotes, cmd.exe can still expand `%name%` and PowerShell can still expand `$` and
backquotes in a Windows path; such paths are rare and not handled. The POSIX branch is not
exercised by the test suite on a Windows host. Running the printed command in a different shell than the
platform default (Git Bash on Windows) may need the operator to adjust the quoting.

## Alternatives considered
- Always give the snapshot-edit and `kalfa auto --resume` instruction for both checkpoints:
  removes the quoting problem but discards the cheaper in-place `kalfa run` recovery that
  ADR 0099 chose for a current round, so it was rejected.
- Always single-quote (POSIX): breaks on cmd.exe, the default shell for Windows users.
- Reuse `quoteForCmd`: it targets cmd.exe argv for process spawning and is wrong on POSIX.
