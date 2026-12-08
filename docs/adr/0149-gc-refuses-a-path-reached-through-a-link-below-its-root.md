# 0149. gc refuses a path reached through a link below its root, and reads the run lock strictly

- **Status:** accepted
- **Task:** F1.4
- **Reversal cost:** trivial

## Context
Review finding 20261207-110428:T9:1 showed that containment (ADR 0139) only
asks whether a path's real path is inside a root. A link or junction at
`<root>/<runA>` that leads to `<root>/<runB>` passes, is registered with git,
and `applyGc` ran `git worktree remove --force` on it, removing run B's
worktree even when B was kept or protected. The regression test confirmed
the removal. The finding suggested refusing a link, or a path whose real path
differs from its resolved path. The second form would also refuse every path
whose root is reached through an ordinary link above it (a temp directory, a
symlinked home), so a choice was needed.

Finding 20261207-110428:T9:2 showed that ADR 0138 calls protection
fail-closed while `planGc` read the lock with `readLock`, which treats a
corrupt `run.lock` as no lock.

## Decision
- `src/gc/gc.ts` adds `reachedWithoutLinks(roots, path)`. It walks up from the
  resolved path. Every component below the root must not be a link (Node's
  `lstat` reports Windows junctions as links). The walk stops at the first
  ancestor whose real path is a root. That ancestor may be a link only when
  its parent's real path is outside every root, so a configured
  `isolation.dir` that is a symlink still works, but a link from `<root>/x`
  back to `<root>` does not.
- The check runs in `describe` right after containment, before any git status
  or size walk, and again in `applyGc` right before each removal. A path that
  fails is skipped with `THROUGH_LINK` (`reached through a link`).
- `planGc` reads the lock with `readLockStrict`. A malformed lock throws
  `MalformedLockError` before anything is chosen, as an unreadable chain file
  does. Lock acquisition writes the file by `link`, so a reader never sees a
  half-written lock.

## Consequences
- A tampered `state.json` or a planted link can no longer point gc at another
  run's worktree, artifacts or task worktree.
- A worktree root that is a link nested inside another root, such as
  `.kalfa/worktrees` linked elsewhere, makes every path under it skip. This is
  safe but not obvious. The skip reason names the cause.
- A corrupt `run.lock` now stops `kalfa gc`, and the warning-only gc at chain
  end and queue end, until someone removes or repairs the lock. Run liveness
  and lock acquisition still use the lenient `readLock`.

## Alternatives considered
- **Refuse when the real path differs from the resolved path:** this is simpler,
  but it refuses everything when any ancestor of the root is a link.
- **Check only the final component:** this misses a linked `<run>.tasks`
  directory and a tampered `worktree` that goes through a link inside the root.
- **Correct ADR 0138's wording instead of the code:** this keeps a gap in
  which a live run's lock that cannot be read protects nothing.
