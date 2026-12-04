# 0031. Journal events are numbered by their position in the file, and the stream polls by byte offset

- **Status:** superseded by 0039
- **Task:** P2
- **Reversal cost:** trivial

## Context
`GET /api/journal?runId=&after=` takes an `after` that docs/PANEL.md does not define, and journal events carry no id. The SSE stream also needs an event id. The stream must also stop its watcher or timer when the client goes away and when the server closes.

## Decision
- Each event's `seq` is its 1-based position among the valid events of `.kalfa/journal.jsonl` (ADR 0032), read by `JournalTail`, the same reader `kalfa status --watch` uses. `after=n` returns events with `seq > n`. The stream sends each event as `event: journal`, with `id: <seq>` and data `{ seq, event, description }`. `description` comes from `describe`, or is `null` when that prints nothing.
- With no `runId`, `/api/journal` returns the current run's events. When there is no readable current run it returns every event, and `runId: null`. A `runId` the client names must be the current run or a directory under `.kalfa/runs/`, or the route answers 404.
- The stream sends only events appended after the client connected. On connect it skips what is already there, and the backlog stays with `/api/journal`. It looks for new events with an unref'd `setInterval` (500 ms) over `JournalTail`'s byte offset, not `fs.watch`, for the reasons `JournalTail` gives. A 15 s keep-alive comment is sent through `SseStream.keepAlive`. Both timers are cleared in `stream.onClose`, which runs on client disconnect and on server `close()`.

## Consequences
- A client can fetch the backlog, note the highest `seq`, and open the stream. If an event lands between the two calls it is missed, unless the client re-fetches with `after` when it reconnects.
- `seq` depends on the file. A rotated or rewritten journal renumbers, and so does a line that was unparseable and is later fixed.
- Polling adds up to 500 ms of latency and a `stat` per tick per client.

## Alternatives considered
- Byte offsets as ids. They are exact, but opaque to a person and odd for `after`.
- `fs.watch`. Rejected for the cross-platform reliability reasons `JournalTail` already documents.
- Replaying the backlog on the stream. Rejected so the stream stays small and does one job; `/api/journal` already serves history.
