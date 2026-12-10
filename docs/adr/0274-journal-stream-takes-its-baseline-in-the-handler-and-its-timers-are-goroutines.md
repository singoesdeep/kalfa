# 0274. The journal stream reads its history in the route handler, and its timer tests count goroutines

- **Status:** accepted
- **Task:** T13
- **Reversal cost:** trivial

## Context
followJournal (src/panel/data/journal.ts) counts the events already in the
journal as history, then polls on a `setInterval`. In the Go server
(ADR 0266) the stream's `: open` comment is flushed before the route's start
function runs, so a baseline taken inside it races a client that appends as
soon as it sees the stream open: that event would be counted as history and
never sent. Two tests in panel-journal-stream.test.ts count live intervals by
wrapping `setInterval`/`clearInterval`, which Go has no equivalent of.

## Decision
`GET /api/journal/stream` builds the `journalFollower` (its tail and the
count of existing events) in the handler, before returning `SSE(...)`; the
start function only starts polling. Polling is a `time.Ticker` and one
goroutine, `(*journalFollower).run`, stopped from the stream's `OnClose`; the
keep-alive is `SSEStream.KeepAlive`'s goroutine. `DataDeps` carries
`IsAlive`, `PollInterval`, `KeepAlive` (zero means the 500 ms and 15 s
defaults) and `Clock`, which falls back to the panel `Context`'s clock when
nil; no route ported so far reads `Clock` or `IsAlive`. The two timer tests count goroutines whose
stacks are in those two functions (`runtime.Stack`), expect 2 while a client
is connected and 0 after it leaves or the server closes, and run as a
non-parallel top-level test so no other stream is counted.

## Consequences
No production seam exists only for tests. The tests depend on the two
function names; renaming either breaks them loudly, not silently. A poll in
progress may finish after the stream closes; its writes are dropped by the
closed stream.

## Alternatives considered
An unexported package counter of live pollers: a production seam for tests,
and it would not see the keep-alive, which lives in `sse.go`. Taking the
baseline inside the start function, as the TypeScript does: racy in Go, as
above.
