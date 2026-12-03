# 0014. Keep a replaced run's state in its run directory, and read the chain's ancestors from there

- **Status:** accepted
- **Task:** K6
- **Reversal cost:** moderate

## Context
SPEC W6 caps a chain of follow-up runs with `policy.max_chain_cost_usd`. It counts "the
recorded spend of every ancestor whose state is still readable", found by following
`parentRunId`. But `.kalfa/state.json` holds one run only. When a new run id starts,
`StateStore` drops the old record, and its first write renames over the file. Nothing kept
an earlier run's state, so in practice every ancestor would be "missing". The journal keeps a
`run_end` cost per run (ADR 0012), but no `parentRunId`, so a chain cannot be followed
through it. W6 also says "state", not the journal.

## Decision
- **Snapshot.** When `StateStore` is constructed for a run id that differs from the record
  in `.kalfa/state.json`, it first copies that file to `.kalfa/runs/<old-run-id>/state.json`.
  That is the directory `runDir()` already gives each run. An existing copy is overwritten,
  because the newest record is the most complete.
- **Walk.** `ancestorCost(cwd, parentRunId)` in `src/state/chain.ts` reads each ancestor from
  `.kalfa/runs/<id>/state.json` only. `.kalfa/state.json` always holds the run being
  measured, never an ancestor. It adds up tasks' and replans' `costUsd`, the same sum as
  `StateStore.totalCostUsd()`, then follows the ancestor's own `parentRunId`.
  - A missing or unreadable ancestor (no file, bad JSON, invalid, too new) counts as $0, and
    the walk stops there because its parent is unknown.
  - A visited set ends a chain that loops back on itself.
- **Recording the parent.** `parentRunId` is an optional field in run state, with no schema
  version bump. The runner copies it from the plan at the start of a run, only if state has
  none yet, so a resume keeps the parent the run started with.
- **Enforcement.**
  - When the cap is set, the runner computes the ancestors' total once per invocation, at
    the start of `run()`. Each missing ancestor gives one `chain_ancestor_missing` journal
    event and runner event, which is the "one warning".
  - Every place `max_run_cost_usd` is checked (between tasks, in one-at-a-time and lanes
    mode, and in `budget()` before each attempt and review) also checks
    `ancestors + this run's spend` against the chain cap.
  - The run cap is checked first. The smaller remainder becomes the invocation's hard
    limit, under the binding `chain`. A hit has scope `run`, so it stops the run exactly as
    the run cap does, with the reason `chain cost ceiling $X reached`.
  - The cap also applies to a run with no parent, whose chain is just that run.
- **Status.** `kalfa status` prints
  `chain total $X over N run(s), following up <parent>` when the run has a `parentRunId`,
  and names any ancestor counted as $0. `status --json` adds `chainCostUsd`.

## Consequences
- Chains begun before this change have no snapshots: their ancestors count as $0, with the
  warning, until the runs that come after them are made by this version.
- A run's snapshot is written only when the next run's `StateStore` is created. A child
  started any other way, for example in a different checkout, sees its parent as missing.
- Ancestor spend is read once per invocation. An ancestor resumed concurrently in another
  checkout is not seen until this run is restarted.
- `.kalfa/runs/` now holds one more small file per run, never pruned.
- Spend by the mid-run planner (`src/plan/replan.ts`) still checks only the run cap. W6 asks
  for checks before attempts and reviews, not planner calls.

## Alternatives considered
- **Journal `run_end` cost (ADR 0012's fallback).** It has no `parentRunId`, so the chain
  past the parent cannot be followed, and it is not "state". Rejected.
- **Read the parent from `.kalfa/state.json` before the new run overwrites it, and cache it
  in memory.** This loses the grandparent and every resume of the child. Rejected.
- **Mirror state to the run directory on every write.** It keeps the copy current
  mid-run, but doubles every state write for a reader that only needs finished ancestors.
  Rejected.
