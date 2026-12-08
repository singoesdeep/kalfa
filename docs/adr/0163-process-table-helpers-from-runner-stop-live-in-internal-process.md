# 0163. `parseProcessTable`, `descendantsOf` and `listProcesses` from `src/runner/stop.ts` live in `internal/process`

- **Status:** accepted
- **Task:** T1
- **Reversal cost:** moderate

## Context
`src/process/kill-tree.ts` imports `descendantsOf`, `listProcesses` and
`parseProcessTable` from `src/runner/stop.ts`, and the runner imports
`killTree`. TypeScript tolerates that cycle; Go does not. If the helpers
stayed with the runner's stop code, `internal/process` would import
`internal/runner`, which imports `internal/process`.

Two smaller choices were left open by the port:

- `parseProcessTable` reads each field with JavaScript's `Number()`, which
  accepts `0x10`, `1e2`, `+7`, `2.0` and more, and keeps any integer, even
  one beyond 2^53.
- `killTree` on Windows spawns `taskkill` by name, and tests need to make it
  fail.

## Decision
- `internal/process` exports `ParseProcessTable(text) [][2]int`,
  `DescendantsOf(root, table) []int` and `ListProcesses() (string, error)`.
  G3's `runner/stop` port must call these and not keep its own copies.
- `ParseProcessTable` ports `Number()` and `Number.isInteger` exactly
  (unexported `jsNumber`): trim, split on JavaScript whitespace, hex, octal
  and binary prefixes, signed decimals with fraction and exponent,
  `Infinity`, and NaN for the rest, including numeric separators. The one
  narrowing: a value outside the int64 range is dropped, where JavaScript
  would keep an imprecise double. No real pid is that large.
- `DescendantsOf` is breadth first, children in table order, so the order
  equals the TypeScript's (`[101, 103, 102]` for the table in
  `tests/stop.test.ts:429`).
- `ListProcesses` fails with `ps exited with status N[: stderr]`, stderr
  trimmed with `jsstr.Trim`, and `null` for N when ps died by a signal (as
  Node reports it). When ps cannot start, the error is Go's, not Node's
  `spawnSync ps ENOENT`; every caller discards or wraps it.
- `KillTree(p *os.Process, opts)` takes the process, not an `exec.Cmd`, and
  returns nothing. On Windows it starts the package variable
  `TaskkillCommand` (default `taskkill`) with `/PID <pid> /T /F` and stdio on
  the null device, and a goroutine waits for it; a start failure or a nonzero
  exit with `Fallback` calls `p.Kill()` once. Node's check that the child is
  still running is replaced by ignoring `Kill`'s error on a finished process.
- `ShellCommand` builds the command Node's `spawn(command, {shell: true})`
  runs: `/bin/sh -c command` on POSIX, and on Windows `%ComSpec%` (or
  `cmd.exe`) found with `exec.Command`, with `SysProcAttr.CmdLine` set
  verbatim to `<shell> /d /s /c "<command>"`.

## Consequences
- `internal/process` depends only on the standard library and `internal/jsstr`;
  the runner, gates and agents can all import it.
- `stop.ts`'s kill plans (`posixKillPlan`, `treeKillPlan`, `executeKillPlan`,
  `systemTreeKill`) are not here; G3 ports them in `internal/runner` on top of
  these helpers.
- `TaskkillCommand` is a mutable package variable: tests that change it must
  not run in parallel with anything that kills a tree.
- Tests run the Linux path only on a Linux runner (CI); on Windows it is
  compile-checked with `GOOS=linux go vet`.

## Alternatives considered
- **Keep the helpers in `internal/runner` and pass a lister into `KillTree`.**
  Rejected: every caller (gates, agents) would have to construct and inject
  it, for no benefit over owning the code here.
- **A third package just for the process table.** Rejected: it has exactly
  one consumer besides the runner, and that consumer is this package.
- **`strconv.Atoi` for the table fields.** Rejected: it differs from
  `Number()` on inputs such as `2.0` and `0x10`, and the TypeScript is the
  specification.
