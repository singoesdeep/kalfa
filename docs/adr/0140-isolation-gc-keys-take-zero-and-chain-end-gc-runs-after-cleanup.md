# 0140. `isolation.gc` keys take 0, flags override them, and chain-end gc runs after the final round's cleanup as a warning-only step

- **Status:** accepted
- **Task:** T10
- **Reversal cost:** trivial

## Context
QUEUE.md Q3 adds an optional `isolation.gc` block (`keep`, `older_than_days`,
`artifacts`, `auto`). The task text called `keep` a "positive integer" and
`older_than_days` a "positive number", yet its own test uses `keep: 0`, and
`kalfa gc` already accepts `--keep 0` and `--older-than 0`. It also left open
how a boolean flag (`--artifacts`) can override `artifacts: true` from the
config, which a plain commander flag cannot express, and where in `end()` the
collection runs relative to the final round's own worktree cleanup and the
notify hook. Q3 also says gc runs at *queue* end; this task scopes it to
`runAutopilot`'s chain end only.

## Decision
- `isolation.gc` is an optional strict object. `keep` is a non-negative
  integer and `older_than_days` a non-negative number, the same domains as
  the CLI flags. `artifacts` is an optional boolean, `auto` defaults to
  `false`. When the block is absent, the parsed config has no `gc` key at all,
  so existing configs load to exactly the same object.
- `kalfa gc` resolves each option as: the flag, else `isolation.gc.<key>`,
  else the built-in default (keep 3, no age limit, no artifacts). `--keep`
  lost its commander default so an absent flag is distinguishable, and a new
  `--no-artifacts` lets the command line switch artifacts off over the config.
- In `runAutopilot`'s `end()`, when the reason is not `interrupted` and
  `isolation.gc.auto` is true, `collectGarbage` (planGc + applyGc, i.e. `--yes`
  semantics) runs with `gcDefaults(isolation.gc)`, after REPORT.md, the chain
  save, `auto_end`, notify and the final round's `clean()`. It prints
  `gc: removed <n> worktrees, freed <size>`, where n counts removed run and
  task worktrees and size sums the plan's byte counts of everything removed.
  Any thrown error prints `kalfa: warning: gc failed: <message>` and the
  summary is returned unchanged. `AutopilotOptions.collectGarbage` is the
  test seam.

## Consequences
- The ended chain's last round is the current run, so gc never removes it;
  earlier rounds of the same chain are ordinary finished runs and can go
  (their branches stay). With `keep: 0` that is everything gc may touch.
- The gc result is not in REPORT.md, the journal or the notify payload; it
  is only a printed line. A later task that wants it recorded must add that.
- The queue engine calls `runAutopilot` per goal, so with `auto: true` gc runs
  after every goal's chain, not once at queue end, and no `protectedRunIds`
  are passed for other goals' runs. Their branches are kept, which is what
  stacking needs, but their worktrees can be collected mid-queue.

## Alternatives considered
- Positive-only `keep`/`older_than_days` as literally worded: rejected, it
  makes the task's own `keep: 0` test config invalid and disagrees with the CLI.
- Running gc before notify so the payload could carry the totals: rejected,
  the task orders it after REPORT.md, and keeping it last means a gc failure
  or a slow walk of the disk cannot delay or alter the notification.
- A separate gc at queue end as well: out of this task's scope.
