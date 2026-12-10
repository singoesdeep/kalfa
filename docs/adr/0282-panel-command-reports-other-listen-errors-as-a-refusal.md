# 0282. `RunPanelCommand` returns only an exit code, and reports a listen error other than a taken port as a `kalfa: ` refusal

- **Status:** accepted
- **Task:** T17
- **Reversal cost:** trivial

## Context
`runPanelCommand` in `src/panel/command.ts` returns a refusal (`kalfa: <message>`, 1) for a
missing repository, a bad `--port` and a `PortInUseError`, and rethrows any other error from
`listen()`. The task asked for a Go `RunPanelCommand(ctx, opts) int`, which has no way to throw.
Earlier ports chose `(int, error)` where the TypeScript throws (ADR 0251, 0255), so the shape was
open.

## Decision
`panel.RunPanelCommand(ctx context.Context, opts panel.CommandOptions) int`. A listen error that is
not a `*PortInUseError` (say, a permission error on the socket) closes the server and goes through
the same `refuse` path: `kalfa: <err>\n` to `Write` and exit 1. `CommandOptions` lists the
`ServerOptions` fields it forwards (Cwd, StateDir, Version, Token, Clock, CLI, Spawner, UI,
Routes) by name instead of embedding `ServerOptions`, because its `Port` is the string as typed
and `ServerOptions.Port` is an int. `kalfa panel` passes `panel.DefaultCLI()` (`os.Executable()`,
ADR 0265) as `CLI`; if that fails the action returns the error, which the CLI prints as
`kalfa: <err>` with 1 (ADR 0248).

## Consequences
Through the CLI the outcome is byte-for-byte what the TypeScript's thrown error produces
(`kalfa: <message>` on stderr, exit 1), since `cmd_panel.go` routes `kalfa: ` lines to stderr. A
caller of `RunPanelCommand` cannot tell an unexpected listen failure from a refusal except by the
message text. A new `ServerOptions` field must be added to `CommandOptions` by hand to reach the
command.

## Alternatives considered
`(int, error)` like `watchRun`: more precise for an embedding caller, but the only caller is the
CLI, which would print the same line, and the task named an `int` result. Embedding
`ServerOptions`: its int `Port` would be shadowed by the string one and silently ignored, which
invites mistakes.
