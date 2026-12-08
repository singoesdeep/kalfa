# 0146. `queue add`, `remove` and `skip` hold an exclusive pid lock file in `.kalfa/` from their read to their rename

- **Status:** accepted
- **Task:** F1.3
- **Reversal cost:** trivial

## Context
Finding `20261207-110428:T3:1` holds. In `src/cli/queue.ts` each editing
command did `readQueue(cwd)`, changed the value in memory and called
`writeQueue(cwd, …)`, with nothing between two processes. Two concurrent
`queue add` calls could read the same queue, both pick `G<n+1>` and both
print success, with only the last rename surviving. A concurrent add could
likewise undo a `skip` or bring back a removed goal. ADR 0125's temp file
and rename make each write atomic, but not the read-modify-write.

Node has no portable advisory file lock, the queue commands must not run git
(QUEUE.md Q2), and they must work outside a git repository. How to lock, where
the lock lives, how a crashed holder is recovered and how long to wait were
all open.

## Decision
- `withQueueLock(cwd, body)` in `src/queue/file.ts` wraps the whole
  read → check → mutate → write of `add`, `remove` and `skip`. `list` takes
  no lock: it only reads, and every write is an atomic rename.
- The lock is the file `.kalfa/queue.lock` (`queueLockPath(cwd)`), created
  with `openSync(path, 'wx')`, so only one process can create it. It holds
  the owner's pid followed by a newline. `ensureStateDir` creates `.kalfa/`
  with its ignore-everything `.gitignore`. A crash that leaves the lock
  behind therefore never shows in `git status` or trips the clean-tree
  preflight.
- The lock is removed in a `finally`, so a refused edit (unknown id, a goal
  that is not pending, a malformed file) releases it too.
- When the file exists, its owner is checked with `process.kill(pid, 0)`. A
  pid that no longer runs (`ESRCH`) makes the lock stale. A lock with no
  readable pid is stale once its mtime is older than the timeout. A stale
  lock is read again and removed only if its text is unchanged, and then the
  create is retried.
- A live owner is waited for, retrying every 25 ms (`Atomics.wait` sleep; the
  commands are synchronous), for up to `QUEUE_LOCK_TIMEOUT_MS` (10 s). After
  that the command exits 1 with `the queue is locked by another kalfa queue
  command (pid N); try again, or remove <path> if no such process is
  running`, and the queue file is left untouched.

## Consequences
- Concurrent edits serialize: each one reads the queue as the previous one
  left it, so ids stay unique and skips and removals are not undone.
- The queue engine (`kalfa auto --queue`) does not take this lock. It only
  reads `kalfa.queue.json` in the user's checkout and records goal status in
  its own state files and in the copy it commits on the goal's branch, so
  it never writes the file the CLI edits.
- If a pid has been reused by an unrelated process, a leftover lock looks
  live. The command then waits 10 s and fails with a message that names the
  lock file to remove.
- Stale-lock takeover has a narrow race. Two waiters can both see the same
  dead pid. One removes the lock and creates its own, and the other can then
  remove that new lock between its second read and its `rmSync`. Closing that
  window needs a lock primitive Node does not offer portably. A real
  conflict needs a crashed holder and two concurrent edits at once.
- A lock held on one machine is not seen as live from another machine that
  shares the directory, for example over a network share. The queue is a
  per-checkout file, so this case is out of scope.

## Alternatives considered
- `proper-lockfile` or a similar dependency. It does the same mkdir/mtime
  work, but adds a dependency for about 60 lines of code.
- Optimistic concurrency, which rereads before the rename and retries on a
  change. A check followed by a rename is still not atomic, so two writers can
  still interleave between the reread and the rename.
- A lock next to the queue (`kalfa.queue.json.lock`). A leftover one would be
  an untracked file in the user's checkout, and auto's clean-tree preflight
  would refuse it.
