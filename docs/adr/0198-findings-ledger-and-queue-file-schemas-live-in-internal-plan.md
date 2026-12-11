# 0198. The findings ledger and queue file schemas live in `internal/plan`, and G4's `internal/followup` and `internal/queue` import them from there

- **Status:** accepted, in part superseded by 0200
- **Task:** T8
- **Reversal cost:** moderate

## Context
In the TypeScript, the findings ledger schema and its file IO are in
`src/followup/ledger.ts`, next to the follow-up logic (`mergeIntoLedger`,
`roundFor`, `reopenedEntry`). The queue schema and file IO are in
`src/queue/schema.ts` and `src/queue/file.ts`, next to the queue lock. GOPORT.md
G1 places both file formats in `internal/plan`, ahead of the G4 packages that use
them. That splits each TypeScript module in two. It also puts a constraint on
`internal/plan`: `internal/config` imports it, and `internal/state` will, so it
must not import either of them back.

## Decision
- `internal/plan/ledger.go` holds `LedgerFile`, `FindingStatus`, `LedgerEntry`,
  `Ledger`, `LedgerError`, `LedgerPath`, `ReadLedger`, `RenderLedger` and
  `WriteLedger`. `internal/plan/queue.go` holds `QueueFile`, `GoalStatus`,
  `IsRepoRelativePath`, `Goal`, `Queue`, `ParseQueue`, `QueueFileError`,
  `QueuePath`, `ReadQueue`, `WriteQueue` and `NextGoalId`.
- G4's `internal/followup` ports `mergeIntoLedger`, `roundFor` and
  `reopenedEntry`, and imports the ledger types from `internal/plan`. G4's
  `internal/queue` ports `withQueueLock` and the queue commands, and imports the
  queue types from `internal/plan`. Neither package redeclares the schemas.
  - *Superseded by ADR 0200 for the lock only:* `withQueueLock` lives in
    `internal/state` as `WithQueueLock`, not in `internal/queue`. The rest
    of this record stands.
- `internal/plan` imports only `internal/validation`, `internal/jsstr` and the
  standard library.
- `WriteQueue` validates before it writes, as `QueueSchema.parse` does. An
  invalid queue returns a plain error (`refusing to write an invalid queue to
  <path>:` followed by `validation.FormatValidationErrors`) where the TypeScript
  throws a `ZodError`. It is not a `QueueFileError`, because the file was not
  involved.

## Consequences
- Every file format the runner reads or writes at the repository root (plan,
  ledger, queue) has its schema in one package, and the G4 packages depend on
  `plan` rather than on each other.
- Anyone reading the TypeScript module has to look in two Go packages: the
  schema and IO are in `internal/plan`, and the logic that uses them is in
  `internal/followup` or `internal/queue`.
- If a later schema change needs something from `internal/state` or
  `internal/config`, it cannot go in `internal/plan`. The types would have to
  move into a leaf package first.

## Alternatives considered
- **Put each schema with its G4 package now** (`internal/followup/ledger.go`,
  `internal/queue/schema.go`). This mirrors the TypeScript layout, but it
  contradicts GOPORT.md G1 and creates two G4 packages early, holding only half
  of their code.
- **A new `internal/files` package for every root file format.** That would
  mean moving the plan schema out of `internal/plan` as well, which is a
  larger, unrelated change.
