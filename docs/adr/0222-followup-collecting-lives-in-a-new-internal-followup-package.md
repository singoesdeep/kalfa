# 0222. The follow-up merging and collecting logic lives in a new `internal/followup` package

- **Status:** accepted
- **Task:** T4
- **Reversal cost:** moderate

## Context
`src/followup/ledger.ts` is half schema and file I/O, half merge logic, and
ADR 0198 already put the schema half (`LedgerEntry`, `Ledger`, `ReadLedger`,
`WriteLedger`, ...) in `internal/plan`, so that `internal/state`'s chain
residual could hold ledger entries. The other half — `mergeIntoLedger`,
`roundFor`, `reopenedEntry` — and the collecting half of
`src/followup/followup.ts` need `internal/adr` (`CitesAdr`,
`ApplyAdrRenumbering`) and `internal/config` (`FindConfigPath`,
`LoadConfig`, `SeverityRank`). The ground rules say one Go package per
`src/<dir>`, which names `followup`, but ADR 0198 could be read as putting
all ledger code in `internal/plan`.

## Decision
Create `internal/followup` for everything in `src/followup/` except what ADR
0198 placed in `internal/plan`. `internal/followup/ledger.go` holds
`MergeIntoLedger`, `RoundFor`, `ReopenLineWindow` and `ReopenedEntry`;
`internal/followup/collect.go` holds the collecting half of `followup.ts`.
Both use `plan.Ledger`, `plan.LedgerEntry` and the rest from `internal/plan`
and redefine none of them. The later port of `buildFollowupPlan`,
`renderFindingsDoc`, the trend and `followup()` goes in the same package.

## Consequences
- `internal/plan` stays free of `internal/adr` and `internal/config`
  imports, so nothing that imports `plan` (state, planning, runner) picks up
  a cycle risk.
- `src/followup/ledger.ts` is split across two Go packages; a reader looking
  for `mergeIntoLedger` next to `readLedger` has to follow this record.
- `internal/followup` may import `plan`, `adr`, `config` and `state`; none
  of those may import `followup`.

## Alternatives considered
- Put the merge logic in `internal/plan` (next to `ReadLedger`): rejected,
  it would make `plan` import `adr` and `config`.
- Move the ledger types out of `internal/plan` into `internal/followup`:
  rejected, it contradicts ADR 0198 and `internal/state` already depends on
  `plan.LedgerEntry`.
