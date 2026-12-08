# 0190. `StateStore` mutations return the write's error, and `Unset` refuses keys outside its three

- **Status:** accepted
- **Task:** T4
- **Reversal cost:** moderate

## Context
`src/state/store.ts` throws from every mutating method when the write of
`state.json` fails (`writeFileSync`, `renameSync`, `ensureStateDir`), and
from its constructor when existing state cannot be read. The task names the
Go methods (`SetRunMeta(meta RunMeta)`, `SetStatus(id, status, patch)`, ...)
but not their results. Go has no exceptions; a write failure has to be either
returned, panicked, or swallowed.

`unset` accepts only `'worktree' | 'blockedBranch' | 'stashRef'`, enforced by
the TypeScript type checker. The Go signature `Unset(id, keys ...string)`
cannot enforce that at compile time.

## Decision
- `NewStateStore` returns `(*StateStore, error)`. A state file that cannot be
  used is the `*StateError` from `ReadStateFile`; an archive naming another
  run is a plain error with the TypeScript's text.
- `SetRunMeta`, `Reopen`, `SetStatus`, `Unset`, `AddAttempt`, `AddTaskCost`
  and `AddReplan` return `error`: the error of `EnsureStateDir`, of encoding,
  of writing `state.json.tmp` or of the rename. The in-memory record keeps
  the change even when the write fails, as the TypeScript's does after a
  throw.
- `Reopen` and `AddTaskCost(_, 0)` return `nil` without writing when they
  have nothing to change.
- `Unset` checks every key before changing anything. A key other than
  `worktree`, `blockedBranch` or `stashRef` returns an error and nothing is
  changed or written.
- `Task`, `Run`, `ReplanCount`, `IsDone`, `TotalCostUsd` and `Counts` do not
  write and return no error.

## Consequences
- Callers (the runner, G3) must check each mutation's error and decide what a
  failed state write means; it cannot be silently dropped without an explicit
  `_ =`, which `go vet`-style review will see.
- A failed write leaves memory and disk disagreeing until the next
  successful write, exactly as in the TypeScript.
- An `Unset` with a wrong key is a runtime error rather than a compile
  error. Callers pass string literals, so a test of the calling path finds it.

## Alternatives considered
- **Panic on a write failure**, mirroring `throw`. Rejected: a panic crosses
  goroutines badly and is not how Go code reports an I/O error.
- **Typed key constants (`type TaskKey string`)** for `Unset`. This would make
  a wrong key harder to write, but the task names the signature
  `Unset(id, keys ...string)`, and an untyped string constant converts to a
  named string type anyway, so it would not stop a wrong literal.
- **Ignore unknown keys in `Unset`.** Rejected: it would hide a caller's typo
  that the TypeScript compiler would have caught.
