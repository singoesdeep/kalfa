# 0264. `kalfa auto` and `kalfa run` build their agents through a nil-by-default package variable, `newRunInvoker`

- **Status:** accepted
- **Task:** T10
- **Reversal cost:** trivial

## Context
tests/auto-cli.test.ts stubs `AgentInvoker.prototype.invoke`. Because it
patches the prototype, the stub covers every agent in the process: the
builder and reviewer of each autopilot round, and also those of the plain
`kalfa run` that two of its cases call afterwards ("adds status metadata…",
"resumes a stopped follow-up round…"). Some of the stubs block until the run
is aborted, and they need the invocation's cancellation.

`internal/auto`'s tests stub through `runner.Options.MakeInvoker`, set in
their `Options.Run`. `cli.Run` gives no access to that seam: `kalfa auto`
builds its own `Run` callback, and `kalfa run` builds its own
`runner.Options`. A fake `claude` on PATH (ADR 0260) cannot block on
cancellation. It also cannot tell builder from reviewer without parsing
argv, and it is far slower over 20 autopilot invocations.

## Decision
`internal/cli/auto.go` declares
`var newRunInvoker func(role string, run runner.Options) agents.Invoker`. It
is nil in production.

`withTestInvoker(run)` sets `run.MakeInvoker` to call it when it is non-nil,
and otherwise leaves the options untouched. Both `kalfa auto`'s round `Run`
callback and `runAction` pass their options through `withTestInvoker` before
`runner.New`.

Tests set the variable and reset it to nil in `t.Cleanup`. This follows
`newPlannerInvoker` (ADR 0261) and `exitProcess` (ADR 0259).

## Consequences
- The ported cases drive the real autopilot, runner, git worktrees, stop
  requests and notify hooks. Only the agent subprocess is replaced.
- A non-nil `MakeInvoker` also switches off the runner's real replanner
  (`MakePlanner` stays nil), as it does in `internal/auto`'s tests.
- Tests that set the variable cannot run in parallel with each other. No
  `internal/cli` test calls `t.Parallel`.
- The production path has one nil check per run.

## Alternatives considered
- **A fake `claude` binary (ADR 0260).** It cannot wait on the run's context,
  and it cannot easily tell roles apart.
- **A field on `cli.Env`.** This widens the public API for a need that only
  tests have.
