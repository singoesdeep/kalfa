# 0005. `kalfa stop` trusts the lock's pid, with no pid-reuse detection

- **Status:** accepted
- **Task:** K3cb
- **Reversal cost:** moderate

## Context
`kalfa stop` kills the process named in `.kalfa/run.lock` and its descendants.
A pid can be reused by the OS after the runner dies, so in principle a stale
lock could name an unrelated live process. The lock records only pid, runId,
startedAt and command; it carries no process identity (start time, executable).
`acquireLock` and status liveness (ADR 0003) already trust the pid the same way.
SPEC W2 asks for no more than that, and this task explicitly excludes
start-time verification, process identity in the lock, and lock guard files.

## Decision
`stop` reads the lock and treats the pid as the run's process if the injected
`isAlive` says it is alive, exactly as `acquireLock` does. After the tree kill
it re-checks `isAlive` and removes the lock only if the pid is confirmed dead
and the lock on disk still names the same pid and runId as at the start — the
same best-effort ownership check `acquireLock`'s release uses. `acquireLock` is
unchanged and no new lock protocol is added.

## Consequences
This is an accepted limitation shared with the existing lock design: if a run
died without removing its lock and the OS reused its pid, `kalfa stop` would
kill the unrelated process tree holding that pid (and `status` would call the
run live, and `acquireLock` would refuse to start). The window needs a crashed
run, a leftover lock and a pid collision, and `stop` is run by an operator who
can read the pid it prints first. The read-check-remove of the lock is not
atomic; a takeover between the check and the unlink could lose its lock, as
with release today. Closing either gap later means recording process identity
in the lock, which touches `acquireLock` and status as well.

## Alternatives considered
- Verify the process start time against the lock's `startedAt`: per-platform
  process inspection, rejected as out of scope for this task.
- A guard file serialising lock changes: a new acquisition protocol, out of
  scope and a larger change than the risk it closes.
