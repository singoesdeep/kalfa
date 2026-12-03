# 0019. A claude result object is a `type: "result"` object, or an untyped object carrying a result field

- **Status:** accepted
- **Task:** F1.2
- **Reversal cost:** trivial

## Context
Review finding 20261203-124337:R5:1. `parseClaudeStream` falls back to
`parseClaudeResult(stdout)` when no `type: "result"` line exists. A transcript
of a single `system/init` event is valid JSON, so `parseClaudeResult` accepted
it, defaulted `subtype` to `success`, and reported a $0 success — the case ADR
0018 says must be an abort of unknown cost. The fix needed a rule for which
JSON values count as a result object, while still accepting the legacy
non-stream `{ result: '...' }` output, which carries no `type` field.

## Decision
`parseClaudeResult` (src/agents/provider.ts) accepts a parsed value only if
`isResultObject` holds: it is a non-array object and either its `type` is
`"result"`, or it has no `type` at all and has at least one of the keys
`result`, `structured_output`, `subtype`, `is_error` or `total_cost_usd`.
The untyped error form (`{ subtype: 'error_max_budget_usd', is_error: true,
total_cost_usd }`, pinned by tests/claude-args.test.ts) stays accepted. Anything else goes to the existing
`unparseable` branch from ADR 0018: raw text kept, `aborted: true`, cost unknown.

## Consequences
Any stream event (`system`, `assistant`, `user`, …) that ends up as the whole
stdout is now an abort instead of a silent success. The check works from the
`type` field, so an untyped object that happens to have one of those keys is
still read as a result. `{}` and other untyped JSON with none of them are
aborts. A future CLI that adds a new `type` to the result
object would need this check updated.

## Alternatives considered
- Reject anything with a `type` other than `result`, and accept every
  untyped object. That is looser. It accepts `{}` or stray untyped JSON as a
  $0 success, which is the bug class this finding is about.
- Require `result` or `structured_output` on an untyped object. That rejects
  the untyped budget-stop error object, which an existing test pins as
  supported.
- Check only in `parseClaudeStream`'s fallback. That leaves
  `parseClaudeResult` with the same hole for any other caller. Checking in the
  parser covers both paths.
