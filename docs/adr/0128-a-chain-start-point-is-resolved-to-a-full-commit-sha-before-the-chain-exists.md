# 0128. A chain's given start point is resolved to a full commit sha before the chain exists, and its base branch is recorded as given

- **Status:** accepted
- **Task:** T5
- **Reversal cost:** trivial

## Context
`runAutopilot` gained `startPoint: {sha, baseBranch}` so a queued goal can stack
on the previous goal's final branch (docs/QUEUE.md, Q2 steps 4-5). The task fixed
that the sha is checked with `git rev-parse --verify <sha>^{commit}` and that a
bad one throws before any branch or worktree exists. It left open what is
recorded when the caller passes an abbreviated sha or a ref name, whether the
base branch must exist, where in the start-up sequence the check runs, and what
happens to a value git would read as an option.

## Decision
- `git.verifyCommit(cwd, rev)` runs `git rev-parse --verify --quiet <rev>^{commit}`
  and returns the full sha. The chain's `baseCommit` and round zero's
  `startPoint` hold that full sha, never the caller's spelling, so a later ref
  move cannot change where a saved chain started.
- A value that is empty or starts with `-` is refused without calling git.
- Any failure becomes `autopilot start point "<sha>" does not resolve to a commit`.
- The check runs in the new-chain path after the autopilot lock is taken and
  after the plan loads, and before `nextRound`, so no branch, worktree or chain
  file exists when it throws. The lock is released by the existing `finally`.
- `baseBranch` is recorded as given and not checked: it is only a label for the
  round's run record and report, like the user's current branch was before.
- On resume `startPoint` is ignored; the saved chain wins.

## Consequences
Saved chains are immune to the given ref moving later. A caller can pass a
branch name as `sha` and it works. A misspelt `baseBranch` is recorded without
complaint; callers (the queue) must pass the branch they actually stacked on.
The error does not say why git refused, only that the value did not resolve.

## Alternatives considered
- Store the caller's spelling: a branch name would make resume and the report's
  `git log <base>..<branch>` depend on where that branch points later.
- Verify `baseBranch` exists: it would refuse a detached start that is otherwise
  valid, and the base branch is not used to create anything.
- Pass `--end-of-options` to git instead of refusing a leading `-`: needs a
  newer git than the rest of the code assumes.
