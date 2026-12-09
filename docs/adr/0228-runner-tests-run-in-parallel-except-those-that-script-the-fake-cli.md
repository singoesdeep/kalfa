# 0228. Run `internal/runner`'s top-level tests in parallel, except those that script the fake provider CLI

- **Status:** accepted
- **Task:** T7
- **Reversal cost:** trivial

## Context
`internal/runner` imports `internal/planning`. Any change to planning
invalidates the runner's cached test result, so the `go test ./...` gate has to
run the whole runner suite again. That suite ran its tests one after another
and took about 240s on an idle machine. It creates temporary git repositories
and starts many `git` processes, which are slow on Windows. Under the gate's
load (every package's tests at once, plus other task worktrees on the same
machine), it went past the gate's 600s limit. T7's first attempt failed that
way, with every package that finished reporting `ok`. Earlier tasks that did
not touch the runner's dependencies got a cached runner result, so they never
saw the problem.

## Decision
Every top-level `Test*` function in `internal/runner` starts with
`t.Parallel()`, except the three that reach `fakeProvider`. `fakeProvider` sets
`PATH` and the fake-CLI variables with `t.Setenv`, and Go refuses `t.Setenv` in
a parallel test. Those three are:
`TestProviderStopsOnTheRealClaudeOAuthResultAndResumesTheSameRun`,
`TestProviderStopsAtTheWaitLimitWithoutConsumingAnAttempt` and
`TestProviderCodexFailures`, which calls it through `codexFailureHarness`.
Go runs the sequential tests first and starts the parallel ones only after they
return, so the environment those three set is restored before any parallel test
starts. Subtests still run one after another inside their parent test. No
assertion was changed.

On an idle machine the runner suite now takes about 80s, and all of
`go test -count=1 ./...` takes about 92s.

## Consequences
- The gate has room to spare again when planning, agents, state or anything
  else the runner imports changes.
- A new runner test that scripts the fake CLI (or calls anything that does)
  must not call `t.Parallel()`. Go panics at once if it does, so the mistake
  cannot go unnoticed.
- Parallel runner tests must not share mutable state. Today they share only
  read-only package values (`testBinary`, fixtures read from `tests/fixtures`,
  `failingGate` and `noBad`, which are only read). A test that writes to
  a shared value, or to a path outside its own `t.TempDir()`, would now race.
- This change touches test files outside T7's package. It is a test-harness
  change only: no production code in `internal/runner` changed.

## Alternatives considered
- **Leave it and rerun the gate.** Attempt 1 already failed this way. The
  suite's runtime does not depend on T7's code, so it would fail again whenever
  the machine is busy.
- **Raise the gate's timeout.** The gate is defined outside this repository's
  tests and is not this task's to change.
- **Move the new planning code into a package the runner does not import.** The
  task fixes these names in `internal/planning`, and later tasks call them there.
- **Make subtests parallel too.** That would save more time, but many subtests
  share a parent's setup and some depend on running in order. Top-level
  parallelism already brought the suite well under the limit.
