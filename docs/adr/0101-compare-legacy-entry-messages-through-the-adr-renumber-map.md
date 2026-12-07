# 0101. Compare a legacy entry's message with the collected finding's exactly or through the attempt's ADR renumber map

- **Status:** accepted
- **Task:** F2.5
- **Reversal cost:** trivial

## Context
ADR 0091 decides when a ledger entry with no attempt, written before ADR 0081,
reads as a collected finding. It compares messages with every run of four
digits masked, so ADR renumbering at landing cannot cause a mismatch. Its
Consequences accepted that ports and years are ignored too. Finding
20261206-153903:F1.5:1 shows the cost. Take a fixed legacy entry that says
`Port 8080 bypasses validation`, and a final attempt that reports
`Port 9090 bypasses validation` at the same file, line and severity. The two
read as one finding. The final blocker takes the fixed entry's id, and the
append-only merge skips it. `readRunFindings` already knows the exact
renumbering each attempt's text went through (`renumberMapFor`), so the mask
is wider than it needs to be.

## Decision
This amends ADR 0091. It replaces the Decision sentence "In the message
comparison, every run of four digits is masked..." and the Consequences
bullet about four-digit numbers other than ADR numbers. The rest of 0091
stands.
- `RunFindings` carries an optional `renumbered` field. For each task and
  then attempt, it holds the renumber map applied to that attempt's text
  when the map is non-empty. It lives on the collection, not on each
  finding, so it never reaches `kalfa.findings.json`.
- `sameFinding` in `src/followup/followup.ts` treats two messages as the
  same when they are equal. They also match when `applyAdrRenumbering`,
  given the collected finding's (task, attempt) map, turns the entry's
  message into the finding's. Nothing is masked. When the field or the map
  is absent, the messages must be exactly equal.
- Exact equality is tried first. An entry recorded after the renumbering
  already reads as the finding, and applying the map again could move a
  chained number (0007 -> 0008, 0008 -> 0009) a second time.

## Consequences
- A final-attempt blocker that differs from a legacy entry only by a port, a
  year or any number that is not a renumbered ADR reference gets its own
  open entry, under its qualified `a<k>` id.
- A legacy entry written after only some of the run's renumberings, with
  its text rewritten through a partial map, may match neither form. ADR
  0091's mismatch rule then applies, and the collected finding is added next
  to it. A builder may have to mark an already-handled finding again. That
  is the cost of never dropping one.
- A hand edit to a legacy entry's message, beyond what renumbering
  explains, also gives a mismatch. This was already true for every
  character except four-digit runs.
- Whatever builds a `RunFindings` by hand, such as a test or another caller,
  gets exact message matching unless it supplies `renumbered`.

## Alternatives considered
- Mask only the numbers inside ADR reference syntax (`ADR 0007`,
  `adr/0007-x`, links). This is robust to partial renumbering, but two
  findings that cite different ADRs would read as one. It also needs the
  reference pattern exported from `src/adr/adr.ts`.
- Keep the four-digit mask. This is the defect being fixed.
- Store the raw, unrewritten summary on each collected finding and compare
  against it too. That puts a field on findings that flows into ledger
  entries, which is a change to the persisted format.
