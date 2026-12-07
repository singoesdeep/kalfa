# 0112. Give the snapshot-edit recovery when no Windows shell takes the plan path literally

- **Status:** superseded by 0115
- **Task:** F4.1
- **Reversal cost:** trivial

## Context
ADR 0106 had `shellArg` in `src/auto/index.ts` wrap a Windows path in double quotes for the
`kalfa run --run-id <id> --plan <path>` recovery command, and accepted that cmd.exe and
PowerShell still expand inside them. Review finding 20261207-072609:F3.2:1 showed that this
prints a different path for valid names: PowerShell expands `$HOME` in
`"C:\My Repo\plans\custom $HOME.json"`, and cmd.exe expands `%NAME%` inside double quotes.
ADR 0106's bare set also let `%` (cmd.exe expansion), `@` (PowerShell splatting) and `,`
(a PowerShell array, and a cmd.exe batch-argument delimiter for npm's `kalfa.cmd` shim, as is
`=`) through unquoted. No quoting renders `$`, `` ` ``, `%` or `!` literally in both shells, and
the operator's shell is unknown when the message is written.

## Decision
This supersedes ADR 0106. On `win32`, `shellArg` leaves only `[A-Za-z0-9_.:\/-]` bare. It
returns `undefined` when the argument holds `$`, `` ` ``, `%`, `!`, `"` or a typographic quote
(U+2018 to U+201E, which PowerShell treats as quotes); otherwise it wraps it in double quotes.
Elsewhere, as in ADR 0106, an argument made only of `[A-Za-z0-9_@%+=:,./-]` prints bare and
any other is wrapped in POSIX single quotes, with an embedded `'` written as `'\''`. When `shellArg` returns `undefined` for the current round zero's
`--plan` argument, `missingPlanMessage` prints the same instruction it gives an archived round:
put the plan in the `"plan"` field of `.kalfa/auto/<chainId>.json`, then run
`kalfa auto --resume`. A saved `chain.plan` makes `initialPlan` skip the file entirely, so the
resume continues the current run in place.

## Consequences
The printed command is never silently a different path. Operators with such a plan path get a
JSON edit instead of a one-line command, which is more work but always correct. A Windows path
with `@`, `,`, `+` or `=` is now quoted where it used to print bare. Only the Windows branch is
exercised on a Windows host; the POSIX branch of the same tests checks single quoting. A path
containing `!` falls back even though delayed expansion is off by default in cmd.exe.

## Alternatives considered
- PowerShell-specific escaping (`` `$ ``) or cmd.exe-specific escaping (`^%`): each is wrong
  in the other shell, and the message cannot know which one the operator uses.
- Single quotes on Windows: PowerShell takes them literally, cmd.exe does not understand them.
- Always print the snapshot-edit instruction: discards the cheaper `kalfa run` recovery that
  ADRs 0099 and 0106 chose for the common case of a path that renders literally.
