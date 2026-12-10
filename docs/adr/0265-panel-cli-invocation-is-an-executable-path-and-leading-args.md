# 0265. The panel's `CliInvocation` is an executable path plus leading arguments, defaulting to `os.Executable()` with none

- **Status:** accepted
- **Task:** T11
- **Reversal cost:** moderate

## Context
`src/panel/route.ts` describes how the panel re-spawns the CLI that is running it as
`{ execPath, execArgv, entry }`: the Node binary, Node's own flags (`--import tsx` under the dev
entry point) and the entry script. A Go binary has no interpreter, no interpreter flags and no
entry script, so those three fields have no direct counterpart, and the task left the Go shape and
its default to be fixed here. Later tasks (the jobs routes and their `Spawner`) build commands from
it, so the shape has to be settled before them.

## Decision
`internal/panel.CliInvocation` is `struct { Path string; Args []string }`. A command is started as
`Path`, then `Args`, then the subcommand and its arguments — the Go form of
`execPath, ...execArgv, entry, ...args`. `DefaultCLI()` returns `os.Executable()` with no `Args`;
`Context.CLI` is set from it by the panel command. `Clock` is `interface{ Now() int64 }` in
milliseconds with `SystemClock` as the real one, and `Context.OnClose` takes `func() error`.

## Consequences
The default is right for the shipped `kalfa` binary and needs no configuration. `Args` keeps room
for a wrapper (e.g. `go run`-style launchers) without changing the type. Downside: under
`go test` or `go run`, `os.Executable()` is the test binary or a temporary build, not `kalfa`, so
any later test that starts a CLI job must inject a `CliInvocation` (a built binary or a fake
spawner) rather than rely on the default. The TypeScript's distinction between interpreter flags
and the entry script is gone; anything that inspected `entry` separately has to look at `Args`.

## Alternatives considered
Keeping three fields (`ExecPath`, `ExecArgv`, `Entry`) for a literal port: two of them would always
be empty in Go and invite misuse. A plain `[]string` argv: loses the obvious "which file is run"
field that the jobs code and error messages want.
