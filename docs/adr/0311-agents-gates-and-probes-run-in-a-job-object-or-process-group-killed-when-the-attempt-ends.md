# 0311. Run every agent, gate and doctor probe in a Windows job object or a POSIX process group, killed once the attempt has ended

- **Status:** accepted
- **Task:** T1
- **Reversal cost:** moderate

## Context
docs/HANDOFF.md H3c names two gaps. First, processes outlive their attempt.
`process.KillTree` ran only on a timeout or an abort, so anything a builder
started in the background survived a normal end. Second, a kill can miss a
process that is being created. `taskkill /T` lists the tree first, so a
child that `cmd.exe` creates after the listing is orphaned.

The task fixed the mechanism: a job object with
`JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` on Windows, and `Setpgid` with
`kill(-pgid)` on POSIX. Several choices were left open:

- how the suspended process gets resumed;
- whether to take `golang.org/x/sys/windows`;
- when the group is killed;
- whether the timeout and abort paths change.

ADR 0016 had rejected process groups for gates, because they change how
Ctrl-C reaches the gates.

## Decision
- `internal/process` gets `Start(cmd) (*Group, error)` and an idempotent
  `(*Group).Kill()`. Agents (`agents.RunProcess`), gates (`runShell`) and
  doctor probes (`ProbeCli`) call `process.Start` instead of `cmd.Start`,
  and call `group.Kill()` right after `cmd.Wait()` returns. That is the
  single settle point of every attempt, whether it succeeded, failed,
  timed out or was cancelled.
- **Windows:**
  - `Start` creates an unnamed, non-inheritable job object with
    `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`.
  - It ORs `CREATE_SUSPENDED` into the command's existing `SysProcAttr`
    and starts it. `ShellCommand`'s `CmdLine` is kept.
  - It opens the process by pid, which is safe while the process is
    suspended and `cmd` holds its handle, and calls
    `AssignProcessToJobObject`.
  - It then resumes the main thread. `os/exec` closes the thread handle
    that `CreateProcess` returned, so the thread is found with a
    `CreateToolhelp32Snapshot(TH32CS_SNAPTHREAD)` walk and resumed with
    `OpenThread` and `ResumeThread`. These are documented APIs. The
    undocumented `NtResumeProcess` is not used.
  - Every process the command creates is therefore in the job from its
    first instruction.
  - `Kill` calls `TerminateJobObject` with exit code 1, the code
    `taskkill /F` leaves, and then closes the handle. If Kalfa itself
    exits, the closed handle kills the job as well.
- **Windows failure handling:**
  - If the job cannot be created or assigned, the command runs outside any
    job, as before, and `Kill` does nothing.
  - If the resume fails, the suspended process is killed and waited for,
    and `Start` returns the error.
  - The procs are nine hand-written `kernel32` calls through
    `syscall.NewLazyDLL`. No new dependency is added. A test pins the
    struct sizes.
  - `process.JobObjects` is a test-only switch for the no-job path.
- **POSIX:** `Start` sets `Setpgid` (with `Pgid` 0) on the existing or a new
  `SysProcAttr`. `Kill` sends `SIGKILL` to `-pgid` and ignores `ESRCH`.
- **Timeout and abort paths are unchanged.** They still call `KillTree`
  with the same options, so ADR 0016's descendant sweep, ADR 0020's
  fallback and ADR 0287's `-1` exit code still hold. The group kill runs
  after them, once `Wait` has returned.
  - It catches whatever `taskkill /T` missed, including a child created
    during the kill.
  - It catches whatever the agent's POSIX `p.Kill()` (child only) left
    running.
- **Out of scope:** notify hooks and panel jobs still use `KillTree` only.
  `KillTree` is unchanged.
- This record reverses ADR 0016's rejection of process groups as an
  alternative. ADR 0016's decision itself stands.

## Consequences
- After `RunProcess`, `RunGate` or `ProbeCli` returns, nothing the command
  started is still running. The only exceptions are a POSIX descendant
  that called `setsid`/`setpgid` to leave the group, and a Windows command
  that could not be put in a job.
- **The group is killed after `Wait`, not when the leader exits.** A
  background descendant that holds the pipes therefore still costs the
  `StdioDrain` (2 s) before the kill. That is the same bound as before.
  Killing at the leader's exit would need a second waiter on the process.
  It would also cut off the drain window in which a descendant's late
  output still reaches the caller; the gates `handoff` test relies on that
  window.
- **POSIX Ctrl-C:** agents, gates and probes are no longer in the
  terminal's foreground process group, so a terminal Ctrl-C no longer
  reaches them directly.
  - The first Ctrl-C cancels the run, and the cancel path kills them.
  - The second Ctrl-C (`exitProcess(130)`, ADR 0259) would exit Kalfa
    without killing the group, and on POSIX those children would survive
    a hard exit. On Windows the job's kill-on-close ends them anyway.
  - Amended before merge (review finding on T1): `process.Start` records
    every group in a process-wide registry until it is killed, and the
    hard exit calls `process.KillAll()` before `exitProcess(130)`.
- **Pid reuse on POSIX:** a small window remains. Once every member of the
  group is gone, the pgid number can be reused. A new process that then
  made itself a group leader with that number would receive the `SIGKILL`.
  The kill runs immediately after `Wait`, which keeps the window short.
- **Nested jobs on Windows:** these need Windows 8 or later. If Kalfa runs
  inside a job that forbids nested jobs or breakaway, assignment fails and
  the command runs as before.

## Alternatives considered
- **`PROC_THREAD_ATTRIBUTE_JOB_LIST`:** `syscall.SysProcAttr` cannot pass
  it. Using it would mean reimplementing `os.StartProcess` (handle
  inheritance, environment block, pipes) for every caller.
- **`golang.org/x/sys/windows`:** allowed, but it would bring a new
  module and `go.sum` entries for nine calls that are short to write.
  `NtResumeProcess` would be one call instead of a thread walk, but it is
  undocumented.
- **Replacing `KillTree` on the timeout and abort paths with the group
  kill:** this would change exit-code semantics that ADR 0287 pins, and
  the gate's taskkill-failure tests. It would also add nothing to the
  end-of-attempt guarantee, which the after-`Wait` kill already gives.
- **Killing only on timeout or abort, as before:** this does not close
  "processes outlive their attempt".
