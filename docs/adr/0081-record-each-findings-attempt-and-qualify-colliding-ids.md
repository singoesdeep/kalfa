# 0081. Record each finding's attempt in the ledger and qualify ids that another attempt already holds

- **Status:** accepted
- **Task:** C2.3
- **Reversal cost:** moderate

## Context
ADR 0008 keys a ledger entry by its position in the task's latest reviewed
attempt (`<runId>:<task>:<n>`), and ADR 0056 qualifies earlier blockers of a
task landed over review as `<runId>:<task>:a<attempt>:<n>`. The latest attempt
is only final once the run is. When `kalfa followup` (or autopilot, which
merges through `mergeRunFindings`) runs after attempt 1 and again after the
task lands on attempt 3, attempt 1's finding already owns `<runId>:<task>:1`.
The append-only merge (`mergeIntoLedger` in `src/followup/ledger.ts`) then
skipped attempt 3's first finding and added attempt 1's finding a second time
as `a1:1` (finding 20261205-232222:A6:2). The ledger had no way to tell which
attempt an existing entry came from.

## Decision
- `LedgerEntrySchema` gets an optional `attempt` (positive integer), placed
  after `task`. `readRunFindings` sets it on every finding it collects.
- `mergeRunFindings` reconciles ids before the append-only merge
  (`reconcileIds` in `src/followup/followup.ts`). For each existing entry of
  the run, its attempt is its `attempt` field, else the `a<k>` segment of its
  id; its position is the trailing `:<n>`. Then, for each collected finding:
  1. If an entry of the same task already holds that attempt and position,
     the finding takes that entry's id, so the merge skips it.
  2. Otherwise, if its id is held by an entry whose known attempt differs,
     the finding is qualified as `<runId>:<task>:a<attempt>:<n>`.
  3. Otherwise the id is unchanged.
- Existing entries are never rewritten. Their ids, status, `test` and `adr`
  stay as the builder left them. This extends ADR 0008 and ADR 0056; neither
  is superseded, and the id formats they define are unchanged.

## Consequences
- A final attempt's findings are never shadowed by an earlier follow-up, and
  re-running `followup` stays byte-identical.
- An id with no `a<k>` segment no longer always means "latest attempt". After
  an early follow-up, the latest attempt's findings can carry an `a<k>`
  segment. Readers that need the attempt should use the `attempt` field.
- Entries written before this record have no `attempt`. An unqualified one is
  assumed to be the same finding as the collected one, which is the old
  behaviour, so the bug can still hit ledgers that were already affected.
- An entry first recorded before its task landed over review is not later
  marked `landedOverReview`, because existing entries are never touched.
- Every new ledger entry is one field larger.

## Alternatives considered
- Always qualifying ids by attempt would change the documented id of every
  latest-attempt finding and duplicate entries in existing ledgers.
- Renaming the existing entry to its qualified id would preserve its
  disposition, but it rewrites an entry that builders and commits may
  reference by id, breaking the append-only rule.
- Matching existing entries by message text fails when ADR renumbering at
  landing, or a hand edit, rewrites the text.
