# 0261. `kalfa plan` and `kalfa spec` build their planner through a replaceable package variable, `newPlannerInvoker`

- **Status:** accepted
- **Task:** T9
- **Reversal cost:** trivial

## Context
tests/planner-config.test.ts stubs the planner with
`vi.spyOn(AgentInvoker.prototype, 'invoke')` and reads the agent config each
invoker was built with. Go has no prototype to patch, and `cli.Run` takes no
invoker: `plannerInvoker` builds an `*agents.AgentInvoker` itself. The task
allowed either a Go stub or a fake `claude` on PATH (ADR 0260), but the cases
also need a codex planner and must observe the exact `config.Agent` built,
which a fake CLI can only infer from argv.

## Decision
`internal/cli/planner.go` declares
`var newPlannerInvoker = func(agent config.Agent, pricing map[string]config.Price) agents.Invoker`,
defaulting to `agents.NewAgentInvoker`. `plannerInvoker` is the only caller.
Tests assign it (restoring it in `t.Cleanup`) with a stub that records the
agent and prompt and returns a canned `types.AgentRun`, as the
internal/planning tests stub `agents.Invoker`. This follows the
`exitProcess` seam of ADR 0259.

## Consequences
The ported cases compare the built agent with `planning.PlannerAgent(...)`
by `reflect.DeepEqual`, the analogue of `toEqual`. Tests that replace the
variable cannot run in parallel with each other; none of `internal/cli`'s
tests call `t.Parallel` today. The real subprocess path of the planner is not
exercised by these tests; it is covered by `internal/agents`.

## Alternatives considered
- A fake `claude`/`codex` binary on PATH (ADR 0260): exercises more of the
  stack but cannot show the agent's fields directly, needs a codex stand-in
  too, and is slower.
- A field on `Env`: widens the public `cli.Env` for a test-only need.
