# 0191. `StateStore` serialises its methods with a mutex; the pointers `Run` and `Task` return are the caller's to guard

- **Status:** accepted
- **Task:** T4
- **Reversal cost:** trivial

## Context
The TypeScript `StateStore` runs on one JavaScript thread, so two
`flush()` calls never overlap even when the runner works on several tasks at
once (`parallel` in the run record). A Go runner will most likely run
parallel tasks on goroutines. Two concurrent flushes would write the same
`state.json.tmp` at once and could rename a mixed file into place, which is
the corruption the atomic write exists to prevent. The task does not say
whether the store is used concurrently.

`run` and `task(id)` in the TypeScript hand out the live objects, and callers
read them freely.

## Decision
- `StateStore` holds a `sync.Mutex`. Every method takes it for its whole body,
  including the flush, so writes are serialised and each write sees a
  consistent record.
- `Run()` returns the live `*RunRecord` and `Task(id)` the live
  `*TaskRecord`, as the TypeScript does. They are documented as not safe to
  change while another goroutine calls a store method; changes go through
  `SetStatus`'s patch function, which runs under the lock.

## Consequences
- Concurrent mutations from several goroutines are safe, and the file on disk
  is always one whole record.
- A caller reading `Run()` fields while another goroutine mutates the store
  races; the runner port has to read through the methods or hold its own
  coordination. This is the price of keeping the TypeScript's live-object
  interface.
- Uncontended locking costs nothing measurable next to a file write per
  mutation.

## Alternatives considered
- **No locking, callers serialise.** Matches the TypeScript most literally,
  but leaves an easy way to corrupt `state.json` for the runner port.
- **Return copies from `Run` and `Task`.** Race-free, but deep-copying a
  record with `Extra` and `Tasks` on every read is heavy, and callers that
  mutate a task through `Task(id)` before a later write (as the TypeScript
  allows) would silently lose the change.
