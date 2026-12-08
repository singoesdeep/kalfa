# 0150. A goal's spec is checked for containment at its native real path before anything else, and read from that path

- **Status:** accepted
- **Task:** F1.6
- **Reversal cost:** trivial

## Context
ADR 0127 confines a goal's spec to the planning worktree. It checks the path
lexically, then checks that the target exists and is a regular file, then
compares `realpath(target)` with `realpath(cwd)`, and then reads the
*unresolved* target. Review finding 20261207-110428:T4:1 showed two problems
with that order and with the read:

- Node's JavaScript `fs.realpathSync` resolves a link's target with
  `path.resolve(previous, linkTarget)`, which collapses `..` lexically. A
  kernel resolves an earlier link component first. On Linux, a spec link
  `docs/spec.md -> x/../secret.md`, where `docs/x` leads outside, passes the
  JavaScript check (it lands on `docs/secret.md`). But
  `readFileSync(target)` opens the outside `secret.md` and puts it in the
  planner prompt.
- A spec that is a directory link leading outside the worktree failed the
  existence check first. It got "does not exist" rather than "outside the
  repository".

This changes steps 2 to 4 of ADR 0127, so 0127 is superseded rather than
silently contradicted.

## Decision
`readGoalSpec` in `src/queue/plan-goal.ts`, before any planner is built:
1. `target = path.resolve(cwd, spec)`. If it is lexically outside `cwd`, the
   result is `spec <path> is outside the repository`. This is unchanged from 0127.
2. `real = fs.realpathSync.native(target)`. If that throws (missing file,
   dangling link, unreadable component), the result is
   `spec <path> does not exist on the branch this goal builds on`.
3. If `real` is not inside `fs.realpathSync.native(cwd)`, the result is
   "outside the repository". This step comes before the file-type check, so
   an escaping directory link also gets this reason.
4. If `real` is not a regular file (`statSync(real).isFile()`), the result is
   "does not exist".
5. The spec text is `readFileSync(real)`, the canonical path that passed the
   check, never the unresolved target.

This replaces ADR 0127.

## Consequences
- The file whose location was checked is the file that is read. The only gap
  left is a race in which something swaps a path component between the
  realpath and the read. The planner cannot cause that, because planning has
  not started yet.
- A dangling link now gets "does not exist" from step 2, the same reason as
  before.
- `realpathSync.native` uses the operating system's resolution, so on Windows
  it returns the long, case-canonical path. Both sides of the comparison come
  from the same call, so this changes nothing for containment.
- A directory link that stays inside the worktree still gets "does not
  exist", as in 0127.
- The `..`-through-a-link escape exists only where the kernel follows links
  before applying `..`. On Windows 11 the same layout resolves lexically: the
  read and `realpathSync.native` both land on the decoy inside the worktree.
  The regression test for that case is therefore skipped on Windows and runs
  on Linux and macOS. On every platform, the
  directory-link test covers the reordered check.

## Alternatives considered
- Keep JavaScript `realpathSync` and only read from its result. Rejected:
  this closes the read-what-you-checked gap, but it reads the decoy inside the
  worktree instead of the file the link really names. The goal would then be
  planned against the wrong document without any error.
- Open the file first and check the descriptor's path. Rejected: Node has no
  portable way to get a path from a descriptor.
