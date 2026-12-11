# 0280. The panel jobs tests re-execute the test binary for real children and replace cork, fake timers and unref with Go seams

- **Status:** accepted
- **Task:** T16
- **Reversal cost:** trivial

## Context
`tests/panel-jobs.test.ts` does several things that have no Go equivalent:
- It spawns real children as `node -e` scripts.
- It runs the real CLI under tsx.
- It corks the Node response to make the queued bytes independent of socket buffers.
- It fakes `setInterval`.
- It asserts `child.unref()`, `shell: false`, `windowsHide: true` and the `stdio` array.

The port has to keep all 19 cases, the `it.each` included, as Go subtests named after them.

## Decision
- **Package split.** `jobs_test.go` (package `panel`) holds every case that needs no
  `internal/cli`. `jobs_cli_test.go` (package `panel_test`, so `internal/panel` never imports
  `internal/cli`, ADR 0277) holds two cases: "runs `contract` …" and "serves the dangerous
  autopilot command …". It also holds the binary's only `TestMain`.
- **Real children.** Where the TypeScript spawns a real child, the test calls `DefaultSpawner` on
  the test binary itself, with the job's own `SpawnOptions` plus `KALFA_PANEL_JOBS_HELPER=<mode>`
  in `SpawnOptions.Env`. `TestMain` dispatches on that before `m.Run`:
  - `cli` is `cli.Run`, with a leading `kalfa-cli` argument standing in for `execArgv` and entry.
  - `burst`, `echo` and `ready` are the three scripts.
- **Fake children.** A `fakeProc` uses `io.Pipe` stdout and stderr, a scripted `Wait` and a no-op
  `Kill`, and has no pid unless the case sets one.
- **The exact-limit (`it.each`) cases.** These drive `JobManager.Stream` over a `gatedWriter`, an
  `http.ResponseWriter` that blocks every write after `: open` until its write deadline. That is
  the Go form of `cork()`. Output is appended through `JobManager.append`, the function the pipe
  readers call, so each chunk is exactly one frame. The keep-alive is fired through the
  `JobDeps.ticker` seam instead of fake timers. The keep-alive case fills from
  `floor(limit / 64 KiB) − 4` chunks rather than `− 3`, because Go frames carry fewer overhead
  bytes than Node's chunked `writableLength`. The dropped client is checked as `stream.Aborted()`.
- **Dropped assertions.** `unref` has no Go counterpart and is not asserted. `neverShell` asserts
  that every spawn ran the CLI path with the CLI's leading arguments, since `SpawnOptions` has no
  shell or window flags. `stdio` becomes `SpawnOptions.Stdin` and `SpawnOptions.Output`.
- **Shutdown.** The shutdown case watches `JobManager.closing` to know that shutdown has started
  before it sends the rest of the late request's body.

## Consequences
The tests cover the same behaviour without Node. The real-child cases depend on the helper modes
staying in `TestMain`, and any later `internal/panel` test that needs a re-executed binary has to
add its mode there. The exact-limit cases test the queue accounting, not a real socket. The "stops
reading" case still covers the socket end to end.

## Alternatives considered
- **Building `cmd/kalfa` for the real-CLI case.** It is slower and needs a build step inside
  `go test`.
- **Real sockets for the exact-limit cases.** Kernel buffer sizes make the byte boundary
  nondeterministic.
