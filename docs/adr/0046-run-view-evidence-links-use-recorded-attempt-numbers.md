# 0046. Run-view evidence links use the attempt numbers the runner recorded, with the block report as the fallback

- **Status:** accepted
- **Task:** F1.7
- **Reversal cost:** trivial

## Context
Findings 20261204-171053:P4:5 and P5:1. "What needs you" linked evidence to
`attempts.length`, but the runner's attempt loop (src/runner/runner.ts, `for (let
attempt = 1; ...)`) restarts at 1 on a resume and appends records, so the count is not
an attempt id. `protected_paths_touched` is journaled with the real `attempt` before
that attempt's record exists, so the count can point at no attempt or an older one.
A task blocked before any attempt had no link at all. What to link when there is no
attempt was not specified.

## Decision
In `js/views/run.js`, `evidenceLink`:
- Blocked task: `decision.json` of the last attempt record's own `attempt` value
  (`recordDecision` writes it under that number). With no attempt record: the
  `kind: 'blocked'` document from `/api/docs` (BLOCKED.md) via `documentHash`; when
  there is none, the run in History.
- Tests changed: `diff.patch` of the attempt named by the latest
  `protected_paths_touched` journal event for that task and run; when the journal has
  none, the last attempt record's `attempt`; with neither, no link.
- The Run view's redraw key includes those events' seqs and the blocked documents, so
  a link changes when its evidence does.

## Consequences
Links follow what the runner wrote. Because attempt numbers restart on resume and
artifacts live at `artifacts/<task>/<attempt>/`, a resumed task's attempt 1 directory
may hold the newest attempt's files, not the first's; this record does not change
that (runner behaviour, out of this task's scope). The protected-path link depends on
the journal; with a truncated journal it falls back to the last recorded attempt,
which may be an older diff.

## Alternatives considered
- Add the evidence attempt to `needsYou()` in `lib/board.js`: purer, but that model
  does not see the docs list's blocked reports by task, and its callers would need the
  journal events passed separately anyway.
- Link a no-attempt block to the History run only: always available, but the block
  report is the document that says why.
