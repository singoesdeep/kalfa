# 0080. Predict autopilot's worktree cleanup when printing a round's evidence locations

- **Status:** superseded by 0100
- **Task:** C2.2
- **Reversal cost:** trivial

## Context
Finding 20261205-232222:A3:4: `kalfa auto` prints each round's summary (the
`read … BLOCKED.md` and `read … docs/adr/README.md` lines) from the `run`
callback in `src/cli/auto.ts`, as soon as the round's runner returns. Whether
that round's worktree survives is decided later, in `runAutopilot`
(`src/auto/index.ts`): with `isolation.keep: false`, `clean()` removes every
clean round worktree after its follow-up, and `end()` removes the final one for
every end reason except `interrupted`. The CLI used to print worktree paths for
any round with `summary.stoppedEarly`, but a `run_stopped` or
`provider_unavailable` stop ends the chain and the worktree is then removed.

The finding offers two fixes: print evidence locations after cleanup is
decided, or use branch references for files that may outlive the worktree.

Finding 20261205-232222:A3:3 also needed a choice: autopilot runs one worktree
per round, and the missing-setup warning `kalfa run` prints once per run could
be printed once per round.

## Decision
The CLI predicts the cleanup with the engine's own interruption rule. In the
`run` callback, the worktree counts as kept when `isolation.keep` is true, when
the round's signal (autopilot's stop-request signal) is aborted, or when
`interruptedStop(summary.stoppedEarly)` holds. `interruptedStop` is the predicate
`runAutopilot` uses to classify a stop as `interrupted`, now exported from
`src/auto/index.ts` instead of copied. A kept worktree gets worktree paths. Any
other round gets `git show <branch>:<path>`, which is still correct if removal
fails and the worktree stays.

`kalfa auto` prints the uncommitted-changes warning (`uncommittedWarning`) once,
before the chain starts. It prints the missing-setup warning (`setupWarning`,
now shared with `kalfa run` from `src/runner/workspace.ts`) once per invocation,
at the first round whose worktree has a lockfile while `isolation.setup` is
empty. Both go through the command's `write`, which goes to stderr under `--jsonl`.

## Consequences
- The per-round summary stays where it is, so the order of prose output does
  not change.
- If the engine's cleanup rule changes (for example, keeping stopped worktrees
  for some new end reason), the CLI's `kept` expression must change with it.
  The two live in different files, and only the shared `interruptedStop` ties
  them together.
- For a clean, kept, interrupted round, `git show` would also have worked. The
  worktree path is preferred there because an interrupted task's work may be
  uncommitted.
- A lockfile first added by a later round is reported once at most. Rounds after
  the first warning do not repeat it.

## Alternatives considered
- **Print evidence locations after `end()` decides cleanup.** This is exact, but
  the engine would have to return or call back with each round's cleanup outcome,
  and the round summaries would move out of round order. That is a larger
  interface change for the same output.
- **Always print branch references when `keep: false`.** This is simpler, but an
  interrupted round keeps its worktree for resume and may hold uncommitted work
  that is visible only there.
- **Repeat the setup warning every round.** This matches `kalfa run` literally,
  but repeats an identical config warning for every round of an unattended chain.
