# 0026. `kalfa panel` is a function taking an AbortSignal; the CLI only wires Ctrl-C to it

- **Status:** accepted
- **Task:** P1
- **Reversal cost:** trivial

## Context
The acceptance criteria require that `kalfa panel` exits 0 on SIGINT, tested, and CI runs on
Windows, where a child process cannot be sent SIGINT (`kill('SIGINT')` terminates it without running
handlers). The task also asks that the commander program be importable without parsing `process.argv`.

## Decision
`src/panel/command.ts` exports `runPanelCommand({ cwd, port, write, signal, ... })`, which does the
git-repository check, port validation, listening, printing the URL and the "Ctrl-C stops the panel. It
does not stop a run." line, and on `signal` abort closes the server and resolves 0 (1 on a refusal).
The commander action in `src/cli/program.ts` aborts the signal on SIGINT and SIGTERM and calls
`process.exit` with the result. Tests drive `runPanelCommand` in process on both platforms, plus a
POSIX-only subprocess test that sends a real SIGINT through `src/cli/main.ts`.

`src/cli/main.ts` was split: `src/cli/program.ts` exports `buildProgram()` (a fresh `Command` per
call) and `fail()`; `main.ts` is the entry point that builds, parses and catches. The version string
moved to `src/version.ts` so `--version` and the panel's ping report the same value.
`tests/operator-docs.test.ts` read `main.ts` as text to find command definitions; its `MAIN`
constant now reads `program.ts`, with every assertion unchanged.

## Consequences
The real signal path on Windows is untested; it is three lines. Text-level tests of the CLI must look
in `program.ts`. P3 can compare its catalog with `buildProgram().commands`.

## Alternatives considered
Keeping everything in `main.ts` and parsing only when it is the entry module (`import.meta.url`
compared with `process.argv[1]`): fragile through npm's bin shims and symlinks. Sending CTRL_C events on
Windows: needs a console-sharing child and is unreliable in CI.
