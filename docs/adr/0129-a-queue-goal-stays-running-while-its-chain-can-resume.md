# 0129. A queued goal stays `running` while its chain can resume, and a failed goal's chain is never resumed

- **Status:** accepted
- **Task:** T6
- **Reversal cost:** moderate

## Context
docs/QUEUE.md Q2 step 6 says a chain that ends anything but `converged`,
`max_rounds`, `stalled` or `cost` makes the goal `failed`, and that on
`interrupted` or `provider_unavailable` the queue stops resumably. Taken
literally, an interrupted goal would be `failed` and then resumed, which is
contradictory. `runAutopilot` only leaves a chain resumable on `interrupted`:
every other end, `provider_unavailable` included, sets the chain's
`endReason`, and `kalfa auto --resume` refuses an ended chain. The task also
left open what a queue does when `runChain` or `planGoal` throws (a held lock,
an unfinished run in the checkout), and how a resume finds a chain whose id
was never saved.

## Decision
- Chain ended `interrupted`: the goal stays `running`, records the chain id and
  the cost so far, `current` is kept with `phase: 'running'`, `lastStop` is
  `interrupted`, and the planning worktree is kept. `--resume` calls
  `runChain({resume: true})` and refuses when the resumed chain is not the
  goal's.
- Chain ended `provider_unavailable`: the goal is `failed` with
  `chain ended provider_unavailable`, the planning worktree is removed, and the
  queue stops with `lastStop: provider_unavailable` and `current` kept. A resume
  sees the goal already settled, clears `current`, and moves to the next goal.
- On resume with `phase: 'running'`, the chain is found by `current.chainId`
  (saved as soon as the chain's `auto_start` event fires), otherwise by the
  chain whose `baseCommit` is `current.planCommit`. A chain that has already
  ended is recorded from its saved state without calling `runChain`; no chain
  at all means one is started from the plan commit, re-adding the detached
  planning worktree when it is gone.
- An abort during planning leaves `phase: 'planning'`, so a resume replans.
- Anything `runChain` or `planGoal` throws saves
  `lastStop: {reason: 'interrupted', detail: <message>}` and rethrows. Later
  goals are not failed for it.
- The same rules apply to a hand-made initial plan: `initialPlan` is saved as
  `interrupted` when its chain starts and replaced when it ends, and a resume
  continues it while it is unfinished.
- `current.planCostUsd` and `initialPlan.costUsd` are extra optional fields
  that hold what was already counted. A resumed chain's total then replaces
  the earlier figure instead of being added to it.

## Consequences
A goal's status always agrees with whether its chain can still be resumed.
The queue file the panel and report read later can show `running` for a
stopped queue, so readers must look at `lastStop` to tell a live goal from a
paused one. An error such as a held lock leaves the queue unfinished, and
`kalfa auto --queue` refuses to start a new one until it is resumed.

## Alternatives considered
- Marking an interrupted goal `failed` as step 6 literally reads, then
  resuming it anyway. A failed goal would come back to life.
- Retrying a `provider_unavailable` chain on resume. `runAutopilot` cannot
  resume an ended chain, and starting a second chain for the same goal would
  leave two branches for one goal.
- Failing the goal and moving on when `runChain` throws. A held lock or an
  unfinished run would fail every remaining goal in turn.
