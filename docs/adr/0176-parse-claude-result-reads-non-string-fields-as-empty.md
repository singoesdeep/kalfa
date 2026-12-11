# 0176. `ParseClaudeResult` reads a non-string `result` as `""`, a non-number cost as 0, a non-string `subtype` as its `String()`, and ignores a non-string `session_id`

- **Status:** accepted
- **Task:** T7
- **Reversal cost:** trivial

## Context
`parseClaudeResult` in `src/agents/provider.ts` casts `JSON.parse(stdout)` to
an interface and never checks the field types. A result object whose fields
have the wrong JSON type flows through untyped: `text` can be a number,
`costUsd` a string, `subtype` an array, `sessionId` a number. Go's
`ClaudeResult` has typed fields (`Text string`, `CostUsd float64`,
`Subtype string`, `SessionID string`), so it cannot carry those values. The
TypeScript leaves open what they become.

## Decision
- `Text`: `structured_output` (present and not null) re-serialised with
  `jsstr.Stringify`; otherwise `result` when it is a string; otherwise `""`.
- `CostUsd`: `total_cost_usd` when it is a JSON number (an out-of-range
  literal is ±Inf, as `JSON.parse` gives `Infinity`); otherwise 0.
- `Subtype`: `"success"` when the key is absent or null (`??`). Otherwise it
  is JavaScript's `String(value)`: a string as is, a number by
  `validation.FormatNumber`, `true`/`false`, an array joined with `,` (null
  items empty), an object `[object Object]`. That is the text the
  TypeScript's `describeAbort` template would print for it.
- `Aborted` is computed from the raw value, not from that string:
  `is_error === true` or the subtype is anything other than absent, null or
  the string `"success"`. So `{"subtype":["success"]}` is an abort with
  `Subtype` `"success"`, as in the TypeScript, where `["success"] !==
  'success'`. `BudgetExceeded` needs the string `"error_max_budget_usd"`.
- `SessionID`: `session_id` when it is a non-empty string; anything else is
  absent (`""`).

## Consequences
- A malformed result never makes the Go port fail to build a `ClaudeResult`,
  and whether a run aborted is the same as in the TypeScript for every input.
- Where the TypeScript would store a number as the text, the cost or the
  session id of a run, Go stores `""`, 0 or no session. Those inputs come only
  from a broken or hostile CLI; with them the TypeScript would write
  ill-typed values into the run state, which the Go state schema could not
  read back anyway.
- A cost of 0 here means "not reported", which callers already treat as an
  unknown cost when the run aborted.

## Alternatives considered
- **Treat a wrongly typed field as an unparseable result.** That would turn a
  successful run with, say, a string cost into an abort, which the TypeScript
  never does.
- **Use `any` fields in `ClaudeResult`.** Faithful, but every caller would
  have to type-switch, and the state record has typed fields anyway.
