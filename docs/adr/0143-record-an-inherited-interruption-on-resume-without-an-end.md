# 0143. Record an inherited interruption on resume in chain state only, and print a resume line instead of an end

- **Status:** accepted
- **Task:** T13
- **Reversal cost:** trivial

## Context
docs/QUEUE.md Q5: `kalfa auto --resume` printed `autopilot <id> ended ·
interrupted` and then went on running the chain. The line came from
`runAutopilot` (`src/auto/index.ts`): on resume, a chain with no `lastStop`
whose phase was `followup` or whose active round was `running` was handed to
`end('interrupted', 'The previous invocation exited before recording a stop.',
false)`. That `end` journaled `auto_end` through the invocation's
`onChainEvent`, which the CLI (`src/cli/auto.ts`) renders with `describe()` as
an end line. It also rewrote REPORT.md, ran the `auto_end` notification and
printed `Autopilot report:`. ADR 0107 chose to keep that recovery `end`
(listing "stop calling `end` for an inherited interruption" as a rejected
alternative). This record supersedes ADR 0107, because Q5 now requires the
opposite.

## Decision
- On resume, the inherited interruption is recorded only in chain state:
  when there is no `lastStop` and the chain is in `followup` or its active
  round is `running`, `chain.lastStop = 'interrupted'` is saved. No
  `auto_end` is journaled, no notification is sent, REPORT.md is not
  rewritten, and no `Autopilot report:` line is printed. The existing step
  that clears `lastStop` once the invocation continues is unchanged.
- Every resume then writes one line through `write`, before the round's
  config reload and start: `resuming chain <chainId> at round <n> (<phase>),
  last stopped: <reason>`. `<n>` is `chain.runs.length - 1`, the number the
  `round <n> · run …` line uses. `<phase>` is `chain.phase`. `<reason>` is
  the saved `lastStop` (`interrupted`), or `the previous invocation exited
  before recording a stop` when none was saved.
- `end()` is now called only by the end that stops this invocation, so it
  loses ADR 0107's `settle` parameter. An `interrupted` end always settles
  the final round's worktree. The rule that a round is settled at most once
  per invocation (the `settledRuns` set) is kept.
- The CLI keeps rendering `auto_end` from `onChainEvent`. `Journal` calls
  that callback only for events this invocation writes, so it renders only
  this invocation's end.

## Consequences
- A resumed chain prints its end line, and sends its `auto_end`
  notification, exactly once, when it really stops.
- The journal no longer holds a synthetic `auto_end · interrupted` for a
  process that died without recording a stop. A reader that relied on every
  interruption having an `auto_end` (for example, counting interruptions)
  sees only the interruptions that were recorded at the time.
- REPORT.md for a crashed invocation keeps whatever was last written until
  this invocation ends and rewrites it.

## Alternatives considered
- **Keep calling `end` and filter the stale `auto_end` in the CLI.** This
  would still notify and journal a false end, and every consumer of the
  journal or the notification would have to filter it as well.
- **Print the resume line only when an interruption is inherited.** Q5 asks
  every resume to say where it picks up, so it prints on every resume, with
  a fallback reason when none was saved.
