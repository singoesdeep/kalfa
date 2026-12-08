# 0138. `kalfa gc` ranks every finished run for `--keep`, finds runs only from state files, and protects fail-closed

- **Status:** accepted
- **Task:** T9
- **Reversal cost:** trivial

## Context
QUEUE.md Q3 and the task say candidates are finished runs that are not the
current run, not held by a live lock, not in an unfinished chain and not in
`protectedRunIds`, and that `--keep <n>` keeps "the newest n finished runs".
Neither says whether protected runs count toward those n. They also do not say
where the list of runs comes from, or what gc does when the files that decide
protection cannot be read.

## Decision
- **Where runs come from:** `.kalfa/state.json` (the current run) and every
  `.kalfa/runs/<id>/state.json`, deduplicated by run id. gc never scans the
  worktree root for directories to collect. Queue planning worktrees
  (ADR 0131) and other runs' directories live there too.
- **Order:** finished runs (those with `finishedAt`) are sorted newest
  `finishedAt` first, ties broken by run id, newest first.
- **Keep:** the newest `keep` of all finished runs are kept, protected runs
  included. Protection is checked first, then `keep`, then `--older-than`
  (finished strictly before `now - days`). Each run that is not a candidate is
  listed in `kept` with its reason.
- **Fail-closed protection:** gc reads the current state, the chain files and
  the lock before it chooses anything. If the current state or a chain file
  cannot be read, the error propagates and nothing is planned or deleted. An
  archived `state.json` that is unreadable, or that names a different run,
  only keeps that run, and its reason is listed.
- **Live lock:** the lock protects its run only while `isAlive(pid)`. The
  `isAlive` seam is an option of `planGc` for tests.

## Consequences
This follows the plain reading of rule 2. With the default `keep: 3`, a
finished current run or a run in an unfinished chain fills one of the three
slots, so fewer unprotected runs are kept than a reader might expect. A run
whose state.json was deleted by hand is invisible to gc even if its worktree
is still on disk. One corrupt chain file stops every collection until it is
repaired or moved away.

## Alternatives considered
- **Count only unprotected runs toward `keep`:** this keeps more on disk, but
  it is not what "the newest n finished runs" says.
- **Scan the worktree root for orphaned directories:** this would also reclaim
  what a lost state file leaves behind. It would also make queue planning
  worktrees and unknown directories candidates, which ADR 0131 already treats
  as unsafe.
- **Skip an unreadable chain and carry on:** the chain that cannot be read is
  exactly the one whose runs gc could not protect.
