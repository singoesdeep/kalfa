# 0119. Reconcile each attempt on its own in History's snapshot loop, so an attempt that never agrees does not make a confirmed open execution stale

- **Status:** accepted
- **Task:** F6.2
- **Reversal cost:** trivial

## Context
This supersedes ADR 0117. Everything 0117 decided stands except how the
`loadSnapshot` loop in `src/panel/ui/js/views/history.js` ends.

Review finding 20261207-091207:F5.3:1. Under 0117 the loop accepted a pair
early only when `left.settled.length === 0` and no `unsettled` attempt
showed a new start. One attempt elsewhere in the run that stays `settled`
(two saved records against one journalled end, for example an execution
that saved its record and was interrupted before its end, then a rerun that
ended) blocks that path for every attempt. On a live run, other tasks'
events change the journal between every two reads, so `sameJournal` never
holds either. The rounds ran out, `resolved` became false, and every
disagreeing attempt was marked `stale`, including a resumed execution the
rereads had confirmed open. History then showed the older record's failed
gates in place of the resumed execution's passing ones, which is the
F4.3:1 symptom 0117 fixed for the single-attempt case.

## Decision
`loadSnapshot` keeps one journal and one run read for the whole view, and
decides staleness per attempt:

- Each round computes `newerRecords(run, events)`. If both lists are empty,
  the pair is accepted with no stale attempt.
- Otherwise the journal is read again, on every round, the last one
  included. The last round now takes one more journal read than under 0117.
  - The reread fails: every `settled` and `unsettled` attempt is stale.
  - `sameJournal`: the pair is accepted with no stale attempt, as before.
  - `open` is the `unsettled` attempts whose `attemptSettlement(...).starts`
    differs between the two reads. If `settled` and `open` are both empty,
    the pair is accepted with no stale attempt, as before.
  - On the last round (`round === SNAPSHOT_ROUNDS`): the pair is kept, and
    only `settled` and `open` attempts are stale. An `unsettled` attempt with
    no new start between this pair's journal read and the reread keeps its
    journal results, by 0117's ordering argument.
  - Otherwise the reread is adopted, the run is read again, and the loop
    repeats.
- The snapshot is cached only when no attempt is stale and the journal was
  read, as before.

## Consequences
- A confirmed open execution keeps its journal results however other
  attempts in the run turn out, so one stuck attempt no longer changes
  another attempt's page.
- The confirmation always refers to the pair that is returned: it is taken
  from the last reread against that pair's journal, never carried over from
  an earlier pair.
- A run that never agrees costs one more journal read than before:
  `SNAPSHOT_ROUNDS + 1` rereads instead of `SNAPSHOT_ROUNDS`.
- A pair with any stale attempt is still not cached, so the next draw reads
  both again even for the attempts that were confirmed.

## Alternatives considered
- **Separate events per attempt** (keep the journal each attempt was
  confirmed against): the view, the setup results and every helper take one
  event list. Giving each attempt its own would change their interface for
  no case the single last pair does not cover.
- **Carry a confirmation over to the next pair:** the next run read can hold
  a record from an execution that started after the confirming reread, so
  the confirmation does not hold for the new pair.
- **Stop rereading once only `settled` attempts are left, with the stale
  ones marked:** a `settled` attempt can still resolve on a later round,
  which is the point of 0110's rereads.
