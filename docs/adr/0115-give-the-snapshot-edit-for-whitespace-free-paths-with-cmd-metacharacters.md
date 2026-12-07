# 0115. Give the snapshot-edit recovery for a whitespace-free Windows plan path holding a cmd.exe metacharacter

- **Status:** accepted
- **Task:** F5.1
- **Reversal cost:** trivial

## Context
ADR 0112 had `shellArg` in `src/auto/index.ts` wrap any other Windows path in double quotes
for the `kalfa run --run-id <id> --plan <path>` recovery command, unless the path held `$`,
`` ` ``, `%`, `!`, `"` or a typographic quote. Review finding 20261207-082935:F4.1:1 showed
that the quotes do not always reach cmd.exe. When PowerShell resolves `kalfa` to npm's
`kalfa.cmd` batch shim, Windows PowerShell passes an argument without whitespace with no
quotes. The shim then expands `%*` on a cmd.exe command line. There cmd.exe consumes `^`, acts
on `&`, `|`, `<` and `>`, and can close an enclosing block at `)` (older shims wrap the call
in `IF EXIST … ( … )`). So `C:\repo\plans\pre^fix.json` reaches kalfa as
`C:\repo\plans\prefix.json`. An argument with whitespace keeps its quotes, and inside them
cmd.exe takes these characters literally.

## Decision
This supersedes ADR 0112 and keeps all of its rules. On `win32`, `shellArg` also returns
`undefined` when the argument has no whitespace (`\s`) and holds one of `^ & | < > ( )`.
`missingPlanMessage` then prints the snapshot-edit instruction ADR 0112 already uses: put the
plan in the `"plan"` field of `.kalfa/auto/<chainId>.json`, then run `kalfa auto --resume`.
An argument with whitespace and those characters is still printed in double quotes.

## Consequences
The printed command never names a path that cmd.exe would change at the shim boundary.
Operators with such a path get the JSON edit instead of a one-line command. The rule depends
on the observed PowerShell behaviour of keeping quotes only around whitespace. If a PowerShell
version dropped quotes in more cases, this rule would need widening again. `;`, `,` and `=`
stay quoted, as ADR 0112 left them: `%*` passes them to node unchanged. The regression test
asserts the fallback only when the test repository's absolute path has no whitespace. When the
temporary directory has spaces, the test checks the quoted command instead.

## Alternatives considered
- Escaping with `^` for cmd.exe: PowerShell would pass the caret literally when the operator
  runs `kalfa` some other way (for example through `kalfa.ps1` or `node`), which changes the path.
- Falling back for these characters even with whitespace: this is correct but discards the
  one-line command for common paths such as `C:\Program Files (x86)\…`, where the quotes do
  survive.
- Always printing the snapshot edit on Windows: ADR 0112 rejected this for the common case.
