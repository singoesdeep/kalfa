# 0293. Keep `t.Parallel()` on every runner test that writes no process-wide state; the three that do stay sequential

- **Status:** accepted
- **Task:** T5
- **Reversal cost:** trivial

## Context
A review finding on the T7 port run flagged the `t.Parallel()` calls that
ADR 0228 added to eleven `internal/runner` test files. The finding cites
"ADR 0222", but 0222 is about `internal/followup`. The record that covers
these calls is 0228. T5's acceptance criterion requires `t.Parallel()` only
where a test shares no global state (cwd, environment or process-wide
hooks), and requires `go test -race ./internal/runner/` to pass. It was not
settled whether the calls ADR 0228 added meet that criterion, or whether
some of them should be removed.

## Decision
Audit the calls and keep them all. No runner test changes. The audit
covered every `internal/runner/*_test.go` file:

- **Working directory:** no test calls `os.Chdir`. The fixtures under
  `tests/fixtures/state`, reached through the relative `chainFixtures` path,
  are only read.
- **Environment:** only `fakeProvider` sets the environment (`PATH` and the
  fake-CLI variables), through `t.Setenv`. It is reached only from the three
  sequential tests that ADR 0228 names. Go panics on `t.Setenv` in a
  parallel test, so this rule enforces itself.
- **Process-wide hooks:** `internal/runner` has no package-level variable
  that tests reassign. No runner test assigns another package's exported
  variable, with one exception: the subtest "schedules a zone-less Codex ISO
  reset in the runner local zone" swaps `time.Local` and restores it in its
  `t.Cleanup`. It runs inside `TestProviderCodexFailures`, which is one of
  the three sequential tests. Parallel top-level tests stay paused at
  `t.Parallel()` until every sequential test has returned, so they never see
  the swapped zone.
- **Shared package values:** `testBinary`, `chainFixtures`, `failingGate`
  and `noBad` are only read.
- **Files:** after a full run, `git status --porcelain` showed nothing new
  or changed. No test wrote outside its own `t.TempDir()`.

`CGO_ENABLED=1 go test -race -count=1 ./internal/runner/` reports `ok`.

## Consequences
- The runner suite keeps the runtime that ADR 0228 bought it.
- `TestProviderCodexFailures` now has two reasons to stay sequential: it
  calls `fakeProvider` (`t.Setenv`), and it swaps `time.Local`. If its
  provider scripting is ever reworked so that it no longer needs `t.Setenv`,
  it still must not become parallel while it swaps `time.Local`. Nothing
  enforces this, because Go does not panic on that swap.
- Any new runner test that writes the environment, the working directory,
  `time.Local` or any other process-wide value must stay sequential.

## Alternatives considered
- **Remove `t.Parallel()` from the runner tests:** this would bring back the
  roughly 240s suite runtime that pushed the gate past its limit (ADR 0228),
  and the audit found no test that needs it removed.
- **Move the `time.Local` subtest into its own sequential top-level test:**
  this would have the same effect, but it moves code that is already safe,
  and the task forbids unrelated diffs.
