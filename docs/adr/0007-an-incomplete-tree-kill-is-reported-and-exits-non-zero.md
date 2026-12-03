# 0007. An incomplete tree kill is reported and makes `kalfa stop` exit non-zero

- **Status:** accepted
- **Task:** K3cb
- **Reversal cost:** trivial

## Context
SPEC W2 says what `kalfa stop` kills but not what it does when part of the
kill fails. The first attempt swallowed every failure: `taskkill` errors and
non-zero exits were ignored, every `process.kill` exception was suppressed
(including EPERM), and a failed `ps` silently shrank the kill to the runner
alone. If the runner died while descendants survived, `stop` still exited 0.
Lock removal, though, must keep following only the runner's own liveness, as
the task and ADR 0005 require.

## Decision
- `KillEffects.exec` returns `{ status, error?, stderr? }`; a spawn error or a
  non-zero status (e.g. from `taskkill /PID <pid> /T /F`) is a failure that
  carries the command line and stderr.
- `KillEffects.signal` returns `'sent'` or `'gone'`. The real one maps only
  ESRCH to `'gone'` and rethrows anything else.
- `executeKillPlan` runs every step, records each failure and carries on
  signalling the rest of the tree, then returns the failures.
- `systemTreeKill` records a failed `ps` listing (spawn error or non-zero exit),
  still signals the root, and rejects with `TreeKillError(failures)` when the
  list is not empty.
- `stopRun` keeps re-checking the root with the injected `isAlive` and removes
  the lock on that check alone (plus the same pid/runId check). It journals the
  failure as `killError` on `run_stopped`, prints that the tree kill did not
  fully succeed, and returns 1 unless the root is confirmed dead *and* the
  tree kill reported nothing.

## Consequences
An operator sees a partial stop instead of a false success, and scripts get a
non-zero exit. A run whose root died but whose kill was incomplete has its
lock removed and exits 1 — the lock follows the runner, the exit code follows
the whole tree. `taskkill` exits non-zero when a child died mid-walk or one
process could not be ended, so some of those reports may be about processes
that are already gone; that is preferred to hiding a real survivor. No
liveness check of descendants after SIGKILL is done: a zombie still answers
`kill(pid, 0)`, so such a check would cry wolf, and only signal errors are
trusted as evidence.

## Alternatives considered
- Stop at the first failure: leaves the rest of the tree running.
- Re-check every descendant's liveness after SIGKILL: misreports zombies and
  needs a settle delay; signal errors already cover EPERM, the real case.
- Leave the lock when the tree kill is incomplete: contradicts the spec, which
  ties lock removal to the runner's pid being confirmed dead.
