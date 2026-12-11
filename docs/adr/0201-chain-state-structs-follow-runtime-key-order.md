# 0201. Chain state structs write keys in the TypeScript's runtime insertion order, keep unknown keys in `Extra`, and refuse values they cannot hold

- **Status:** accepted
- **Task:** T9
- **Reversal cost:** moderate

## Context
`saveChain` writes `JSON.stringify(chain)`. `readChainFile` casts `JSON.parse`'s
result without a schema, so the key order on disk is whatever order the objects
were built in. That is not the order of the `ChainState` and `AutoRound`
interfaces:
- The chain literal in `src/auto/index.ts` puts `baseCommit` before
  `baseBranch`.
- `nextRound` puts `parentRunId` after `worktree`.
- `followupBase`, `followupCommit`, `lastStop` and `endReason` are assigned
  later, so they land last.

A Go struct writes one fixed order, and `readChainFile` validates only the ids,
`startedAt` and `runs`. The task asked for interface order in its field list,
but also for the struct order to match the runtime.

## Decision
- **`AutoRound` field order:** `runId, branch, startPoint, worktree, parentRunId?,
  status, costUsd, done, blocked, protected, raised, fixed, rejected, open,
  openAtThreshold, openIds, followupBase?, followupCommit?`.
- **`ChainState` field order:** `chainId, startedAt, settings,
  maxFindingsPerTask, branchTemplate, baseCommit, baseBranch?, planPath, plan?,
  runs, residual, phase, lastStop?, endReason?`.
- **Nested values:**
  - `settings` is `config.Autopilot` (keys `fix_severity, max_rounds,
    stall_rounds, max_cost_usd`).
  - `plan` is `*plan.Plan`.
  - `open` is `blocker, major, minor`.
  - `blocked` entries are `taskId, reason?, parked?`.
  - `protected` entries are `taskId, paths`.
- **Optional fields:** they are pointers, so a field present with an empty
  string (a `baseBranch` given as `""`) is still written. Nil slices are written
  as `[]`.
- **Unknown keys:** keys of a chain or round that the struct does not know are
  kept in a state `Extra` and written after the known keys, through the same
  `marshalObject` the run record types use (ADR 0188). Unknown keys inside a
  residual entry are kept by `LedgerEntry.Extra` (ADR 0199). Unknown keys
  inside `settings`, `plan`, `open`, `blocked` or `protected` are not kept.
- **Read failures:**
  - A file that is not JSON returns the decoder's error, as `JSON.parse`
    throws.
  - A file that fails `readChainFile`'s checks is `invalid autopilot chain state
    at <path>`.
  - So is a file whose values the structs cannot hold: a mistyped field, or a
    residual entry that `LedgerEntrySchema` rejects.
- **Sorting:** `NewestChainFirst` and `ReadQueues` compare bytes where the
  TypeScript uses `localeCompare`. The values are fixed-shape ISO timestamps and
  run ids that first differ at a digit, where both orders agree.

## Consequences
- A chain in the shape `src/auto/index.ts` builds re-saves byte-identically
  from Go, unknown root and round keys included. `chain_state_test.go` pins
  this with a hand-written golden of that shape; no file written by the
  TypeScript was captured for it.
- Residual entries are written in `LedgerEntrySchema`'s order, through
  `LedgerEntry.MarshalJSON`. This is also the order the TypeScript writes:
  `collectFindings` takes the residual from `mergeRunFindings`, whose entries
  are either read back through `readLedger` (schema-parsed) or added by
  `mergeIntoLedger`, which pushes `LedgerEntrySchema.parse(entry)`
  (`src/followup/ledger.ts`) to get the schema's key order. A residual the
  TypeScript wrote since `mergeIntoLedger` began parsing entries is therefore
  kept in the same key order on a Go save. No TypeScript-written chain was
  captured to confirm this byte for byte.
  - *Corrected in T4:* this bullet first said the TypeScript kept the
    residual in the order `collectFindings` built it (`id, runId, task,
    attempt, ...`) and that Go reordered it on first save. That was wrong;
    review finding 20261208-214933 T9 pointed out the parse in
    `mergeIntoLedger`. Only the description changes; the code is the same.
- A legacy chain without a key the structs always write (such as
  `maxFindingsPerTask` or `residual`) gains it, as a zero value or `[]`, on its
  first Go save.
- A legacy chain whose keys were in another order, for example one where
  `plan` was added after `runs` by the recovery of ADR 0099, is rewritten in
  struct order on its first Go save. The values are the same; only the order
  changes.
- Go is stricter than the TypeScript on read. A chain with a mistyped field
  that the TypeScript would have carried along is refused with the invalid-state
  message.
- Unknown keys nested in `settings`, `plan`, `open`, `blocked` and `protected`
  are dropped on save.

## Alternatives considered
- **Interface order:** it differs from every file the TypeScript has written,
  so re-saves would reorder every chain.
- **Holding the whole chain as an ordered `jsstr.Object`:** this would preserve
  any document exactly, but callers would lose typed fields. G4's autopilot
  engine mutates rounds and the chain field by field.
- **Lenient decoding of mistyped fields to zero values:** a silently changed
  cost or count in the chain's history is worse than refusing the file.
