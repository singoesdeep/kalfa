# 0211. The Go runner is `New(Options)` and `Run(ctx) (RunSummary, error)`, with ordered-field events, errors in place of throws, and `ProviderWait` built in `Run`

- **Status:** accepted
- **Task:** T6
- **Reversal cost:** moderate

## Context
`src/runner/runner.ts` is a class built from `RunnerOptions` whose `run()`
returns a `Promise<RunSummary>` and throws on failure. Several parts of it do
not carry over to Go as written:

- the abort signal is `opts.signal`, an `AbortSignal`;
- `RunnerEvent` is a discriminated union of object literals, and the CLI,
  `status --watch` and the journal all depend on their key order and on
  undefined keys being absent;
- every git, store, journal, board and ADR call can throw, and a throw ends
  the run;
- the constructor builds `ProviderWait` with `opts.signal`, but in Go the
  cancellation arrives as the `context.Context` given to `Run`, after `New`;
- `ProviderWait`'s report and charge callbacks have no way to fail in the Go
  port (`internal/agents`, ADR 0202), but they write to the journal and the
  store, which can.

## Decision
- `Options` has `Cwd`, `WorkDir`, `Config config.Config`, `Plan plan.Plan`,
  `PlanPath`, `RunID`, `Store *state.StateStore`, `Journal *journal.Journal`,
  `Artifacts *state.ArtifactStore`, `OnEvent func(Event)`,
  `MakeInvoker func(role string) agents.Invoker` (role `builder` or
  `reviewer`), `ProviderClock agents.ProviderClock` and
  `MakePlanner func() agents.Invoker`. An empty `WorkDir` is `Cwd`. Without
  `MakeInvoker` the builder is `agents.NewAgentInvoker(cfg.Agents.Builder,
  cfg.Pricing)`.
- `New(opts Options) *Runner` and
  `(r *Runner) Run(ctx context.Context) (RunSummary, error)`. `ctx` is the
  TypeScript `AbortSignal`: "aborted" is `ctx.Err() != nil`, and `ctx` is
  what agents and gates are run with.
- `RunSummary` has `Counts map[state.TaskStatus]int`, `CostUsd`, `Branch`,
  `BaseCommit` and `StoppedEarly`; an empty string is the TypeScript's absent
  field.
- `Event` is `struct{ Type string; Fields []journal.Field }` with
  `Get(key) (any, bool)`. Fields follow the TypeScript object literal's key
  order, and a field whose TypeScript value would be undefined is left out.
  The same rule holds for every `Journal.Event` call: undefined is an omitted
  `Field`, never a nil `Value`, because `JSON.stringify` drops it. Nested
  literals keep their order through small structs with JSON tags in
  TypeScript order (`gates_done` results) or a `*jsstr.Object` (`run_end`
  counts: pending, running, done, blocked, skipped).
- Where the TypeScript throws, the Go function returns the error and `Run`
  returns it, ending the run at that point, as the throw does.
  `ProviderPaused` is an error too: `runTaskAttempts` returns it and
  `runTask` catches it with `errors.As`.
- `ProviderWait` is built at the start of `Run`, from `Run`'s context, not in
  `New`. Its report writes the journal (`provider_wait`: provider, taskId,
  message, waitMs and retryAt when set; `provider_unavailable`: provider,
  taskId, reason) and emits the same fields as an `Event`.
- The report and the provider charge (`noteCost`, `AddTaskCost`) drop their
  write errors, because their callbacks cannot return one. A journal or
  state file that cannot be written fails the next write the runner makes
  itself.
- Builder `command_start`, `command_finished` and `phase` events are
  journalled and emitted as in the TypeScript. An error writing
  `command_started` from inside `OnSpawn` is kept and returned once the
  invocation ends.

## Consequences
- Callers (the CLI in G5, tests) cancel a run by cancelling the context, and
  have to check the error as well as the summary.
- An `Event` consumer reads fields by key with `Get`, or walks them in order.
  It gets no static typing per event type. In exchange the emitted shape is
  the TypeScript's, key for key.
- A `Runner` is meant to be run once. `Run` sets the provider wait and the
  context on it.
- Lost write errors from the two callbacks are a small difference from the
  TypeScript, where such a throw would reach the invocation. It only matters
  when the state directory has become unwritable, and then the next write
  reports it.

## Alternatives considered
- **One Go struct per `RunnerEvent` variant.** Rejected. It means about 30
  types and a sum-type interface, it is harder to keep in key order with
  undefined omission, and every later task (lanes, review, replan) would add
  more.
- **`New(opts) (*Runner, error)` building `ProviderWait` with
  `context.Background()`.** Rejected. A user abort during a provider wait
  would then not stop the wait, which the TypeScript does.
- **Panicking on write errors and recovering in `Run`.** Rejected as
  un-idiomatic, and it hides which calls can fail.
