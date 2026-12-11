# 0171. The provider-failure and reset-hint regexes are rewritten for RE2 token by token, with two accepted differences

- **Status:** accepted
- **Task:** T5
- **Reversal cost:** trivial

## Context
`src/agents/provider-failure.ts` classifies provider errors and reads reset
hints with JavaScript regexes, all with the `i` flag and without `u` or `s`.
Go's `regexp` is RE2. It has no lookahead, and its `\s`, `.`, case folding
and multiline `^` differ from JavaScript's. ADR 0169 solved the same problem
for globs exactly, because protected paths are a security check. Here a
mismatch only changes how a provider error is worded or retried.

## Decision
Every pattern is written out by hand in `internal/agents/failure.go` and
`reset.go`, with these rewrites:

- **`i` flag.** It becomes a leading `(?i)`.
- **`\s`.** It becomes the constant `jsSpace`, JavaScript's WhiteSpace and
  LineTerminator set: `[\t-\r \x{00A0}\x{1680}\x{2000}-\x{200A}\x{2028}\x{2029}\x{202F}\x{205F}\x{3000}\x{FEFF}]`.
  It appears in `missing-cli` (twice), in `api-status` (four times), in the
  relative and hint reset patterns, and in the clock pattern.
- **`.`.** It becomes the constant `jsDot`, `[^\n\r\x{2028}\x{2029}]`. It
  appears twice in `authentication`, in each `.*`.
- **`\/`.** It becomes `/` in `authentication` (`run /login`) and `api-status`
  (`HTTP/1.1`).
- **Kept as is.** `\b`, `\d`, `\w`, the `[^\r\n]` of the hint capture and
  the `[^)]` of the zone capture keep their meaning: they are ASCII or
  explicit in both engines. Alternation is leftmost-first in both, so the
  same alternative and the same submatches win.
- **The `m` variant.** `new RegExp(pattern.source, pattern.flags + 'm')` in
  `codexProviderFailure` becomes `(?m)` before each pattern. These are
  compiled once into a slice parallel to `ProviderFailurePatterns`.
- **The ISO lookahead.** The ISO pattern
  (`provider-failure.ts:90`) ends in `(?:Z|[+-]\d{2}:?\d{2}|(?![\w:+-]|\.\d))`.
  RE2 has no lookahead, so `isoMatch` matches the fixed prefix
  `^\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}` (with `(?i)`). It then tries the end
  positions in backtracking order: seconds with the longest fraction first,
  then shorter fractions, then seconds alone, then no seconds. At each end
  it tries `Z` or `z`, then `^[+-]\d{2}:?\d{2}`, then the lookahead by hand.
  The lookahead fails on an ASCII word character, `:`, `+`, `-`, or a `.`
  followed by a digit, and passes at the end of the string.

The two differences below are accepted, not emulated.

- **Case folding.** Go's `(?i)` uses Unicode simple folding, so `s` also
  matches `ſ` (U+017F) and `k` matches the Kelvin sign (U+212A). JavaScript
  without `u` does not fold them. For example, `toKen` with a Kelvin sign is
  a fatal authentication failure in Go and nothing in TypeScript.
- **Multiline caret.** RE2's `(?m)^` matches only after `\n`. JavaScript's
  also matches after `\r`, U+2028 and U+2029. A bare `503 Service
  Unavailable` that follows a lone `\r` in codex stderr is found in
  TypeScript and not in Go.

## Consequences
- Each pattern can be read against its TypeScript source token by token.
  Tests pin `jsSpace` (U+00A0, U+FEFF) and `jsDot` (CR, U+2028).
- Both accepted differences need text that real CLIs do not print. Each
  would cost a case-canonicalisation table (ADR 0169) or a CR-aware rewrite
  of every anchored alternative.
- A new pattern added to the TypeScript must be rewritten by the same rules.
  There is no automatic translator.

## Alternatives considered
- A general JavaScript-to-RE2 translator. It is more code than the patterns
  it would translate, and it still cannot express the lookahead.
- ADR 0169's exact case classes. They are justified for a security check,
  not for error wording.
- A third-party backtracking regex library. It is ruled out by the
  standard-library-only rule.
