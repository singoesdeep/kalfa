# 0043. Disconnect a job stream client once more than 8 MB of its live output is unsent

- **Status:** accepted
- **Task:** F1.6
- **Reversal cost:** trivial

## Context
Finding 20261204-171053:P3:2: the job stream's live listener (`JobManager.stream` in
`src/panel/jobs.ts`) sent every chunk, and `openSse` (`src/panel/sse.ts`) kept calling
`res.write` after it returned `false`. A paused or slow client therefore made the
panel queue a job's whole output for it, past the 4 MB `MAX_OUTPUT_BYTES` cap the
job's own history obeys. How much to allow, what to do past it, and whether replay
counts were all open.

## Decision
- `SseStream` gains `pendingBytes` (the response's `writableLength`: written but not yet
  taken by the client's socket) and `abort()`, which destroys the response, discarding
  the queued frames, and runs the stream's close cleanups. `close()` is unchanged.
- `MAX_SSE_PENDING_BYTES = 2 * MAX_OUTPUT_BYTES` (8 MB), exported from `jobs.ts`.
- Right after the replay, the job stream sets `limit = pendingBytes + MAX_SSE_PENDING_BYTES`.
  Before forwarding a live `output` chunk it checks `pendingBytes`; above `limit` it calls
  `abort()` and forwards nothing more. No `exit` or error event is sent:
  the connection just drops, and the client reconnects and replays what the job keeps
  (ADR 0029's replay is unchanged).
- The replay sent when a stream opens is not counted against the 8 MB: it is already
  bounded by the job's retained output, and SSE framing (about 60 bytes of `id:`, `event:`
  and JSON per chunk, plus escaping) can make it well over twice that size. Counting it
  would disconnect a client before it had a chance to read anything.

## Consequences
- Per-connection memory is bounded by the replay (at most the job's retained output,
  JSON-framed) plus 8 MB plus one chunk (at most 64 KB from a pipe or a log read).
- A client that disconnects this way loses the chunks the job has since dropped; on
  reconnect it gets a `truncated` event saying so.
- A client that is slow but steady can be disconnected and reconnected repeatedly under
  a very chatty job. The browser's `EventSource` reconnects by itself (`readyState` goes
  to CONNECTING, which the console's error handler in `src/panel/ui/js/views/commands.js`
  ignores), and the console drops chunks it has already shown by `seq`
  (`src/panel/ui/js/components.js`), so the reconnect's replay does not duplicate output.
  A `truncated` note can show again if output was dropped meanwhile.
- The limit applies only to job streams. The journal stream polls a file by offset and
  sends what it reads, so it is not covered here.

## Alternatives considered
- Pausing the child's pipes while a client is behind: one slow tab would stall the job
  for everyone and could deadlock an interview.
- Dropping chunks for that client and keeping it connected: it would see a silent gap
  with no `truncated` event, since that event only comes at the start of a replay.
- An absolute limit on `pendingBytes`, replay included: a client that connected a moment
  ago to a job with a long history could be cut off by its first live chunk, and again
  on every reconnect.
