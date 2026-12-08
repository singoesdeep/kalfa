# 0135. `status` shows the newest unfinished queue, and `watch` follows the queue whose state names the watched chain

- **Status:** accepted
- **Task:** T7
- **Reversal cost:** trivial

## Context
`kalfa status` must print `queue <id> · goal <G> (<n> of <m>) · <phase>`
while a queue is unfinished. A queue's state has no `current` goal between
goals, or after a planner outage sends its goal back to pending. While the
first goal is planning, no run exists yet, and `status` used to exit 1 with
"no run state found". `kalfa status --watch` selects journal events by run id
or chain id. Queue events carry the queue id as their `runId`, so making
catch-up "always show `queue_` events" would have had no effect unless those
events were also selected.

## Decision
- `status` reads `readQueues(cwd)[0]`. When it has no `endReason`, the goal
  shown is `current.goalId`, or else the first pending goal. Its phase is
  `current.phase`, or else `pending`. `--json` adds `queue: {queueId, goalId,
  position, total, phase, costUsd, lastStop?}`. When no run exists yet but
  such a queue does, `status` prints only the queue line (or `{queue}`) and
  exits 0. A queue file that does not load prints a `kalfa:` line in text
  mode and is otherwise ignored. With no unfinished queue, output is
  byte-for-byte unchanged.
- `watch` looks up the queue whose `initialPlan.chainId` or any
  `goals[].chainId` is the watched chain. It accepts that queue's `queue_*`
  events (matched by `queueId`), and catch-up always prints them.

## Consequences
While a goal is still planning, the watched run belongs to the previous
goal's chain. Its queue is found only if that chain ran under the same queue.
A queue that has not yet started any chain is not followed by `watch`. A
corrupt queue file never breaks `status` or `watch`.

## Alternatives considered
- Matching every `queue_*` event in the journal: this would show other
  queues' events.
- Failing `status` on an unreadable queue file: this would hide the run
  status that the operator came for.
