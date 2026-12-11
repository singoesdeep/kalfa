# 0241. `RunQueue` takes a context, returns errors where `runQueue` throws, and holds the error of recording a chain's start until the chain returns

- **Status:** accepted
- **Task:** T13
- **Reversal cost:** moderate

## Context
`src/queue/engine.ts` and `src/queue/report.ts` have TypeScript shapes with no direct Go equivalent:
an `AbortSignal`, functions that throw, optional fields, a `Record<string, unknown>` of event fields,
callbacks typed as `typeof runAutopilot` / `typeof planGoal` / `typeof collectGarbage`, and
`watchChainStart`, whose `save()` can throw from inside the chain's journal write. The Go
`auto.Options.OnChainEvent` callback returns nothing, so that throw cannot travel back through
`auto.RunAutopilot`. The queue copy committed with each plan also goes through `QueueSchema.parse`,
which throws a ZodError whose text the Go validator does not produce.

## Decision
- `RunQueue(ctx context.Context, opts QueueOptions) (QueueSummary, error)`. `ctx` is the signal, and
  `ctx.Err() != nil` is `signal.aborted`. Where `runQueue` rejects, `RunQueue` returns the error with a
  zero `QueueSummary`. Errors before `drive()` (no commits, unreadable queues, the resume and unfinished
  refusals, the queue file, the plan check, the first save, the journal, `queue_start`, `git rev-parse
  --show-toplevel`) are returned bare. Errors from `drive()` first set `lastStop` (when the queue has not
  ended), then run `conclude` (whose own error is only written as a warning), and then return the original
  error, as the TypeScript `catch` does.
- Following ADRs 0237 and 0238, optional values are pointers (`MaxGoals *int`, `MaxCostUsd *float64`,
  `Settings *auto.Settings`, and `QueueSummary.FinalBranch` / `Detail *string`). `QueueSummary.Reason` is a
  plain string that holds either a `state.QueueEndReason` or a `state.QueueStopReason`.
- The seams are `RunChain func(ctx, auto.Options) (auto.AutoSummary, error)`,
  `PlanGoal func(ctx, PlanGoalOptions) (GoalPlanOutcome, error)` and `CollectGarbage` with
  `auto.Options.CollectGarbage`'s signature. Each defaults when nil. `Write func(string)` defaults to
  `os.Stdout`.
- `OnQueueEvent func(QueueEventType, []journal.Field)` gets the fields in the TypeScript key order: the same
  slice that goes to `Journal.Event`. A field that `JSON.stringify` would drop (`finalBranch` when there is
  none) is left out.
- `watchChainStart` is a small `chainWatch`. Its record function's first error is held, the callback
  ignores later events, and the error is returned once `RunChain` returns. The TypeScript would instead
  abort the chain at that journal write. Following ADR 0213's "keep the first error" for host callbacks,
  the Go chain runs to its end first.
- `report.ts`'s functions take `*state.QueueState` (`StartedGoals` returns pointers into `Goals`, so the
  engine mutates goals in place, as the TypeScript mutates the array's objects). `GoalCounts` returns
  `QueueGoalCounts{Done, Failed}`, and `QueueFinalBranch` returns `""` for none.
  `WriteQueueReport(cwd, st) (string, error)` returns the read or write error that the TypeScript throws.
- The queue copy is validated with `plan.ParseQueue`. A failure becomes the goal's "could not write the plan
  into the planning worktree: …" reason, as the caught ZodError does, but its text after the prefix comes
  from `validation.FormatValidationErrors`, not zod.

## Consequences
Callers and the CLI (a later task) cancel a context in place of aborting a signal, and must treat a non-nil
error as "the queue is resumable and already reported" whenever the queue had started. A failed save inside
`OnChainEvent` now lets the chain finish before the queue sees it. The chain's state is then on disk and the
queue's is not, but a resume finds the chain by its plan commit (`continueCurrent`), so nothing is lost. The
validation text of an invalid queue copy differs from the TypeScript's. That can only happen if the queue
state holds goals the schema rejects, and `SaveQueueState` already refuses those.

## Alternatives considered
- Panicking out of `OnChainEvent` to mimic the throw. Rejected: it would unwind through the runner's
  goroutines and locks.
- Adding an error return to `auto.Options.OnChainEvent`. Rejected: it changes T11's API for one caller, and
  autopilot would then need its own policy for those errors.
- Using `map[string]any` for event fields. Rejected: it loses the key order that the journal and parity
  rely on.
