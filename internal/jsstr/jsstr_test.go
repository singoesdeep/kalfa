package jsstr

import (
	"math"
	"testing"
	"time"
)

// Expected values below were taken from node (v22): node -e "...".

const rocket = "\U0001F680" // U+1F680, a surrogate pair in UTF-16

func TestLen(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"", 0},
		{"abc", 3},
		{"\u00E9" + rocket, 3}, // '\u00E9\U0001F680'.length
		{rocket + rocket, 4},
		{"\u4E2D", 1},
	}
	for _, c := range cases {
		if got := Len(c.in); got != c.want {
			t.Errorf("Len(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestSlice(t *testing.T) {
	cases := []struct {
		name       string
		in         string
		start, end int
		want       string
	}{
		{"plain", "abcdef", 1, 3, "bc"},
		{"negative start", "abcdef", -2, 6, "ef"},
		{"negative end", "abcdef", 0, -1, "abcde"},
		{"both negative", "abcdef", -3, -1, "de"},
		{"start past end", "abcdef", 4, 2, ""},
		{"clamped high", "abcdef", 2, 100, "cdef"},
		{"clamped low", "abcdef", -100, 2, "ab"},
		{"empty", "", 0, 5, ""},
		{"whole emoji", "a" + rocket, 0, 3, "a" + rocket},
		{"split pair keeps high half as U+FFFD", "a" + rocket, 0, 2, "a\uFFFD"},      // 'a\U0001F680'.slice(0, 2)
		{"split pair keeps low half as U+FFFD", "a" + rocket + "b", 2, 4, "\uFFFDb"}, // 'a\U0001F680b'.slice(2, 4)
		{"negative index into a pair", rocket + "x", -2, -1, "\uFFFD"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Slice(c.in, c.start, c.end); got != c.want {
				t.Errorf("Slice(%q, %d, %d) = %q, want %q", c.in, c.start, c.end, got, c.want)
			}
		})
	}
}

func TestSliceFrom(t *testing.T) {
	cases := []struct {
		in    string
		start int
		want  string
	}{
		{"abcdef", -2, "ef"},
		{"abcdef", 2, "cdef"},
		{"abcdef", 6, ""},
		{"abcdef", 10, ""},
		{"abcdef", -10, "abcdef"},
		{rocket + "z", 1, "\uFFFDz"},
	}
	for _, c := range cases {
		if got := SliceFrom(c.in, c.start); got != c.want {
			t.Errorf("SliceFrom(%q, %d) = %q, want %q", c.in, c.start, got, c.want)
		}
	}
}

func TestTrim(t *testing.T) {
	all := "\t\n\v\f\r \u00A0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200A\u2028\u2029\u202F\u205F\u3000\ufeff"
	cases := []struct {
		name                string
		in                  string
		trim, start, endStr string
	}{
		{"nbsp and bom", "\u00A0x y\ufeff", "x y", "x y\ufeff", "\u00A0x y"},
		{"every js whitespace", all + "x" + all, "x", "x" + all, all + "x"},
		// U+0085 is whitespace to unicode.IsSpace but not to JavaScript:
		// '\u0085x'.trim().length === 2.
		{"next line survives", "\u0085x\u0085", "\u0085x\u0085", "\u0085x\u0085", "\u0085x\u0085"},
		// U+180E stopped being whitespace in Unicode 6.3: '\u180Ex'.trim().length === 2.
		{"mongolian vowel separator survives", "\u180Ex", "\u180Ex", "\u180Ex", "\u180Ex"},
		{"only whitespace", " \u3000 ", "", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Trim(c.in); got != c.trim {
				t.Errorf("Trim = %q, want %q", got, c.trim)
			}
			if got := TrimStart(c.in); got != c.start {
				t.Errorf("TrimStart = %q, want %q", got, c.start)
			}
			if got := TrimEnd(c.in); got != c.endStr {
				t.Errorf("TrimEnd = %q, want %q", got, c.endStr)
			}
		})
	}
}

func TestISOString(t *testing.T) {
	cases := []struct {
		in   time.Time
		want string
	}{
		{time.Date(2026, 1, 2, 3, 4, 5, 6_000_000, time.UTC), "2026-01-02T03:04:05.006Z"},
		{time.Date(2026, 1, 2, 3, 4, 5, 6_999_999, time.UTC), "2026-01-02T03:04:05.006Z"},
		{time.Date(2026, 1, 2, 6, 4, 5, 0, time.FixedZone("TRT", 3*3600)), "2026-01-02T03:04:05.000Z"},
		{time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC), "+010000-01-01T00:00:00.000Z"},
		{time.Date(-1, 1, 1, 0, 0, 0, 0, time.UTC), "-000001-01-01T00:00:00.000Z"},
	}
	for _, c := range cases {
		if got := ISOString(c.in); got != c.want {
			t.Errorf("ISOString(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestToFixed(t *testing.T) {
	cases := []struct {
		x      float64
		digits int
		want   string
	}{
		{1.03125, 4, "1.0313"}, // exact tie: the larger n, where strconv gives 1.0312
		{-1.03125, 4, "-1.0313"},
		{2.5, 0, "3"},
		{-1.5, 0, "-2"},
		{0.5, 0, "1"},
		{1.005, 2, "1.00"}, // 1.005 is below the tie in binary
		{-0.0001, 2, "-0.00"},
		{math.Copysign(0, -1), 2, "0.00"},
		{0, 0, "0"},
		{0.000001, 7, "0.0000010"},
		{123.456, 10, "123.4560000000"},
		{12.345, 1, "12.3"},
		{1e21, 2, "1e+21"},
		{-1e21, 2, "-1e+21"},
		{math.Inf(1), 2, "Infinity"},
		{math.NaN(), 2, "NaN"},
		{0.1, 20, "0.10000000000000000555"},
	}
	for _, c := range cases {
		if got := ToFixed(c.x, c.digits); got != c.want {
			t.Errorf("ToFixed(%v, %d) = %q, want %q", c.x, c.digits, got, c.want)
		}
	}
}
