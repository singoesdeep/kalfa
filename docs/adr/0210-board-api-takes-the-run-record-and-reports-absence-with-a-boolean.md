# 0210. `internal/board` takes `*state.RunRecord` everywhere, reports "no caveat" with a boolean, and `WriteBoard` returns its error

- **Status:** accepted
- **Task:** T4
- **Reversal cost:** trivial

## Context
`src/board/board.ts` has four signatures that do not carry over to Go as
written:

- `costLabel(totalUsd, run, format = usd)` takes a
  `Pick<RunRecord, 'costIncomplete' | 'costEstimated'>` and an optional
  formatter. Its callers (`status.ts`, `watch.ts`, `run-prose.ts`) all pass
  a whole run record. The tests pass object literals such as `{}` and
  `{ costEstimated: true }`.
- `costCaveat(run)` returns `string | undefined`.
- `renderBoardPlain(plan, run, opts = {})` takes an options object with one
  optional boolean.
- `writeBoard` throws on failure, from `checkedTreePath` or from
  `writeFileSync`.

The board also looks up `run.tasks[id]` with JavaScript's property
semantics, so an id such as `constructor` would resolve on
`Object.prototype`.

board.ts reads neither the clock nor the environment, so nothing needs to be
passed in for tests or parity to pin.

## Decision
- `CostLabel(totalUsd float64, run *state.RunRecord, format func(float64) string) string`.
  It reads only `run.CostEstimated` and `run.CostIncomplete`. A nil `format`
  is the TypeScript default, `"$" + jsstr.ToFixed(n, 4)`. Callers with no
  record in hand pass `&state.RunRecord{...}` with only the two flags set.
- `CostCaveat(run *state.RunRecord) (string, bool)`. The boolean is false
  where the TypeScript returns `undefined`.
- `RenderBoardPlain(p plan.Plan, run *state.RunRecord, opts PlainOptions)`,
  where `PlainOptions{Interrupted bool}` and the zero value is `{}`.
- `WriteBoard(cwd string, p plan.Plan, run *state.RunRecord) error`. It
  returns the error from `git.CheckedTreePath(cwd, "TASKS.md", "file")` or
  from `os.WriteFile` (mode 0666, as Node's default), where the TypeScript
  throws.
- `run.tasks[id]` is `run.Tasks.Get(id)`, which looks up own keys only.
  This follows ADR 0175. Task ids from a plan cannot be prototype names that
  matter here, because a prototype value has no `status`, `attempts` or
  `costUsd`, so the TypeScript would crash on one rather than render it.
- `retired.includes(task)` in `renderBoardPlain` is object identity in
  JavaScript. In Go it is a position test: an index at or after the end of
  `TopoOrder`. `retiredWithHistory` never returns an id that is in the plan,
  so the two are the same set.

## Consequences
- G3's runner and G5's `status`, `watch` and end-of-run line call these
  directly, passing the record they already hold.
- A caller with only the two cost flags has to build a `RunRecord`. That is
  slightly heavier than the TypeScript `Pick`, but it is one struct literal.
- A board that fails to write is an error value the runner must handle or
  ignore explicitly. In the TypeScript it would have propagated as a throw.

## Alternatives considered
- **A two-field `CostMarks` struct or a small interface for
  `CostLabel`/`CostCaveat`.** Rejected: every caller in the TypeScript has a
  run record, and a second type would need converting at each call site.
- **Returning `*string` from `CostCaveat`.** Rejected: the comma-ok form is
  the Go idiom, and ADR 0205 already reports "none" this way.
- **Variadic options for `RenderBoardPlain`.** Rejected: a plain struct is
  clearer, and its zero value is exactly the TypeScript default.
