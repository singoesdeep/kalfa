# 0231. `RunCostUsd` returns `(float64, bool, error)` and `RoundTrends` passes its error on

- **Status:** accepted
- **Task:** T5
- **Reversal cost:** trivial

## Context
The task prescribed `RunCostUsd(cwd, runID, stateDir string) (float64,
bool)`. `runCostUsd` catches an unreadable `state.json` and falls back to
the journal, but two failures escape it:
- `readFileSync` on a journal that exists and cannot be read;
- `event['type']` on a journal line that is JSON `null`. The property read
  sits outside the `try` around `JSON.parse`, so it throws a `TypeError`.

`roundTrend` calls `runCostUsd` for each run, so it throws too, and so does
`followup()`, which prints the message and exits 1. ADR 0224 already makes
`ReadRunFindings` and `RenumberMapFor` fail on a null journal line with
V8's message, and ADR 0223 returns errors wherever this package's
TypeScript throws.

## Decision
- `RunCostUsd(cwd, runID, stateDir) (float64, bool, error)`. `ok` is false
  when nothing records the cost. The error is the journal read error, or
  `Cannot read properties of null (reading 'type')` (the same
  `nullEventError` as ADR 0224) at the first null line. It reads the journal
  through `journalEvents`, which `RenumberMapFor` also uses. The state path
  uses `state.RecordCostUsd`, which sums in the same order as the
  TypeScript. An empty `stateDir` means `.kalfa`.
- `RoundTrends` returns `([]RoundTrend, error)` and stops at the first
  error. It still calls `RunCostUsd` for every run of a round after one cost
  turns out unknown, as the TypeScript does, so a later run's error is not
  skipped.

## Consequences
- The later `followup()` port prints these errors the way it prints the
  other errors of this package.
- One more return value than the task's prescribed signature.
- A journal with a null line, which kalfa never writes, fails the trend
  instead of being skipped silently.

## Alternatives considered
- Keep `(float64, bool)` and treat a failure as an unknown cost: rejected.
  The TypeScript would fail `kalfa followup` where Go printed `$?`, and that
  contradicts ADR 0224.
- Panic: rejected, as in ADR 0230.
- Keep going past the throw, as ADR 0221 does in `internal/gc`: rejected.
  ADR 0221 covers signatures an earlier package had already fixed. This
  package's signatures are new, and ADRs 0223 and 0224 already make it
  return the errors its TypeScript throws.
