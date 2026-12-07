# 0082. Read the named run's archive when the current state cannot be read

- **Status:** accepted
- **Task:** C2.3
- **Reversal cost:** trivial

## Context
`readRunFindings` called `readRunRecord`, which throws on a malformed
`.kalfa/state.json` or one with an unsupported schema version. It did this
before it checked the requested run's archived copy,
`.kalfa/runs/<id>/state.json` (ADR 0014). So `kalfa followup --run-id <old>`
failed because of an unrelated current state, even when the archive and every
review artifact were intact (finding 20261205-232222:A6:3). The state record
supplies the `landedOverReview` data ADR 0056 needs, so losing it silently is
not an option either.

## Decision
`readRunFindings` catches the current state's error.
- If the current state can be read and is the requested run, it wins, as
  before.
- Otherwise the run's archive is read with `readAncestorState`.
- If neither yields a record and the current state failed to read, the
  current state's error is thrown, because followup cannot then tell whether
  the run landed tasks over review. A readable current state for another run
  with no archive still yields no record, as before.

## Consequences
An archived run can be followed up whatever state the current run left behind.
When the requested run *is* the current run and its state is corrupt, an
older archive of the same run (left by an earlier switch away from it) is
used instead of failing. That archive may be less complete than the corrupt
file was.

## Alternatives considered
- Swallowing the error and continuing with no record would silently drop
  earlier-attempt blockers. ADR 0010 rejects guessing when evidence is lost.
- Reading the archive first, before the current state, would prefer a stale
  copy over a valid current record of the same run.
