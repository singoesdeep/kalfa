# 0185. `InlineDiff` and the unparseable-output error cut at UTF-16 units and keep the TypeScript's split surrogate pair

- **Status:** accepted
- **Task:** T11
- **Reversal cost:** trivial

## Context
`src/review/review.ts` cuts text twice. `inlineDiff` shortens the pending
diff with `full.slice(0, INLINE_DIFF_MAX_CHARS)` (80000) when
`full.length` is past it, and `reviewTask` reports unparseable reviewer
output as `reviewer returned unparseable output: ${run.text.slice(0, 500)}`.
Both count UTF-16 code units, so a character outside the Basic
Multilingual Plane that straddles the cut is split, and Node writes the
lone surrogate as U+FFFD. A Go port could cut on bytes, on runes, or on
UTF-16 units. ADRs 0159, 0181 and 0184 record the same TypeScript bug
elsewhere and keep it.

## Decision
Port it as is, following 0184. `InlineDiff` measures the diff with
`jsstr.Len` and cuts with `jsstr.Slice(full, 0, InlineDiffMaxChars)`; the
error cuts with `jsstr.Slice(run.Text, 0, 500)`. `jsstr.Slice` turns a split
half into U+FFFD. Both lines carry `// TODO(port): ADR 0185`. A test pins an
ASCII character followed by emoji, so unit 500 falls inside a pair: the
error ends in 249 emoji and U+FFFD. Another pins a diff of three-byte
characters whose byte length is past 80000 and whose UTF-16 length is not,
which is not truncated.

## Consequences
The review prompt, its `promptChars` in the request capture and the error
text stay identical between Go and TypeScript. A truncated diff or error
can end in a replacement character. Fixing it means changing both
implementations together.

## Alternatives considered
- Cut on a code point boundary in Go only: correct text, but the prompt
  length and the error text would differ from the specification.
- Cut on bytes: cheaper, but changes where truncation happens for any
  non-ASCII diff and can produce invalid UTF-8.
