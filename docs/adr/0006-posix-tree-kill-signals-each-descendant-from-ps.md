# 0006. On POSIX, `kalfa stop` signals each descendant found with `ps`, not the process group

- **Status:** accepted
- **Task:** K3cb
- **Reversal cost:** trivial

## Context
SPEC W2 allows either SIGTERM to the process group or to each descendant. The
documented launch is `nohup kalfa run > .kalfa/run.log 2>&1 &` from a
non-interactive shell, so the runner is usually not a process-group leader and
`kill(-pid)` would fail or hit the launching shell's group.

## Decision
`systemTreeKill` lists processes with `ps -A -o pid=,ppid=`, computes the
runner's descendants with the pure `descendantsOf`, and executes the pure
`posixKillPlan`: SIGTERM to every descendant (deepest first) and the root, a
grace period (5 s by default), then SIGKILL to the same set; signalling a gone
process (ESRCH) is ignored, and any other failure is reported (ADR 0007). Windows runs `taskkill /PID <pid> /T /F`. Plans are data
(`KillStep[]`) behind the injectable `TreeKill` interface so tests check them
without executing anything.

## Consequences
Works whether or not the runner leads a process group. A descendant spawned
after the `ps` snapshot, or one that reparented away before it, escapes the
kill. It depends on a `ps` that accepts `-A -o pid=,ppid=` (Linux, macOS, BSD);
if `ps` fails, only the runner itself is signalled and the stop is reported
as incomplete (ADR 0007).

## Alternatives considered
- `kill(-pid)`: misses or misfires when the runner is not a group leader.
- Reading `/proc`: Linux only.
