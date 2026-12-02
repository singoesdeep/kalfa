# 0013. Reopened findings are tagged once, in the ledger, and planned in a last "Challenges to earlier decisions" task

- **Status:** accepted
- **Task:** K5
- **Reversal cost:** moderate

## Context
SPEC W5: a new finding whose file matches a ledger entry marked `rejected`, with its line
within 15 of it or its text citing that entry's ADR number, is tagged `reopens: <id>`,
and reopened findings go into a separate final task that re-examines each and either
reverses the decision with a superseding ADR or keeps it. Open: where the tag lives, when
it is computed, what counts as citing an ADR, which entry wins when several match, and
what the builder records in the ledger afterwards. The acceptance criterion's wording
("near a rejected entry, or citing its ADR") is looser than the spec; the spec is
followed: the file must match in both cases.

## Decision
- **Tag.** An optional `reopens` field on `LedgerEntrySchema`, set only on entries
  `mergeIntoLedger` adds; existing entries are never retagged (ADR 0008), so a re-run is
  byte-identical.
- **Match** (`reopenedEntry` in `src/followup/ledger.ts`), against the ledger before the
  merge: the same `file` string (findings are normalised to forward slashes when read; the
  ledger entry is compared as stored), `status: "rejected"`, and either both lines present and
  at most 15 apart, or the finding's message or suggestion citing the entry's `adr`. A
  citation is what `applyAdrRenumbering` already treats as one (`ADR 0007`, `ADR-0007`,
  `adr/0007-…`, a link to `0007-….md`; exported as `citesAdr` in `src/adr/adr.ts`), never
  a bare number. The entry's `adr` is read as its digits padded to four. The first
  qualifying entry in ledger order wins.
- **Plan.** Open findings with `reopens` are left out of the area tasks and go into one
  task titled `Challenges to earlier decisions`, after every area task (including
  `(no file)`), with id `F<round>.<n+1>`. Its `files` and `deps` follow ADR 0009. Its
  details list each finding with the id it reopens and that entry's ADR, and say: to
  reverse, write a superseding ADR naming the old record, set the old record's Status to
  `superseded by NNNN`, fix with a regression test, and set the finding `fixed` with
  `test` and `adr` (the new record); to keep, set it `rejected` with `adr` naming the
  record that stands.

## Consequences
- A decision rejected after a finding was first recorded does not reopen it; only later
  findings are compared.
- Line proximity is mechanical: an unrelated finding near a rejected one is challenged
  too, which costs a builder a re-examination, not a wrong change.
- Hand-written `adr` values like `ADR 7` still match; anything without digits does not.

## Alternatives considered
- **Computing reopens at plan time instead of storing it.** The tag would change as
  builders edit statuses, and the ledger would not show why a task exists. Rejected.
- **Matching a bare four-digit number.** Years, ports and line numbers would match.
  Rejected.
- **Tagging every matching entry.** The spec says `reopens: <id>`, one id. Rejected.
