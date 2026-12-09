# 0221. Where gc.ts throws past a fixed Go signature, or leans on V8's `Date.parse` and ICU's `localeCompare`, the Go port keeps going or approximates

- **Status:** accepted
- **Task:** T2
- **Reversal cost:** trivial

## Context
The task fixes `ApplyGc(plan) []GcResult` and `PathBytes(path) int64`, with
no error return. In gc.ts both can throw:
- `applyGc` calls `lstatSync(entry.path, { throwIfNoEntry: false })` outside
  its `try`. Any error other than ENOENT or ENOTDIR, such as EACCES or
  ENAMETOOLONG, escapes `applyGc` and `collectGarbage`.
- `pathBytes` calls the same `lstatSync`, which throws for the same errors,
  and that makes `planGc` throw.

gc.ts also sorts finished runs with `Date.parse(finishedAt)` and breaks ties
with `b.runId.localeCompare(a.runId)`. Go has neither function, and the
repository has no general port of either (ADR 0173 ports `Date.parse` only
for the reset-hint shapes inside `internal/agents`).

## Decision
- **`ApplyGc`:** an lstat error on a planned path is reported for that path as
  `skipped: <first line of the error>`, and removal goes on with the next
  path. Nothing is removed for that path. Marked `TODO(port): ADR 0221`.
- **`PathBytes`:** the exported function counts a path it cannot lstat as 0
  bytes. `PlanGc` uses an internal `pathBytes` that returns the error, so
  planning still fails where gc.ts throws. Marked `TODO(port): ADR 0221`.
- **`finishedTime`:** parses the ECMAScript date-time string format.
  - Accepted forms: `YYYY`, `YYYY-MM`, `YYYY-MM-DD`, each optionally followed by
    `THH:mm`, `:ss` and `.fraction`, then `Z` or `±HH:mm`. The six-digit
    signed year is also accepted.
  - A date alone is UTC, and a date-time without an offset is local time,
    as V8 does.
  - Every other string counts as 0, the value gc.ts uses for NaN. V8's legacy
    fallback formats (`Dec 1 2026`, RFC 2822, and so on) therefore sort as
    the oldest runs.
  - Marked `TODO(port): ADR 0221`.
- **Tie-break:** runs that finished in the same millisecond are ordered by
  descending byte comparison of their run ids, instead of `localeCompare`.
  The reasoning is that of `state.ReadQueues` and `NewestChainFirst`: run ids
  are `YYYYMMDD-HHMMSS` and differ first at a digit, where ICU and byte order
  agree. Marked `TODO(port): ADR 0221`.
- **OS error text:** OS error text in `state unreadable: …` and in
  `skipped: …` from `os.RemoveAll` is Go's, not Node's. This follows the
  precedent of ADRs 0158 and 0188.

## Consequences
- `kalfa gc --yes` never stops halfway because one path cannot be
  stat'ed; that path is listed as skipped. The TypeScript aborts the whole
  apply at that point. Paths that were already removed stay removed, and the
  rest stay too.
- A `finishedAt` that is not ISO, written by hand or by some future writer,
  ranks as the oldest run, so it can be collected before newer runs. Kalfa
  itself always writes `toISOString()` output.
- Run ids that are not of the `YYYYMMDD-HHMMSS` shape and that tie on finish
  time may sort differently from Node's ICU collation. This changes only
  which of the tied runs `keep` retains.

## Alternatives considered
- **Panic in `ApplyGc` and `PathBytes`, to mirror the throw.** This crashes
  the CLI and the chain-end and queue-end collection steps, which ADRs
  0140/0141 make warning-only.
- **Change the signatures to return errors.** The task fixes them.
- **Port V8's full legacy date parser.** It is large, and nothing Kalfa
  writes needs it.
