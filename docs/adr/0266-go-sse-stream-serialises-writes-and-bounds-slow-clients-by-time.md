# 0266. The Go SSE stream serialises writes under a lock, is closed by the server on disconnect, and bounds a slow client by write time instead of pending bytes

- **Status:** accepted
- **Task:** T11
- **Reversal cost:** moderate

## Context
`src/panel/sse.ts` relies on Node's event loop: writes never interleave, `res.on('close')` tells the
stream the client went away, `res.writableLength` (exposed as `pendingBytes`) shows how much is
queued for a slow client, and `abort()` destroys the socket. `jobs.ts` uses `keepAlive(ms, limit)`,
`pendingBytes` and `abort()` to drop a client that cannot keep up. In Go, handlers and timers run on
separate goroutines, a write to a slow client blocks instead of queueing, there is no
`writableLength`, and the task fixes `OpenSSE(w, headers)` without the request.

## Decision
- `OpenSSE(w, headers)` sets the caller's headers, then `Content-Type`, `Cache-Control: no-store` and
  `Connection: keep-alive` over them, writes `: open\n\n` and flushes. Frames are byte-identical to
  the TypeScript; non-string data goes through `jsstr.FromGo`/`jsstr.Encode` (JSON.stringify rules;
  a Go map's keys come out sorted). `Send(event, data)` and `SendID(event, data, id)` return an error
  only for a value that cannot be encoded.
- Every write and its flush happen under one mutex; after the stream closes, writes are no-ops.
  `Close`/`Abort` mark the stream closed, wait for a write in progress, then run the `OnClose`
  cleanups once, in registration order, outside the lock, each with its own `recover`, and close
  `Done()`. `OnClose` on a closed stream runs the function at once.
- The server owns disconnect: it calls `Close` when the request context is done, waits on `Done()`
  before returning from the handler, and when `Aborted()` is true drops the connection with
  `panic(http.ErrAbortHandler)` instead of ending the response. A failed write or flush aborts.
- `keepAlive(ms, maxPendingBytes)` becomes `KeepAlive(interval)` plus `SetWriteTimeout(d)`: with a
  timeout set, each write gets a deadline and a write the client does not take in time aborts the
  stream; after a successful write the deadline is cleared, so an idle stream, the server's final
  flush and a reused connection do not inherit it. `Abort` sets an immediate write deadline so a
  blocked write returns. `pendingBytes` is not ported.

## Consequences
A route can send from any goroutine and register cleanups without racing the keep-alive timer.
The jobs port must translate its byte limit into a write timeout, so "too slow" is now measured in
time rather than backlog size; a client that reads slowly but steadily is never dropped. The server
task has to implement the close-on-context, wait-on-`Done` and abort-panic steps, or streams leak.
`Close` can wait on a write blocked by a slow client unless a write timeout is set.

## Alternatives considered
A buffered channel per stream with a writer goroutine, aborting when the channel is full: closer to
`pendingBytes` but counts messages, not bytes, and adds a goroutine per stream. Passing the request
into `OpenSSE`: contradicts the signature the task fixes.
