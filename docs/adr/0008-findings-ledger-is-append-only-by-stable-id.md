# 0008. The findings ledger is append-only by stable id, and handled findings name their evidence in `test` or `adr`

- **Status:** accepted
- **Task:** K4
- **Reversal cost:** moderate

## Context
W4 asks for a committed ledger, `kalfa.findings.json`, whose entries carry a stable id
(`<runId>:<task>:<n>`), `round`, `runId`, `task`, `severity`, `file`, `line`, `message`
and `status: "open"`, and says re-running `followup` is idempotent. It leaves open the
file's top-level shape, what a re-run does to an entry a builder already marked `fixed`
or `rejected`, where the test or ADR a builder must name is recorded, what `<n>` counts,
whether findings git refuted are carried, and how `round` is computed before W5 lands.
This ports the decision of the abandoned K4 attempt (run `20261201-223849`).

## Decision
- **Shape.** `{ "version": 1, "findings": [ ... ] }`, pretty-printed with a trailing
  newline, no timestamps. Schema: `LedgerSchema` in `src/followup/ledger.ts`, passthrough
  at every level so hand-added fields survive a rewrite.
- **Merging.** `mergeIntoLedger` only appends ids it has not seen, in run, task and
  finding order, and never changes an existing entry. That alone makes a re-run write
  byte-identical output.
- **Evidence.** A `fixed` entry carries `"test"` (file and test name); a `rejected`
  entry carries `"adr"`, the four-digit number. The generated plan's wording names these
  fields.
- **Numbering.** `<n>` is the 1-based position in the stored `review.findings.json`
  `findings` array, refuted findings included, so ids never shift.
- **Refuted findings** (`check.status: "unsupported"`) are not carried.
- **Which attempt.** The highest-numbered attempt directory (numeric order) that has a
  `review.findings.json`.
- **ADR renumbering.** The map is the union of `adrs_renumbered` journal events for that
  run, task and an attempt at or after the reviewed one, and `adrsRenumbered` in those
  attempts' `decision.json`, deduplicated, applied with `applyAdrRenumbering` (W3) to
  `message` and `suggestion`.
- **Round.** A run already in the ledger keeps its round; otherwise one past the highest
  round of its parent's entries (parent = `parentRunId` in state, else in the plan the
  run executed); otherwise 1. Isolated in `roundFor` for W5.

## Consequences
- A finding's text is frozen at first sight; to regenerate an entry, delete it by hand.
- The ledger grows without bound; nothing prunes handled entries.
- A parent run with no findings leaves no entries, so its follow-up starts at round 1.
- Unrecognised severities are recorded as `major`.

## Alternatives considered
- **Re-deriving every entry on each run, keeping only `status`.** Would overwrite a
  builder's hand edits. Rejected.
- **JSON Lines.** Friendlier diffs, but no version or top-level metadata. Rejected.
- **One `evidence` field for both outcomes.** W5 needs the ADR number on its own. Rejected.
