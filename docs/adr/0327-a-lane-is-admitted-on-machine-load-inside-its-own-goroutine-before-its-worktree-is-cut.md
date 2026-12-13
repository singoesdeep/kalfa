# 0327. A lane is admitted on machine load inside its own goroutine, before its worktree is cut

- **Status:** accepted
- **Task:** L2
- **Reversal cost:** trivial

## Context
ADR 0314 says the lane host must call `r.admitLane(taskID)` before it
starts a lane and release it when the lane ends. The first lane is never
held, and the wait is journalled as `load_wait` / `load_admitted`. It does
not say where in the scheduler the call goes. The TypeScript had no
admission at all.

If the call went in the scheduler loop, a held lane would block the
scheduler. Completions, skips of dependents and replans would then wait for
memory, though none of them needs any.

## Decision
- `runLanes` starts the lane's goroutine as soon as the task is ready, as
  before: `lanes.start`, the `task_start` event, the `handled` mark.
- The goroutine (`runLane`) first calls `admitLane(task.ID)` and defers its
  `release`. The lane is released on every exit: landed, blocked,
  interrupted, or an error.
- Only after admission does it run `runTask`: the `task_start` journal
  event with `lane: true`, the cut, setup and attempts.
- A lane whose wait ends because the run was stopped is never admitted. It
  returns `pending` and never touched the task record, so a resume starts
  it like any other pending task.
- A journal error from the wait fails the lane (see ADR 0326).

## Consequences
- A held lane counts toward `parallel` while it waits. `parallel` stays a
  ceiling on lanes in flight, held or running.
- The TASKS.md board and `kalfa status` show a held task as pending until
  it is admitted. The `load_wait` event and status's "waiting for the
  machine" list say why.
- `Admission.Gate`'s escape ("every running lane waits on its gate")
  counts a lane queued on the lane lock as active. A landing re-run whose
  heavy gate is held on load, with other lanes queued behind the lane lock
  to land, block or replan, does not get the escape. It waits for the
  machine to recover or for those lanes to finish waiting. A lane queued on
  the lock is not running a builder, so in practice the machine frees up. A
  stricter count, with lock waiters as idle, is left for when this is seen.

## Alternatives considered
- **Admit in the scheduler loop before starting the goroutine.** It is
  simpler to read, but a held lane stops completions and replans.
  Rejected.
- **Admit inside `laneCut`, after the `task_start` journal event.** The
  task would then read as running while it waits, and a stop during the
  wait would leave a running task with no worktree for the resume to
  recover. Rejected.
