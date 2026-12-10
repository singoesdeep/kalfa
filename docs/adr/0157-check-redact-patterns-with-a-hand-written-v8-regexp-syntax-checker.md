# 0157. Check `observability.redact_patterns` with a hand-written V8 RegExp syntax checker, not Go's `regexp`

- **Status:** accepted
- **Task:** T2
- **Reversal cost:** moderate

## Context
ConfigSchema's superRefine runs `new RegExp(source, 'g')` on each
`observability.redact_patterns` entry. For a pattern that throws, it reports
`observability.redact_patterns: "<source>" is not a valid regular expression
(<V8's message>)`, for example `(Invalid regular expression: /(/g:
Unterminated group)`. The port has to reproduce both the verdict and the
message. Go's `regexp` package (RE2) uses a different dialect. It rejects
valid JavaScript such as lookbehind `(?<=a)`, backreferences `\1` and
`\k<name>`, and Annex B forms such as `a{` and `]`. It accepts some patterns
JavaScript rejects, and its error text is unrelated to V8's. A config that
loads under the TypeScript Kalfa would fail under the Go one. No library is
allowed (docs/GOPORT.md), and the port must not run Node.

## Decision
`internal/config/regexp.go` holds a hand-written syntax checker for V8's
non-unicode grammar, which is what the `'g'` flag selects. It covers Annex B,
regexp modifiers (`(?i-m:…)`) and duplicate named groups in different
alternatives, as Node 26 ships them. `CheckRegExp(source) error` returns nil
or V8's exact message: "Invalid regular expression: /<source>/g: <reason>".
It produces V8's reasons for unterminated or unmatched groups, `\` at the
end, "Nothing to repeat", "Invalid quantifier" (a quantified lookbehind),
quantifier range order, "Invalid group", flag-group errors, capture group
names (ID_Start and ID_Continue from Go's `unicode` tables, plus `\u`
escapes), duplicate names, named references, character-class ranges
compared in UTF-16 code units, and Annex B escapes. It checks syntax only.
`InvalidPatterns` ports `invalidPatterns` from `src/state/redact.ts` on top
of it.

`testdata/regexp.json` holds about 220 patterns with what
`new RegExp(p, 'g')` said for each on the Node version named in the file.
The Go test requires the same verdict and the same message for every one.

## Consequences
Configs keep their TypeScript verdicts, and users get the same messages.
There are some downsides:

- **The checker does not execute patterns.** Whoever ports redaction
  (`src/state/redact.ts`) still needs a way to run JavaScript-dialect
  patterns. Go's `regexp` cannot run the lookbehind or backreference
  patterns that this checker correctly accepts. That gap is inherited, not
  solved, and that port needs its own decision.
- **The grammar is tied to V8's version.** If a future Node changes what it
  accepts (for example, new flags inside groups), the corpus must be
  regenerated with that Node and the checker updated.
- Limits that V8 enforces only on size ("Too many captures", "Regular
  expression too large") and stack overflow are not reproduced. Patterns
  that large are not realistic in a config file.
- ID_Start and ID_Continue come from Go's Unicode tables, whose Unicode
  version can differ slightly from the ICU in Node for newly added
  characters.

## Alternatives considered
- **Compile with Go's `regexp`.** It gives the wrong verdict for common
  JavaScript patterns and the wrong message for every invalid one.
- **Translate the pattern to RE2 and compile it.** That is a larger piece of
  work that still cannot express lookbehind or backreferences, and it still
  would not give V8's messages.
- **Accept every pattern and report nothing.** The check exists so that a
  pattern which protects nothing is caught before artifacts are written.
  Dropping it is a behaviour change.
