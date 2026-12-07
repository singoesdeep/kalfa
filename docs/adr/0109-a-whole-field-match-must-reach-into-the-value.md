# 0109. A whole-line match keeps a journal key only if it reaches into the value, not just the colon

- **Status:** accepted
- **Task:** F3.4
- **Reversal cost:** trivial

## Context
This record supersedes ADR 0102. Everything in 0102 still holds except one detail:
what counts as a match that "took the whole field".

ADR 0102 kept an entry's key when every covered range on the key started at or before
it and ended past it, "reaching the colon or the value". Review finding
20261207-055613:F2.6:1 shows that the colon is not enough. A contextual rule such as
`"privateKey":(?=123)` covers the quoted key and its colon, and leaves the value
outside the match. The whole-line pass then writes `[redacted]123`, which is not valid
JSON, so the event takes the masking fallback. Under 0102 the range ended past the
key, so `mask` kept `privateKey` and replaced the value with `[redacted]`. With the
value gone, the rule's lookahead no longer matches in the finer pass. As a result,
`"privateKey":"[redacted]"` reached the disk journal and the structured callback.
A match that stops at the colon redacted the key's name, not the field.

## Decision
`spanned` (src/journal/journal.ts) records, for each object entry, `valueStart`: the
offset of the first character of the value's serialization, just after the colon.
In `mask`, among the covered ranges that intersect the key span:

- The key is kept only if every range starts at or before the key and ends past
  `valueStart` (`b > valueStart`). In other words, the range must cover at least one
  character of the value.
- The value becomes `[redacted]` whole only if some such range ends past
  `valueStart`. Otherwise it is masked recursively.

A range that ends at the colon therefore redacts the key to `[redacted]` and leaves
the value to the recursive mask. For `"privateKey":(?=123)` the result is
`"[redacted]":123`, the same as under the rule `privateKey(?=":123)` in 0102.

## Consequences
- The existing `"runId":"[^"]+"` regression is unchanged: that match reaches into the
  value, so the key stays and the value is masked.
- Regression: tests/journal-redact.test.ts, "F2.6 ... keeps a key redacted when its
  contextual match consumes the colon but not the value".
- A rule written as `"apiKey":` with no value part, meant to blank the field, now
  renames the key and leaves the value visible on the fallback path. This matches
  what the whole-line pass does with that rule when no fallback is needed, so the
  fallback no longer differs from the whole-line output. A rule that should hide the
  value has to match the value.

## Alternatives considered
- **Keep 0102's rule and treat a colon-ending match as a whole-field match.** This is
  the reported bug: it leaks the key name.
- **Compare against `end + 1` instead of recording the value start.** This gives the
  same result today, because the serializer always writes one colon. It hides that
  assumption in an arithmetic constant. Recording the offset where the value starts
  keeps the rule tied to the value span, as the finding suggests.
