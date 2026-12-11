# 0239. `Options.OnRoundStart` returns an error, and an error fails the round as a run that threw does

- **Status:** accepted
- **Task:** T12
- **Reversal cost:** trivial

## Context
In `src/auto/index.ts`, `executeRound` calls `opts.onRoundStart?.(options, workspace)`
inside the same `try` as `await run(options)`. A throwing callback therefore
takes the same path as a runner that throws: the `failed` notification is sent
with the error text, the error is rethrown, and `advance()`'s inner catch marks
the round `interrupted` with the error as the detail. The test
`reconciles an unjournaled running round on resume` depends on this: its second
invocation's `onRoundStart` throws `interrupted again`.

ADR 0238 ported `OnRoundStart` as `func(runner.Options, runner.Workspace)`, with no
way to fail. Nothing outside `internal/auto/autopilot.go` used it.

## Decision
`OnRoundStart` is `func(runner.Options, runner.Workspace) error`. `executeRound`
calls it, and calls `Options.Run` only when it returns nil. A non-nil error from
either one goes through the same branch: `announce("failed", err.Error())`, then
the error is returned. `advance()` then captures the tasks and marks the round
`interrupted` with the error text as the detail, as it does for a runner error.

## Consequences
- Every `OnRoundStart` must return a value, usually `nil`. The CLI (G5) has to
  follow this when it wires the callback.
- A callback cannot fail a round without the `failed` notification being sent,
  which is the TypeScript behaviour.

## Alternatives considered
- Recovering a panic from the callback: this would port "throw" literally, but
  using panics for control flow is not idiomatic Go. It would also catch real
  programming errors.
- Leaving the signature alone and making the test fail through `Options.Run`
  instead: the path is the same, but the test would no longer exercise
  `onRoundStart`, and the port would still have no way to express a throwing
  callback.
