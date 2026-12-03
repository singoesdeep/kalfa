# 0009. Follow-up plan tasks list the files their findings name, never the ledger, and chain on those

- **Status:** accepted
- **Task:** K4
- **Reversal cost:** trivial

## Context
W4 says to group findings into tasks by their first two path segments, chain tasks that
share a file through `deps`, and fill `files` accurately. Grouping by area partitions the
findings' own files, so tasks would never share one. Every task does edit
`kalfa.findings.json`; listing it would chain every task into a strict line, the failure
`src/plan/deps.ts` warns about. The spec also does not say what happens when nothing is
open. This ports the plan-shape part of the abandoned K4 attempt's decision; its
plan-overwrite guard is not ported, because SPEC W4 step 5 now fixes that rule outright
(refuse when the file exists, unless `--force`; no other check).

## Decision
- **Areas.** First two directory segments of the file (`src/runner/lanes.ts` ->
  `src/runner`, `src/main.ts` -> `src`, a root file -> `.`). Findings without a file go
  into a final `(no file)` task. Areas are sorted; task ids are `F<round>.<i>`.
- **Files.** A task's findings' files plus repository paths named in their message or
  suggestion (`dir/…/name.ext`), sorted. Decision records (`…/adr/NNNN-slug.md`) and
  `kalfa.findings.json` are left out.
- **Chaining.** Each task depends on the last earlier task listing each of its files.
- **No open findings.** No plan is written (a plan needs a task); the ledger and the
  findings list still are.
- **Schema.** `parentRunId` is optional in `PlanSchema`; `validateRevision` carries it
  over a mid-run revision; `kalfa run` passes it to `freshRunNote` (ADR 0004).

## Consequences
- Cross-area chaining appears only when a finding's text names another area's file, so
  most follow-up tasks run in parallel lanes; two lanes editing adjacent ledger entries
  can still hit a rebase conflict.
- Paths extracted from text are mechanical; a path mentioned in passing adds an edge.

## Alternatives considered
- **Listing `kalfa.findings.json` in every task.** Makes every follow-up plan a strict
  chain where one blocked task skips the rest. Rejected.
