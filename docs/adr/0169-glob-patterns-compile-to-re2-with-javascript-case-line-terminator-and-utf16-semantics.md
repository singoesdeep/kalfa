# 0169. Glob patterns compile to RE2 with JavaScript's case canonicalisation, line terminators and UTF-16 unit counting for `?`

- **Status:** accepted
- **Task:** T4
- **Reversal cost:** moderate

## Context
`globToRegExp` in `src/gates/protected.ts` builds a JavaScript `RegExp` with
the `i` flag and no `u` or `s` flag. The Go port has to return a
`*regexp.Regexp` that matches the same strings. A token-for-token
translation with RE2's `(?i)` gets three things wrong.

- **Case folding.** RE2's `(?i)` uses Unicode simple case folding. So `s`
  also matches `ſ` (U+017F), `k` matches the Kelvin sign (U+212A), `å`
  matches the Angstrom sign, and `ᾳ` matches `ᾼ`. JavaScript's non-unicode
  ignoreCase compares `Canonicalize(ch)`: the single-unit `toUpperCase()`,
  except that a unit stays itself when its upper case is longer than one
  unit, or when it is non-ASCII and its upper case is ASCII. None of those
  pairs match in Node. The default patterns contain `s` and `k` (`tests`,
  `check`), so with `(?i)` a path like `teſts/a` would be protected in Go
  and not in TypeScript.
- **Line terminators.** JavaScript's `.` without `s` stops at `\n`, `\r`,
  U+2028 and U+2029. RE2's stops only at `\n`. `**` produces `.*`, so a
  path like `a\rb/check.js` differs.
- **`?` and astral characters.** Without `u`, JavaScript's `[^/]` (from `?`)
  consumes one UTF-16 unit. So `?` does not match `😀` but `??` does, and
  `*?` does too. RE2 matches whole code points, so a per-token translation
  cannot express half a character.

## Decision
`GlobToRegExp` walks the pattern by rune. It never emits `(?i)` or `.`.

- **Literals.**
  - An ASCII letter becomes the class of its two ASCII cases (`[kK]`).
    Other ASCII characters go through `regexp.QuoteMeta`.
  - A BMP literal becomes the class of every non-surrogate BMP unit with
    the same `Canonicalize` value. That value comes from `unicode.ToUpper`,
    plus a table of the 102 BMP units whose JavaScript `toUpperCase()` is
    multi-unit (generated with Node, Unicode 17.0). The classes are
    computed once.
  - An astral literal matches only itself.
  - A class with one member is quoted instead.
- **`*` and `**`.** `*` is `[^/]*`, and `**` is `[^\n\r\x{2028}\x{2029}]*`.
  `**/` is `(?:[^\n\r\x{2028}\x{2029}]*/)?`.
- **Runs that contain `?`.** Each maximal run of wildcards between literals
  that contains a `?` is translated through two states. `a` (aligned) means
  no character is split. `h` means the high surrogate of an astral
  character has been consumed and its low one is owed.
  - Each wildcard gets a 2×2 table of regexes for a→a, a→h, h→a and h→h.
    For example, `?` gives a→a `[^/\x{10000}-\x{10FFFF}]`, a→h
    `[\x{10000}-\x{10FFFF}]`, h→a the empty string, and h→h impossible.
  - The run's tables are composed by halves (matrix product, alternation
    over the middle state), and the run contributes its a→a entry.
  - Literals, the start and the end are always aligned, because no literal
    begins with a low surrogate.
- **Runs without `?`.** These use the plain aligned translation. Every star
  accepts a whole astral character, so a split between two stars matches
  nothing more.

**Checks.**
- The `Canonicalize` values were compared with Node for all 63,488
  non-surrogate BMP units, with no differences.
- `GlobToRegExp` and `IsProtected` were compared with the real
  `src/gates/protected.ts` on 80,000 random pattern/path pairs, with no
  differences. 19,273 of the pairs had `?` in the pattern and an emoji in
  the path. The alphabet included `ſ`, the Kelvin sign, `µ`/`μ`,
  `\n`/`\r`/U+2028, regex metacharacters and an emoji.
- The tests pin a table of those answers.

## Consequences
- **Agreement.** Go and TypeScript agree on which strings each pattern
  matches, astral characters included.
- **Regex size.** The regex grows quadratically with the length of a
  wildcard run that contains `?`. 64 `?` give about 48 KB and compile in
  about 2 ms. Runs without `?`, and therefore every default pattern, keep
  the short linear form.
- **Unicode drift.** The case classes follow Go's Unicode tables plus a
  Node-generated exception list. A Unicode version change on either side
  can make them drift, and nothing re-checks this automatically.
- **Regex text.** The text differs from the JavaScript `source`. Callers
  must use the `*regexp.Regexp`, not compare or print its source.
- **First-use cost.** The first non-ASCII literal builds a map of 64K
  entries once, which takes a few milliseconds.

## Alternatives considered
- **`(?i)` and `.` as written.** Simpler, but it differs on `ſ`, the Kelvin
  sign and `\r` for the default patterns themselves.
- **`?` as one code point.** Simple, but it differs whenever a path has an
  astral character, and the port's rules ask for the same behaviour.
- **Left-to-right composition of the two states.** The regex doubles with
  each wildcard, which is exponential for runs like `*?*?*?`.
- **Transcoding the input to UTF-16-like runes before matching.** Go
  strings cannot hold lone surrogates, private-use stand-ins could collide
  with real characters, and the returned regex would not work on plain
  paths.
