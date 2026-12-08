# 0131. A queue only removes planning worktrees git lists, and never writes the plan through a link

- **Status:** accepted
- **Task:** T6
- **Reversal cost:** trivial

## Context
The queue engine creates a detached planning worktree at
`<worktreeRoot>/<queueId>-<goalId>-plan` and cleans it up before reuse and after
each goal. The first attempt treated any directory at that path that `git
worktree list` did not know as the queue's own leftover and deleted it
recursively, which could destroy an unrelated directory. It also wrote
`kalfa.plan.json` into the worktree with `writeFileSync`, after the planner agent
had worked in that tree; a link the planner left there could redirect the write
into the user's checkout. Docs/QUEUE.md does not say how to treat an occupied
path or a planted link.

## Decision
- Ownership of a planning path is proven only by git: the path (compared after
  canonicalising with `isInside` both ways) must be listed by `git worktree list`
  for this repository. Only then does the queue run `git worktree remove --force`.
  `git worktree prune` runs before and after. There is no recursive-delete
  fallback.
- Before `git worktree add --detach`, if anything (file, directory or link)
  still occupies the path, the queue throws "refusing to create the planning
  worktree at <path>". The queue saves `lastStop: interrupted` and can be
  resumed once the user moves the thing away.
- `kalfa.plan.json` and the working-copy `kalfa.queue.json` are written with
  `writeAtomic` from src/auto/state.ts. It rejects a symbolic link, a non-regular
  file or a hard-linked file on the path (`checkedTreePath`). Otherwise it writes
  a new `wx` sibling and renames it into place.
- If that write is refused, the goal fails with the reason "could not write the
  plan into the planning worktree: ..." and the queue moves on, the same way it
  handles an invalid plan.

## Consequences
- The queue can no longer delete data it did not create. In return, a planning
  worktree that git has forgotten (for example a half-removed one on Windows)
  blocks the queue until someone deletes it by hand. The error names the path.
- A planner that leaves a link at a plan path costs that goal, not the queue.
  Resuming would only replan into the same trap.
- Later work that adds more files to the planning commit must write them with
  `writeAtomic` too.

## Alternatives considered
- Keep deleting unlisted directories, but only when they look like a worktree
  (they contain a `.git` file). Rejected: that is still a guess about ownership,
  and the reviewer asked for verified ownership.
- Delete any link before writing. Rejected: refusing is simpler, and a planted
  link points to a misbehaving planner that should not produce a commit.
- Treat a refused write as a resumable stop. Rejected: a resume would replan in
  the same way, so the queue would never move past the goal.
