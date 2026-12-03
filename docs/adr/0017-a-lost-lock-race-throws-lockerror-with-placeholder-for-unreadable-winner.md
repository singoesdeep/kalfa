# 0017. A lost lock race throws `LockError`, with placeholder fields when the winner's lock is unreadable

- **Status:** accepted
- **Task:** R3
- **Reversal cost:** trivial

## Context
SPEC R3 makes `acquireLock` create `run.lock` with `flag: 'wx'`, and says that when the
retry after removing a stale or forced lock also hits `EEXIST`, it must throw `LockError`
"naming the lock now on disk". `LockError.held` is a `LockInfo`, but the lock on disk may
not be parseable at that moment: the winner's `writeFileSync(..., { flag: 'wx' })` creates
the file before writing its bytes, so a reader can see an empty or partial file. The spec
does not say what to report then.

## Decision
On the second `EEXIST`, `acquireLock` reads the lock with `readLock`. If it parses, the
`LockError` carries it. If it does not, the `LockError` carries the placeholder
`{ pid: 0, runId: 'unknown', startedAt: 'unknown', command: 'unknown' }`, with the
unchanged message text. Either way the lock on disk is left untouched. Removing a lock that
is already gone (`ENOENT`) is not an error; the retried create decides the outcome. Any
other filesystem error from the create or the removal propagates as before.

## Consequences
A lost race always stops with the familiar `LockError`, which `kalfa run` already turns into
its "refuse to start" message. The user may see `run unknown, pid 0` in the rare case where
the winner had not finished writing. Retrying then shows the real holder.

Some windows remain. They come from the spec's remove-then-retry design, not from this
choice. On the first `EEXIST`, a lock that is still being written reads as unreadable and
is treated as stale, so it gets removed. A process that judged the old lock stale can also
remove a lock that another process created after that judgement. The exclusive create
closes the window between "no lock" and "write"; it does not make a takeover atomic.

## Alternatives considered
- **Re-read until the lock parses.** This adds a polling loop and a timeout that the spec
  does not ask for.
- **Throw a different error type.** The spec says `LockError`, and `main.ts` relies on
  `instanceof LockError`.
- **Make `held` optional.** That changes the exported `LockError` shape for one rare case.
