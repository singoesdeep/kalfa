# 0219. A timed-out notify hook has its whole process tree killed, and `Notify` settles through `exec.Cmd.WaitDelay`

- **Status:** accepted
- **Task:** T1
- **Reversal cost:** trivial

## Context
On timeout, `src/cli/notify.ts` runs `child.kill('SIGKILL')` and resolves
right away. It never waits for `close`. The child is the shell
(`shell: true`), so the real hook is a grandchild. Node does not care
whether that grandchild survives, because the promise has already settled.
Go's `cmd.Wait` does care: it blocks until the copy goroutine for stderr
sees EOF. A grandchild that still holds stderr open keeps `Notify` from
returning, and an unattended run must not hang on its notification. The
gate runner had this problem first and solved it (ADRs 0016, 0020, 0167).

## Decision
- When `timeout_ms` passes, `Notify` sets a timed-out flag under a mutex,
  then calls `process.KillTree(cmd.Process, KillTreeOptions{Descendants:
  true, Fallback: true})`. On POSIX that kills every descendant `ps` lists,
  then the shell. On Windows it runs `taskkill /T /F`, and kills the shell
  itself if taskkill fails.
- `cmd.WaitDelay = process.StdioDrain` (2 s). If something survives the
  kill and holds stderr, `Wait` still returns. `exec.ErrWaitDelay` counts
  as a normal exit.
- `Notify` returns after `Wait`. The flag decides the result: a timeout
  that fired before settling wins over any exit code, the same as the
  TypeScript's `settled` guard. The warning is
  `notify command timed out after <timeout_ms>ms`.

## Consequences
- `Notify` returns within roughly `timeout_ms` plus the time a kill takes,
  plus at most the 2-second drain. It is not instant at the deadline the
  way the TypeScript is. The test allows timeout + 5 s.
- Unlike the TypeScript, the hook's children are killed too. A hook that
  forks a long-lived daemon and then hangs loses the daemon.
- The drain also applies when there is no timeout, and there it diverges
  from the TypeScript. Take a hook whose shell exits in time but leaves a
  background process holding stderr (`mydaemon &`):
  - **TypeScript:** `close` waits for stderr to close, so `notify` stays
    pending until `timeout_ms`. It then reports `timed out after <n>ms`.
  - **Go:** two seconds after the shell exits, `WaitDelay` closes the pipe
    and `ErrWaitDelay` is treated as a normal exit. `Notify` returns `""`
    or `exited <code>: …`. The stderr may be cut short, and the survivor is
    not killed.

  Without the drain, that case would hang forever, not stop at the
  timeout. Once the shell is reaped, `KillTree` finds no descendants on
  POSIX, and `taskkill /PID` fails on Windows. The code is marked
  `// TODO(port): ADR 0219`.
- On POSIX the descendant sweep depends on `ps`. Without `ps`, only the
  shell dies and the drain bounds the wait.

## Alternatives considered
- **Kill only the shell, like `child.kill`.** On Windows and in the
  `sh -c` case, the grandchild keeps stderr open and `Wait` blocks until
  the hook ends by itself, or until the drain. Every timeout would also
  leave an orphan running.
- **Return at the deadline without waiting, from a goroutine.** That is
  closer to Node's timing, but it leaks a goroutine and a process that
  nothing ever reaps.
- **Exact parity: an own `os.Pipe` for stderr, settling on exit plus EOF or
  the timer.** That reproduces the TypeScript's timeout for a background
  process that holds stderr. Then the timer, not `Wait`, decides when the
  call returns, and the tree kill must still find the orphan, which it no
  longer can once the shell is gone. It is more code and more risk for a
  hook pattern (backgrounding while holding stderr) that the
  documentation does not suggest. Rejected for now. The TODO marks where
  to change it.
