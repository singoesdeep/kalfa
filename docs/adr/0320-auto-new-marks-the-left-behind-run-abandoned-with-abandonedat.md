# 0320. `kalfa auto --new` marks the left-behind run with `abandonedAt` in its run record and leaves any chain it belonged to alone

- **Status:** accepted
- **Task:** T6
- **Reversal cost:** moderate

## Context
H3b: after a reboot killed a `kalfa run`, `kalfa auto` refused with `run … is unfinished; resume it before starting
a chain`, and it had no way out. `kalfa run --new` exists, but it marks nothing; the new run's store only archives
the old record to `runs/<id>/state.json`. The task asks `kalfa auto --new` to start a chain anyway and to mark the
left-behind run abandoned in its run record. The run record had no field for that. The task also did not say what
happens to a chain the run belonged to, or what "unfinished" means afterwards.

## Decision
- `RunRecord` gets an optional `abandonedAt` (an ISO time). It is parsed, written after `stoppedEarly`, listed in
  `runKeys`, and set by `StateStore.Abandon()`. The schema version does not change: an older binary keeps the key
  through `Extra`.
- `auto.Options.New` (`--new`): `RunAutopilot` waits until the new chain's plan, settings, start point and first round
  are all settled. It then opens the old run's store, calls `Abandon()` and prints
  `abandoned unfinished run <id>; starting a new chain`. This happens before the chain is saved, so the copy in
  `state.json`, which the first round archives, carries the mark.
- Autopilot no longer counts a run with `abandonedAt` as unfinished. `finishedAt` stays unset, because the run did not
  finish.
- The refusal without `--new` now ends with `or start over with kalfa auto --new`.
- `--new` conflicts with `--resume` and `--queue`. The conflict is declared on `--resume` and `--queue`, not on
  `--new`, so the panel catalogue's walk over conflicts still accepts every compatible set. The panel catalogue
  offers `--new` as dangerous, as it does for `kalfa run --new`.
- An unfinished chain that the abandoned run belonged to is left as it is. It is not ended.

## Consequences
- `abandonedAt` tells a reader why a run without `finishedAt` was never resumed. `kalfa status` and the board do not
  show it yet.
- `kalfa run` still treats such a record as unfinished, but autopilot's first round replaces `state.json` within
  seconds. `kalfa run --new` still marks nothing. Giving it the same mark is a separate change.
- An unfinished chain whose run was abandoned stays resumable with `kalfa auto --resume` while it is the newest chain
  that has not ended. gc keeps its runs. Its round record now carries `abandonedAt`, and resume does not clear it.
- `kalfa auto --queue` has no `--new`. A queue goal whose chain meets an unfinished run still gets the refusal, and
  the refusal's `kalfa auto --new` hint applies only outside the queue. The way out there is to resume or finish
  that run first.
- Abandoning happens before the chain's first save. If the save fails, the run is marked and no chain exists. Running
  `kalfa auto` again works, because the record no longer counts as unfinished.

## Alternatives considered
- **Setting `stoppedEarly: "abandoned"` or `finishedAt`.** Rejected because both already mean "the run stopped or
  finished itself". Status would then report a run that never finished as finished.
- **Ending the old chain (`endReason: abandoned`).** Rejected because it adds an end reason that the exit-code maps,
  the report and the queue would all have to learn. It would also throw away a chain that might still be worth
  resuming.
- **Marking the run before validating the new chain.** Rejected because a typo in `--plan` would then abandon the run
  for nothing.
