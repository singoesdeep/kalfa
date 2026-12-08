# 0125. Validate the queue against its schema before every write, and write through a temp file and rename

- **Status:** accepted
- **Task:** T3
- **Reversal cost:** trivial

## Context
docs/QUEUE.md says a malformed queue file is refused and never rewritten. It
does not say whether `writeQueue` may write a queue object that fails
validation. A caller bug could produce one, for example a `failed` goal
without a reason, or two goals with the same id.

## Decision
`writeQueue(cwd, queue)` parses `queue` with `QueueSchema` first, so an
invalid queue throws before any file is touched. It then writes
`JSON.stringify(queue, null, 2) + "\n"` to `kalfa.queue.json.<pid>.tmp` in the
same directory and renames that file over `kalfa.queue.json`. If the write or
the rename fails, it removes the temp file. Every command reads the queue with
`readQueue` first, which refuses a malformed file, so an existing malformed
file is never reached by a write.

## Consequences
- Every committed queue file is one that `readQueue` accepts.
- `GoalSchema` and `QueueSchema` are strict. A later task that adds a field,
  for example for the `auto --queue` engine, has to add it to the schema.
  Until it does, both reads and writes refuse the field.
- A rename over an existing file is atomic on POSIX. On Windows it can fail if
  another process holds the file open, and the command then exits 1 with the
  underlying error.

## Alternatives considered
- Write whatever the caller passes. That defers the failure to the next
  command, which would then refuse the file it was just given.
- Write the file in place. An interrupted write would leave a truncated file
  that every later command refuses.
