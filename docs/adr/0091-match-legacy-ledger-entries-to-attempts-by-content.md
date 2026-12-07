# 0091. Match ledger entries without an attempt to the collected finding they read as

- **Status:** accepted
- **Task:** F1.5
- **Reversal cost:** moderate

## Context
ADR 0081 added `attempt` to ledger entries and reconciles collected ids
against it. It kept one older rule: an entry with neither `attempt` nor an
`a<k>` id segment "is taken to be the same finding" as the collected finding
that has its id. Those entries were written by follow-ups that ran before 0081.
Suppose such a follow-up ran after attempt 1, and the task then landed over
review on attempt 3. The legacy `<run>:<task>:1` holds attempt 1's blocker.
`reconcileIds` (`src/followup/followup.ts`) gave attempt 3's first finding
that id, so the append-only merge skipped it. It also added attempt 1's
blocker again as `a1:1` (finding 20261206-001551:C2.3:1). The ledger has no
other record of which attempt such an entry came from. The review artifacts
that `readRunFindings` reads do. ADR 0081 rejected matching by message text
because ADR renumbering or a hand edit can change it.

## Decision
This amends ADR 0081's rule for legacy entries. The rest of 0081 stands.
- Two findings read as the same when their severity, normalized file, line
  and message match. In the message comparison, every run of four digits is
  masked, so ADR renumbering at landing cannot cause a mismatch.
- A legacy entry of the run (no `attempt`, no `a<k>` segment) gets the
  attempt of the collected findings at its task and position that it reads
  as. This applies only when they all come from a single attempt. That slot
  then keeps the entry's id, as an entry with a recorded attempt does.
- When a collected finding's id is held by a legacy entry that no single
  attempt claims, the finding keeps the id only if the entry reads as it.
  Otherwise the finding is qualified as `<run>:<task>:a<attempt>:<n>` and
  added.
- Existing entries are still never rewritten. Their id, status, `test` and
  `adr` stay as they are, and no `attempt` is added to them.

## Consequences
- A final attempt's blocker is no longer lost to a legacy entry, and the
  earlier attempt's finding is not added a second time.
- Any mismatch, including a hand-edited message, severity, file or line,
  produces a new entry next to the old one. It never skips the collected
  finding. A builder may therefore see a finding that was already handled,
  under a new `a<k>` id, and has to mark it again. This is the price of
  never silently dropping one.
- Four-digit numbers other than ADR numbers (years, ports) are also ignored
  when comparing messages. Two findings that differ only in such a number at
  the same task and position are treated as the same.
- If two attempts raised identical findings at the same position, the legacy
  entry stays the unqualified one and the other attempt's finding is added
  with its qualified id.

## Alternatives considered
- Keeping 0081's rule leaves already-affected ledgers losing blockers.
- Writing `attempt` into legacy entries, or renaming them, rewrites entries
  that builders and commits reference, which breaks the append-only rule.
- Exact text matching without masking fails on ADR renumbering, the most
  common reason the text changes between an early follow-up and landing.
- Always qualifying collected findings whenever a legacy entry holds their
  id would duplicate every legacy entry on the next re-run.
