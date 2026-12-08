# 0184. `FormatDiscarded` cuts at 90 UTF-16 units and keeps the TypeScript's split surrogate pair

- **Status:** accepted
- **Task:** T10
- **Reversal cost:** trivial

## Context
`formatDiscarded` in `src/review/claims.ts` collapses whitespace in a
discarded finding's summary and shortens it with `summary.slice(0, 90)`
when `summary.length > 90`. Both count UTF-16 code units, so a character
outside the Basic Multilingual Plane that straddles the 90th unit is cut in
half and Node writes the lone surrogate as U+FFFD. ADRs 0159 and 0181 record
the same TypeScript bug in `kalfa validate` and the history section.

## Decision
Port it as is. `FormatDiscarded` measures with `jsstr.Len` and cuts with
`jsstr.Slice(summary, 0, 90)`, which turns a split half into U+FFFD, the
bytes Node writes. The line carries `// TODO(port): ADR 0184`. A unit test
pins 89 ASCII characters followed by an emoji: node prints the 89
characters, U+FFFD, then `…`. The whitespace collapse uses JavaScript's
`\s` class, spelled out for RE2.

## Consequences
The run log and board lines stay byte-identical between Go and
TypeScript. A discarded summary whose 90th unit splits a character ends in
a replacement character. Fixing it means changing both implementations
together.

## Alternatives considered
- Cut on a code point boundary in Go only: correct text, but it breaks byte
  parity with the specification.
