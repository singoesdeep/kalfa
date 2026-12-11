# 0304. `kalfa queue list` shows the unfinished queue's saved goals instead of kalfa.queue.json

- **Status:** accepted
- **Task:** T2
- **Reversal cost:** trivial

## Context
`kalfa queue list` read only `kalfa.queue.json` (`plan.ReadQueue`). When
`kalfa auto --queue` starts, it copies the file's goals into the queue state
`.kalfa/queue/<queueId>.json` (`state.QueueState.Goals`). From then on it
updates statuses, chain ids, branches and costs only there. So while a queue
ran, `queue list` showed every goal `pending` (docs/HANDOFF.md, H3b). The
TypeScript `queue list` (`src/cli/queue.ts`) has the same behaviour, so fixing it
in Go is a deliberate divergence.

Two points were open. The first was which queue state counts as running. The
second was what to do with goals that exist only in the file.

## Decision
- "A queue is running" uses ADR 0135's rule, the one `kalfa status` already
  applies: the newest state from `state.ReadQueues(cwd)` whose `EndReason` is
  nil or empty. That includes a stopped queue that `kalfa auto --queue --resume`
  would continue. The selection is now one unexported function,
  `newestUnfinishedQueue(cwd)` in `internal/cli/status.go`. It returns nil, nil
  when no queue qualifies. `unfinishedQueue` (status) and the `list` action both
  call it, and `kalfa status` output does not change.
- If such a queue exists, `list` prints that queue's `Goals` in their saved
  order and does not read `kalfa.queue.json`, so a missing or broken file has
  no effect. Text mode uses the existing `goalLine` per goal and prints
  `the queue is empty` when there are no goals. `--json` prints
  `stringifyIndent(plan.Queue{Version: 1, Goals: goals})`, which has the same
  shape and indentation as the file output.
- If `ReadQueues` fails (an invalid or unreadable file in `.kalfa/queue/`), the
  command prints `kalfa: <message>` and exits 1. It never falls back to the file.
- With no unfinished queue, or no `.kalfa/queue` directory, the output is the
  same as before: the file's goals.
- `add`, `remove`, `skip` and every description string are unchanged, so the
  queue help parity golden still holds. No parity golden changed: the e2e
  queue scenario has no queue state.

## Consequences
While a queue runs, `queue list` reports what the autopilot is actually doing.

**Known limitation:** goals added to `kalfa.queue.json` with `queue add` after
the queue started are not listed while that queue is unfinished, because the
running queue does not hold them. They reappear once the queue ends. The two
lists are not merged.

A corrupt state file in `.kalfa/queue/` now breaks `queue list` as well as
`kalfa status`. Previously `list` ignored it. `--json` always reports
`version: 1` for a queue state, whatever version the file has. Today the file
version is always 1.

## Alternatives considered
- **Merge the file's extra goals after the state's goals.** Rejected. It would
  show goals the running queue will never work on as if they belonged to it, and
  it would make the output depend on two sources that can disagree.
- **Overlay the state's statuses onto the file's goals by id.** Rejected for the
  same reason, and because a goal removed from the file would hide a goal the
  queue is still running.
- **Fall back to the file when the state is unreadable.** Rejected. A silent
  fallback would print the misleading all-pending view this record exists to
  fix.
- **Pick only a queue with a `Current` goal.** Rejected. That would differ from
  `kalfa status` and hide a stopped, resumable queue.
