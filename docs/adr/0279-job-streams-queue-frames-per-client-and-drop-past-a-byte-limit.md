# 0279. Job streams queue frames per client and drop the client past a byte limit, under one manager lock that nothing blocks under

- **Status:** accepted
- **Task:** T16
- **Reversal cost:** moderate

## Context
`src/panel/jobs.ts` runs on Node's one thread: output listeners call `stream.send` synchronously,
Node queues what a slow client has not taken in the response, and the job compares
`stream.pendingBytes` (`res.writableLength`) with `MAX_SSE_PENDING_BYTES` after each live chunk and
each keep-alive, aborting the client past it. ADR 0266 ported the SSE stream with blocking,
serialised writes and no `pendingBytes`, and said in its consequences that "the jobs port must
translate its byte limit into a write timeout". T16's acceptance criteria instead require that a
job stream "disconnects a client over MAX_SSE_PENDING_BYTES unread", and the two `it.each` cases of
`tests/panel-jobs.test.ts` check the exact byte boundary. In Go, calling `SSEStream.Send` from an
output listener would also block the pipe reader, and with it the job, on the slowest client.

## Decision
This replaces, for job streams only, ADR 0266's consequence that the jobs port turns its byte
limit into a write timeout. The rest of 0266 (the stream's lock, close-on-disconnect, `Abort`,
`SetWriteTimeout`) stands and is used here.

- `JobManager` keeps its jobs in a start-ordered slice behind one mutex. Spawning, `Process.Kill`,
  writing to a child's stdin and every write to a stream client happen outside it. Pipe readers,
  waiters, log tails, keep-alives and stream writers are goroutines.
- Each stream client is a `jobSubscriber`: a queue of encoded frames (`encodeFrame` and
  `commentFrame`, split out of `sse.go` so the queued bytes are the exact wire bytes) and one
  writer goroutine. `pending` counts queued bytes plus the frame being written. Listeners and the
  keep-alive goroutine only `push`, which never blocks. When `pending` passes the limit the client
  is marked dead, its queue is dropped and `stream.Abort()` runs on a new goroutine, since its
  cleanups take the manager lock.
- As in the TypeScript, the replay (truncated note, kept chunks) is queued in the same locked step
  as the subscription, the limit is the replay's bytes plus `MAX_SSE_PENDING_BYTES`, and the check
  is "greater than" after queuing a live chunk or a keep-alive. A finished job's stream gets the
  replay, the exit event, and is closed, with no limit.
- Keep-alives run on their own goroutine (`JobDeps.ticker`, `time.NewTicker` by default), so they
  are counted, and they fire even while a write is stuck, as Node's interval does. They do not use
  `SSEStream.KeepAlive`.
- Every job stream also gets `SetWriteTimeout(JOB_STREAM_WRITE_TIMEOUT)` (2 × `KEEP_ALIVE_MS`,
  30 s), so a client that takes nothing at all cannot hold `Server.Close` (which closes streams
  before anything else) on a blocked write forever.

## Consequences
The byte limit means what it does in the TypeScript, and the boundary is testable without real
sockets. What the queue counts is close to `writableLength` but not the same: bytes already in the
kernel's socket buffers are not counted in either, and the Go count includes the frame being
written. A client that takes nothing for 30 s is dropped even under the byte limit, which Node
would not do. It can reconnect and replay. Each open job stream costs two goroutines and holds up
to about 8 MiB of frames. Later stream routes that need a backlog limit should reuse
`jobSubscriber` rather than `SSEStream.KeepAlive`.

## Alternatives considered
- **A write timeout only, as 0266 foresaw.** This does not meet the acceptance criterion and cannot
  express the byte-boundary cases.
- **Sending from the listeners under the lock.** One stalled client would stop every job's output.
- **A channel per client.** It counts messages, not bytes.
- **Adding `pendingBytes` to `SSEStream`.** That puts the queue in the shared stream for one user,
  and changes the journal stream's behaviour.
