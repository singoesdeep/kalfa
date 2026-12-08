# 0127. A goal's spec is confined to the planning worktree by resolved path and by real path

- **Status:** superseded by 0150
- **Task:** T4
- **Reversal cost:** trivial

## Context
A goal's `spec` must fail as "outside the repository" when it resolves
outside the planning worktree. The queue schema (ADR 0125, src/queue/schema.ts)
already rejects absolute paths and `..` segments. But `planGoal` takes a
`Goal` value that may never have been through the schema, and a symlink
committed inside the worktree can point anywhere on the host.

## Decision
In `planGoal`, before any planner is built:
1. `target = path.resolve(cwd, spec)`. If `path.relative(cwd, target)` is
   `..`, starts with `..` plus the separator, or is absolute, the goal is
   `invalid` with `spec <path> is outside the repository`. A file named like
   `..notes.md` is not outside.
2. If `target` does not exist or is not a regular file, the goal is `invalid`
   with `spec <path> does not exist on the branch this goal builds on`.
3. If `realpath(target)` is not under `realpath(cwd)` (a symlink out), the
   goal is `invalid` as outside the repository.
4. Otherwise the file is read as UTF-8 and passed as the spec text.

## Consequences
- An absolute path that resolves inside the worktree is accepted here, though
  the queue schema never lets one into the file.
- A symlink to another file in the worktree is accepted. A symlink out of the
  worktree fails the goal even though its path looks fine.
- A directory named as the spec counts as "does not exist".

## Alternatives considered
- A lexical check only. Rejected: a committed symlink would let a goal put an
  arbitrary host file into the planner prompt.
- Rejecting every absolute path. Rejected: the task's rule is "resolves
  outside cwd", and the schema already handles absolute paths.
