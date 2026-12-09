# 0216. Review artifact and spawn-journal errors are held until the review returns, then end the run

- **Status:** accepted
- **Task:** T8
- **Reversal cost:** moderate

## Context
`invokeReview` in `src/runner/runner.ts` gives `reviewTask` two callbacks
that write things down:

- `capture(kind, content)` writes `review.request.json`, `review.raw.txt`
  and `review.findings.json` (or their `review.second.*` forms) through the
  `ArtifactStore`, and returns the path;
- `observe.onSpawn` journals `command_started`.

In the TypeScript either can throw, and the throw leaves `reviewTask`, is
caught by `invokeReview`'s `.catch` (which closes the sinks) and ends the
run. In Go, `review.ReviewOptions.Capture` returns only a path and
`OnSpawn` returns nothing (`internal/review`, T10/T11). The Go
`ArtifactStore.Write` and `Journal.Event` return their errors (ADR 0211,
ADR 0214). A failure in a callback therefore has no way back to the caller.

## Decision
`invokeReview` keeps the first error from either callback in a local
variable. When the error comes from `Capture`, the callback returns `""`
(no path), so `ReviewTask` treats that artifact as not written. Once
`review.ReviewTask` returns, `invokeReview` closes both sinks and appends
their paths to the evidence. If an error was held, `invokeReview` returns it
and the run ends, as the TypeScript throw does. If `ReviewTask` itself
returned an error (an invoke error, a `ProviderPaused`), that error is
returned instead, after the builder spend is charged with `AddTaskCost` for
a `ProviderPaused`. This is the same pattern ADR 0211 uses for the
builder's `OnSpawn` and ADR 0214 uses for the gate observer.

## Consequences
- When `review.request.json` cannot be written, the reviewer is still
  invoked and paid for before the run ends. The TypeScript would end before
  the invocation. This only happens when `.kalfa/` has become unwritable,
  and then the next write fails regardless.
- `internal/review`'s API stays as T10/T11 left it.
- A later change that needs a capture failure to stop the review early has
  to add cancellation through the context passed to `ReviewTask`.

## Alternatives considered
- **Add an error result to `ReviewOptions.Capture` and `OnSpawn`.**
  Rejected. It changes `internal/review`'s API and its tests for one caller,
  and puts runner error policy inside the review package.
- **Ignore capture errors, as `ArtifactSink.Write` does.** Rejected. The
  TypeScript ends the run on them, and evidence that silently fails to
  appear is the problem these artifacts exist to solve.
- **Cancel a derived context on the first error so the invoke stops.**
  Rejected for now. A cancelled context looks like a user abort to
  `ProviderWait` and the invoker, which would change how the attempt is
  recorded.
