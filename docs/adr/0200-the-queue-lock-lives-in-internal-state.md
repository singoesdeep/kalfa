# 0200. The queue lock (`WithQueueLock`) lives in `internal/state`, not with the queue file in `internal/plan` or in G4's `internal/queue`

- **Status:** accepted
- **Task:** T9
- **Reversal cost:** moderate

## Context
In the TypeScript, `withQueueLock` and `queueLockPath` are in `src/queue/file.ts`,
next to the queue file's read and write. ADR 0198 moved that file's schema and IO
to `internal/plan`, and said G4's `internal/queue` would port `withQueueLock`.
The lock needs `ensureStateDir` and the process-liveness check, which in Go are
`state.EnsureStateDir` and `state.IsProcessAlive`. `internal/plan` cannot hold
the lock: `internal/config` imports `plan`, `internal/state` imports `config`
and `plan`, so `plan` importing `state` would be an import cycle. The queue
state (`src/queue/state.ts`) and the chain state it builds on
(`src/auto/state.ts`) also needed a home in this task, and they need
`EnsureStateDir`, `MakeRunId` and `WriteAtomic` too.

## Decision
- `internal/state/queue_lock.go` holds `QueueLockPath`, `QueueLockTimeout` and
  `WithQueueLock(cwd string, body func() error) error`, step for step as
  `withQueueLock`: exclusive create, `<pid>\n`, body, removal in a `defer`
  (so a panicking body releases it too); a missing holder is retried at once
  and never removed (ADR 0152); a stale holder is re-read and removed only when
  still present, still stale and unchanged.
- `internal/state/queue_state.go` and `internal/state/chain_state.go` hold the
  ports of `src/queue/state.ts` and `src/auto/state.ts`.
- `internal/plan` exports `ParseGoal`, GoalSchema without QueueSchema's
  refinements, for `QueueState.goals`, and a JSON codec on `LedgerEntry`
  (`MarshalJSON` in `RenderLedger`'s key order, `UnmarshalJSON` validating as
  `LedgerEntrySchema`), for `ChainState.residual`.
- This replaces only the sentence of ADR 0198 that puts `withQueueLock` in
  `internal/queue`. The rest of 0198 stands, and G4's `internal/queue` imports
  the lock from `internal/state`.
- The holder's pid is parsed as `Number(text.trim())` (`jsstr.Number`,
  `jsstr.Trim`); a pid past `math.MaxInt32` counts as not running. Tests lower
  the timeout and wrap the lock read through the unexported seams
  `queueLockTimeout` and `readQueueLock`.
- `SaveQueueState` refuses an invalid state with `refusing to save an invalid
  queue state:` and `validation.FormatValidationErrors`, where the TypeScript
  throws a `ZodError`, as `WriteQueue` does under ADR 0198.

## Consequences
- The queue file's format and the lock that guards it are in different
  packages; a reader of `src/queue/file.ts` has to look in two places.
- `internal/state` grows beyond run records into every `.kalfa/` file format,
  which matches what the directory holds but makes the package larger.
- G4's queue commands call `state.WithQueueLock` around `plan.ReadQueue` and
  `plan.WriteQueue`.
- `WithQueueLock` takes `func() error` rather than a generic result. A caller
  that needs a value captures it in a closure.

## Alternatives considered
- **`internal/plan`:** an import cycle through `config` and `state`.
- **G4's `internal/queue`, as ADR 0198 said:** that defers the lock to G4.
  `internal/queue` would then either duplicate `IsProcessAlive` or import
  `state` anyway, and this task asks for the lock now.
- **A new `internal/queuelock` package:** one more package for three functions
  that already depend only on `state`.
