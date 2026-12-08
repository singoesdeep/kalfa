# 0173. Reset hints reimplement V8's `Date.parse` for the ISO form and accept a subset of `Intl` time zone names

- **Status:** accepted
- **Task:** T5
- **Reversal cost:** moderate

## Context
`providerResetAt` (`provider-failure.ts:82-121`) relies on two JavaScript
built-ins that Go does not have.
- **`Date.parse`** of the matched ISO text. Its behaviour depends on the
  input:
  - lower-case `t` and `z` are accepted;
  - `+0530` goes through V8's legacy parser;
  - a day up to 31 rolls into the next month, and `24:00` is the next
    midnight;
  - local times are disambiguated at DST transitions;
  - an invalid date gives `NaN`.
- **`Intl.DateTimeFormat`** with `timeZone` set to the captured zone. It
  accepts IANA names in any case, legacy links, `UTC` and `GMT` in any case,
  and offsets `±HH`, `±HHMM` and `±HH:MM`, with U+2212 as a minus too. It
  rejects everything else with a `RangeError`. With `timeZone: undefined`
  it uses the process zone.
`time.Parse` and `time.LoadLocation` behave differently on most of these
points.

## Decision
- **`dateParseISO`** parses the fields of the only shapes `isoMatch` can
  return. The rules were pinned with Node 26, and `TestDateParseISO` holds
  each probe:
  - the month is 1..12 and the day 1..31, and a day past the month's end
    rolls into the next month;
  - the hour is 0..24, with 24 only at exactly `24:00:00.000`;
  - minutes and seconds are 0..59;
  - the fraction is truncated to milliseconds;
  - an offset, with or without a colon, has hours 0..23 and minutes 0..59;
  - `Z` and `z` are UTC.
- **Zone-less times.** A time with no zone is local (`time.Local`). It is
  resolved by ECMAScript's rule rather than `time.Date`'s undocumented one:
  a repeated hour takes its earliest instant, and a skipped hour uses the
  offset before the transition, which moves it forward. Node agrees for
  `America/Los_Angeles` (`2026-03-08T02:30` gives 10:30Z and
  `2026-11-01T01:30` gives 08:30Z).
- **`NaN`.** Where TypeScript returns `NaN`, Go returns `false`. Its only
  caller (`src/runner/provider-wait.ts`) tests `resetAt > now`, which is
  false for both, so the caller falls back to backoff either way.
- **`intlTimeZone`** accepts:
  - `UTC` and `GMT` in any case, as `time.UTC`;
  - fixed offsets as `time.FixedZone`, with the same ranges as Intl;
  - other names through `time.LoadLocation` with their exact case.
  It rejects `Local` and the empty string, which `LoadLocation` would accept
  and Intl rejects. A clock hint with no zone uses `time.Local`.
- **Relative hints.** These are float arithmetic, as in TypeScript. A
  result past `time.Duration`'s range saturates at the maximum duration
  instead of wrapping to a negative.
- **The clock form's `wallTime` arithmetic.** This is ported literally in
  int64 milliseconds. `time.Date` in UTC stands in for `Date.UTC`, since
  both normalise overflow.

## Consequences
- The hints the CLIs actually print, and every Date.parse case probed,
  give the same instant as TypeScript.
- **Known difference.** An IANA name in non-canonical case, such as
  `america/los_angeles`, resolves in Node and not in Go. That hint falls
  back to the ordinary retry schedule. Supporting it would need a
  case-insensitive index of the zone database, which the standard library
  does not expose.
- `LoadLocation` and ICU may disagree on legacy aliases. Where a name is
  missing from Go's database, the result is again a fallback, never a wrong
  time.
- A future change to the ISO regex has to be mirrored in both `isoMatch`
  and `dateParseISO`.

## Alternatives considered
- `time.Parse` with layouts. It rejects day 31 in short months, `24:00`, and
  fractions longer than nine digits, and it has no hook for ECMAScript's
  DST rule.
- `time.Date` with `time.Local` for zone-less times. Go documents no
  guarantee in gaps or overlaps.
- Title-casing unknown zone names before retrying `LoadLocation`. That is a
  heuristic, and it fails for names like `America/Port-au-Prince`.
