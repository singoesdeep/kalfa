# 0337. A gate's server runs in a process group of its own, its start is not on the gate's clock, and its exit before it is ready fails the gate at once

- **Status:** accepted
- **Task:** T6
- **Reversal cost:** moderate

## Context
docs/VISUAL.md V4 lets a gate run against a live server and says the server
"runs in the gate's process group or job object (ADR 0311)". The gate command
gets its group from `process.Start`, which makes a new group for every command
and has no way to add a second one. V4 also leaves open whether waiting for
the server counts against the gate's `timeout_ms`, and what happens when the
server exits while Kalfa waits for it.

## Decision
`internal/gates/serve.go` runs the server; `RunGateIn` owns it.

- **Group.** The server is started with `process.Start` and so has a job
  object or process group of its own, beside the gate command's. One
  idempotent stop runs on every way out: `KillTree` with `Descendants` and
  `Fallback`, wait for `cmd.Wait`, then `group.Kill()`. A server that was
  already waited for is not given to `KillTree`, because its pid may belong to
  another process by then. The stop comes before the declared outputs are
  collected and before the `ServeLog` sink is closed.
- **Clock.** `ready_timeout_ms` starts when the server has started. The gate's
  `timeout_ms` starts with the gate command. `DurationMs` covers both.
- **Early exit.** A server that exits before it is ready fails the gate as
  soon as `cmd.Wait` returns, also while a request is pending. An answer seen
  after the exit came from another process and does not count. After the
  server was ready its exit is ignored and the gate command decides.
- **Order of reasons.** Cancelled, then exited, then not ready in time. With a
  context that is already done the server is not started.
- **Output.** Stdout and stderr share one pipe, which keeps them in the order
  they were written. The tail for a failure is 50 lines of at most 4096 bytes
  each, keeping the end of a longer line. It is read before the server is
  killed, so what a shell prints about the kill is not in it. The heading
  `last 50 lines of its output:` is left out when no server was started.
- **Port.** Taken from a listener that is closed again, and held in a set of
  this process until the gate ends. A failure to get one is reported as a
  server that could not be started.

## Consequences
A slow start does not eat the gate's timeout, and a server that crashes costs
seconds rather than `ready_timeout_ms`. The server also ends if Kalfa dies on
Windows, and on POSIX through `process.KillAll` at a hard exit.

- A gate can take `ready_timeout_ms` plus `timeout_ms`, and holds its slots
  for all of it.
- A `serve.run` that starts the server in the background and returns fails:
  the command exited. While the background process holds the output pipe the
  exit is noticed only after `StdioDrain` (2 s), so one that answers within
  that time counts as ready, and its output is lost after the drain.
- Another program can take the port between the listener closing and the
  server listening. If it answers before the server has exited, the gate
  starts against the wrong server.
- A POSIX server that leaves its group (`setsid`) and whose parent has exited
  survives, as in ADR 0311.
- `ready_url` over https needs a certificate the machine trusts; a
  self-signed one is reported as no answer.
- On Windows, when the job object could not be created and the server's shell
  has already exited, neither `KillTree` nor `group.Kill()` reaches what that
  shell left in the background, so it survives.
- A character split between stdout and stderr writes is decoded wrongly.

## Alternatives considered
- **One group for the server and the gate command.** V4's wording, but
  `process.Start` would need a way to join a group, and `runShell` ends its
  group when the command ends, before the server's output is complete. Two
  groups owned by the same call give the same guarantee.
- **`group.Kill()` alone.** On Windows the job can be absent, and then
  nothing would end the server.
- **Counting the start against `timeout_ms`.** A cold build would then fail a
  gate whose own command is fast, and the message would blame the command.
- **Waiting out `ready_timeout_ms` after an exit**, for commands that
  daemonize. It makes every crash cost two minutes by default.
