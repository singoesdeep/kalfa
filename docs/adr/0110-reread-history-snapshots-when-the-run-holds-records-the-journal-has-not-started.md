# 0110. Reread History's journal and run while the run holds more records for a settled attempt than the journal shows ended executions of it

- **Status:** superseded by 0114
- **Task:** F3.5
- **Reversal cost:** trivial

## Context
ADR 0104 made History read the journal first and the run second, so that
every settlement the journal shows has its record in the run. Finding
20261207-055613:F2.7:1 shows the other half of the race. The first read can
capture a settled execution of an attempt. A rerun of the same attempt
number can then start, save its record and finish before the run is read.
History then joined the new record (Passed) with the old execution's
journalled landing failure. 0104 rejected "retry until the two reads agree"
because no field ties a record to a journal event. The two responses can
still be compared by count, though. `RunStore.addAttempt` appends, and
does not replace, so a rerun of an attempt number adds a second record. The
runner saves an execution's record before it journals the event that ends
the execution (ADR 0095, ADR 0103). So the run holds at least one record for
every execution the journal shows ended.

## Decision
This supersedes ADR 0104. Its order (journal, then run) and its caching of
the pair as one snapshot stay. `attemptSettlement(events, taskId, attempt)`
in `src/panel/ui/js/lib/artifacts.js` uses the same walker as
`attemptGateResults`, so it applies the same rules (0095, 0103, 0111). It
returns `executed`, `settled` (the latest execution ended) and `ended` (how
many executions the journal shows ending). `loadSnapshot` in
`src/panel/ui/js/views/history.js` runs `newerRecords(run, events)` on each
pair. For every `(task, attempt)` with records, it asks whether the journal
shows the latest execution settled while the run holds more records than
`ended`. If so, the extra record is from an execution that started after the
journal read, and History reads the journal again:
- If the reread journal is unchanged (same length and same last event), the
  pair is kept as read.
- Otherwise the new journal replaces the old one, the run is read again, and
  the check repeats, at most `SNAPSHOT_ROUNDS` (3) times.

A pair that still disagrees after the last round is shown but not cached, as
an unreadable journal already is. The same happens when the reread journal
fails. An attempt whose latest execution the journal shows still running, or
does not show at all, is not compared. Its record is not applied in the
first case and is the only source in the second.

## Consequences
In the common case History still makes exactly two requests. It makes more
only when a rerun lands between them. A disagreement the journal does not
explain, such as an interrupted execution that saved its record but never
journalled an end, costs one extra journal read. The pair is then shown
and cached as read. On a run that keeps restarting attempts, the view can
show a disagreeing pair for one draw, uncached. The check relies on two
runner rules: it saves a record before it journals the end, and records are
only appended. A runner that rewrites or prunes records breaks the count.
The check also relies on the settlement rules in `walkAttempt`, which it
shares with `attemptGateResults` rather than copying.

## Alternatives considered
- **Compare records with `attempt_start` counts:** an execution killed
  before it saved its record leaves one start without a record, and a
  rerun's record fits into that gap unnoticed. Counting ended executions has
  no such gap.
- **Recheck the journal after every run read, and retry whenever it
  advanced:** this costs a third request on every draw. On a live run, where
  the journal advances every few seconds, it would retry almost always. It
  would also have changed the exact request count the F1.7:2 regression
  asserts.
- **An execution identifier on records and events:** this changes the state
  schema and the writer. It was rejected for the reasons ADR 0069 and ADR
  0095 give.
- **A combined server endpoint:** this needs the same ordering on the
  server. ADR 0104 rejected it for that reason.
