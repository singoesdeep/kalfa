# 0183. `ParseReviewPayload` drops a `line` whose magnitude is past 2^53 instead of keeping it

- **Status:** accepted
- **Task:** T10
- **Reversal cost:** trivial

## Context
`FindingSchema.line` in `src/review/review.ts` is `z.number().int()`. zod
3.25 checks `Number.isInteger`, so any integer-valued double is accepted:
`1e20` parses and `formatFindings` prints `(a.ts:100000000000000000000)`.
`types.ReviewFinding.Line` is a Go `*int`. It cannot hold values past
2^63, and above 2^53 JavaScript prints a double with rounded trailing
digits (`2**60` prints `1152921504606847000`) where Go prints the exact
integer (`1152921504606846976`). So Go cannot reproduce the TypeScript
output for those lines. The choice is what to do with such a value.

## Decision
The `line` value is decoded as a `json.Number` and read with
`strconv.ParseFloat`, so rounding matches `JSON.parse`. Infinity (an
overflowing literal) and a fraction fail the candidate, as in zod. An
integer value whose magnitude is at most 2^53 becomes `Line`. A larger one
is treated as an absent line: the finding and the payload are kept. A
`// TODO(port): ADR 0183` comment marks the spot, a unit test pins `2^53`
(kept) and `1e20` (dropped), and the parity cases avoid such values.

## Consequences
Every payload the TypeScript accepts, Go accepts too, so an absurd line
number can never make a review unparseable and block a task. For lines past
2^53 the Go output omits `:line` where the TypeScript prints a
rounded number. No real file has that many lines. Note that 2^53 + 1 cannot
appear: it rounds to 2^53 when parsed, in both languages.

## Alternatives considered
- Fail the candidate: diverges in the dangerous direction, since an
  unparseable review blocks the task.
- Saturate to `math.MaxInt` or keep the value up to 2^63: still prints
  digits the TypeScript does not, so it is no closer to parity and claims a
  precision the input never had.
- Change `Line` to `*float64`: touches `internal/types` and every later user
  for a value no reviewer will produce.
