# 0238. `RunAutopilot` takes a context as its signal, returns errors where the TypeScript throws, and reads optional settings through pointers

- **Status:** accepted
- **Task:** T11
- **Reversal cost:** moderate

## Context
`src/auto/index.ts`'s `runAutopilot` takes an `AbortSignal`, throws for refusals
before a chain starts, catches whatever `advance()` throws, and reads its
options with JavaScript's optional semantics. Go has none of these. Some
choices were open:

- how to port `signal.aborted` when the stop watch (ADR 0237) follows its
  parent context through `context.AfterFunc`, which runs on another goroutine.
  The TypeScript signal aborts synchronously with its parent.
- how to port the many internal calls that throw in the TypeScript and return
  errors in Go (`journal.event`, `saveChain`, `lock.setRunId`, `isInside`,
  `readRunRecord`, git calls).
- how to port `Partial<AutopilotConfig>`, where `max_cost_usd: null` and an
  absent `max_cost_usd` differ.
- how to port `AutopilotSchema.parse` and `PlanSchema.parse`, which throw a
  `ZodError` whose message is the issues as JSON.
- what type `onChainEvent` takes. The `journal` package exports no event
  type: its callback is `func(map[string]any)`.

## Decision
- `RunAutopilot(ctx, opts)` takes the TypeScript `signal` as `ctx`, and `nil` is
  allowed. Every `stopRequest.signal.aborted` read is one helper that is true
  when either `ctx` or the watch's `Context()` is done. A cancel is therefore seen
  as soon as it happens, as in the TypeScript. The context handed to
  `Options.Run` (the runner) is the watch's `Context()`, the TypeScript's
  `signal: stopRequest.signal`.
- Errors follow the position of the TypeScript `throw`:
  - Everything before `advance()` returns `(AutoSummary{}, err)`: the lock,
    reading the run record, the resume lookup, loading the plan, the settings,
    the start point, the first `saveChain`, and the `auto_start` write.
  - Any error inside `advance()` becomes the stop that the TypeScript `.catch`
    builds: `interrupted` while `chain.phase` is `run`, otherwise
    `followup_failed`, with the error's text as the detail.
  - An error from the round's run (`executeRound`) takes the inner catch:
    the tasks are captured, the findings are collected best effort, and the
    round is marked `interrupted`.
  - Errors from `end()` (the report, the chain save, the `auto_end` write) are
    returned to the caller. The stop watch is still closed and the lock
    released, through `defer`.
- `Options.Followup` returns `(int, error)`. A non-nil error is the TypeScript
  `followup()` throwing out of `commitFollowup`, and it is checked before the
  abort check.
- `Settings` holds one pointer per autopilot key; nil means absent. `max_cost_usd`
  is `MaxCostUsd *float64` plus `MaxCostUsdSet bool`: when the flag is set and
  the pointer is nil, the value is null. The merged object
  `{...config.autopilot, ...settings}` is built as a raw map and validated with
  `config.ParseAutopilot`. The `??=` fallback to `policy.max_chain_cost_usd`
  then applies, as in the TypeScript.
- Where `AutopilotSchema.parse` or `PlanSchema.parse` throws, the error text is
  `validation.FormatValidationErrors(issues)`, not zod's JSON (the precedent is
  ADR 0230). A `JSON.parse` failure keeps Go's text (ADR 0158).
  - `chain.plan` is validated again through `plan.ParsePlan` before round zero
    runs, because `state.ChainState` decodes it without validation.
- `Options.OnChainEvent` is `func(map[string]any)`, the callback type
  `journal.New` takes.
- `StartPoint` is a pointer; nil is absent. A set `StartPoint.BaseBranch` is
  recorded as given, the empty string included, as `!== undefined` does.
- `InterruptedStop` and the provider-unavailable check match the letters
  case-insensitively in ASCII only. JavaScript's `i` flag without `u` does not
  fold `ſ` or the Kelvin sign, and Go's `(?i)` would.

## Consequences
- Callers cancel a chain with a context. A test that cancels inside a seam and
  then needs the runner itself to see the abort must wait on the context the
  seam was handed, because the watch's context is cancelled asynchronously.
- Error text for invalid settings or plans held in chain state differs from the
  TypeScript's `ZodError` JSON. Only the condition matches.
- An `end()` that fails returns an error after the chain state may already be
  saved, as the TypeScript throw does.
- `shellArg` and `missingPlanMessage` are ported in full, but nothing in this
  task's tests reaches them. The resume tests come in the next task.

## Alternatives considered
- Checking only the watch's context: this races in the cases where a seam
  cancels and autopilot checks `aborted` right afterwards, for example
  `commitFollowup` after the follow-up returns.
- Making the watch's context a child of `ctx`: ADR 0237 rules this out, because
  `Close` would then cancel it.
- Rendering zod's JSON issue list by hand: a large amount of code for error
  paths no test reaches, and ADR 0230 already accepted the issue list.
- `MaxCostUsd **float64` for null versus absent: a double pointer is harder to
  read and to fill in than a flag.
