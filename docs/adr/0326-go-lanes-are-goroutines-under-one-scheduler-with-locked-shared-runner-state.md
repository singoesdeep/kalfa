# 0326. Go lanes are goroutines under one scheduler on Run's goroutine, with the Runner's shared state locked and errors drained before they are returned

- **Status:** accepted
- **Task:** L2
- **Reversal cost:** moderate

## Context
`runLanes` in `src/runner/runner.ts` ran every lane as a promise on Node's
one thread. While one lane ran, nothing else touched the Runner. The Go
port runs lanes as goroutines, and the TypeScript does not say how they
share the Runner. Several things were open:

- `r.plan` is replaced by a replan's `Adopt` while other lanes read it
  (`completedSoFar`, `remainingAfter`, the board).
- `board.WriteBoard` walks `store.Run()` without the store's lock. Other
  lanes call `SetStatus` and `AddAttempt` at the same time, and a new
  task's record is a write to the tasks map. A Go map read during a write
  is a fatal runtime error, not a flaky value.
- `Options.OnEvent` was only ever called from one goroutine. The CLI
  renderer and the tests assume that.
- `runLanes` threw out of the scheduler on its own failures (a skip or a
  replan that could not write). In Node the lanes still running were simply
  abandoned. A Go function that returns while its goroutines still run
  leaves them writing to a run that has already ended.
- The race detector cannot run here (cgo; ADR 0325), so no test would catch
  any of this.

## Decision
- **Scheduler.** `runLanes` stays on `Run`'s goroutine and starts one
  goroutine per lane (`runLane`). Each lane sends exactly one `laneResult`
  on a channel buffered to `parallel`, so a lane never blocks on its result.
  Completions are handled one at a time, as in the TypeScript. `inFlight`
  is an ordered slice, so the planner hears the running tasks in start
  order.
- **Errors.** A lane's error is handled as the TypeScript handles a lane
  that throws: `lane_failed` is journalled, `stoppedEarly` becomes "kalfa
  failed in <task>: …", nothing new starts, and the first error is returned
  once every lane has finished. An error in the scheduler itself (`skipTask`
  or `replan`) gets the same treatment: nothing new starts, the running
  lanes are waited for, then it is returned.
- **Plan.** `r.plan` is read through `currentPlan()` and replaced through
  `setPlan()`, both under `Runner.planMu`.
- **State.** `StateStore.View(fn)` calls `fn` with the record under the
  store's lock. `refreshBoard` renders the board inside it. `fn` must not
  call a store method.
- **Events.** `Runner.emit` holds `Runner.emitMu` while it calls `OnEvent`,
  so observers never see two events at once.
- **Lane state.** Everything else a lane touches is its own (`taskContext`,
  `laneState`), already locked (`StateStore`, `Journal`, `ProviderWait`,
  the lane host, ADR 0325), or written only under the lane lock (the run
  worktree, BLOCKED.md, the board, the ADR index).

## Consequences
- An observer's `OnEvent` must not block for long: every lane waits behind
  it. It also must not call back into the Runner.
- A failing run is slower to fail than in the TypeScript. It waits for the
  builders already running, which have been paid for, and ends without
  leaving goroutines behind.
- Fields of `store.Run()` read outside the lock (`CostIncomplete`,
  `CostEstimated`, the pointer `store.Task(id)` returns) are still
  unsynchronized single-word reads. Only the same lane writes a task's own
  record; the others are flags set once. They are left as they are.
- The board is rendered under the store's lock, so a slow disk write of
  TASKS.md holds back other lanes' state writes for that long.

## Alternatives considered
- **A copy of the record for the board** (marshal and parse it). It is safe
  too, but costs a full JSON round trip on every board write, and the store
  already has a lock. Rejected.
- **Running the whole lane under one Runner mutex.** That serializes the
  builders and defeats the purpose of lanes. Rejected.
- **Returning a scheduler error at once, as the TypeScript does.** That
  leaves goroutines writing state, the journal and git after `Run` has
  returned. Rejected.
