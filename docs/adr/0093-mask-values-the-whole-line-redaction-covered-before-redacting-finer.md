# 0093. Mask every value the whole-line redaction covered before redacting a journal event finer

- **Status:** superseded by 0102
- **Task:** F1.6
- **Reversal cost:** moderate

## Context
ADR 0083 keeps redacted journal lines valid JSON. When the whole-line redaction breaks
JSON syntax, `redactEvent` (src/journal/journal.ts) rebuilds the event from the
**original** values. It redacts each value and `"key":value` pair in isolation, then
re-redacts the result, and as a last resort keeps only the envelope. Review round 1
of run 20261206-001551 found two leaks in that rebuild:

- **20261206-001551:C2.4:1.** With `"runId":"[^"]+"`, the retry also matches the
  `"runId":"[redacted]"` placeholder, so the event falls back to the envelope. The
  envelope then redacts the original run ID on its own, where the field-aware pattern
  cannot match, and the raw run ID is written.
- **20261206-001551:C2.4:2.** A cross-field rule (`"costUsd":0\.01,"finalBranch":"[^"]*"`)
  followed by a cost-only rule (`"costUsd":0\.01`) masks both fields in the whole-line
  pass. In the finer pass, only the cost is changed, so the cross-field rule no longer
  matches. The line then parses and is accepted with the raw branch name.

Both leaks have the same root cause. The fallback steps cannot see what the first
pass covered. `Redactor.redact` returns only text, and the redaction function
`redactEvent` received was `text => string`, so the match positions were lost.

## Decision
This amends steps 2 and 3 of ADR 0083. Step 1 is unchanged: if the whole-line result
parses, it is used byte for byte.

- `Redactor` gains `redactWithCoverage(text)` (src/state/redact.ts). It returns the
  same text as `redact`, plus `covered`, the `[start, end)` ranges of the
  **original** text that any replacement consumed. Each output character carries the
  original range it stands for. A placeholder stands for the whole range it replaced,
  so a later pattern that matches over an earlier placeholder covers that range too.
  `redact` is unchanged and stays the path for transcripts, because coverage costs
  two offsets per character.
- `redactEvent(event, redactor)` now takes the `Redactor` (as `EventRedactor`), not a
  `text => string` function. When the whole line does not parse, it calls
  `redactWithCoverage` on the same serialized line. It re-serializes the event while
  recording the span of every key and primitive value, then builds a **masked**
  event:
  - every primitive whose span intersects a covered range becomes `[redacted]`
  - every entry whose key span intersects one keeps its key, and its whole value
    becomes `[redacted]`
  
  If re-serializing does not reproduce the line exactly, the offsets are not trusted
  and every value is masked.
- Steps 2 and 3 of ADR 0083 (the per-value and per-pair pass, then the envelope) now
  run on the masked event, never on the original values.

## Consequences
- No fallback step can restore a value that a whole-line match touched. That holds
  whatever the patterns' order, overlap or field-awareness.
- On this fallback path only, a value is masked whole even when a match covered just
  part of it. A long gate output with one matched token becomes `[redacted]`
  entirely, where 0083's string pass would have kept the rest. This happens only
  when a configured pattern also crosses JSON syntax somewhere in the same event.
  Redaction errs towards over-redacting.
- Values whose syntax a match merely touched, such as an adjacent closing quote, are
  masked too.
- A key that a match covered is still written. It is passed through the key's own
  isolated redaction, as in 0083, so a secret that only matches a key in context
  stays visible. Journal keys are field names Kalfa chooses, so this was accepted.
- The `Redactor` surface grows by one method that callers of `redactEvent` must
  provide. A stub redactor must now implement `redactWithCoverage`.

## Alternatives considered
- **Diff the redacted line against the original to infer coverage.** Using
  `text => string` alone keeps the interface. However, the alignment is ambiguous
  when the original already contains `[redacted]`, and an ambiguous alignment can
  under-mask.
- **Fall back to an envelope with every value masked whenever the whole line breaks
  syntax.** This is simple and safe, but it discards every field of every event a
  syntax-crossing pattern touches, including `auto_start` settings that 0083 kept
  readable.
- **Have the regex replacements report positions inside `redact` itself.** That would
  add per-character bookkeeping to every transcript Kalfa writes, for a need only
  the journal has.
