# 0148. Reject the duplicate config-reload message finding in queue mode, and keep both reload points printing

- **Status:** accepted
- **Task:** F1.3
- **Reversal cost:** trivial

## Context
Finding `20261207-110428:T12:1` (minor) says that when `kalfa.yaml` is broken
in queue mode, the `kalfa.yaml no longer loads: …` line appears twice per
goal. That is accurate. `reloadConfig()` in `src/queue/engine.ts` (line 258)
prints it before a goal is planned (lines 445 and 525). Because
`src/cli/auto.ts` passes `configPath` into each queued chain, the per-round
reload in `runAutopilot` (`src/auto/index.ts`, around line 491) prints it
again in round 0 and in every later round. The finding itself says the
behaviour is otherwise correct and that no change is needed.

## Decision
Reject the finding. The message is not a defect. Each line reports a
separate reload attempt that failed, made by a separate consumer of the
configuration, at a separate time:
- The queue's reload, before planning, decides the configuration the planner
  runs with (`config` in `runQueue`). Planning can take minutes and can fail
  before any chain exists. Silencing this line would leave the operator with
  no word that the goal was planned with the old configuration.
- The chain's reload, each round, decides the builder, gates and policy for
  that round. ADR 0142 requires each round to reload and to print this line
  on a failure, and requires queued chains to reload per round as well as per
  goal.

Both reload points stay as they are and keep printing.

## Consequences
- With a broken `kalfa.yaml`, an operator of a queue sees the line once
  before each goal's planning and once at the start of each of its rounds.
  That is the number of times kalfa tried and failed to load the file.
- Merging the two lines would need either cross-module state (the queue
  telling the chain what it already printed) or giving up the planner-time
  warning. Neither is worth it for a minor, cosmetic duplicate.

## Alternatives considered
- Let the queue stay silent and rely on the chain's round-0 message. That
  loses the warning when planning fails, and it delays the warning past
  planning in every other case.
- Have `runAutopilot` print the message only when the problem differs from
  the last one printed. That would also hide the repeats on later rounds,
  which ADR 0142 keeps on purpose, so it would need to supersede part of 0142
  for a cosmetic gain.
