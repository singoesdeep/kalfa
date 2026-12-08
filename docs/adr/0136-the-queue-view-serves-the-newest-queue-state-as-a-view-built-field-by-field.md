# 0136. `GET /api/queue` serves the newest queue state, finished or not, as a view built field by field

- **Status:** accepted
- **Task:** T8
- **Reversal cost:** trivial

## Context
docs/QUEUE.md Q2 asks for a Queue view served from `GET /api/queue` "with the
same path confinement as every other read". Three things were open:

- Which queue is "the" queue. ADR 0135 has `kalfa status` show the newest
  *unfinished* queue (from `readQueues`, sorted by `startedAt`). The panel
  task says the newest `.kalfa/queue/<id>.json`.
- What to do with a state file that does not read. `readQueues` throws on
  the first invalid file in the directory, which would turn one bad old file
  into a problem for every request.
- How much of `QueueState` to serve. It holds resume state: `baseSha`,
  `initialPlan`, and `current.planWorktree`, which is an absolute path outside
  the repository plus the ownership token of ADR 0132.

## Decision
- The route lists `<stateDir>/queue/` the way `panelChains` lists
  `<stateDir>/auto/`: the directory must resolve to itself inside the
  repository (a junction or symlink there yields `null`), entries must be
  regular files named `<8 digits>-<6 digits>.json`, and each is confined with
  `confineExact`. The newest is the greatest queue id. Queue ids are start
  timestamps from `makeRunId`, so this is the same order as `startedAt`
  without needing to parse every file first.
- Only the newest file is parsed (capped at the document limit). If it is not
  JSON, fails `QueueStateSchema`, or names another queue id, `queue` is
  `{ problem: "invalid queue state at <stateDir>/queue/<id>.json[: …]" }`.
  The route does not fall back to an older queue, because that would show
  stale progress as if it were current.
- The view shows the newest queue whether it ended or not, so the operator
  sees a finished queue's results. `status` keeps its own rule from ADR 0135,
  which still holds.
- `QueueView` is copied field by field: `queueId`, `endReason`, `lastStop`
  `{reason, detail}`, `costUsd`, `finalBranch`, `current` `{goalId, phase,
  chainId}`, and per goal `id, goal, status, finalBranch, costUsd, endReason,
  reason, chainId` plus `reportAvailable`. `baseSha`, `baseBranch`,
  `initialPlan`, `planCommit`, `planCostUsd`, `planWorktree`, `spec`,
  `maxGoals`/`maxCostUsd` and timestamps are not served.
- `reportAvailable` is `autoReportAvailable(chainId)`, a helper exported from
  `src/panel/data/auto.ts`. It runs the same checks `GET
  /api/auto/:chainId/report` runs (a chain-id-shaped name, a readable
  checkpoint, a confined `REPORT.md`). A true value therefore never links to
  a 404, and a chain id containing `..` is never resolved.
- `file` is `null` when `kalfa.queue.json` is absent, otherwise
  `attempt(readQueue)`.

## Consequences
The panel and `status` can disagree about which queue is current: after a
queue finishes, `status` shows no queue line, while the panel still shows it.
A corrupt newest state hides older queues until it is fixed or removed.
Adding a field to the view means editing `src/panel/data/queue.ts`. A new
`QueueState` field is never served by accident.

## Alternatives considered
- Reusing `readQueues(cwd)[0]`: it ignores the panel's `stateDir`, does no
  confinement, and fails the route on any bad file in the directory.
- Serving the parsed state as-is: it leaks the planning worktree's path and
  ownership token.
- Showing only unfinished queues, as `status` does: the view would go empty
  the moment a queue finished, which is exactly when the operator wants to
  read its results.
