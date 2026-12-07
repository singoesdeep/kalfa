# 0117. Reread the journal before showing an open execution from its record, and keep its journal results when no new execution of the attempt started

- **Status:** superseded by 0119
- **Task:** F5.3
- **Reversal cost:** trivial

## Context
This supersedes ADR 0114. Two review findings show where 0114 went wrong.

1. 20261207-082935:F4.3:1. An execution saves its record and is interrupted
   before it journals its end. ADR 0103 and ADR 0111 then leave that record
   uncounted. A resume reruns the attempt and journals different gate
   results. It has not saved its own record yet. The run then holds one
   record against zero ended executions, and the record contradicts the
   open execution's results. 0114 treated that as proof the record was
   newer. It marked the attempt stale and showed the older record's gates
   in place of the running execution's.
2. 20261207-082935:F4.3:2. The first journal read shows an execution that
   stopped after its landing gates passed and before it saved a record. A
   rerun then saves a Passed record with the same lane results and runs no
   landing check, all before the run read. A non-reverted record carries no
   landing results, so `contradicts` found nothing. History cached the pair
   and showed landing checks the rerun never ran.

By content alone, an older record, the open execution's own record and a
newer record can look identical. What separates them is order. An
execution journals its `task_worktree` or `attempt_start` before it saves a
record. Every record in the run read was saved before that read. A journal
read taken after the run read therefore shows the start of every execution
whose record the run holds.

## Decision
In `src/panel/ui/js/views/history.js`:

- `contradicts` becomes `suspect`. It keeps 0114's two tests and adds a
  third. The open execution journalled any `landing-gates` results, and the
  record is not `landing: 'reverted'`.
- `newerRecords` puts an attempt in `unsettled` when its latest execution is
  open, the run holds more records than `ended`, and its latest record is
  `suspect`. The attempt is no longer marked stale on that alone.
- The `loadSnapshot` loop now runs while either `settled` or `unsettled` is
  non-empty. Each round rereads the journal and takes one of these paths:
  - The reread fails, or `SNAPSHOT_ROUNDS` runs out: every attempt still
    disagreeing is `stale` and is shown from its record alone, as in 0114.
  - The reread is the same journal (`sameJournal`): the pair is accepted, as
    0110 did for `settled`.
  - No attempt is `settled`, and no `unsettled` attempt shows a new start:
    the pair already read is accepted, and the open executions' journal
    results stay shown. A start counts if `attemptSettlement(...).starts`,
    the number of that attempt's `task_worktree` and `attempt_start` events,
    differs between the two reads. Events of other tasks do not count, so a
    live run with other work in progress still settles here.
  - Otherwise: the newer journal is adopted, the run is read again, and the
    loop repeats.
- `stale` is empty whenever the loop accepted the pair or found no
  disagreement. Only an accepted snapshot with no `stale` attempt is cached,
  as before.

`attemptSettlement` in `src/panel/ui/js/lib/artifacts.js` returns the new
`starts` count beside `executed`, `settled` and `ended`.

## Consequences
- The common case and the F1.7:2 window still take two requests. That
  window has no journalled landing results and no contradiction.
- A suspect open execution costs one more journal read. That includes an
  execution in its save-then-journal window after a landing rerun, since
  its own Passed record carries no landing results. 0114 rejected a reread
  in that window, but only for every open execution. Here it happens only
  after a landing rerun or on a contradiction.
- A resumed execution keeps its journalled results while it runs, even
  next to an older record's outcome badge. The badge still comes from the
  latest record, as before.
- Correctness rests on the runner journalling an execution boundary for the
  attempt before it saves that attempt's record. A writer that saves first
  would be read as an older record, and its results would be paired with
  the wrong execution.
- 0114's undetected cases still stand when the reread confirms nothing new.
  For example, a record with no gate results is still not compared.

## Alternatives considered
- **Mark every suspect attempt stale, as 0114 does:** this is finding
  F4.3:1.
- **Mark an open execution with journalled landing results stale when the
  record is not reverted:** this hides the landing results of an execution
  that saved its own Passed record and has not journalled its end yet. That
  is ordinary, so the regression `keeps the landing gates of an execution
  that saved its Passed record and has not journalled its end` covers it.
- **Accept only when `sameJournal` holds:** on a live run, other tasks'
  events change the journal on every read. The loop would run out of rounds
  and mark the attempt stale, which is F4.3:1 again.
- **An execution id on records and events:** this changes the state schema,
  which ADR 0069, ADR 0095, ADR 0110 and ADR 0114 rejected.
