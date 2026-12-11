# 0291. Skip a redact pattern whose digit escape V8 and RE2 read differently, bounding capture groups by every unescaped `(`

- **Status:** accepted
- **Task:** T4
- **Reversal cost:** trivial

## Context
ADR 0187 runs a user redact pattern with Go's `regexp` only when V8 accepts
it, RE2 accepts it, and a lexical check (`sameMeaningInRE2`) finds no syntax
the two dialects read differently. Review finding 20261208-214933 T2 noted
that the check ignored digit escapes, and two kinds compile in both dialects
with different meanings. This was confirmed against Node and Go:

- `\400`–`\777`: V8's Annex B reads a legacy octal escape of at most two
  digits when the first is 4–7, so `/\400/` matches `" 0"`. RE2 reads up to
  three octal digits, so `\400` is U+0100.
- `\N` with N ≥ 1, when the pattern has at least N capture groups: V8 reads a
  backreference (`(a)…(a)\10` with ten groups matches eleven `a`s). RE2 has no
  backreferences and reads `\10` as octal, a backspace.

With fewer than N groups, V8 falls back to the same legacy octal value RE2
reads (`(z)\12` is `z\n` in both). `\0…` is octal in both. RE2 rejects `\1`
alone, `\8`, `\9` and `\18`, so those are skipped already.

## Decision
`sameMeaningInRE2` passes each `\` followed by 1–9 to `sameDigitEscape`, which
refuses the escape when either:
- the decimal number V8 would read (every following digit) is at most the
  pattern's number of capture groups, or does not fit an `int`; or
- the first digit is 4–7 and is followed by two more octal digits.

The capture-group count is an upper bound: every `(` not preceded by a
backslash, including those in classes and in `(?:…)`, `(?=…)` and similar.
A refused pattern is skipped by the `Redactor` and listed by
`state.InvalidPatterns`, as ADR 0187 does for the other different-meaning
syntax. That record's list now points here.

## Consequences
- No pattern that RE2 would run with a meaning different from V8's slips
  through on a digit escape.
- The check over-rejects. Inside a class, `\10` is octal in both dialects
  but is refused once the pattern has ten `(`. A non-capturing group or a
  `(` inside a class also counts toward the bound. A user hitting this sees the
  pattern in `InvalidPatterns`, and the fix is to write the character
  another way, such as `\x08`.
- If a later task counts capture groups exactly, it must follow V8's rules,
  which count named groups and ignore `(` inside classes.

## Alternatives considered
- **Count capture groups exactly:** this needs class tracking and
  group-syntax parsing that would duplicate part of `config.CheckRegExp`, to
  save only a few obscure patterns from being skipped.
- **Translate the escape to RE2** (rewrite `\400` as `\x{20}0`): this runs
  more patterns, but ADR 0187 rejected translating patterns as a second
  grammar to keep in sync, and a backreference cannot be translated at all.
