# 0325. The Go lane host guards its shared state behind a mutex, serializes lane worktree changes, and keeps an arrival-order lane lock

- **Status:** accepted
- **Task:** L1
- **Reversal cost:** moderate

## Context
`src/runner/lanes.ts` depended on Node running on a single thread. Every git
call was synchronous, so two lanes could interleave only at an `await`.
`LaneHost.grants` (a `Map`), `running` (a `Set`) and `landings` (an array)
were read and written with no locking. The `Mutex` class queued its holders
in arrival order on a promise tail.

The Go lanes that L2 will build run as goroutines. If two of them write a
plain map at the same time, the program panics. Two lanes can also be
running `git worktree add`, `remove` or `prune` against the same
repository's worktree list at once. The TypeScript never had to say how
lanes coordinate, so the port has to choose.

## Decision
- `laneHost` holds a private `sync.Mutex` (`mu`) that guards `landings`,
  `grants` and `running`. Nothing touches those fields directly; every
  access goes through a method:
  - `start` and `finish` (`finish` also drops the task's grant);
  - `runningCount`;
  - `setGrant`, `clearGrant`, `grantOf`, and `spend` (lowers a grant by a
    recorded cost, never below 0, and only if the task holds a grant);
  - `addLanding`, `landingCount`, and `landedSince(seq)` (the distinct
    tasks in `landings[seq:]`);
  - `runShare`, the TypeScript formula computed under `mu`.
- `laneHost.worktrees` is a second `sync.Mutex`, held by `cutLane` and
  `laneHost.discardLane` for their whole run. It keeps the lane worktree
  list consistent while two lanes cut and remove worktrees at the same time.
  It is separate from the lane lock because the TypeScript discards lanes
  both inside and outside the landing lock. `discardLaneIn(runDir, …)` takes
  no lock. It is for recovering lanes that an earlier invocation left
  behind, before any lane of this invocation starts.
- `laneLock` ports `Mutex`. It hands the lock over in the order callers
  arrived: each caller waits on the channel of the caller before it.
  `busy()` reports whether a section holds the lock. It does not use
  `sync.Mutex`, which promises no ordering.
- The other functions in `lanes.ts` are ported as unexported functions:
  `cutLane`, `checkLanePath`, `parkLaneWork`, `restoreBookkeeping`,
  `renumberAdrs`, `rewriteAdrReferences` and `restoreTree`. `waves` and
  `formatWaves` stay where they are, in `internal/plan`. `TasksRootFor` stays
  exported because `gc` and `cli` call it.
- No new state is persisted. The lane fields that the TypeScript wrote to the
  run record already exist in `internal/state`: `parallel`, a task's
  `worktree` and `blockedBranch`, and an attempt's `landing`. A test now
  reads them from a state file the TypeScript wrote.

## Consequences
- L2 can call the grant, running and landing methods from any goroutine
  without extra locking. The price is that `landings`, `grants` and
  `running` are reachable only through the methods above, unlike the
  TypeScript's open fields.
- `cutLane` is not safe without the lane lock. It reads the run tip and
  `landingCount()` as two separate steps. If a landing came between them,
  `landedSince` would not report it, and the lane would skip re-running its
  required gates on the run branch. L2 must call `cutLane` inside
  `lock.run`, as `laneCut` called it inside `serialized`. The `worktrees`
  mutex keeps cuts and removals apart and does nothing more.
- `cutLane` and `discardLane` serialize against each other, even for lanes
  of different tasks. Cuts are rare and short next to builder runs, so the
  cost is small.
- Lane-lock sections must not take `worktrees` and then wait for the lane
  lock. The lane-lock-then-`worktrees` order is the only safe nesting.
- The race detector cannot run in this environment (it needs cgo). The
  concurrency test checks only that the code neither panics nor loses
  updates.

## Alternatives considered
- **Use `sync.Mutex` as the lane lock.** It is simpler, but it does not hand
  the lock over in arrival order. Landings would no longer happen in the
  order lanes asked for them, which the TypeScript guaranteed.
- **Rely on the lane lock alone and add no host mutex.** `runShare`, `spend`
  and `finish` run outside the landing lock in `runner.ts` (budget checks,
  cost callbacks). Routing them through the lane lock would make a budget
  check wait behind a landing's gate run.
- **Leave worktree changes unserialized.** git takes no lock on the worktree
  list across `add` and `prune`. In the TypeScript, two such calls could not
  overlap. In Go they could.
