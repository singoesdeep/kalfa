# 0120. List an attempt's landing gate logs only when the reconciled results hold landing results, once the journal shows an execution of it

- **Status:** superseded by 0144
- **Task:** F6.2
- **Reversal cost:** trivial

## Context
Review finding 20261207-091207:F5.3:2. The runner writes an attempt's
evidence to `artifacts/<task>/<attempt>/` (`ArtifactStore.attemptDir` in
`src/state/artifacts.ts` only creates the directory, it never clears it).
A resume that repeats an attempt number writes into the same directory. ADR
0117 already drops an interrupted execution's landing results from the
journal join, but `attemptEntries` still builds a `landing-gates/` group
from the files on disk. When the interrupted execution's landing check
wrote a log, History listed that check beside a rerun that skipped
landing checks.

Files carry no execution of their own, so History must decide from the
journal which execution a landing log belongs to.

## Decision
In `src/panel/ui/js/views/history.js`, `drawAttempt` passes the attempt's
files through `currentFiles` before `attemptEntries`. `currentFiles` removes
every file under `landing-gates/` when both of these hold:

- the run's journal shows an execution of it
  (`attemptSettlement(...).executed`), even when the attempt is `stale` and
  its results come from its record alone, and
- the reconciled results (`attemptGateResults`, record included where it
  applies) hold no `landing-gates` results.

Otherwise the files are listed as before. That covers an attempt the
journal does not show, a reverted landing whose record carries the landing
results (stale or not), and an execution that journalled its landing
results.

## Consequences
- A rerun that skipped landing checks shows none, whether or not the
  earlier check printed anything. This matches the case without files that
  ADR 0117 and the P1.6:1 regression already cover.
- While a landing check is running, its logs exist before its
  `landing_gates` event. History hides them until that event is journalled.
  That window is as long as the landing gates run. The page shows them on
  the next draw after the event.
- An execution killed during its landing check never journals
  `landing_gates`, so its logs stay hidden until a later execution of the
  attempt journals landing results of its own.
- A stale attempt whose newer, unseen execution did run a landing check and
  saved a non-reverted record also has those logs hidden. The record cannot
  vouch for them, and the next draw rereads both.
- Only `landing-gates/` is filtered. A rerun's lane gates overwrite logs of
  the same name, but a lane gate an earlier execution ran and the rerun did
  not would still be listed. That case was not raised and is left as it is.

## Alternatives considered
- **Clear the attempt directory when an execution starts:** that is a runner
  change outside this task's scope, and it deletes evidence of the
  interrupted execution that later reads may want.
- **Compare file modification times with event times:** the run listing
  does not carry them, and clocks of the journal writer and the filesystem
  need not agree.
- **Hide landing logs only when the latest execution has ended:** the
  P1.6:1 regression already expects no `landing-gates/` entry while a
  resumed execution is running, and leftover logs would come back in that
  window.
