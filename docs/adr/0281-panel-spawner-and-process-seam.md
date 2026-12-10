# 0281. Jobs start through a `Spawner` returning a `Process` with its own pipes, and `Wait` returns at exit

- **Status:** accepted
- **Task:** T16
- **Reversal cost:** moderate

## Context
The TypeScript injects `spawner(execPath, args, SpawnOptions) => ChildProcess` and relies on the
`ChildProcess` events:
- `exit` fires when the process ends.
- `close` fires once its pipes have ended too.
- `error` fires when the spawn fails.
- `pid` is `undefined` for a fake.

Spawn options are Node's `stdio` array, `detached`, `shell` and `windowsHide`. Go has no event
emitter. `exec.Cmd.StdoutPipe` closes the read end when `Wait` returns, which can drop trailing
output. Reading to EOF first can hang on a grandchild that holds the pipe. The task asked for a
`Spawner` seam on `Context`, with a `Process` that exposes pid, stdin, stdout, stderr, `Wait` and
`Kill`.

## Decision
- The seam is `type Spawner func(name string, args []string, opts SpawnOptions) (Process, error)`,
  set as `Context.Spawner` and `ServerOptions.Spawner`, or as `JobDeps.Spawner`. When it is nil the
  jobs use `DefaultSpawner`.
- `SpawnOptions` is `{Dir, Stdin bool, Detached bool, Output *os.File, Env []string}`.
  - `Output` set means stdout and stderr both go to that file, which is a detached job's log.
    Otherwise both are piped.
  - Stdin is piped only when `Stdin` is set, and is the null device otherwise.
  - `Env` nil inherits. The jobs never set it; it exists for test stand-ins.
- `Process` is `Pid() (int, bool)`, `Stdin() io.WriteCloser`, `Stdout() io.ReadCloser`,
  `Stderr() io.ReadCloser` (each nil when not piped), `Wait() (ExitStatus, error)` and `Kill()`.
  - `ExitStatus` is `{Code *int; Signal *string}`, which is Node's `(code, signal)`.
  - A `Wait` error is a failure to wait, not an exit.
- `DefaultSpawner` starts the process with `exec.Command`, never through a shell.
  - It makes its own `os.Pipe`s, so `Wait` returns at the child's exit and the job's readers decide
    when output has ended.
  - A piped job finishes when both readers reach EOF (Node's `close`), or `process.StdioDrain`
    after the exit, whichever comes first. A detached job finishes at its exit, after a last read
    of its log.
  - `Kill` is `process.KillTree` with `Descendants` and `Fallback`.
  - On Windows it sets `HideWindow`, with `CREATE_NO_WINDOW` for piped jobs and
    `DETACHED_PROCESS|CREATE_NEW_PROCESS_GROUP` for detached ones. On POSIX, detached jobs get
    `Setsid`.
  - On POSIX, a signal death reports the Node-style name (`SIGKILL`) and a nil code.
- Spawn errors keep Go's text (`exec: "x": executable file not found …`) in place of Node's
  `spawn x ENOENT`. The job becomes `failed` with that `error`, as when the TypeScript's spawner
  throws or emits `error` without a pid.

## Consequences
Fakes can script output, exit and errors without real processes, and pid-less fakes can never be
killed by mistake. A grandchild that holds the pipes past the drain leaves a reader goroutine
blocked until it exits, as `exec.Cmd.WaitDelay` would. `job.error` text differs from Node's
wording. There is no `unref`: the panel's waiter goroutine never keeps the Go process alive, so
nothing is lost.

## Alternatives considered
- **`exec.Cmd` with `io.Writer` stdout and `WaitDelay`**, as `internal/agents` does. This needs no
  reader goroutines, but leaves nothing for a fake `Process` to plug into, and hides when the
  process exited.
- **An event-emitter interface that mirrors `ChildProcess`.** This is more surface for no gain in
  Go.
