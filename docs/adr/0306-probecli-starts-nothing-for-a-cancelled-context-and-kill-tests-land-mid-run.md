# 0306. `ProbeCli` starts nothing for an already-cancelled context, and its kill tests kill a CLI that is already running

- **Status:** accepted
- **Task:** T1
- **Reversal cost:** trivial

## Context
The first attempt at T1 failed the `go-test` gate in `internal/doctor`, a package T1 does not
touch. A `TestProbeCliTimeoutAndCancel` subtest reported `TempDir RemoveAll cleanup: unlinkat
...\node.exe: Access is denied`. The failure reproduced only under load: the whole suite running
while the doctor test looped. A process dump at cleanup time showed the fake `node.exe` still
running. Its parent `cmd.exe` was gone, and taskkill had exited 0.

On Windows the probe runs `cmd.exe /c node --version`. `process.KillTree` runs `taskkill /PID <cmd>
/T /F`. If the kill lands while `cmd.exe` is still starting the CLI, the CLI can be created after
taskkill has listed the tree. It is then orphaned, which breaks ADR 0243's promise that a hung CLI's
grandchildren are gone when doctor returns. The already-cancelled subtest triggered this every time
it lost the race, because it kills the shell immediately after `Start`. The 500ms timer and deadline
subtests could trigger it under load, when the shell had not yet started the fake after 500ms.

The TempDir failure is the only check that the tree was really killed. If `ProbeCli` killed only the
shell, every result string and the 20s bound would still pass. The fix therefore could not be to
make leftover fakes disappear on their own.

## Decision
- **Product:** `ProbeCli` checks `ctx.Err()` before `Start`. If the context is already done, it
  returns `{Found: true, Error: "probe cancelled: " + err}` without starting anything, as
  `exec.CommandContext` does. The result is the one ADR 0243 already pinned.
- **Regression test:** the subtest "starts nothing for an already-cancelled context" calls
  `ProbeCli` with `process.TaskkillCommand` set to a do-nothing: the test binary exits 0 when run as
  `/PID ...`. It asserts the fake never started, using a marker file the fake writes at start
  (`KALFA_DOCTOR_FAKE_READY`). Without the fix, the probe hangs for the fake's full minute and the
  marker appears, so the subtest fails.
- **Harness:** the mid-run subtests make the kill land on a fake that is already running. The
  cancel subtest cancels when the marker appears. The timeout and deadline subtests fire after 3s
  instead of 500ms. All three then require the marker to exist, so a kill that landed before the CLI
  existed fails the test instead of testing nothing. Their assertions, the 20s bound and the TempDir
  leak check are unchanged.

A mutation check confirmed the leak check still works: with `KillTree` replaced by
`cmd.Process.Kill()`, all three mid-run subtests fail on the TempDir cleanup.

## Consequences
- The doctor kill tests stopped failing at random under the full suite. They are about 5s slower,
  because two of them wait 3s.
- With a cancelled context, a missing binary now reports `Found: true` with the cancellation error
  instead of `Found: false`. A caller that has already cancelled was not going to act on the result,
  and no test pinned the old behaviour.
- **Residual race:** a timeout or cancel that lands while the Windows shell is still spawning the CLI
  can still orphan it. It is much less likely now, but `taskkill /T` cannot close the gap.
  Closing it needs `KillTree` to own the tree, for example with a Job Object assigned at spawn. That
  change touches every `KillTree` caller and is left to later work. ADR 0243's "grandchildren are
  gone" is true only once the CLI has started.

## Alternatives considered
- **Retrying the binary's removal in a test cleanup:** this was tried first and disproved. The file
  stayed locked for the whole 10s because the process was alive, not because the image was slow to
  release. `testing` already retries Windows removal for 2s.
- **A fake that exits when its parent shell dies, or a cleanup that kills leftover fakes:** either
  would pass with a `ProbeCli` that kills only the shell, which removes the only check on ADR 0243's
  tree kill.
- **A Job Object in `internal/process` now:** this is the real fix for the residual race. It is too
  large for a task about moving the panel UI.
