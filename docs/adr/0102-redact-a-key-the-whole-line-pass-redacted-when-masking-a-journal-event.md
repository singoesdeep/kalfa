# 0102. Redact a journal key in the masked event unless the whole-line match took the whole field

- **Status:** superseded by 0109
- **Task:** F2.6
- **Reversal cost:** trivial

## Context
This record supersedes ADR 0093. Everything in 0093 still holds except the rule for
an object entry whose key a whole-line match covered.

ADR 0093 masks the event by what the whole-line redaction covered before the finer
pass runs. An entry whose key span intersected a covered range kept its key, and its
whole value became `[redacted]`. 0093 accepted, as a consequence, that "a secret that
only matches a key in context stays visible".

Review finding 20261206-153903:F1.6:1 shows that this undoes a redaction that worked
before 0093. Take a rule such as `privateKey(?=":123)`. It redacts the key only next
to its original value. With it, the whole-line pass writes `"[redacted]":123`. When a
second rule breaks JSON syntax elsewhere in the same event, the masked event holds
`"privateKey":"[redacted]"`. With the value gone, the key rule no longer matches, so
`privateKey` reaches the disk journal and the structured callback. Before 0093, the
isolated pair `{"privateKey":123}` was redacted to `{"[redacted]":123}`.

The covered ranges cannot by themselves tell a match that redacted a key's name from
one that consumed the whole field. The existing regression for
`"runId":"[^"]+"` needs the second case to keep its key (`runId: "[redacted]"`). A
choice was needed about where to draw the line.

## Decision
In `mask` (src/journal/journal.ts), for each object entry, take the covered ranges
that intersect the key's span. The span is the serialized key, quotes included.

- No range: unchanged. The key is kept and the value is masked recursively.
- Every range starts at or before the key and ends past it, reaching the colon or
  the value: the match took the whole field. The key is kept and the value becomes
  `[redacted]`, as in 0093.
- Otherwise, a range starts or ends inside the key, so the match redacted part of
  the key's own text. The key becomes `[redacted]`. The value becomes `[redacted]`
  whole if any range on the key also reaches past it. If not, the value is masked
  recursively like any other value, so `"[redacted]":123` survives as it did before
  0093.

The finer pass and the envelope fallback of ADRs 0083 and 0093 then run on this
masked event, unchanged.

All object entries built by `mask` and `redactJson` are defined as own data
properties (`Object.defineProperty`). A JSON key named `__proto__` is kept as a
property and does not set the object's prototype (finding 20261206-153903:F1.6:2).
This is not a separate decision; it is recorded here because it is in the same code.

## Consequences
- A rule that redacts a key name in context gets the same result on the fallback
  path as on the whole-line path. The tests are in tests/journal-redact.test.ts,
  under "F2.6".
- Several keys of one object can each become `[redacted]`. They then collide, and
  only the last one survives in the line. That loses data, but not secrets: each
  colliding value was already masked or was visible in the whole-line output.
- If an envelope key (`runId`, `taskId`, ...) is redacted this way and the event falls
  back to the envelope, that field is absent from the envelope rather than
  `[redacted]`.
- A match that takes the whole field still leaves the key readable. Over-redacting
  key names that Kalfa chooses (`runId`, `api_key`) would make chain events harder to
  read for no secrecy gain, since the rule matched the field and not the name.

## Alternatives considered
- **Redact every key that a covered range touches.** This is simplest and strictest.
  However, it renames `runId` to `[redacted]` under `"runId":"[^"]+"`. That breaks the
  existing F1.6 regression and the envelope's `runId`.
- **Redact the key through the original isolated pair `{"key":original}`, as before
  0093.** That reproduces the old result for the reported case. However, it reads the
  original value again, which is what 0093 exists to avoid, and it misses rules whose
  context lies outside the pair, such as a lookbehind on the previous field.
