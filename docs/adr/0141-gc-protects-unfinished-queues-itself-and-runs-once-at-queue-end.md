# 0141. gc protects unfinished queues itself, from the queue state files, and runs once more at queue end

- **Status:** accepted
- **Task:** T11
- **Reversal cost:** trivial

## Context
QUEUE.md Q3 says gc candidates are not "part of an unfinished chain or
queue", and that `isolation.gc.auto` collects "at chain and queue end". ADR
0140 left the queue case open: chain-end gc inside `runAutopilot` ran after
every goal's chain and could remove earlier goals' worktrees mid-queue. The
task did not say where queue protection lives: `planGc` already had a
`protectedRunIds` option that the engine could fill, or `planGc` could read
the queue states itself. It also did not say how an ended queue's leftover
planning worktrees interact with `--keep` and `--older-than`, which count
runs, or where in the queue's conclusion the collection goes relative to the
`queue_end` notify.

## Decision
- `planGc` reads `.kalfa/queue/*.json` with `readQueues`, next to the chain
  files. For every queue without `endReason`, it gathers the chain ids of
  `initialPlan`, `current` and every goal, finds those chains in `readChains`
  (ended or not), and keeps each `runs[].runId` with the reason
  `in unfinished queue <queueId>`. That check comes after the unfinished-chain
  check and before `protectedRunIds` and `keep`. A queue file that does not
  validate throws, so nothing is planned (fail-closed, as ADR 0138 does for
  chain files). `protectedRunIds` is left as it was, unused by the engine.
- Planning worktrees `<worktree root>/<queueId>-<goalId>-plan` are never
  considered while their queue is unfinished. For an ended queue, each such
  path that still exists (by lstat) is listed in one candidate with
  `queueId`, no `runId`, `finishedAt` the queue's `finishedAt` (or
  `startedAt`), and kind `worktree`, through the same `describe` checks as a
  run worktree: containment after resolving links, and a dirty registered
  worktree is skipped. `keep` and `--older-than` do not apply to them.
- gc follows the ownership rule of ADRs 0131 and 0132 for these paths. A
  planning path stays, skipped as `not a planning worktree its queue
  created`, unless two things hold. Git must list it as a worktree. Its git
  admin dir's `kalfa-queue-owner` must hold a token starting with
  `<queueId>-`, which is the shape `addPlanWorktree` writes. The full token is
  gone once `current` is cleared, so the queue id prefix is the proof gc can
  still check. At removal, a planning path that git no longer lists is
  skipped and never deleted recursively.
  `GcCandidate.runId` and `GcResult.runId` became optional, and both carry an
  optional `queueId`.
- `runQueue`'s single conclusion (ADR 0134) runs `collectGarbage` with
  `gcDefaults(isolation.gc)` when the queue has `endReason` and
  `isolation.gc.auto` is true. This happens after REPORT.md, `queue_end` and
  notify, and before the `Queue report:` line, the same place chain end uses.
  A resumable stop does not collect. A throw prints
  `kalfa: warning: gc failed: <message>`. `QueueOptions.collectGarbage` is
  the test seam. Chain-end gc in `runAutopilot` still runs after each goal.
  The queue protection is what keeps it off the queue's own runs.

## Consequences
- Every caller of `planGc` gets queue protection, `kalfa gc` included, with
  no wiring in the engine. A corrupt queue state file now stops every
  collection, like a corrupt chain file does, until it is repaired.
- During a queue, the chain-end collections can only reach runs outside the
  queue. The queue's own worktrees pile up until it ends, which can take a lot
  of disk on a long queue.
- A queue that stops and is never resumed has no `endReason`, so it pins all
  its runs and planning worktrees indefinitely. The only way to release them
  is to resume it to its end, or to remove its state file by hand.
- Ownership is checked by queue, not by goal. Another planning worktree of
  the same queue, moved by hand to a sibling goal's path, would pass the check.
  A user worktree or directory at the path carries no token and stays. It is
  listed as skipped on every gc until the user moves it away.
- gc output and JSON now have candidates and results with no `runId`.
  Anything reading them must handle that.
- The queue-end gc result is printed only, as at chain end (ADR 0140). It is
  not in REPORT.md or the notify payload.

## Alternatives considered
- **Engine passes `protectedRunIds`:** this protects only inside one queue
  invocation. `kalfa gc`, run by hand mid-queue or between a stop and
  `--resume`, would still collect the queue's runs.
- **Skip chain-end gc while a queue runs:** this saves work, but rule 3 of
  the task expects chain-end gc to keep running and to be safe by
  protection. Suppressing it would also need a new `runAutopilot` option.
- **Apply `keep` / `--older-than` to planning worktrees:** they are not runs
  and have no run to rank. Keeping them would leave dead planning trees on
  disk with nothing that ever removes them.
- **Collect before notify:** rejected for the same reason as in ADR 0140. A
  slow or failing collection must not delay or change the notification.
