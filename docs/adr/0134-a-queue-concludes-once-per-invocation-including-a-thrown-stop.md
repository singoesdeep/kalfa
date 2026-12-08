# 0134. A queue reports, journals `queue_end` and notifies once per invocation, at its single exit, including a stop by a thrown error

- **Status:** accepted
- **Task:** T7
- **Reversal cost:** moderate

## Context
docs/QUEUE.md Q2 asks for `.kalfa/queue/<queueId>/REPORT.md`, one `queue_end`
journal event and one `notify.command` run "when the queue stops". The engine
from T6 (`runQueue` in src/queue/engine.ts) ends through `finish()` (no more
goals, `--max-goals`, cost), through `stopResumable()` (interrupted, provider
unavailable), or by throwing: a refused planning path or a git failure is
caught, saved as `lastStop: interrupted`, and rethrown. That last path is a
resumable stop too, but neither the spec nor the task said whether it gets a
report and a notification. `finish` and `stopResumable` are synchronous and
returned from many call sites, while `notify` is asynchronous.

## Decision
The body of `runQueue` runs as an inner `drive()` that returns the
`QueueSummary`. After it returns, and also in the `catch` path after
`lastStop` is saved, one guarded `conclude(reason)` runs: it writes REPORT.md
(`writeQueueReport`), journals `queue_end` with `{queueId, reason, done,
failed, costUsd, finalBranch}`, runs `notify` with event `queue_end` and
prints `Queue report: <path>`. A guard flag makes it run at most once per
invocation. In the `catch` path its own failure is printed, never thrown, so
the original error still propagates. For a resumable stop, `reason` is the
stop reason (`interrupted`, `provider_unavailable`), and the final branch is
computed the way `finish` computes it, without being saved on the queue.

`queue_stop` stays an `onQueueEvent` hook event only. It is not journaled,
because `queue_end` carries the stop's reason. A goal returned to `pending`
by a fatal planner outage is also kept out of the journal, which uses only
the four phases the spec names.

## Consequences
Each invocation of `kalfa auto --queue` (and each `--resume`) leaves exactly
one `queue_end` and one notification, so a stopped-then-resumed queue
notifies twice: once for the stop, once for the end. Each goal's chain still
fires its own `auto_end` notification through `runAutopilot`, so the hook
sees those too. A consumer that wants "the night is over" must look for
`queue_end` with a reason other than `interrupted` or `provider_unavailable`.
Errors thrown before the queue state exists (an unfinished queue blocking a
new one, a malformed queue file) produce no report or notification.

## Alternatives considered
- Making `finish` and `stopResumable` async and notifying inside them: this
  touches every return path and still misses the thrown stop.
- Notifying only at a final end (never at a resumable stop): the task says
  `queue_end` is emitted when the queue stops resumably, and an operator
  away overnight most needs to hear about a stop.
- Doing the work in src/cli/auto.ts: the tests and any other caller of
  `runQueue` would then get no report or journal event.
