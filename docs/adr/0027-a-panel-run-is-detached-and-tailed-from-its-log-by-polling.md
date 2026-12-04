# 0027. A panel-started run is detached, logged to `.kalfa/panel/`, tailed by polling, and survives the panel; other jobs die with it

- **Status:** accepted
- **Task:** P3
- **Reversal cost:** moderate

## Context
docs/PANEL.md (P3, "Starting a run") says a real `run` is spawned detached with output
appended to `.kalfa/panel/run-<timestamp>.log`, unref'd, and that its stream "tails that
file". It leaves open how the tail works, when the job counts as finished, what Cancel
does to a detached run, what happens to jobs when the panel closes, and whether a
`run --dry-run` is detached or counts as mutating.

## Decision
- `run` without `dryRun` is spawned with `detached: true`, `stdio: ['ignore', fd, fd]`
  where `fd` is the log file opened in append mode; the panel closes its own copy of the
  fd right after `spawn` (an open handle would lock the file on Windows) and calls
  `child.unref()`. The file name is `run-<ISO time from ctx.clock with ':' and '.' as '-'>.log`.
  Only `.kalfa/panel/` is created (`mkdirSync`, recursive); the panel does not call
  `ensureStateDir`, because the ground rules allow it no write under `.kalfa/` but logs,
  and `run`'s own `preflight` writes `.kalfa/.gitignore` before its clean-tree check, so
  the log never counts as uncommitted work.
- The tail polls every 200 ms (`TAIL_POLL_MS`): open, read from the last offset in 64 KB
  pieces, close. No `fs.watch` and no held handle. All of it is recorded as `stdout`
  (the two streams share one file and cannot be told apart).
- The job ends on the child's `exit` event (which still fires while the panel lives,
  unref or not), after one final read.
- Cancel on any job, detached or not, is `killTree(child, { descendants: true, fallback: true })`
  and marks the job `cancelled`.
- When the panel closes, piped jobs are tree-killed and awaited (bounded by
  2 × `STDIO_DRAIN_MS`); a detached run only has its tail stopped and keeps running.
- Piped jobs end on `close` (all output flushed), with a `STDIO_DRAIN_MS` fallback after
  `exit` so a grandchild holding the pipes cannot keep a job "running" forever.
- `run --dry-run` is piped, not detached, and needs no confirmation; it still counts as
  mutating (the spec lists `run` without exception), so it waits for an active `spec`.

## Consequences
- A run started from the panel outlives it, and the log file is the durable record of its
  console; after a panel restart only the state file, lock and journal (P2) know about it.
- Up to 200 ms latency on a run's console, and one open/read/close per poll while a run
  is active. Cheap, and portable across Ubuntu and Windows.
- stdout and stderr of a run are not distinguishable in the panel's console.
- Log files accumulate under `.kalfa/panel/`; nothing rotates or deletes them.
- Cancelling a run from the panel kills it the way `kalfa stop` would; the UI should
  treat it as the dangerous action it is.

## Alternatives considered
- `fs.watch` on the log: event delivery differs by platform and it holds a handle that
  makes Windows temp-dir cleanup fail with EBUSY.
- Piping a detached child's stdout to the panel: the run would die of SIGPIPE/EPIPE (or
  block) once the panel exits, which defeats detaching it.
- Leaving piped jobs running on panel close: a `spec` or `plan` would keep spending with
  nobody able to see or answer it.
