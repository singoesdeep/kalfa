# 0376. The citations gate is the runner's own, and gives way to a configured gate of the same name

- **Status:** accepted
- **Task:** T6
- **Reversal cost:** moderate

## Context

The task fixes when the sources of a research task are fetched, what the result
is called and how a failure is retried. It leaves open where the output goes when
the user has a gate called `citations` too: gate logs are appended to by name, so
both would write to `gates/citations.stdout.log`. It also leaves open how an
attempt is recorded that finds `policy.web` off, and what happens to snapshots
that git tracks although a later `.gitignore` covers them.

## Decision

`internal/runner/research.go` has all of it.

- `checkCitations` runs after the diff is captured and returns a gate result. The
  runner keeps it apart from the configured results, and puts it before them
  wherever results are recorded, journalled or emitted. Only the configured ones
  decide about required and optional gates.
- When the task has a configured gate whose log would have the same name, in any
  letter case, Kalfa's log is `gates/kalfa-citations.stdout.log`. Both results are
  still named `citations`, Kalfa's first.
- With `policy.web` off at that point the attempt is recorded as `gate_failed`
  without gates, so that its cost counts, and the task is blocked at once.
- The index is made to match the task's base before the tree is hashed after the
  check. Snapshots that are tracked are then part of
  the tree although git ignores them. Only untracked ignored ones fail.
- Ignored snapshots, and changes since the check, are looked for in `checkProduct`
  after the configured gates, so they are reported together with failed gates.
- A regular file in place of the snapshot directory is removed like the directory.
  A link there, or on the way, fails the attempt.

## Consequences

- A configured gate called `citations` works, and its log is where it always was.
- Two results of one attempt can then have the same name. The panel's artifact view
  keys results by name, so it shows the configured gate's result under `citations`
  and Kalfa's log as `kalfa-citations` without one. The record, the journal and the
  terminal have both, Kalfa's first.
- The configured gates run once before ignored snapshots are reported, and a
  researcher cannot repair that: it takes a change to `.gitignore`.
- Every retry fetches all sources again, one after another, so a document with
  many slow sources takes up to 20 s for each.
- Stopping the run during a fetch records the attempt with sources that were
  `cancelled`, as a stopped gate is recorded as failed.

## Alternatives considered

- **Reserving the name `citations` in the config**: breaks configs that have it.
- **Another name for the built-in result on a clash**: consumers would have to
  know two names for one gate.
- **Checking for ignored snapshots before the configured gates**: earlier, but a
  third place where an attempt can fail, for a mistake made once.
