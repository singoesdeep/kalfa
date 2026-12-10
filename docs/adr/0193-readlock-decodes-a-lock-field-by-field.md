# 0193. `ReadLock` decodes a lock field by field, reading a mistyped field as its zero value

- **Status:** accepted
- **Task:** T5
- **Reversal cost:** trivial

## Context
`readLock` in `src/state/lock.ts` returns `JSON.parse(text) as LockInfo`: any parseable JSON,
unchecked. Its callers then use whatever is there — `null` or a number reads as no lock, a
string pid fails `isProcessAlive`'s `Number.isInteger` check, a numeric `runId` never equals
a run id. Go's `ReadLock` returns `*LockInfo` with an `int` pid and string fields, so it
cannot carry a mistyped value, and `json.Unmarshal` into the struct would reject the whole
file for one wrong field, and would turn `null` into an empty lock rather than none. Separately,
`readLockStrict` accepts any positive integer `number`, which in JavaScript includes values
an `int` cannot hold.

## Decision
`ReadLock` and `ReadLockStrict` decode the file into `map[string]any`.
- A file that is not a JSON object (unparseable, `null`, an array, a scalar) is `nil` from
  `ReadLock` and `*MalformedLockError` from `ReadLockStrict`.
- `ReadLock` reads each field on its own: a string field that is not a string is `""`, and a
  pid that is not an integer-valued number in `[MinInt32, MaxInt32]` is `0`.
- `ReadLockStrict` requires a pid that is an integer-valued number in `(0, MaxInt32]`
  (so `1e3` and `1.0` pass, as `Number.isInteger` lets them), and string `runId`, `startedAt`
  and `command`. Extra keys are ignored and not returned.

## Consequences
Every decision the TypeScript callers make comes out the same: a zero pid is never alive, an
empty run id names no run, and a lock that is not an object is stale. The difference is in
reporting: where JavaScript would print `run undefined` or `pid abc` in a held-lock message
for a mistyped lock judged alive by an injected check, Go prints an empty string or `0`. A
pid above `MaxInt32` is treated as malformed by the strict reader, though no platform Kalfa
runs on issues one.

## Alternatives considered
- **Unmarshal into `LockInfo` directly.** One mistyped field would make the whole lock
  unreadable, and `null` would read as a lock with pid 0.
- **Keep the raw JSON alongside `LockInfo`.** No caller needs it, and it widens the API.
