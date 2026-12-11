# 0258. The renderer reads runner events through their JSON form, and its clocks are injected

- **Status:** accepted
- **Task:** T7
- **Reversal cost:** trivial

## Context
`src/cli/render.ts` switches on `RunnerEvent`, a union of plain objects, and
reads their fields with JavaScript semantics: `!== undefined`, `??`,
truthiness, `${n}` for numbers, `.length` and `.slice` in UTF-16 units. The
Go `runner.Event` (ADR 0211) is a type plus ordered `journal.Field`s, and
each value has whatever Go type the runner built it from: `int`, `int64`,
`float64`, `[]types.GateResult`, `[]types.ReviewFinding`, `types.ToolEvent`,
`*jsstr.Object`. A renderer that type-asserted each value would silently
read zero for a field built as `int64` where it expected `int`, and would
need a case for every Go type a caller might use.

The renderer also reads the clock twice in the TypeScript: `new Date()` for
the `at` of a `--jsonl` line, and `Date.now()` in `writeRunTotals`. The task
requires deterministic tests.

## Decision
- `createRenderer(renderOptions{verbose, jsonl, write, now})` returns
  `func(runner.Event)`. Before rendering, each event is converted once to
  `{type, ...fields}` as a `*jsstr.Object` with `jsstr.FromGo`, which is
  exactly what the journal writes. The renderer reads that form through
  small accessors (`has`, `present`, `truthy`, `text`, `num`, `join`, ...)
  that follow JavaScript semantics. Review findings, which
  `review.FormatDiscarded` and `renderFinding` take as
  `[]types.ReviewFinding`, are decoded back from that form.
- `--jsonl` writes `{at, type, ...fields}` with `jsstr.Encode`. It does not
  go through `journal.Event`, which adds `runId` and redacts, because the
  TypeScript does neither.
- An event whose fields `encoding/json` cannot marshal prints nothing. The
  runner has already failed writing the same fields to the journal.
- A malformed event renders leniently. A missing array prints as empty, and a
  missing string prints as `undefined`. This applies where `render.ts` would
  throw a TypeError: a `landed` event without `over`, for example. ADRs 0196
  and 0255 reproduce throws for journal lines read back from disk, which may
  hold anything. The renderer reads only events the runner builds in
  process from typed values, where such a shape cannot occur, so this record
  does not contradict them.
- `renderOptions.now` is the clock for `at`; nil means `time.Now`.
- `writeRunTotals(out, summary, record, startedAt, now time.Time)` prints
  `now - startedAt`. The caller passes `time.Now()` where the TypeScript
  reads `Date.now()`.
- `writeRunStart(out, run runner.Options, workspace)` takes the whole
  `runner.Options` and reads only `Cwd`, `RunID`, `Plan`, `Config` and
  `Journal`, as the TypeScript's `Pick` does.
- `freshRunNote(previous, plan, parentRunID *string)`: nil is undefined, so
  an absent parent never equals a run id.
- `testdata/parity/render` holds event streams. `scripts/parity.mjs` renders
  them with the TypeScript in plain, verbose, jsonl and jsonl+verbose modes,
  and pins `at` to `2026-12-10T00:00:00.000Z`. `TestRenderGoldens` compares
  the Go output with those goldens byte for byte.

## Consequences
- The renderer, the journal and `--jsonl` read the same values. Tests can
  build events from Go structs or from parsed JSON.
- Each rendered event is marshalled and re-parsed. That costs very little
  next to a run's agents and gates, but it is work the TypeScript does not
  do.
- `kalfa run` and `kalfa auto` must pass `time.Now()` to `writeRunTotals`
  when they are wired.
- A field whose value cannot be marshalled is invisible to the renderer
  rather than a crash.

## Alternatives considered
- **Type-switch on each Go value.** This is fragile, as the Context explains,
  and it duplicates the JSON conversion `jsstr.FromGo` already performs.
- **One Go struct per event type.** This would change `runner.Event`, which
  ADR 0211 fixed and which the runner, the journal and the tests already
  use. It is a larger change than this task covers.
- **Reading `time.Now` inside `writeRunTotals`.** The output would then not
  be testable byte for byte.
