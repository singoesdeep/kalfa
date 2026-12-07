# 0114. Show an attempt History cannot reconcile from its record alone, and detect a newer record on an open execution by its gate results

- **Status:** superseded by 0117
- **Task:** F4.3
- **Reversal cost:** trivial

## Context
ADR 0110 rereads History's journal and run when an attempt's latest
execution is settled but the run holds more records for it than the journal
shows ended executions. Two review findings show what it missed.

1. 20261207-072609:F3.5:1. The first journal read can show the latest
   execution still open. For example, the runner stopped after journalling
   failed gates, or failed landing gates, and before saving a record. A
   resume then reruns the attempt and saves a Passed record before the run
   read. 0110 skipped open executions, so History showed the Passed outcome
   next to the stopped execution's failed gates.

   The finding suggests rereading the journal whenever an open execution
   has more records than ended executions. That would contradict the
   request count the F1.7:2 regression asserts (`reads === 2`). In that test
   the open execution has saved its own record and has not yet journalled
   its end. The runner opens that window at the end of every attempt. By
   count alone, that case looks the same as the finding's case, and so does
   an execution interrupted after it saved its record (ADR 0103).
2. 20261207-072609:F3.5:2. When the reread failed or `SNAPSHOT_ROUNDS` ran
   out, 0110 only skipped caching. The pair it had found inconsistent was
   still drawn as it was.

## Decision
This supersedes ADR 0110. It carries forward 0110's read order, its reread
loop and round limit, and its rule that an unchanged reread journal is
accepted. It reverses two of 0110's statements: a pair that still disagrees
is no longer shown as read, and an open execution is now compared.

`newerRecords(run, events)` in `src/panel/ui/js/views/history.js` now
returns the disagreeing attempts as keys (`attemptKey(taskId, attempt)`) in
two lists:
- `settled`: the 0110 case. The latest execution ended, and the run holds
  more records than `ended`. This list drives the reread loop.
- `unsettled`: the latest execution is open, the run holds more records
  than `ended`, and the attempt's latest record (the one the run API shows)
  contradicts the open execution's journalled results. Those results come
  from `attemptGateResults(events, taskId, attempt)` with no record. The
  record contradicts them in either of two cases (`contradicts`):
  - Both have results for the record's gate group (`landing-gates` when the
    record has `landing: 'reverted'`, otherwise `gates`), and the two lists
    differ in name, `ok` or exit code. The runner saves a record with the
    results it journalled.
  - The execution journalled a landing gate with `ok: false`, and the record
    is not `landing: 'reverted'`. After a failed or interrupted landing
    gate, `src/runner/runner.ts` saves only the revert record. A skipped gate
    only follows a halt (`runGates` in `src/gates/gates.ts`).

  Either way the record is from a later execution. History does not reread
  for this case.

After the loop, `loadSnapshot` returns `{ run, events, stale }`. `stale`
holds every `unsettled` key, and every `settled` key the loop left
unresolved because the reread failed or the rounds ran out. It does not
hold a key the loop accepted because the journal was unchanged. A snapshot
with any `stale` key is not cached. `drawAttempt` passes no journal events
to `attemptGateResults` for a stale attempt. That attempt is then shown from
its record alone, the way an unreadable journal already shows every
attempt.

## Consequences
History still makes two requests in the common case and in the F1.7:2
window. A stale attempt shows no journal results, including its task setup
results, until a later draw reads a pair that agrees. Some cases still go
undetected:
- A record with no gate results, such as `agent_failed`, contradicts
  nothing. A rerun that failed in its builder after the journal read still
  shows the open execution's journalled gates beside the rerun's outcome.
- Two executions with the same gate results go unnoticed. The gates shown
  are the same either way.
- An interrupted landing's revert record with no results falls back to
  empty gates, which compare as nothing.

The check relies on two runner rules: it journals exactly the results it
records, and it never saves a non-reverted record after a failed landing
gate. A writer that breaks either rule would mark its own attempts stale on
every draw.

## Alternatives considered
- **Reread the journal for every open execution with an extra record (the
  finding's suggestion):** this adds a request to the F1.7:2 window, whose
  regression asserts exactly two. It also rereads during every attempt's
  save-then-journal window on a live run.
- **Treat every open execution with an extra record as stale:** this hides
  the journal results of an execution interrupted after saving its record.
  The existing malformed-result regression (R5 attempt 6) asserts that those
  results stay shown.
- **Draw the inconsistent pair uncached (as ADR 0110 does):** this is the
  bug in F3.5:2.
- **An execution id on records and events:** this changes the state schema,
  which ADR 0069, ADR 0095 and ADR 0110 rejected.
