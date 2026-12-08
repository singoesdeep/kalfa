# 0186. Agents parity goldens use named cases in sections, a fixed result shape with null for every absent optional, and a fixed clock

- **Status:** accepted
- **Task:** T12
- **Reversal cost:** trivial

## Context
T12 adds parity goldens for `internal/agents`. The task names the functions
and the inputs, but leaves open the layout of `cases.json`, how a result that
the TypeScript leaves `undefined` is written, and how Go values without JSON
tags are compared. Several results make this awkward:

- `ClaudeResult` and the `codexOutcome` result have optional members
  (`sessionId`, `providerFailure`, `budgetExceeded`, `note`, `error`) that
  the TypeScript leaves out entirely. The Go `ClaudeResult` and
  `CodexOutcomeResult` have no JSON tags, and use `""`, `false` and `nil`
  for absent.
- `toolEventsFromLine` stamps each event with `new Date().toISOString()`.
- `providerResetAt` reads `now`, and a hint with no zone is local time, so
  its answer depends on the machine's time zone.
- `quoteForCmd`, `formatBudget` and `describeAbort` take bare values, but
  each case needs a name for its Go subtest.

## Decision
- `testdata/parity/agents/cases.json` is an object with one list per
  section: `claudeArgs`, `codexArgs`, `quoteForCmd`, `formatBudget`,
  `denySettings`, `claudeTranscripts`, `toolEventsFromLine`, `codexUsage`,
  `codexMessageFromJsonl`, `codexOutcome`, `classifyProviderFailure`,
  `codexProviderFailure`, `providerResetAt` and `describeAbort`. Every case
  is an object with a unique, non-empty `name`. `scripts/parity.mjs` throws
  on a missing or duplicate name, an unknown section, or a section it runs
  that the file lacks.
- An agent is either `agent` (parsed with `AgentSchema`) or `config` (parsed
  with `ConfigSchema`, then `agents.reviewer` is used, so the reviewer
  defaults apply). `denySettings` uses `DEFAULT_DENY_COMMANDS` when a case
  has no `commands`. Stdout inputs for `claudeTranscripts`, `codexUsage` and
  `codexMessageFromJsonl` are files under `transcripts/`, named by
  `transcript`. A `claudeTranscripts` case runs both `parseClaudeStream` and
  `parseClaudeResult` on the same file. `codexUsage` feeds each
  `split('\n')` line to `add`, which is how the invoker feeds it, then
  applies `priceFor(agent, pricing)` and `estimateCostUsd`.
- `expected.json` has the same sections, sorted by case name. Each entry is
  `{name, ...result}` with a fixed set of keys. Every optional the
  TypeScript leaves `undefined` is written as `null`, so every key is always
  present:
  - `sessionId`, `providerFailure` and `budgetExceeded` in a claude result;
  - `budgetExceeded`, `note` and `error` in a codex outcome;
  - `detail` in a tool event;
  - `price` and `costUsd` in a usage entry;
  - `message`, `failure` and `resetAt`.
- The Go test builds the same maps by hand. It maps `""` to null for
  `SessionID`, `Note` and `Error`, `false` to null for `BudgetExceeded`,
  nil to null for pointers, and a `false` return to null. The TypeScript
  only ever sets those members to a non-empty string or `true`, so the
  mapping loses nothing. The test round-trips the result through
  `json.Marshal` and `json.Unmarshal`, and compares it with the decoded
  golden entry using `reflect.DeepEqual`. It runs one subtest per case,
  named `<section>/<case name>`, and fails on a section or case that is
  present on only one side.
- Tool events leave out `at`. The script builds `{name, detail}` without it,
  and the Go test does the same.
- `providerResetAt` runs with `now` fixed at `2026-12-05T16:00:00Z`, and its
  result is written with `toISOString()`. Go formats it as
  `2006-01-02T15:04:05.000Z` in UTC. Every hint is relative, or names its
  zone with `Z`, an ISO offset, a parenthesised IANA name, or `UTC`/`GMT`.
  No hint is a zone-less ISO time or a zone-less clock time. No hint puts an
  offset in parentheses (`5pm (+05:30)`): `Intl` accepts offset time zones
  only in newer Node versions, `engines` allows Node 20 and CI runs Node 20,
  so that golden would depend on the Node version. The script throws instead of writing a `NaN` result, which
  ADR 0173 lets Go report as `false`.
- `claudeArgs` entries also hold `quoted`, which is each argument passed
  through `quoteForCmd`. This pins the quoting of a real `--json-schema`
  argument as well as the standalone `quoteForCmd` cases.
- `jsonSchema` is decoded in Go as a `json.RawMessage`. That keeps the key
  order `JSON.stringify` sees, which a `map[string]any` would sort.

## Consequences
A new case is one object in `cases.json` (plus a transcript file if it reads
stdout) and a regenerated golden. The Go test needs no change unless a new
section is added. A golden cannot tell a TypeScript `undefined` from an
explicit `null` result. No function covered here returns `null`, but a later
port that does would need its own key. Inputs the earlier ADRs accept as
differences cannot be cases: the regex case folding and multiline caret
(0171), `Object.prototype` model names (0175), non-string `result` (0176), a
JSON `null` tool line (0177), and `NaN` or local-time reset hints (0173).
Their behaviour stays pinned only by the Go unit tests.

## Alternatives considered
- Omitting absent keys, as `JSON.stringify` does: the Go side would then need
  `omitempty`-style logic per field to match. A fixed shape makes a missing
  field a visible difference rather than an accidental match.
- Top-level arrays of bare values for `quoteForCmd` and `formatBudget`, as
  `normalizeClaimPath` does in the review goldens: shorter, but the task
  wants one named subtest per case.
- Injecting a clock into `toolEventsFromLine`: it would change the
  TypeScript and Go signatures for a test. Dropping the field is enough.
