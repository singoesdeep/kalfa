# 0100. Print a round's evidence locations after autopilot reports what cleanup did to its worktree

- **Status:** superseded by 0107
- **Task:** F2.4
- **Reversal cost:** moderate

## Context
Finding 20261206-153903:F1.4:1. ADR 0080 had `kalfa auto` guess each round's
worktree cleanup in the `run` callback of `src/cli/auto.ts`, before
`runAutopilot` (`src/auto/index.ts`) ran `clean()`. The guess fails when
`git worktree remove` refuses, for example because the worktree has
uncommitted changes. The summary then said `(removed — the branch still has
everything)` and pointed at `git show <branch>:…`, while the same command
warned `kalfa: kept the worktree at …`. The branch does not have the
uncommitted changes. This replaces ADR 0080. 0080 rejected this approach as a
larger interface change. A guess can be wrong, so that cost is now worth paying.

## Decision
- `AutopilotOptions` gets `onWorktreeSettled(runId, kept)`. `runAutopilot` calls
  it after `clean()` has tried the removal, whether or not `isolation.keep` let
  it, for a round cleaned after its follow-up and for the final round at a
  non-interrupted end. At an `interrupted` end it calls it for the final round
  without cleaning. `kept` is `existsSync(round.worktree)` at that moment. It
  reflects what is on disk, not what was intended.
- In the `run` callback, the CLI still prints the run totals right away. It holds
  back the location-dependent lines until the round is settled: the
  `reviewHints` block, `stopped early:`, the `read … BLOCKED.md` and
  `read … docs/adr/README.md` lines, and the artifacts line. A kept worktree
  gets worktree paths and `cd`. A removed one gets `git show <branch>:<path>`
  and `(removed — the branch still has everything)`.
- If `runAutopilot` returns or throws without settling a round that ran, the CLI
  prints that round's lines in a `finally` block, using whether the worktree
  exists then.
- The CLI no longer imports `interruptedStop`. It stays exported from
  `src/auto/index.ts`, where the engine uses it.

## Consequences
- The hints match the filesystem, including when cleanup fails for any reason.
- Output order changes. A non-final round's location lines now come after its
  follow-up commit, just before the next `round N` line. The final round's lines
  come after the `auto_end` line, any notify warning, and any `kept the
  worktree` warning, and before the end detail and `Autopilot report:`.
- Other `runAutopilot` callers (tests, a future panel) can ignore the callback.
  If they need the same accuracy, they must use it instead of guessing.
- Any new cleanup path in the engine must also call `settled()`. Otherwise the
  CLI's `finally` fallback covers it, but only after the report line.

## Alternatives considered
- **Keep predicting (ADR 0080) and soften the wording** ("may have been
  removed"). This is cheaper, but it leaves the operator unsure where the work
  is, and the work that is only in the worktree is exactly what is at stake.
- **Check `git status` in the worktree to predict refusal.** The worktree can
  still change before cleanup (follow-up writes, notify hooks), and removal can
  fail for reasons other than uncommitted changes, such as locked files on
  Windows.
- **Print every round's lines only after `runAutopilot` returns.** This is exact
  and needs no callback, but it moves all round summaries to the end of a long
  unattended chain.
