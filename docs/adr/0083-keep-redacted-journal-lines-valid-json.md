# 0083. Keep redacted journal lines valid JSON by redacting finer when a pattern crosses JSON syntax

- **Status:** accepted
- **Task:** C2.4
- **Reversal cost:** trivial

## Context
`Journal.event` (src/journal/journal.ts) redacts the whole serialized event line and
then hands `JSON.parse(line)` to the structured-event callback that `kalfa auto` uses
for `auto_start`, `auto_end`, and the other chain events. A valid
`observability.redact_patterns` entry can match JSON syntax as well as a value, for
example `"max_rounds":\d+` matching `"max_rounds":6` in `auto_start`'s settings. The
line then becomes invalid JSON, `JSON.parse` throws, and autopilot aborts before its
first round (finding 20261205-232222:A3:2). Even before the callback existed, such a
line was written to `journal.jsonl`, and `Journal.read` silently dropped it.

The finding asks for redaction that keeps JSON valid. How to do that was not
specified, and per-value redaction alone would stop catching patterns users wrote
against the serialized line (for example `"api_key":"[^"]*"`).

## Decision
`redactEvent(event, redact)` in src/journal/journal.ts builds the line in three steps:

1. Redact the whole serialized line, as before. If the result parses, use it. Every
   pattern that already worked behaves exactly as it did.
2. Otherwise, walk the event recursively. A subtree whose redacted serialization
   still parses takes the parsed result. A string whose match needed its quotes
   becomes `[redacted]`, as does any other primitive whose redaction breaks syntax.
   For each object entry, the pair `{"key":value}` is redacted on its own. If the
   redacted pair parses, it replaces the entry. If it does not, the key is kept and
   the value becomes `[redacted]`. The re-serialized result is redacted again as a
   whole line.
3. If a match still crosses fields, the line is reduced to the event's envelope
   (`at`, `runId`, `type`, `taskId`, `attempt`, `phase`, each redacted separately)
   plus `"redacted":"event"`.

The disk line and the callback's object are always the same valid JSON.

## Consequences
- A redaction pattern can no longer abort a run or make `Journal.read` drop a journal
  line.
- When a pattern swallows a field's syntax, the field keeps its key, but its value is
  the string `[redacted]`, whatever its original type. Readers of chain events (such as
  `settings.max_rounds`) may now see a string where they expected a number. That only
  happens when the user asked for that field to be redacted.
- A pattern spanning several fields loses the whole event body except the envelope.
  That is deliberate: redaction errs towards over-redacting.
- The redacted text is never exactly what an unconstrained regex replace would give.
  Users who write patterns against the serialized form get field-granular results.

## Alternatives considered
- **Redact each string value only.** This always produces valid JSON, but it stops
  matching patterns that include a key or quotes, which is a silent loss of redaction
  coverage.
- **Catch the parse error and skip the callback.** The run survives, but the JSONL
  stdout and the disk journal still carry an unreadable line, and `auto_end` could
  vanish from the report.
- **Reject such patterns in `kalfa validate`.** Whether a pattern can cross JSON
  syntax is not decidable in general, and these are valid patterns.
