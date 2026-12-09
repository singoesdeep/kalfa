# 0225. Collecting drops numbers past `Number.MAX_SAFE_INTEGER` and keeps Go's text after the TypeScript's error prefixes

- **Status:** accepted
- **Task:** T4
- **Reversal cost:** trivial

## Context
`readRunFindings` reads reviewer-written `review.findings.json` files and
directory names, and some values have no exact Go equivalent:
- A finding's `line` passes `Number.isInteger`, so the TypeScript keeps
  `1e300` and writes it to the ledger. `plan.LedgerEntry.Line` is an `int`,
  and `internal/plan` refuses ledger integers past
  `Number.MAX_SAFE_INTEGER` (ADR 0199).
- `attemptsOf` reads a directory name as `Number(name)` and later rebuilds
  the path with `String(n)`. A digit string past 2^53 changes on that
  round trip.
- The tails of `cannot read <artifact>: <Node message>` and
  `<artifact> is not valid JSON: <JSON.parse message>` are Node's own text.

## Decision
- A stored `line` that is not a safe integer is treated as absent, as ADR
  0183 does for review payload lines.
- An attempt directory whose number is past `Number.MAX_SAFE_INTEGER` is
  skipped.
- The error prefix up to the colon, which names the artifact path with
  forward slashes as the TypeScript builds it, matches byte for byte. The
  text after it is Go's (`os` or `encoding/json`), the same exemption ADR
  0158 gives the config loader. The same goes for directory-read errors that
  the TypeScript lets escape from `readdirSync`.

## Consequences
- A finding with an absurd line number is recorded without a line, so it
  cannot reopen a rejected entry by distance. The TypeScript would write a
  ledger that the Go reader refuses anyway.
- A run with an attempt directory named, for example, `9007199254740993`
  is collected as if that directory did not exist. The TypeScript would
  look for a different directory and usually find nothing there either.
- Tests and users can match on the artifact path but not on the parser's
  wording.

## Alternatives considered
- Keep such lines as `float64`: rejected. It would change
  `plan.LedgerEntry`, which ADR 0199 settled.
- Reproduce Node's `ENOENT: ...` and V8's `JSON.parse` messages: rejected
  as in ADR 0158. The cost is high and nothing reads past the prefix.
