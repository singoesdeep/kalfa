# 0187. Run user redact patterns with Go's `regexp`, and skip and report any pattern either dialect rejects

- **Status:** accepted
- **Task:** T2
- **Reversal cost:** moderate

## Context
This record was first written for an earlier port attempt that was set aside
(it carried the number 0159, which another record now holds). It is
re-recorded here, rewritten where the code it describes has changed.

`Redactor` in `src/state/redact.ts` compiles each `observability.redact_patterns`
entry with `new RegExp(source, 'g')`, skips the ones that throw, and
`invalidPatterns` reports those same ones. ADR 0157 gave `internal/config` a
hand-written V8 syntax checker (`config.CheckRegExp`) and a port of
`invalidPatterns` (`config.InvalidPatterns`), so `kalfa validate` keeps its
verdicts and messages. That checker only checks syntax; it explicitly left
open how the Go redactor would *run* JavaScript-dialect patterns. The Go port
may use only the standard library plus `gopkg.in/yaml.v3` (docs/GOPORT.md),
and the standard `regexp` is RE2: it has no lookaround, no backreferences, no
`\u` escapes and no `[^]`. Some patterns that compile in both dialects also
mean different things (`\s` is Unicode in JavaScript and ASCII in RE2; `.`
excludes `\r`, U+2028 and U+2029 in JavaScript and only `\n` in RE2; `[]a]`
is the empty class then `a]` in JavaScript but a class of `]` and `a` in RE2;
a character outside the BMP is two code units to JavaScript's non-unicode
mode, so `😀{2}` repeats only its low surrogate). RE2 also accepts patterns
V8 rejects, such as `(?i)x`.

The redactor also reports `covered` ranges (`redactWithCoverage`), which
JavaScript measures in UTF-16 code units, and harvests secrets from an
environment object whose order decides the label when two secrets are equal.

## Decision
- A user pattern is usable only when `config.CheckRegExp` accepts it (V8
  would compile it), it contains none of the syntax both dialects compile
  with different meanings, **and** `regexp.Compile` accepts it (RE2 can run
  it). The different-meaning syntax is:
  - an escaped letter that V8's non-unicode mode reads as the letter itself
    (Annex B identity escapes) but RE2 reads as an operator, that is any
    `\<letter>` other than `\d \D \w \W \s \S \b \B \f \n \r \t \v \c \u \x \k`
    (this covers `\A`, `\z`, `\a`, `\Q…\E`, `\p{L}`, `\pL`), plus `\x{`;
  - a POSIX class `[:name:]` anywhere;
  - a class that opens with `]` (`[]…`, `[^]…`);
  - any character outside the BMP;
  - a digit escape that V8 and RE2 read differently (added in T4, ADR 0291):
    `\400`–`\777`, and a `\N` that V8 reads as a backreference.

  The Go `Redactor` applies exactly the usable patterns, with RE2's semantics
  and no translation.
- `state.InvalidPatterns` returns exactly the unusable ones, in input order:
  those JavaScript rejects, and those JavaScript accepts but the Go Redactor
  will not run. It is built on `config.CheckRegExp` and does not duplicate
  it. `config.InvalidPatterns` and its validation message stay as ADR 0157
  made them, so the two functions differ on purpose: `config`'s is the
  TypeScript `invalidPatterns`, `state`'s is what the Go Redactor skips.
- The six built-in patterns are valid RE2 as written and match the same
  strings (`[\s\S]*?` is lazy in both). None needed rewriting.
- The secret-name test (`SECRET_NAME`, `/…/i`) is an ASCII-only
  case-insensitive substring check, because JavaScript's non-unicode `/i`
  never folds a non-ASCII character onto an ASCII letter. Go's `(?i)` would
  fold the Kelvin sign onto `K` and the long s onto `S`.
- `NewRedactor(extraPatterns, env []string)` takes the environment as
  `os.Environ()`-style `NAME=value` entries, in order. Secret length (the
  minimum of 8 and the longest-first sort) is measured in UTF-16 code units
  with `jsstr.Len`, and the sort is stable, as in JavaScript.
- `RedactWithCoverage` reports `[start, end)` offsets into the original text
  in **UTF-16 code units**, the numbers the TypeScript reports. Internally it
  tracks byte offsets, which are always on character boundaries, and
  converts each range with `jsstr.Len(text[:offset])` at the end.
- Replacements use `ReplaceAllLiteralString`, so `$` in the marker is never
  expanded.

## Consequences
- A config that uses lookbehind, a backreference or `\u` in a redact pattern
  passes `kalfa validate` (ADR 0157 checks the V8 verdict) but protects
  nothing under the Go binary, and so does a pattern rejected only by the
  different-meaning check. Only `state.InvalidPatterns` reveals this. A
  later task that ports `kalfa validate` or doctor output must decide whether
  to surface it, because today the TypeScript never warns about a pattern it
  can run. The code carries a `TODO(port)` naming this record.
- The patterns that remain run with RE2's meaning. A pattern that relies on
  Unicode `\s`, on `.` not matching `\r`, or on non-unicode `(?i:…)` case
  folding can redact a little more or less than under Node. The
  different-meaning check is a lexical scan and is conservative: a top-level
  `[:alpha:]`, which is a plain class in both dialects, is rejected too, and
  so is any pattern with an emoji in it. The check looks at the pattern, not
  the text: `.`, a negated class or `\S` consumes a whole astral character
  in RE2 but one code unit in JavaScript, so on text containing such
  characters both the output and the coverage offsets can differ from
  Node's.
- Go's `ReplaceAll`/`FindAll` ignore an empty match right after a non-empty
  match, where JavaScript's global replace takes it. This only changes the
  output of a pattern that can match the empty string, which inserts
  `[redacted]` between characters in either implementation.
  `RedactWithCoverage` and `Redact` still agree with each other.
- A consumer that slices a Go string with the coverage offsets must convert
  them from UTF-16 units first. The offsets match what the TypeScript journal
  redaction (ADR 0109, which superseded 0093 and 0102) computes, so goldens
  produced by the TypeScript compare equal.
- Callers must pass `os.Environ()` explicitly; there is no implicit default.

## Alternatives considered
- **Translate JavaScript patterns to RE2** (rewrite `\u`, `[^]`, `\s`): covers
  a few more patterns but still cannot express lookaround or backreferences,
  and a translator is a second regex grammar to keep in sync with ADR 0157's
  checker.
- **Write a backtracking JavaScript regex engine:** exact, but far beyond the
  scope of a redaction safety net, and a new source of ReDoS on user input.
- **Report only what V8 rejects** (reuse `config.InvalidPatterns` as is):
  silently runs a redactor with fewer patterns than the user configured, with
  nothing able to tell them.
- **Byte coverage offsets** (what the set-aside attempt did): natural for Go
  slicing, but the numbers differ from the TypeScript's on any non-ASCII
  text, and the task requires the TypeScript's offsets.
