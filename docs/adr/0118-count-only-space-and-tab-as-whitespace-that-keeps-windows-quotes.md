# 0118. Count only a space or a tab as the whitespace that keeps a Windows plan path's quotes

- **Status:** accepted
- **Task:** F6.1
- **Reversal cost:** trivial

## Context
ADR 0115 had `shellArg` in `src/auto/index.ts` fall back to the snapshot-edit recovery for a
Windows plan path that holds `^ & | < > ( )` and no whitespace, which it tested with
JavaScript's `\s`. Review finding 20261207-091207:F5.1:1 pointed out that `\s` also matches
U+FEFF, which .NET's `char.IsWhiteSpace` does not treat as whitespace. Windows PowerShell 5.1
uses that kind of test to decide whether to quote a native argument. So `C:\repo\plans\pre<U+FEFF>^fix.json`
was printed in double quotes, but it reached npm's `kalfa.cmd` shim without them, and cmd.exe
removed the caret. Other `\s` characters, such as U+00A0, are whitespace to .NET. Whether their
quotes survive depends on the PowerShell version and the code page, and nothing here checks that.

## Decision
This refines ADR 0115 and keeps its other rules. On `win32`, the whitespace that lets a path with
`^ & | < > ( )` keep its double quotes is only an ASCII space or a tab (`/[ \t]/`). Any other
path with one of those characters gets the snapshot-edit instruction (put the plan in the
`"plan"` field of `.kalfa/auto/<chainId>.json`, then run `kalfa auto --resume`).

## Consequences
U+FEFF, U+00A0 and the other Unicode spaces no longer count toward printing the one-line command
for these characters, so a path such as `C:\plans\a<NBSP>(1).json` now gets the JSON edit, even
where some PowerShell versions would have kept the quotes. The tests' expected-recovery helper uses
the same `[ \t]` rule. Paths that hold an ordinary space behave as before.

## Alternatives considered
- Mirroring .NET's `char.IsWhiteSpace` set exactly: this ties correctness to one PowerShell
  implementation detail and to how cmd.exe treats non-ASCII spaces under each code page. That
  behaviour was not checked, and getting it wrong silently changes the path.
- Always falling back for these characters: this is safe, but it drops the one-line command for
  common paths such as `C:\Program Files (x86)\…`, as ADR 0115 noted.
