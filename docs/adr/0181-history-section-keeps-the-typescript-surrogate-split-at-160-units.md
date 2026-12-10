# 0181. Cut each history line at 160 UTF-16 units and keep the TypeScript's split surrogate pair

- **Status:** accepted
- **Task:** T9
- **Reversal cost:** trivial

## Context
`historySection` in `src/prompts/contract.ts` shortens the first non-blank
line of each earlier failure with `firstLine.slice(0, 160)`. JavaScript's
`slice` counts UTF-16 code units, so when the 160th unit is the high half of
a surrogate pair (an emoji, say) the character is cut in half. The lone
surrogate reaches the agent's prompt, and Node writes it as U+FFFD
(`EF BF BD`). That is a TypeScript bug of the same kind ADR 0159 records for
`kalfa validate`. A Go string cannot hold a lone surrogate at all.

## Decision
Port the behaviour as is. `HistorySection` cuts with
`jsstr.Slice(firstLine, 0, 160)`, which counts UTF-16 units and turns a
split half into U+FFFD, the same bytes Node writes. The line carries a
`// TODO(port): ADR 0181` comment. The parity case `retry-gate-review-agent`
puts a surrogate pair across the cut, so its golden pins the U+FFFD.

## Consequences
Go and TypeScript prompts stay byte-identical, including for this input.
The agent sees one replacement character at the end of a history line whose
160th unit splits a character, which costs nothing in practice. Fixing the
bug later means changing both implementations and regenerating that golden
together.

## Alternatives considered
- Cut at a code point boundary in Go only: correct text, but breaks byte
  parity with the specification, which the port must not do.
- Leave the surrogate pair out of the parity cases: hides the difference
  instead of pinning it.
