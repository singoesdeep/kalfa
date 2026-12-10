# 0230. `BuildFollowupPlan` returns `(plan.Plan, bool, error)`, the trend holds an unknown cost as a nil pointer, and `PATH_IN_TEXT` is a hand-written scanner

- **Status:** accepted
- **Task:** T5
- **Reversal cost:** trivial

## Context
The task prescribed `BuildFollowupPlan` "returning plan.Plan", but
`buildFollowupPlan` returns `undefined` when nothing is open, and its last
step, `PlanSchema.parse`, throws when the plan does not validate (an empty
`runId` makes `parentRunId` an empty string, which the schema rejects).
`maxFindingsPerTask` is optional with a default of 6. `RoundTrend.costUsd`
is `number | undefined`, and `roundTrend` takes an optional
`current: { runId, round }`. `severityCounts` returns a
`Record<Severity, number>`.

`PATH_IN_TEXT`, the pattern that finds repository paths in a finding's text,
uses a lookbehind and a lookahead. Go's `regexp` has neither, and matching
without them and then filtering is not equivalent: JavaScript backtracks
into a shorter match when the lookahead fails (`src/a.b.c/` yields
`src/a.b`).

## Decision
- `BuildFollowupPlan(runID, round, open, ledger, maxFindingsPerTask)
  (plan.Plan, bool, error)`. `ok` is false when `open` is empty, as ADRs 0210
  and 0223 report absence. The plan is built as a plain value and goes
  through `plan.ParsePlan`, as the TypeScript's goes through
  `PlanSchema.parse`; when that reports issues, the error is
  `validation.FormatValidationErrors` of them, as ADR 0223 does for ledger
  entries. A nil `ledger` is `[]`, and a zero `maxFindingsPerTask` is
  `config.DefaultFollowupMaxFindingsPerTask` (ADR 0223's zero-is-absent
  rule).
- `SeverityCounts` returns `SeverityTally{Blocker, Major, Minor int}`.
- `RoundTrend{Round, Findings int; CostUsd *float64}`, with nil for an
  unknown cost. `RoundTrends(cwd, stateDir, ledger, current *TrendRun)`,
  where `TrendRun{RunID, Round}` and nil is "no current run". It also returns
  an error (ADR 0231).
- `pathsInText` scans the text by hand in the regexp engine's backtracking
  order. A match may start only where the previous byte is not in
  `[\w/:.@-]`. The pattern first takes as many `segment/` groups as it can,
  then gives them back one at a time. After the last slash it places the
  `[\w-]\.` pair as far right as it can, takes the longest alphanumeric
  extension, and checks that the next byte is not in `[\w/]`. After a match
  the scan resumes at the match's end. Every byte the pattern accepts is
  ASCII, so a byte index stands in for a UTF-16 index. `ADR_RECORD` has no
  lookaround and stays a `regexp`.
- A JS truthiness test of an optional string (`file`, `suggestion`,
  `reopens`, `adr`) treats both nil and `""` as absent. `line` is tested
  against nil only, as `!== undefined` is.

## Consequences
- Callers, which means the later `followup()` port, handle a third return
  value. That error cannot happen for a non-empty run id.
- The error text is plan's issue list, not zod's `ZodError` JSON.
- `pathsInText` is code to maintain where the TypeScript has one regular
  expression. A change to `PATH_IN_TEXT` has to be ported by hand. The
  parity goldens include text with URLs, `x:` prefixes, trailing dots and
  `a.b.c/`, so a mistake shows up there. 200,000 random strings over the
  pattern's alphabet matched V8 when this was written.

## Alternatives considered
- Return a bare `plan.Plan` and use a zero plan for undefined: rejected. The
  caller would have to know that `Version == 0` means "nothing open", and a
  validation failure would vanish.
- Panic where `PlanSchema.parse` throws, as ADR 0196 does for `Describe`:
  rejected. ADR 0223 already returns errors in this package.
- A regexp-only approximation of `PATH_IN_TEXT` (match, then filter on the
  surrounding bytes): rejected, because it misses the backtracked shorter
  matches.
- A `CostKnown bool` next to a `float64` cost: equivalent. The pointer
  matches how `plan.LedgerEntry` holds optional numbers.
