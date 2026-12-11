package agents

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	// Claude's reset hints name IANA zones; the embedded database resolves
	// them where the system has none (Windows). See ADR 0172.
	_ "time/tzdata"
)

const (
	minuteMs = int64(60_000)
	dayMs    = 24 * 60 * minuteMs
)

var (
	relativeReset = regexp.MustCompile(`(?i)\b(?:resets? in|retry (?:in|after)) (\d+(?:\.\d+)?)` + jsSpace + `*(seconds?|minutes?|hours?|[smh])\b`)
	resetHint     = regexp.MustCompile(`(?i)\b(?:resets?` + jsSpace + `+(?:(?:at|on)` + jsSpace + `+)?|(?:retry|try again) at` + jsSpace + `+)([^\r\n]+)`)
	// The ISO pattern up to its final group. The group's lookahead
	// alternative cannot be written in RE2; isoEnd tries it by hand.
	isoStart  = regexp.MustCompile(`(?i)^\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}`)
	isoOffset = regexp.MustCompile(`^[+-]\d{2}:?\d{2}`)
	// Claude: "resets 5pm (America/Los_Angeles)" or "resets Dec 6, 5pm (UTC)".
	//
	// TODO(port): ADR 0288. Without am/pm, the `*` before the optional
	// meridiem takes the space, so the bare-zone branch's `+` has none left
	// and the optional group matches empty: "7:30 utc" drops its UTC and is
	// read in the process's zone. Ported as the TypeScript behaves.
	clockHint = regexp.MustCompile(`(?i)^(?:([A-Za-z]{3}) (\d{1,2}),?` + jsSpace + `+)?(\d{1,2})(?::(\d{2}))?` + jsSpace +
		`*(am|pm)?\b(?:` + jsSpace + `*\(([^)]+)\)|` + jsSpace + `+(UTC|GMT)\b)?`)
	offsetZone = regexp.MustCompile(`^([+\-\x{2212}])(\d{2})(?::?(\d{2}))?$`)
)

// ProviderResetAt reads a reset hint emitted by the CLIs, including Claude's
// wall-clock time with an IANA zone, and returns when the provider resets.
// It reports false when the message has no hint it can read.
//
// The TypeScript returns NaN when an ISO hint does not parse as a date; here
// that is false. Its one caller treats both the same way: NaN > now is false,
// so it falls back to its backoff.
func ProviderResetAt(message string, now time.Time) (time.Time, bool) {
	nowMs := now.UnixMilli()
	if relative := relativeReset.FindStringSubmatch(message); relative != nil {
		amount, _ := strconv.ParseFloat(relative[1], 64)
		unit := strings.ToLower(relative[2][:1])
		scale := 1000.0
		switch unit {
		case "h":
			scale = float64(60 * minuteMs)
		case "m":
			scale = float64(minuteMs)
		}
		ns := amount * scale * float64(time.Millisecond)
		if ns >= math.MaxInt64 {
			// JavaScript yields a far-future number; saturate rather than wrap.
			return now.Add(time.Duration(math.MaxInt64)), true
		}
		return now.Add(time.Duration(ns)), true
	}
	hintMatch := resetHint.FindStringSubmatch(message)
	if hintMatch == nil {
		return time.Time{}, false
	}
	hint := hintMatch[1]
	if iso, ok := isoMatch(hint); ok {
		ms, ok := dateParseISO(strings.Replace(iso, " ", "T", 1))
		if !ok {
			return time.Time{}, false
		}
		return time.UnixMilli(ms).UTC(), true
	}
	ms, ok := clockResetAt(hint, nowMs)
	if !ok {
		return time.Time{}, false
	}
	return time.UnixMilli(ms).UTC(), true
}

// isoMatch is
// /^\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}(?::\d{2}(?:\.\d+)?)?(?:Z|[+-]\d{2}:?\d{2}|(?![\w:+-]|\.\d))/i.exec(hint)?.[0].
// It tries the end positions in the order a backtracking engine does:
// seconds with the longest fraction first, then shorter fractions, then
// seconds alone, then no seconds; and at each, Z, an offset, then the
// lookahead.
func isoMatch(hint string) (string, bool) {
	base := isoStart.FindStringIndex(hint)
	if base == nil {
		return "", false
	}
	var ends []int
	at := base[1]
	if len(hint) >= at+3 && hint[at] == ':' && isDigit(hint[at+1]) && isDigit(hint[at+2]) {
		seconds := at + 3
		if len(hint) > seconds && hint[seconds] == '.' {
			digits := seconds + 1
			for digits < len(hint) && isDigit(hint[digits]) {
				digits++
			}
			for end := digits; end > seconds+1; end-- {
				ends = append(ends, end)
			}
		}
		ends = append(ends, seconds)
	}
	ends = append(ends, at)
	for _, end := range ends {
		rest := hint[end:]
		if rest != "" && (rest[0] == 'Z' || rest[0] == 'z') {
			return hint[:end+1], true
		}
		if offset := isoOffset.FindString(rest); offset != "" {
			return hint[:end+len(offset)], true
		}
		// (?![\w:+-]|\.\d)
		if rest == "" {
			return hint[:end], true
		}
		c := rest[0]
		if isWordByte(c) || c == ':' || c == '+' || c == '-' {
			continue
		}
		if c == '.' && len(rest) > 1 && isDigit(rest[1]) {
			continue
		}
		return hint[:end], true
	}
	return "", false
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isWordByte(c byte) bool {
	return isDigit(c) || c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// dateParseISO is V8's Date.parse for the strings isoMatch returns (with
// the first space replaced by T): YYYY-MM-DDTHH:mm[:ss[.f+]] followed by
// Z, an offset with or without a colon, or nothing. The rules were pinned
// with Node (see reset_test.go and ADR 0173):
//   - T and Z may be lower case;
//   - the month is 1..12 and the day 1..31, and a day past the month's end
//     rolls into the next month;
//   - the hour is 0..24, 24 only at exactly 24:00:00.000, which is the next
//     day's midnight; minutes and seconds are 0..59;
//   - the fraction is truncated to milliseconds;
//   - an offset's hours are 0..23 and its minutes 0..59;
//   - with no zone the time is local (time.Local), resolved as ECMAScript
//     does at a transition.
func dateParseISO(s string) (int64, bool) {
	num := func(from, to int) int { n, _ := strconv.Atoi(s[from:to]); return n }
	year, month, day := num(0, 4), num(5, 7), num(8, 10)
	hour, minute := num(11, 13), num(14, 16)
	second, milli := 0, 0
	rest := s[16:]
	if strings.HasPrefix(rest, ":") {
		second = num(17, 19)
		rest = s[19:]
		if strings.HasPrefix(rest, ".") {
			end := 1
			for end < len(rest) && isDigit(rest[end]) {
				end++
			}
			fraction := (rest[1:end] + "00")[:3]
			milli, _ = strconv.Atoi(fraction)
			rest = rest[end:]
		}
	}
	if month < 1 || month > 12 || day < 1 || day > 31 || hour > 24 || minute > 59 || second > 59 {
		return 0, false
	}
	if hour == 24 && (minute != 0 || second != 0 || milli != 0) {
		return 0, false
	}
	wall := time.Date(year, time.Month(month), day, hour, minute, second, milli*int(time.Millisecond), time.UTC).UnixMilli()
	switch {
	case rest == "":
		return localToUTC(wall, time.Local), true
	case rest == "Z" || rest == "z":
		return wall, true
	default:
		sign := int64(1)
		if rest[0] == '-' {
			sign = -1
		}
		digits := strings.Replace(rest[1:], ":", "", 1)
		offsetHours, _ := strconv.Atoi(digits[:2])
		offsetMinutes, _ := strconv.Atoi(digits[2:])
		if offsetHours > 23 || offsetMinutes > 59 {
			return 0, false
		}
		return wall - sign*int64(offsetHours*60+offsetMinutes)*minuteMs, true
	}
}

// localToUTC is ECMAScript's UTC(t) for a wall time in loc, in
// milliseconds: of the instants that show this wall time, the earliest (a
// repeated hour resolves to its first occurrence); when none does (a
// skipped hour), the offset in force before the transition applies, which
// moves the time forward.
func localToUTC(wall int64, loc *time.Location) int64 {
	offsetAt := func(ms int64) int64 {
		_, offset := time.UnixMilli(ms).In(loc).Zone()
		return int64(offset) * 1000
	}
	before := offsetAt(wall - dayMs)
	after := offsetAt(wall + dayMs)
	best, found := int64(0), false
	for _, offset := range []int64{before, after} {
		instant := wall - offset
		if offsetAt(instant) == offset && (!found || instant < best) {
			best, found = instant, true
		}
	}
	if !found {
		return wall - before
	}
	return best
}

// clockResetAt ports the clock branch of providerResetAt
// (src/agents/provider-failure.ts:93-120), in milliseconds.
func clockResetAt(hint string, now int64) (int64, bool) {
	clock := clockHint.FindStringSubmatchIndex(hint)
	if clock == nil {
		return 0, false
	}
	group := func(i int) (string, bool) {
		if clock[2*i] < 0 {
			return "", false
		}
		return hint[clock[2*i]:clock[2*i+1]], true
	}
	monthName, hasMonth := group(1)
	dayText, hasDay := group(2)
	hourText, _ := group(3)
	minuteText, hasMinute := group(4)
	meridiem, hasMeridiem := group(5)
	zone, hasZone := group(6)
	utc, hasUTC := group(7)

	hour, _ := strconv.Atoi(hourText)
	minute := 0
	if hasMinute {
		minute, _ = strconv.Atoi(minuteText)
	}
	if minute > 59 || hour > 23 || (hasMeridiem && (hour < 1 || hour > 12)) {
		return 0, false
	}
	targetHour := hour
	if hasMeridiem {
		targetHour = hour % 12
		if strings.ToLower(meridiem) == "pm" {
			targetHour += 12
		}
	}
	var loc *time.Location
	switch {
	case hasZone:
		loc = intlTimeZone(zone)
	case hasUTC:
		loc = intlTimeZone(utc)
	default:
		// timeZone: undefined is the process's own zone.
		loc = time.Local
	}
	if loc == nil {
		// Unknown time zone. Fall back to the ordinary retry schedule.
		return 0, false
	}
	// The zone's wall clock at time, to the minute, read as if it were UTC.
	wallTime := func(ms int64) int64 {
		t := time.UnixMilli(ms).In(loc)
		return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, time.UTC).UnixMilli()
	}
	today := time.UnixMilli(wallTime(now)).UTC()
	month := int(today.Month()) - 1
	if hasMonth {
		month = slices.Index(strings.Split("jan feb mar apr may jun jul aug sep oct nov dec", " "), strings.ToLower(monthName))
	}
	if month < 0 {
		return 0, false
	}
	day := today.Day()
	if hasDay {
		day, _ = strconv.Atoi(dayText)
	}
	target := time.Date(today.Year(), time.Month(month+1), day, targetHour, minute, 0, 0, time.UTC).UnixMilli()
	if !hasDay && target < wallTime(now) {
		target += dayMs
	}
	actual := target + (target - wallTime(target))
	actual += target - wallTime(actual)
	return actual, true
}

// intlTimeZone resolves a timeZone the way Intl.DateTimeFormat accepts it,
// as far as ADR 0173 goes: UTC and GMT in any case, a fixed offset (±HH,
// ±HHMM or ±HH:MM, with U+2212 as a minus too), or an IANA name in its
// canonical case. It returns nil for anything else.
func intlTimeZone(zone string) *time.Location {
	if strings.EqualFold(zone, "UTC") || strings.EqualFold(zone, "GMT") {
		return time.UTC
	}
	if m := offsetZone.FindStringSubmatch(zone); m != nil {
		hours, _ := strconv.Atoi(m[2])
		minutes := 0
		if m[3] != "" {
			minutes, _ = strconv.Atoi(m[3])
		}
		if hours > 23 || minutes > 59 {
			return nil
		}
		seconds := (hours*60 + minutes) * 60
		if m[1] != "+" {
			seconds = -seconds
		}
		return time.FixedZone(zone, seconds)
	}
	// time.LoadLocation also takes "Local" (and ""), which Intl rejects.
	if zone == "Local" || zone == "" {
		return nil
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return nil
	}
	return loc
}
