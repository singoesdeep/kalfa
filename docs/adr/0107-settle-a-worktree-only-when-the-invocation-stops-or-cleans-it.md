# 0107. Report a worktree as settled only when cleanup ran or the invocation stops

- **Status:** superseded by 0143
- **Task:** F3.2
- **Reversal cost:** trivial

## Context
Finding 20261207-055613:F2.4:1. This record supersedes ADR 0100. ADR 0100 has
`runAutopilot` (`src/auto/index.ts`) call `onWorktreeSettled` for the final
round at every `interrupted` end. On `kalfa auto --resume`, when the chain was
left in `followup`, or with a `running` round and no recorded `lastStop`, the
engine first calls `end('interrupted', 'The previous invocation exited before
recording a stop.')` to record the inherited interruption, and then continues
the chain in the same invocation. Under ADR 0100 that recovery `end` reported
the worktree as settled with `kept: true`. The follow-up's `clean()` could then
remove the worktree and report it again with `kept: false`. A caller that took
the first notification as final could publish a path that was about to be
deleted.

## Decision
Everything in ADR 0100 stands except the rule for an `interrupted` end. `end`
takes a third parameter `settle`, which defaults to `true`. The recovery call
for an inherited interruption passes `false`. That `end` still writes the
report, saves `lastStop`, journals `auto_end`, and runs notify, but it does not
call `settled()`. Settlement is reported when `clean()` runs after a follow-up,
or by the `end` that actually stops the invocation. Every path after the
recovery call reaches that final `end`: a stop request seen right away, a
completed or failed `advance()`, or a thrown error. So each round that this
invocation finishes with is still settled exactly once.

## Consequences
- `onWorktreeSettled` now fires at most once per round per invocation, and
  `kept` describes the worktree as this invocation leaves it.
- The CLI (`src/cli/auto.ts`) is unchanged. Its `settle` handler deletes the
  round's closing lines after printing them, and its `finally` fallback still
  covers a round the engine never settled.
- Any later code that calls `end` without ending the invocation must pass
  `settle: false` in the same way.

## Alternatives considered
- **Keep settling at the recovery `end` and settle again after cleanup.** This
  is what the finding objects to. The callback's contract says it is called
  "once a round's worktree is final".
- **Stop calling `end` for an inherited interruption.** That would drop the
  journal `auto_end` event, the report update and the `auto_end` notification
  that the recovery records today. That is a larger behavioural change than the
  finding needs.
