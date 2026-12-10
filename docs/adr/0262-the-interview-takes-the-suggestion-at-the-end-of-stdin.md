# 0262. The interview reads stdin line by line and takes the suggestion when input has ended

- **Status:** accepted
- **Task:** T9
- **Reversal cost:** trivial

## Context
`runInterview` in program.ts asks each question with node's
`readline/promises` `rl.question` on `process.stdin`. What it does when stdin
ends before every question is answered is node-version behaviour (a pending
question never settles, or rejects as used after close), not a designed
outcome. The Go port reads `env.Stdin` with `bufio` and has to pick something.

## Decision
One `bufio.Reader` over `env.Stdin` per interview. Each answer is one line
with its `\n` and a trailing `\r` removed, then trimmed as `String.trim`
does. An empty reply takes the suggestion and is `Defaulted`. The end of
input (`io.EOF`, or a nil `Stdin`) counts as an empty reply, so every
remaining question takes its suggestion; any other read error fails the
command as `kalfa: <err>`. The prompt `   [<suggested>] > ` is written to
stdout before each read, as readline does with `output: process.stdout`.

## Consequences
`kalfa plan` driven from a closed or exhausted stdin (CI, a pipe) finishes
with the planner's suggestions instead of hanging. A reply split across a
CR-only line ending is read as one line, as readline would not; that input
does not occur from a terminal.

## Alternatives considered
- Fail with an error on EOF: stricter, but turns a usable default into a
  crash for piped input, and the TypeScript defines no such message.
- Block forever as a pending question may in node: never useful unattended.
