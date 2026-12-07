# 0108. Plan with the review artifact's path when a ledger entry holds the earlier collector's misread of it

- **Status:** accepted
- **Task:** F3.3
- **Reversal cost:** trivial

## Context
Before F2.5, `normalizePath` in `src/followup/followup.ts` stripped a single
leading `./`. As a result, a stored `.//src/panel/a.ts` was recorded in
`kalfa.findings.json` as the absolute path `/src/panel/a.ts`. F2.5 fixed the
collector. However, the ledger is append-only: `mergeIntoLedger` never
changes an existing entry, and ADR 0075 says ledger paths are kept as
written. When follow-up runs again over a ledger like that, the entry keeps
`/src/panel/a.ts`. `canonicalPlanPath` keeps the leading slash, so
`splitArea` and the task file lists treat it as a different file from
`src/panel/a.ts`. The findings are then split across tasks and lose their
dependency edges (finding 20261207-055613:F2.5:1). The task leaves open
whether to repair the ledger or only the plan, and how to tell a misread
path from one a reviewer really wrote as absolute.

## Decision
- `readRunFindings` reads each stored path two ways: with the current
  `normalizePath`, and with `legacyCollectorPath`, which is the
  pre-F2.5 rule that strips a single `./`. When the two results differ, the
  legacy reading is recorded in a new optional
  `RunFindings.legacyFiles` field, keyed by the collected id. Like
  `renumbered` (ADR 0101), this field is on the collection, so it never
  reaches the ledger.
- `mergeRunFindings` also returns `planFiles`, a map from ledger id to
  corrected path. An id is included only when the entry already existed in
  the ledger before this merge, its `file` equals the legacy reading of the
  stored path for the finding that was reconciled to that id, and the
  current reading has a file.
- `followup` plans from a copy of the merged entries that uses those
  corrected paths. That copy is used for the area grouping, the per-file
  split, the task file lists and dependencies, the findings document and the
  counts. The ledger it writes is unchanged: the entry keeps its id, status
  and recorded `/src/panel/a.ts`.

## Consequences
- A rerun plans an upgraded entry together with the other findings on the
  same file, and the ledger diff is empty for that entry.
- The correction applies only while the run's review artifact is still
  there to confirm it. A ledger entry whose artifacts are gone, or that
  belongs to another run, is planned under its recorded path.
- A task's details now quote the corrected path, which differs from the
  path in `kalfa.findings.json` for that id.
- An entry with no recorded attempt (before ADR 0081) is matched to the
  collected finding in `sameFinding` when its `file` equals the legacy
  reading of that finding's stored path. It keeps its id and status, and
  `planFiles` then corrects its path for planning.
- Code that calls `mergeRunFindings` and plans from `ledger.findings`
  (`src/auto` only counts) has to apply `planFiles` itself.

## Alternatives considered
- Rewrite the entry's `file` in the ledger. This breaks the append-only rule
  in `mergeIntoLedger` and ADR 0075's choice to keep ledger paths as
  written, and it would change a committed record during a rerun.
- Strip a leading `/` from every path in `canonicalPlanPath`. Any reviewer
  path that is actually absolute would then be folded into a repository
  path, even without evidence that the collector introduced the slash.
