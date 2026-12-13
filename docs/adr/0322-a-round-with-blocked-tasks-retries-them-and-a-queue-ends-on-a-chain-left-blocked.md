# 0322. A round that leaves tasks blocked or skipped retries them in its follow-up, ends `stalled` when a retry stays blocked, and a queue ends `blocked` on such a chain

- **Status:** accepted
- **Task:** T8
- **Reversal cost:** moderate

## Context

HANDOFF H3b: chain 20261208-151318 ended `converged` after round 0 with one
task blocked and six skipped behind it, because `chainLimit` in
`internal/auto/autopilot.go` returned `converged` whenever no findings at
`fix_severity` were open, and follow-up rounds only planned findings. The
queue counted the goal `done` and planned the next goal on the incomplete
branch. The task says a round that left blocked or skipped tasks must not
converge, the follow-up retries them with the block reason in the prompt,
and a retry that stays blocked ends the chain `stalled` and stops the queue.

Several things were left open:

- how a retried task is identified, and so what "stays blocked" means;
- where the retried task's definition comes from;
- what a follow-up round's own findings tasks (`F<n>.<m>`) do when they
  block;
- how the block reason reaches the builder;
- how the queue tells a stalled chain with blocked work from a stalled
  chain whose findings stopped decreasing, and how it "stops";
- where the stall rule sits among the chain limits (ADR 0079 fixes the
  order of the others).

## Decision

**Chain state.** `state.AutoRound` gains `skipped` (task ids, JSON key
after `blocked`, omitted when empty, so older chains load and existing
chain files are unchanged). `captureTasks` fills it. `AutoRound.Unfinished(index)`
is the round's blocked ids, then its skipped ids, without the round's own
findings tasks: ids `F<index>.<integer>` in a round with index above 0.
`ChainState.LastRoundUnfinished()` is that for the last round that is not
`pending`.

**Chain limits.** `chainLimit` now:

1. returns `converged` only when the findings are known, none are open at
   the threshold, and `Unfinished` is empty;
2. returns `stalled` when a task unfinished in this round was also
   unfinished in the round before (a retry that did not finish it). This
   comes before `max_rounds`, so a retry that failed in the last allowed
   round reads as `stalled`, not as a round limit. The stop detail is
   `still blocked or skipped after a retry: <ids>`;
3. then `max_rounds`, the findings stall (now only counted when the round
   has findings open at the threshold, since a round with none open goes on
   only to retry tasks), and `cost`, as before.

**Retries.** `commitFollowup` passes `followup.FollowupOptions.Retry`, built
by `retryTasks` from the plan the round's run ended on: the active plan
revision when a replan happened, else the chain's initial plan for round 0,
else the follow-up plan at the round's start point. A task that plan no
longer has is not retried. `followup.WithRetries` puts the retried tasks
ahead of the findings tasks under their own ids, keeps their title, files,
acceptance, gates and review setting, keeps only deps on other retried
tasks, and appends a `## Retry` section to the details: for a blocked task
the block reason recorded in the chain and where its work is parked, for a
skipped one that it was skipped behind a blocked task. The details reach
the builder verbatim through the task prompt, so `internal/prompts` is
unchanged. Only autopilot sets `Retry`; `kalfa followup` alone is unchanged.
The follow-up commit subject is unchanged, because resume recognises it.

A task a replan retired keeps its blocked record in the run, but its
replacements carry the work. `captureTasks` lists such tasks in the round's
`replaced` field (omitted when empty, absent in older chains), and
`Unfinished` leaves them out, so a round whose replacements finished can
converge. They stay in `blocked` for the report.

A follow-up round's findings tasks are never retried: their findings stay
open in the ledger, and the next follow-up plans them again under new ids,
where the findings stall rule governs them.

**Queue.** `auto.AutoSummary.Unfinished` carries `LastRoundUnfinished`, and
the queue's `chainSummary` computes the same from a saved chain, so the
resume path agrees with the live one. A chain that ends with a reason that
counts a goal done (`converged`, `max_rounds`, `stalled`, `cost`) but left
unfinished tasks fails its goal (reason `chain <id> ended <reason> with N
task(s) still blocked or skipped: …`) and ends the queue with the new end
reason `blocked` (exit code 1, report "a chain left tasks blocked or
skipped", panel label). The hand-made initial plan's chain does the same.
The queue ends rather than stopping resumably, so `--if-needed` and the
logon service do not rerun it in a loop.

## Consequences

- A blocked task costs at least one more round before the chain can end;
  with `max_rounds` reached first the chain ends `max_rounds`, and a queue
  still ends `blocked` on it, because the branch is still incomplete.
- A plan whose own ids look like `F1.2` would, in round 1 and later, have
  those tasks taken for findings tasks and not retried.
- A `stalled` report caused by a retry keeps the frozen heading "open
  findings stopped decreasing" (`testdata/parity/auto/report-stalled.md`);
  the line under it names the tasks. Reports say less than they could.
- A queue that ended `blocked` needs a human: fix or drop the blocked work,
  then start a new queue for the remaining goals.
- Readers of the queue state written by this version must accept the
  `blocked` end reason; older binaries reject such a state file.

## Alternatives considered

- **A new chain end reason such as `blocked`.** Clearer, but the task
  asked for `stalled`, and every consumer of chain end reasons (exit codes,
  reports, panel, goldens) would have changed.
- **Retried tasks under new ids (`R1.1`).** Detecting "stays blocked"
  would then need a mapping stored in the chain; keeping the id makes it a
  set intersection between consecutive rounds.
- **Mark the goal `failed` and let the queue continue.** `base()` stacks the
  next goal on any started goal's final branch, failed ones included, so
  the next goal would still be planned on the incomplete branch.
- **Stop the queue resumably.** A resume would find the goal settled and
  plan the next one, which is what the task forbids.
