# 0246. The Go CLI wraps help at a fixed width of 80 columns

- **Status:** accepted
- **Task:** T1
- **Reversal cost:** trivial

## Context
commander 12 wraps help text to `process.stdout.columns` (or
`process.stderr.columns` for help written as an error), and to 80 when the
stream is not a terminal. Go's standard library has no terminal-width lookup;
getting one needs `golang.org/x/term` or platform syscalls, and GOPORT.md
allows no dependency beyond yaml.v3 and cobra. The parity goldens must also be
deterministic, so `scripts/parity.mjs` pins commander to 80 via
`configureOutput({ getOutHelpWidth: () => 80, getErrHelpWidth: () => 80 })`.

## Decision
`internal/cli` formats every help page (stdout or stderr) at a constant
`helpWidth = 80` (`internal/cli/help.go`), with commander's own wrap rules
(item indent 2, separator 2, minimum column width 40, the same break regex).

## Consequences
- Output is byte-identical to the TypeScript whenever the TypeScript writes to
  a pipe or file, or to a terminal 80 columns wide.
- On a wider or narrower terminal the TypeScript CLI re-wraps its help and the
  Go CLI does not; that is the one deliberate difference in help output.
- If a terminal-width source is ever allowed, it plugs into `helpInformation`
  as a width parameter; the goldens keep using 80.

## Alternatives considered
- `golang.org/x/term.GetSize`: a new module, which GOPORT.md forbids without
  a stronger reason than help wrapping.
- Reading `COLUMNS` from the environment: Node does not use it, so it would be
  a third behaviour matching neither.
