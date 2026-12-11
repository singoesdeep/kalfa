# 0223. `internal/followup` returns errors where the TypeScript throws, validates merged entries through `internal/plan`, and reads zero options as absent

- **Status:** accepted
- **Task:** T4
- **Reversal cost:** trivial

## Context
The task prescribed `DefaultRunID(cwd, stateDir string) (string, bool)`, but
`defaultRunId` lets `readRunRecord` throw on a `state.json` it cannot read,
and `followup()` prints that message and exits 1. The prescribed signature
has nowhere to put the error: dropping it would fall through to the newest
run directory and follow up the wrong run. The task also says "anything the
TS throws becomes an error with the same message". The same applies to
`renumberMapFor` (a journal it cannot read, ADR 0224),
`followupPolicyFor` (an invalid config) and `mergeIntoLedger`, which runs
`LedgerEntrySchema.parse` on each added entry and so throws a `ZodError` on,
for example, an attempt directory named `0` (`attempt` must be at least 1).

`FollowupOptions` has optional numbers (`round`, `maxFollowupRounds`,
`maxFindingsPerTask`) and strings (`runId`, `stateDir`, `stateCwd`).

## Decision
- `DefaultRunID(cwd, stateDir) (string, bool, error)`: `ok` is false when
  there is no run, and the error is `state.ReadRunRecord`'s or the directory
  read's.
- `RenumberMapFor(cwd, runID, taskID, fromAttempt, stateDir)` keeps its
  parameters and returns `([]adr.AdrRenumbering, error)`.
- `PolicyFor` returns `(Policy, error)`; `MaxFollowupRoundsFor` returns
  `(int, error)`. An empty `configPath` is "none named".
- `MergeIntoLedger(ledger, incoming) (LedgerMerge, error)` and
  `MergeRunFindings(ledger, collected, round) (RunFindingsMerge, error)`.
  Each added entry goes through `LedgerEntry.MarshalJSON` and
  `LedgerEntry.UnmarshalJSON`, which is `internal/plan`'s port of
  `LedgerEntrySchema`. When it fails, the error is plan's
  `invalid ledger entry:\n<path>: <message>` lines, not zod's
  `ZodError` JSON message. The input ledger's backing array is never written to,
  and `Added` is `[]`, not nil, when nothing is added.
- `ReopenedEntry` returns `(plan.LedgerEntry, bool)` and reads only `File`,
  `Line`, `Message` and `Suggestion` of the `plan.LedgerEntry` it is given.
- The collected findings are `CollectedFinding` (a ledger entry without a
  round, `Attempt` always set). `RunFindings.Renumbered` is
  `map[task]map[attempt][]adr.AdrRenumbering` and `LegacyFiles` is
  `map[id]path`, each nil when the TypeScript leaves the key out.
- `FollowupOptions` uses the convention of ADRs 0180 and 0215: a zero value
  is the TypeScript's absent option (`RunID ""`, `Round 0`, and so on), and
  an empty `stateDir` anywhere in the package means `.kalfa`.

## Consequences
- Callers (the later `followup()` port, the CLI) must handle the extra
  error returns. `followup()` prints them with `kalfa: ` as the TypeScript
  does.
- A caller cannot pass an explicit empty `RunID` or a `Round` of 0. The
  TypeScript accepts both and then fails or writes an invalid ledger, so
  nothing valid is lost.
- When an entry fails validation, the message is plan's, not zod's
  JSON-encoded issue list. No test pins zod's text, and a user sees it
  only on a corrupted artifact tree.

## Alternatives considered
- Keep `(string, bool)` and treat an unreadable state as "no run": rejected,
  it silently follows up a different run than the TypeScript would refuse.
- Skip validation in `MergeIntoLedger`: rejected, Go would then write a
  ledger that `ReadLedger` refuses on the next run.
- Pointers for the optional options: rejected for consistency with the rest
  of the port.
