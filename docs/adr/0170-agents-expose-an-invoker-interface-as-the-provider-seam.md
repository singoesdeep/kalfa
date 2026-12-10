# 0170. `internal/agents` exposes an `Invoker` interface as the provider seam, with the context as the abort signal

- **Status:** accepted
- **Task:** T5
- **Reversal cost:** moderate

## Context
In the TypeScript, `AgentInvoker` (`src/agents/provider.ts`) is a concrete
class. Tests replace it by passing `makeInvoker` factories that return any
object with `provider`, `label` and `invoke`, which works because TypeScript
types are structural. Go needs a named seam for the runner, reviewer and
planner ports to depend on before the real claude/codex subprocess invoker
is ported. `InvokeOptions` also has optional members (`systemPrompt`,
`outputSchema`, `maxBudgetUsd`, `onSpawn`'s `pid`) and an `AbortSignal`,
and the TypeScript does not say how they look in Go.

## Decision
- `agents.Invoker` is an interface with `Provider() string`, `Label() string`
  and `Invoke(ctx context.Context, prompt string, opts InvokeOptions) (types.AgentRun, error)`.
  A test stub is any value implementing it. The real invoker, in a later
  task, is one more implementation.
- The `AbortSignal` is the `ctx` argument. Cancelling it aborts the run.
- `InvokeOptions` keeps the TypeScript members in order: `Cwd`,
  `SystemPrompt` (empty means absent), `OutputSchema any` (nil means absent;
  a `json.RawMessage` is passed through), `MaxBudgetUsd *float64` (nil means
  no ceiling), `DenyCommands []string`, and the callbacks `OnSpawn(SpawnInfo)`,
  `OnOutput(stream, chunk string)` and `OnToolEvent(types.ToolEvent)`. A nil
  callback is absent.
- `SpawnInfo{CommandLine string; Pid int}` uses `Pid` 0 for an absent pid.
- `Invoke` returns an `error` beside the `AgentRun`. It is for failures the
  TypeScript `invoke` would reject with (throw). A provider failure is still
  reported in `AgentRun.ProviderFailure`, not as an error.

## Consequences
- Callers and tests depend on a small interface and can stub it without
  spawning anything.
- An empty `SystemPrompt` cannot be told apart from an absent one. The
  TypeScript only ever appends a present prompt, so an empty one adds
  nothing either way.
- `Pid` 0 as "absent" relies on no real child having pid 0, which holds on
  every supported platform.
- The real invoker must honour `ctx` the way the TypeScript honours the
  signal, including the tree kill.

## Alternatives considered
- A struct of function fields instead of an interface. It makes stubs
  shorter but is unidiomatic, and a nil field would panic at call time.
- Keeping a separate `Signal` field in `InvokeOptions`. Go code passes
  cancellation through `context.Context`; two channels would have to be
  merged at every call.
- `*string` for `SystemPrompt`, per ADR 0156's nil-pointer convention. The
  task asks for a plain string, and empty and absent behave the same.
