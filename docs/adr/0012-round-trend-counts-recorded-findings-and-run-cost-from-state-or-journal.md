# 0012. The round trend counts every finding recorded in a round, and takes run cost from state or the last `run_end`

- **Status:** accepted
- **Task:** K5
- **Reversal cost:** trivial

## Context
SPEC W5 asks the followup summary for the trend across rounds, "open findings per round
and cost per round", e.g. `round 1: 45 findings $51 · round 2: 22 findings $47`. The
ledger records no cost. `.kalfa/state.json` holds only the current run. The journal,
`.kalfa/journal.jsonl`, is append-only across runs, and each run writes `run_end` with a
`costUsd` that is the run's cumulative total, so a resumed run writes several.
Counting entries whose status is `open` now would make earlier rounds collapse to near
zero once they are handled, which is not the 45 → 22 the spec's example shows.

## Decision
- **Findings per round:** the number of ledger entries with that `round`, whatever their
  status now (the findings opened in that round).
- **Runs per round:** the distinct `runId`s of those entries, plus the run being followed
  up in its round, so it appears even with no findings.
- **Cost per run:** the sum of task and replan costs in `state.json` when it is that run;
  otherwise the `costUsd` of the last `run_end` journal event for that run; otherwise
  unknown. `runCostUsd` in `src/followup/followup.ts`.
- **Cost per round:** the sum over its runs, printed as `$12.50`; `$?` when any run's
  cost is unknown, never `$0`.
- **Format:** `trend: round 1: 45 findings $51.00 · round 2: 22 findings $47.00`, on the
  success summary and after a cap refusal (ADR 0011).

## Consequences
- Nothing is persisted, so the trend depends on the journal surviving; deleting
  `.kalfa/journal.jsonl` turns earlier rounds into `$?`.
- A run that left no findings and is not the current one has no ledger entries and does
  not appear (ADR 0008 consequence).
- The current run's figure comes from `state.json`, so mid-run it is what has been spent
  so far, which can differ from its last `run_end`.

## Alternatives considered
- **Writing each run's cost into the ledger.** Survives a lost journal, but adds a
  top-level field that a re-run must keep byte-identical, and the cost of an unfinished
  run would be frozen. Rejected while the journal is the record.
- **Counting only currently open findings.** Matches "open" literally but erases the
  convergence the line exists to show. Rejected.
