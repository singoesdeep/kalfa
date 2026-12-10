# 0237. `StopWatch` owns a context detached from its parent on `Close`, a zero `now` means the clock, and `AutoSummary`'s optional fields are pointers

- **Status:** accepted
- **Task:** T10
- **Reversal cost:** trivial

## Context
`src/auto/stop.ts`'s `watchAutoStop` returns an `AbortSignal` that aborts when
the caller's signal aborts or a request file appears; `close()` stops the
poller and removes the parent listener but never aborts the signal itself.
Go has no `AbortSignal`, and the obvious `context.WithCancel(parent)` would
not let `Close` detach from the parent without cancelling the child.
`pruneAutoStopAcks` and `requestAutoStop` take an optional `now`, which Go's
fixed signature (`now time.Time`) cannot leave out. `AutoSummary.finalBranch`
and `detail` are optional, and `writeReport` treats `finalBranch` two ways:
`??` in the header (an empty string prints as empty) and truthiness for the
"Take the result" section.

## Decision
- `WatchAutoStop` builds its context with `context.WithCancel(context.Background())`.
  A parent that is already done cancels it synchronously; otherwise
  `context.AfterFunc(parent, cancel)` links them, and `Close` calls the
  returned stop function. `Close` never cancels `Context()`. The watch does
  not inherit the parent's values or deadline. A nil parent is allowed.
- `Close` is idempotent: the poller stop runs once and waits for the poll
  goroutine to exit; the ack-if-request-exists and request removal run on
  every call, as in the TypeScript (the TS test calls `close(true)` then
  `close()`). `Check` still works after `Close`.
- A zero `time.Time` passed as `now` to `PruneAutoStopAcks` and
  `RequestAutoStop` means `time.Now()`, the TypeScript default (as ADRs 0215
  and 0223 read zero values as absent).
- `RequestAutoStop` returns every error but `fs.ErrExist`, where the TS throws.
- Prune and `Close` skip a directory where `rmSync` without `recursive`
  would throw, so `os.Remove` never deletes an empty directory the TS keeps.
- `AutoSummary.FinalBranch` and `Detail` are `*string`; nil is `undefined`,
  and the empty string keeps the TS's falsy behaviour. An unknown
  `EndReason` renders as `undefined`, as `REASONS[reason]` does.

## Consequences
The Go autopilot (G5) can keep reading `Context().Err()` after `Close` and see
the same answer the TS signal gives. Callers that want the parent's values or
deadline in the watch's context must carry them separately. Callers must pass
the clock explicitly or rely on the zero value; a genuine `time.Time{}` cannot
be asked for, which no caller needs. Pointers make `AutoSummary` literals a
little noisier.

## Alternatives considered
- `context.WithCancel(parent)` and cancelling on `Close`: simpler, but `Close`
  would abort the signal, which the TS never does, and could not detach.
- A `*time.Time` for `now`: faithful to "optional" but unlike every other
  ported clock parameter.
- Plain `string` for `FinalBranch`: would lose the header's distinction
  between an empty branch and no branch.
