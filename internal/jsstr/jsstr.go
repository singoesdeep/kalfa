// Package jsstr reproduces the JavaScript string and number formatting
// semantics the TypeScript Kalfa relies on, so ported code can match its
// output byte for byte. See ADR 0161.
//
// JavaScript strings are sequences of UTF-16 code units; Go strings are
// UTF-8 bytes. Every length and index here is in UTF-16 code units. A Go
// string cannot hold a lone surrogate, so wherever JavaScript would produce
// one (a surrogate pair cut in half) these functions produce U+FFFD, which
// is the byte sequence Node writes for a lone surrogate (ADR 0159).
package jsstr

import (
	"math"
	"math/big"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/singoesdeep/kalfa/internal/validation"
)

// Len is s.length: the number of UTF-16 code units.
func Len(s string) int {
	return validation.StringLength(s)
}

// Slice is s.slice(start, end) on UTF-16 code units. Negative indices count
// from the end and both are clamped to [0, Len(s)]; start at or after end
// gives "". Half of a split surrogate pair becomes U+FFFD.
func Slice(s string, start, end int) string {
	units := utf16.Encode([]rune(s))
	n := len(units)
	from := clampIndex(start, n)
	to := clampIndex(end, n)
	if from >= to {
		return ""
	}
	if from == 0 && to == n {
		return s
	}
	return string(utf16.Decode(units[from:to]))
}

// SliceFrom is s.slice(start): Slice to the end of the string.
func SliceFrom(s string, start int) string {
	return Slice(s, start, math.MaxInt)
}

func clampIndex(i, n int) int {
	if i < 0 {
		i += n
		if i < 0 {
			return 0
		}
		return i
	}
	if i > n {
		return n
	}
	return i
}

// IsSpace reports whether r is in JavaScript's WhiteSpace or LineTerminator
// set: what String.prototype.trim removes and what /\s/ matches. It differs
// from unicode.IsSpace (U+0085 is not in it; U+FEFF is).
func IsSpace(r rune) bool {
	switch r {
	case 0x09, 0x0A, 0x0B, 0x0C, 0x0D, 0x20,
		0x00A0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
		return true
	}
	return r >= 0x2000 && r <= 0x200A
}

// Trim is s.trim().
func Trim(s string) string {
	return strings.TrimFunc(s, IsSpace)
}

// TrimStart is s.trimStart().
func TrimStart(s string) string {
	return strings.TrimLeftFunc(s, IsSpace)
}

// TrimEnd is s.trimEnd().
func TrimEnd(s string) string {
	return strings.TrimRightFunc(s, IsSpace)
}

// ISOString is date.toISOString(): UTC with millisecond precision. Years
// outside 0..9999 use JavaScript's expanded form, a sign and six digits.
func ISOString(t time.Time) string {
	u := t.UTC().Truncate(time.Millisecond)
	rest := u.Format("-01-02T15:04:05.000Z")
	y := u.Year()
	if y >= 0 && y <= 9999 {
		return pad(y, 4) + rest
	}
	if y < 0 {
		return "-" + pad(-y, 6) + rest
	}
	return "+" + pad(y, 6) + rest
}

func pad(n, width int) string {
	s := big.NewInt(int64(n)).String()
	for len(s) < width {
		s = "0" + s
	}
	return s
}

// ToFixed is x.toFixed(digits). It picks the integer n for which
// n / 10^digits is closest to |x| and, on an exact tie, the larger n — not
// strconv's round half to even. A negative x keeps its sign even when n is
// 0 ("-0.00"); -0 does not ("0.00"). NaN and |x| >= 1e21 are formatted as
// String(x), as JavaScript does. digits outside 0..100 panics, where
// JavaScript throws a RangeError.
func ToFixed(x float64, digits int) string {
	if digits < 0 || digits > 100 {
		panic("toFixed() digits argument must be between 0 and 100")
	}
	if math.IsNaN(x) {
		return "NaN"
	}
	if math.Abs(x) >= 1e21 {
		return validation.FormatNumber(x)
	}
	sign := ""
	if x < 0 {
		sign = "-"
		x = -x
	}
	r := new(big.Rat).SetFloat64(x)
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(digits)), nil)
	r.Mul(r, new(big.Rat).SetInt(scale))
	r.Add(r, big.NewRat(1, 2))
	n := new(big.Int).Quo(r.Num(), r.Denom()) // floor: r is non-negative
	m := n.String()
	if digits == 0 {
		return sign + m
	}
	if len(m) <= digits {
		m = strings.Repeat("0", digits+1-len(m)) + m
	}
	k := len(m) - digits
	return sign + m[:k] + "." + m[k:]
}
