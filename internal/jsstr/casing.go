package jsstr

import (
	"strings"
	"unicode"
)

// ToLowerCase is s.toLowerCase(). It is strings.ToLower except for the two
// mappings JavaScript takes from Unicode's SpecialCasing that Go's simple
// case mapping lacks:
//
//   - U+0130 (capital I with dot above) becomes "i" and U+0307, two
//     characters, where Go gives a plain "i".
//   - U+03A3 (capital sigma) becomes the final form U+03C2 when it ends a
//     word (Final_Sigma): a cased letter comes before it and none after,
//     skipping case-ignorable characters on both sides, as V8 checks it.
//
// The Unicode version is Go's, which may trail or lead V8's for newly
// assigned characters.
func ToLowerCase(s string) string {
	if !strings.ContainsAny(s, "İΣ") {
		return strings.ToLower(s)
	}
	runes := []rune(s)
	var b strings.Builder
	b.Grow(len(s) + 2)
	for i, r := range runes {
		switch r {
		case 0x0130:
			b.WriteString("i\u0307")
		case 0x03A3:
			if finalSigma(runes, i) {
				b.WriteRune(0x03C2)
			} else {
				b.WriteRune(0x03C3)
			}
		default:
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

// finalSigma is the Final_Sigma condition for the sigma at runes[i]. A
// character that is both cased and case-ignorable (U+02B0) is skipped as
// case-ignorable, which is what V8 does: "ʰΣ" lowers to "ʰσ".
func finalSigma(runes []rune, i int) bool {
	before := false
	for j := i - 1; j >= 0; j-- {
		if caseIgnorable(runes[j]) {
			continue
		}
		before = cased(runes[j])
		break
	}
	if !before {
		return false
	}
	for j := i + 1; j < len(runes); j++ {
		if caseIgnorable(runes[j]) {
			continue
		}
		return !cased(runes[j])
	}
	return true
}

// cased is Unicode's Cased property: Lu, Ll, Lt, Other_Lowercase and
// Other_Uppercase.
func cased(r rune) bool {
	return unicode.In(r, unicode.Lu, unicode.Ll, unicode.Lt, unicode.Other_Lowercase, unicode.Other_Uppercase)
}

// caseIgnorable is Unicode's Case_Ignorable property: Mn, Me, Cf, Lm, Sk and
// the Word_Break classes MidLetter, MidNumLet and Single_Quote.
func caseIgnorable(r rune) bool {
	switch r {
	case '\'', '.', ':', 0x00B7, 0x0387, 0x055F, 0x05F4, 0x2018, 0x2019, 0x2024,
		0x2027, 0xFE13, 0xFE52, 0xFE55, 0xFF07, 0xFF0E, 0xFF1A:
		return true
	}
	return unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf, unicode.Lm, unicode.Sk)
}
