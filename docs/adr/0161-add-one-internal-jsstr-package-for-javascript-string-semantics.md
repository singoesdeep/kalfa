# 0161. Add one `internal/jsstr` package that every Go port uses for JavaScript string and number formatting semantics

- **Status:** accepted
- **Task:** T1
- **Reversal cost:** moderate

## Context
The TypeScript is the specification, byte for byte, and it leans on
JavaScript string semantics that Go's standard library does not share:

- `s.length` and `s.slice()` count UTF-16 code units, not bytes or runes,
  and `slice` takes negative indices and can cut a surrogate pair in half.
- `s.trim()` removes JavaScript's WhiteSpace and LineTerminator set, which is
  not `unicode.IsSpace` (U+0085 is space to Go but not to JavaScript; U+FEFF
  is space to JavaScript but not to Go). `strings.TrimSpace` is therefore not
  equivalent.
- `Date.prototype.toISOString()` has a fixed shape (UTC, milliseconds, `Z`,
  six-digit signed years outside 0..9999).
- `Number.prototype.toFixed()` rounds an exact tie to the larger integer,
  where `strconv.FormatFloat` rounds half to even (`(1.03125).toFixed(4)` is
  `1.0313`; strconv gives `1.0312`).

Until now each package wrote its own private helper (`sliceUTF16` in
`internal/config/validate.go`, ADR 0159; `validation.StringLength`). Every G2
and later port (gates trim output, the runner slices and formats times and
costs) needs the same functions, and a dozen private copies would drift.

## Decision
Add `internal/jsstr`, standard library only, with:

- `Len(s)`: UTF-16 length (delegates to `validation.StringLength`).
- `Slice(s, start, end)` and `SliceFrom(s, start)`: `String.prototype.slice`
  on UTF-16 units, negative indices from the end, clamped, `""` when start is
  at or after end. A half surrogate pair becomes U+FFFD, the bytes Node writes
  for a lone surrogate, as in ADR 0159.
- `IsSpace(r)`, `Trim`, `TrimStart`, `TrimEnd`: JavaScript's whitespace set
  (U+0009..U+000D, U+0020, U+00A0, U+1680, U+2000..U+200A, U+2028, U+2029,
  U+202F, U+205F, U+3000, U+FEFF). `IsSpace` is also what `/\s/` matches, so
  a port of `split(/\s+/)` uses `strings.FieldsFunc(jsstr.Trim(s), jsstr.IsSpace)`.
- `ISOString(t)`: `toISOString`, including the expanded-year form.
- `ToFixed(x, digits)`: `toFixed` computed exactly with `math/big`; ties go
  to the larger magnitude, a negative value keeps its sign even when it
  rounds to zero (`-0.00`), `-0` does not, NaN and |x| >= 1e21 are `String(x)`
  (via `validation.FormatNumber`), and digits outside 0..100 panics where
  JavaScript throws a RangeError.

Every expected value in the table tests was produced by `node -e`.
`internal/config` keeps its private `sliceUTF16`, unchanged.

## Consequences
- Later ports call `jsstr` instead of `strings.TrimSpace`, byte slicing or
  `strconv` rounding wherever the TypeScript uses the JavaScript builtin. A
  reviewer should treat `strings.TrimSpace` on a ported `.trim()` as a bug.
- Two implementations of the UTF-16 slice exist until someone moves
  `internal/config` onto `jsstr`; they must stay in agreement.
- A Go string cannot carry a lone surrogate, so any port that needs to keep
  one (rather than write it) cannot use these functions as they are.
- `ToFixed` allocates big numbers on every call; fine for report text, not
  for a hot loop.

## Alternatives considered
- **Private helpers in each package.** Rejected: the same subtle rules (tie
  rounding, the whitespace set) would be re-derived and re-tested many times.
- **Put them in `internal/validation`.** Rejected: that package reproduces
  zod's issues (ADR 0153); string formatting is a different concern, and
  most callers do no validation.
- **`strconv.FormatFloat(x, 'f', d, 64)` for `toFixed`.** Rejected: it
  rounds exact ties to even.
