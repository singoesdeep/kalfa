# 0113. Consult the earlier collector's path reading only when no finding at the position matches the canonical path

- **Status:** accepted
- **Task:** F4.2
- **Reversal cost:** trivial

## Context
ADR 0108 lets a ledger entry with no recorded attempt match a collected
finding when the entry's `file` equals the pre-F2.5 reading of the
finding's stored path (`RunFindings.legacyFiles`). `sameFinding` in
`src/followup/followup.ts` treated that reading and a canonical path match
the same way. Suppose an earlier attempt reported `/src/panel/a.ts`, and
the final attempt reported `.//src/panel/a.ts` at the same position with
the same severity, line and message. Then both attempts read as an entry
that records `/src/panel/a.ts`. `legacyAttempt` saw two attempts and
returned none, so the final finding inherited the entry's id and fixed
status and was skipped, while the earlier finding was re-added as open
(finding 20261207-072609:F3.3:1). ADR 0108 did not say how to rank the two
kinds of match.

## Decision
- `sameFinding` takes a `legacyPath` flag. The legacy file comparison
  applies only when the flag is set.
- `reconcileIds` decides whether an entry reads as a finding with
  `readsAs`. A canonical path match always counts. A match through the legacy
  reading counts only when no collected finding at the entry's task and
  position matches the entry on its canonical path.
- `legacyAttempt` and the final check for a legacy owner (when no single
  attempt claims it) both use `readsAs`.

## Consequences
- An entry that a finding matches by its literal path stays with that
  finding. A finding that matches only through the legacy reading gets its
  own attempt-qualified id and is planned as open.
- The ADR 0108 case still works when no other finding at that position
  matches canonically, and `planFiles` still corrects the plan path there.
- Suppose the only canonical match is a finding in the wrong attempt, for
  example a reviewer really did write `/src/panel/a.ts` in a later
  attempt. Then the legacy reading of the attempt that the entry actually
  came from is ignored. The literal spelling wins, which can attribute
  the entry to the later attempt.

## Alternatives considered
- Keep the two kinds of match equal and break ties by attempt order. Nothing
  in a legacy entry records which attempt it came from, so any order is a
  guess, and the guess that the later attempt is the match is exactly what
  hid the blocker here.
- Drop the legacy fallback for entries without an attempt. That would undo
  ADR 0108 for the case it was written for and duplicate those entries.
