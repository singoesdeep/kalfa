# 0206. `ReplanPrompt` cuts the block detail at 6000 UTF-16 units and keeps the TypeScript's split surrogate pair

- **Status:** accepted
- **Task:** T3
- **Reversal cost:** trivial

## Context
`replanPrompt` in `src/plan/replan.ts` puts the last attempt's account into
the prompt as `input.detail.slice(0, 6000)`. It also shortens each done
task's commit with `t.commit.slice(0, 8)`. `slice` counts UTF-16 code units.
If a character outside the Basic Multilingual Plane straddles unit 6000, it
is cut in half, and Node writes the lone surrogate as U+FFFD. The detail is
gate output and reviewer feedback, so it can contain such characters. A Go
port could cut on bytes, on runes or on UTF-16 units. ADRs 0181, 0184 and
0185 record the same TypeScript bug elsewhere and keep it.

## Decision
Port it as is, following 0185. The detail is cut with
`jsstr.Slice(input.Detail, 0, 6000)`, which turns a split half into U+FFFD,
and the line carries `// TODO(port): ADR 0206`. The commit is cut with
`jsstr.Slice(t.Commit, 0, 8)`. Commit ids are ASCII hex, so the bug cannot
happen there in practice, but the cut counts the same units. A test sets
the detail to one ASCII character followed by emoji, so that unit 6000 falls
inside a pair. It checks that the prompt holds 2999 emoji followed by
U+FFFD.

## Consequences
The replanner's prompt stays byte-identical between Go and TypeScript. A
long detail can end in a replacement character. Fixing it means changing
both implementations together.

## Alternatives considered
- **Cut on a code point boundary in Go only.** The text would be correct,
  but the prompt would differ from the specification.
- **Cut on bytes.** It is cheaper, but it moves the cut for any non-ASCII
  detail and can produce invalid UTF-8.
