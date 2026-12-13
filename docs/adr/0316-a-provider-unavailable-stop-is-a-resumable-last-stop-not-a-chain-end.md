# 0316. A `provider_unavailable` stop is a resumable `lastStop`, not a chain end, and its queue goal stays `running`, superseding the provider part of ADR 0129

- **Status:** accepted
- **Task:** T5
- **Reversal cost:** moderate

## Context
docs/HANDOFF.md H3 and H3b: a chain stopped by a provider outage set
`endReason: provider_unavailable` and `phase: ended`, so `kalfa auto --resume`
refused it and the queue marked the goal `failed` (ADR 0129). The only way
on was `kalfa run --run-id`, which finishes the round but abandons the
follow-up loop. The task asks for the stop to be resumable like
`interrupted`, with the report and the exit code unchanged, for the queue to
keep such a goal `running`, and for states older versions wrote to keep
loading and be resumable. It left open how an old state is recognised and
rewritten, where that happens, and which round status the stop leaves.

This supersedes the part of ADR 0129 that says a `provider_unavailable` chain
fails its goal, removes the planning worktree and is moved past on resume.
The rest of ADR 0129 stands, so its status stays accepted, as with ADR 0268
and 0283. ADR 0076's rule, `lastStop` for a resumable stop and `endReason`
only for a terminal outcome, is kept: `provider_unavailable` simply stops
being terminal.

## Decision
- `state.ResumableStop(reason)` is true for `interrupted` and
  `provider_unavailable`. Autopilot's `end()` saves either as `lastStop`,
  keeps the phase, sets no `endReason`, keeps the final round's worktree
  (settled, not cleaned) and skips `isolation.gc.auto`. `AutoSummary.Reason`,
  REPORT.md, the `auto_end` event, the notification and exit code `1` are as
  before. Only `interrupted` acknowledges a `kalfa stop` request.
- A provider-stopped round's status is `interrupted`, as an interrupted
  round's is.
- On resume a round whose run record's `stoppedEarly` starts
  `provider unavailable:` does not count as ended, so the run is executed
  again: `Reopen` clears its stop, its pending tasks run (a paused task is
  already back to `pending`), and the follow-up loop follows.
- Old chain states: `ChainState.Ended()` is false and
  `LegacyProviderStop()` true for `endReason: provider_unavailable`.
  `ReopenLegacyProviderStop()` turns one into `endReason` absent,
  `lastStop: provider_unavailable`, `phase: run` (the only phase that stop
  happens in). `kalfa auto --resume` applies and saves it on the chain it
  picks. The queue's initial-plan chain resumes on any resumable
  `initialPlan.endReason`, not only `interrupted`. `kalfa status` applies it to its in-memory copy only. Parsing does not
  rewrite anything, so a loaded file round-trips byte for byte.
- Every reader that asked `EndReason != nil` to mean "ended" now asks
  `Ended()`: autopilot's resume lookup, the queue's chain lookups
  (`chainSummary`, `runInitial`, `runGoalChain`, `continueCurrent`) and gc's
  set of unfinished chains.
- Queue: `settleGoal` treats `provider_unavailable` like `interrupted`. The
  goal stays `running` with its chain id, cost and `endReason`, the planning
  worktree is kept, no goal event is journaled, and the queue stops resumably
  with `lastStop: provider_unavailable`. On resume, `continueCurrent` first
  puts back to `running` a current goal an older version marked `failed` with
  `endReason: provider_unavailable`, clearing `reason` and `finishedAt`, then
  resumes its chain. A resumed chain uses its saved plan, so the planning
  worktree the older version removed is not needed.

## Consequences
- An outage of any length costs a `kalfa auto --resume` (or
  `kalfa auto --queue --resume`), not the chain's remaining rounds.
- `endReason: provider_unavailable` no longer appears in chains this version
  writes. A reader that wants to know whether a chain stopped for a provider
  must read `lastStop` as well, and code that tests `EndReason != nil` for
  "ended" is wrong for old files. `Ended()` is the test to use.
- A provider-stopped chain keeps its worktree even with
  `isolation.keep: false`, and gc keeps its runs, until it is resumed to a
  real end.
- The README now sends a provider-stopped chain to `kalfa auto --resume`.
  It keeps the `kalfa run --run-id <id> --plan …` recovery for rounds of
  chains that really ended, such as `run_stopped`.
- A goal an older version failed and then moved past (its `current` already
  cleared) stays `failed`: only the current goal is reopened, because the
  queue may already have stacked later goals on other branches.
- `kalfa auto --resume` resumes the newest unfinished chain. A
  provider-stopped chain now counts as unfinished, so it can be the one picked
  where an older version would have skipped it.

## Alternatives considered
- Rewriting legacy chains in `ParseChainFile`. Every reader would see the new
  shape, but loading a file would no longer be byte-stable, and the
  parity tests and `kalfa status` would silently change saved files.
- Keeping round status `stopped` for a provider stop. The resumed round would
  then be `stopped` while it runs, which `kalfa status` and the crash check on
  resume (`active.Status == "running"`) do not read as live.
- Retrying a provider-stopped chain by starting a new chain for the goal (the
  alternative ADR 0129 rejected). It would leave two branches for one goal.
