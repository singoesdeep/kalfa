# 0147. Reject the finding that the queue commands must search for the repository root, and keep ADR 0124

- **Status:** accepted
- **Task:** F1.3
- **Reversal cost:** trivial

## Context
Finding `20261207-110428:T3:2` (major) says that `kalfa queue` run from a
subdirectory of a checkout uses a separate `kalfa.queue.json` there, so an
`add` can report success while the repository-root queue named by QUEUE.md
Q2 stays unchanged. It asks the commands to walk up from the current
directory to the nearest `.git` entry.

The behaviour described is accurate. `src/cli/queue.ts` passes
`process.cwd()` to `readQueue` and `writeQueue`, and `queuePath(cwd)` in
`src/queue/file.ts` is `resolve(cwd, 'kalfa.queue.json')`. ADR 0124, however,
chose this deliberately and considered and rejected exactly this walk-up.
The finding cites no requirement that 0124 missed.

## Decision
Reject the finding. The queue commands keep using `kalfa.queue.json` in the
current directory, as ADR 0124 decided.

Every command that consumes the queue, and every kalfa file next to it, is
resolved from the current directory, with no search upward:
- `kalfa auto --queue` reads the queue with `readQueue(cwd)`
  (`src/queue/engine.ts:126`, `cwd` being `process.cwd()` from
  `src/cli/auto.ts:90`). It loads `kalfa.yaml` with `loadConfig(cwd, …)`
  (`src/cli/auto.ts:101`) and keeps its state in `<cwd>/.kalfa`.
- The panel reads the queue with `readQueue(repo.cwd)`
  (`src/panel/data/queue.ts:125`).
- `kalfa plan`, `validate` and `run` find `kalfa.plan.json` in the current
  directory.

If only the queue commands walked up to the root, an `add` from `src/` would
change the root queue while `kalfa auto --queue` from the same `src/` read
`src/kalfa.queue.json`. That is the same split the finding describes, moved
to a different pair of commands. Changing every command to resolve the root
is a CLI-wide decision outside the scope of this finding.

## Consequences
- Running `kalfa queue` outside the checkout root still edits a queue file in
  that directory, which ADR 0124 already records as a known consequence. The
  operator must run kalfa from the repository root, as every other command
  already requires.
- `--spec` stays relative to the same directory. ADR 0146 and the `--spec`
  real-path check (finding T3:3) use this directory as the checkout root.

## Alternatives considered
- Walk up to the nearest `.git` file or directory in the queue commands only.
  Rejected for the inconsistency above, and in ADR 0124.
- Walk up in every kalfa command. That is a CLI-wide change to how kalfa
  finds its files, and it belongs to its own task with its own record.
