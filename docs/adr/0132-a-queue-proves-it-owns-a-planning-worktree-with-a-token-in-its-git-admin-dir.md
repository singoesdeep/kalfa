# 0132. A queue proves it owns a planning worktree with a token in its git admin dir

- **Status:** accepted
- **Task:** T6
- **Reversal cost:** moderate

## Context
ADR 0131 treated "git lists this path as a worktree of the repository" as
proof that the queue owned a planning worktree. That is not ownership. A user
can have a linked worktree of the same repository at
`<worktreeRoot>/<queueId>-<goalId>-plan`, on a named branch and with
uncommitted changes, and the queue would `git worktree remove --force` it.
Git's own identity for a worktree does not help either. The admin dir under
`.git/worktrees/` is named after the path's basename, so a user worktree added
at the same path after the queue's was removed usually gets the same name.
docs/QUEUE.md says to "remove any leftover planning worktree" on resume, but it
does not say how to tell a leftover from someone else's worktree.

## Decision
- `current.planWorktree = {path, token}` is a new optional field in the queue
  state (src/queue/state.ts). The token is `<queueId>-<randomUUID>`.
- `addPlanWorktree` saves the path and token to the queue state before it runs
  `git worktree add --detach`. After the add, it writes the token to
  `kalfa-queue-owner` in the new worktree's admin dir. The admin dir comes from
  `git rev-parse --absolute-git-dir` (new helper `absoluteGitDir` in
  src/git/git.ts). The marker sits outside the working tree, so the planner
  cannot commit it or see it as a change.
- `ownsPlanWorktree(path)` requires all three of these:
  - git lists the path as a worktree;
  - the path equals `current.planWorktree.path`;
  - the marker's content equals the saved token.
- Only an owned worktree is removed (`git worktree remove --force`, then
  `prune`) or reused for a chain. Anything else at the path is left alone and
  reported. `addPlanWorktree` then refuses with "refusing to create the
  planning worktree at <path>", and the queue stays resumable.
- `planAndRun` now removes the planning worktree before it clears `current`.
  This applies to the fatal-unavailable branch and to the failed-goal branch.
- This replaces the ownership bullet of ADR 0131. The rest of 0131 still
  applies: no recursive deletes, refusing an occupied path, and writing through
  `writeAtomic`.
- One test changed: "replans a goal whose planning was interrupted". It used
  to create a detached worktree by hand at the planning path and expect the
  queue to delete it. That setup was exactly the reported bug. The test now
  checks replanning only, and a new test checks a leftover the engine itself
  left after a planner crash. Two more new tests check that a dirty user
  worktree at the path survives: one on a named branch, and one added after
  the user removed the queue's leftover.

## Consequences
- The queue cannot delete a worktree it did not create, even one git names
  the same way.
- Crash window: if the process dies after `git worktree add` but before the
  marker is written, the worktree carries no token. Resume then refuses until
  someone removes it by hand. The error names the path.
- A planning worktree created by an older build of this engine has no token,
  so it also needs manual removal.
- Later work that moves or renames planning worktrees must carry the token
  with them.

## Alternatives considered
- Path plus git's admin dir name as the identity. Rejected because git reuses
  the basename-derived name for a new worktree at the same path.
- Also accept a clean, detached worktree at the base commit as "probably
  ours". Rejected because it is still a guess, and a user's clean detached
  worktree holds no work but is still theirs.
- A marker file inside the working tree. Rejected because the planner works
  there and could delete it, edit it or commit it.
