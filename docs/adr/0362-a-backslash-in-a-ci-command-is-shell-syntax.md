# 0362. A backslash in a CI command is shell syntax, so the command is skipped

- **Status:** accepted
- **Task:** F1.1
- **Reversal cost:** trivial

## Context
The allowlist of `internal/audit` compares whole words, and `tokenize` drops
quotes but does not unescape. `eslint . \--fix` and
`go run ./cmd/de\ploy-lint` therefore passed it, and the shell then ran them
without the backslash. [0355](./0355-ci-scripts-are-split-strictly-and-a-skipped-script-is-kept-whole.md)
covers quoted flags and does not mention escaped ones.

## Decision
This adds to 0355. A command with a backslash anywhere, inside quotes too, is
skipped as `uses CI expressions or shell syntax`. Line continuations are joined
before the check, so a command over several lines is not affected.

## Consequences
- What `classify` accepts no longer depends on how the shell unescapes.
- Real checks with a backslash are missed, such as `go test -run 'a\.b'` or a
  Windows path. They show up as skipped, with the reason.
- The rule is in `ciCommands.add`. Another caller that gives `classify` raw
  shell text has to refuse the backslash itself.

## Alternatives considered
- **Unescape in `tokenize`.** It would keep more commands, but has to follow
  the shell's different rules for bare, single-quoted and double-quoted text.
  A mistake there runs something on the user's machine.
- **Refuse only a backslash outside single quotes.** It is literal there, so
  this is correct for bash. It needs quote tracking for a rare command, and
  0355 already prefers to skip what is unclear.
