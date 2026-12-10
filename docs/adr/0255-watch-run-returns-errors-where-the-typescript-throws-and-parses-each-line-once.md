# 0255. `watchRun` returns `(int, error)` where the TypeScript throws, and keeps each journal line as a plain value plus its `JSON.stringify` text

- **Status:** accepted
- **Task:** T6
- **Reversal cost:** trivial

## Context
T6 ports `src/cli/watch.ts` into `internal/cli/watch.go`. The task sketches
the signature as `watchRun(opts) int`. The TypeScript can also throw out of
`watchRun`:
- `readChains` fails (an invalid chain file);
- `readRunRecord` fails with anything but a `StateError`;
- the journal cannot be opened for a reason other than ENOENT, or a read fails;
- a matched event has a mistyped field: `event.type.startsWith` on a
  non-string `type` (catch-up tail, or whenever a queue is followed),
  `event.at.slice` on an event with no `at`, a `null` journal line, and the
  `TypeError`s `describe` throws (ADR 0196, where `journal.Describe` panics).

`program.ts` lets each of these reach `main.ts`, which prints `kalfa: <message>` and exits 1.

`--json` writes `JSON.stringify(event)` for the parsed event. That is not
the raw line: whitespace, number spelling, escapes and key order (integer-like
keys first) can all differ. `journal.Describe` takes a `map[string]any` as
encoding/json decodes it.

## Decision
- `watchRun(watchOptions) (int, error)`. The int is the exit code. A non-nil
  error is where the TypeScript throws, carrying V8's message without the
  `TypeError: ` prefix. watchRun recovers the `"TypeError: ..."` panics of
  `journal.Describe` into such an error and re-panics on anything else. The
  status command returns the error, so the CLI prints `kalfa: <message>` and
  exits 1 (ADR 0248). This matches `showStatus` (T5).
- Each line is parsed once with `jsstr.Parse`. It is kept as a `watchEvent`
  with two fields: `Value`, the plain encoding/json form (objects as
  `map[string]any`, numbers as `float64`, an overflow as ±Inf like
  `JSON.parse`), and `Text`, which is `jsstr.Encode` of the ordered form, i.e.
  `JSON.stringify(JSON.parse(line))`. `--json` writes `Text`. Matching and
  `journal.Describe` read `Value`.
- Bytes are decoded as `Buffer.toString('utf8')` does, with each maximal
  invalid subpart becoming one U+FFFD (a private copy, like `notify`, `gates`
  and `agents` have).
- `chainRuns` is a set keyed by JSON type and value, which is how
  SameValueZero compares these values. An object or array run id is never
  stored and never found, because a value parsed from another line can never
  be the same object.
- `JournalTail` is the unexported `journalTail` in `internal/cli`, with
  `read` and `readDetailed`. `JOURNAL_CHECKPOINT_BYTES` is
  `journalCheckpointBytes`.
- The `Sleep` seam takes the watch context. The real sleep wakes early when
  the context is done. The loop still returns `nothingToWatch` only at the
  top of the next tick, as the TypeScript does.

## Consequences
The CLI reports the same text and exit code as the TypeScript on every
throw. A test can assert the error instead of a crash. Callers must handle
both results.

Every line is kept in two forms, so memory per event roughly doubles while
the catch-up backlog is held. Backlogs are small.

`journalTail` is private to `internal/cli`. When the panel is ported, it will
need to move this reader to a shared package (`internal/journal`).

A lone surrogate escape in a journal string still becomes U+FFFD in
`--json` output (ADR 0161).

The array case of `event.at.slice` follows the TypeScript: an array `at`
is sliced and joined with commas. Nested objects in it print as
`[object Object]`.

## Alternatives considered
- `watchRun(opts) int`, writing the error itself: this would put the
  `kalfa:` error handling in two places and break the `showStatus` pattern.
- Writing the raw line under `--json`: not byte-identical to
  `JSON.stringify`.
- Decoding twice, with `json.Unmarshal` for logic and `jsstr.Parse` for
  text: Go's decoder rejects `1e400`, which `JSON.parse` reads as Infinity,
  so the two decodes could disagree about which lines are malformed.
- Putting the reader in `internal/journal` now: no second user exists yet,
  and the task names `internal/cli/watch.go`.
