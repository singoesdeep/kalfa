# 0197. JavaScript's `Number(string)` lives in `internal/jsstr` as `jsstr.Number`

- **Status:** accepted
- **Task:** T7
- **Reversal cost:** trivial

## Context
`describe` prints `Number(event['waitMs']) / 1000`, and `waitMs` can be a
string, so the Go port needs JavaScript's string-to-number conversion:
whitespace trimming, `""` as 0, `0x`/`0o`/`0b` literals, `Infinity`, and NaN
for anything else. `internal/process` already had a tested private
`jsNumber` doing this for `ps` output. `internal/journal` cannot import
`internal/process` for a string helper without a dependency that makes no
sense, and a copy would drift.

## Decision
Move `jsNumber` with its helpers `digitValue` and `isDecimalLiteral`,
unchanged, into `internal/jsstr/number.go` as the exported `jsstr.Number`.
`internal/process` calls `jsstr.Number`. `internal/jsstr/number_test.go`
tests it directly. `internal/journal`'s `toNumber` builds the rest of
`Number(x)` on it: a number is itself, a boolean is 1 or 0, null is 0,
undefined and an object are NaN, and an array is the `Number` of its
`String`.

## Consequences
- One implementation of `Number(string)` serves every port. `jsstr` is
  already where JavaScript string and number semantics live (ADR 0161, 0194).
- `jsstr.Number` is now public API: a change to it affects `process` and
  `journal` together.

## Alternatives considered
- **Copy the function into `internal/journal`.** About 70 duplicated lines
  that would drift from the tested original.
- **Use `strconv.ParseFloat` after a trim.** It accepts `inf`, `nan`,
  underscores and hex floats, which JavaScript reads as NaN.
