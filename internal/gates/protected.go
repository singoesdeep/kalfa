// Protected paths: the files a task should not normally be rewriting. This
// ports src/gates/protected.ts.
//
// This exists because of a specific observed failure. Given a test suite that
// was mathematically impossible to satisfy, the builder relaxed an assertion,
// wrote a decision record containing a correct impossibility proof, and the
// reviewer passed it. That particular call was defensible. The problem is what
// it reveals: the reviewer accepted a *rationale* it had not independently
// checked, and a builder that fabricates a plausible rationale for weakening a
// test looks identical from the reviewer's seat.
//
// Kalfa cannot judge whether a given test change is legitimate: that needs
// the domain knowledge and the stake that only the human has. What it can do
// is guarantee the change is never quiet: flag it to the reviewer with an
// explicit instruction to verify rather than accept, and put it on the board
// so it is the first thing read in the morning.
//
// A mechanical detector, not an opinion.

package gates

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
	"unicode"

	"github.com/singoesdeep/kalfa/internal/config"
)

// DefaultProtectedPaths is DEFAULT_PROTECTED_PATHS. internal/config holds the
// one copy (src/config/schema.ts imports it for the protected_paths default),
// so this re-exports it rather than defining a second list.
var DefaultProtectedPaths = config.DefaultProtectedPaths

// The JavaScript regex globToRegExp builds has no s flag, so its `.` stops
// at every line terminator; RE2's `.` stops only at \n. This class is the
// JavaScript `.`, spelled out.
const jsDot = `[^\n\r\x{2028}\x{2029}]`

// GlobToRegExp translates a glob into a regex, as globToRegExp does.
//
// Deliberately small: `**` crosses directory separators, `*` and `?` do not,
// everything else is literal. A dependency for this would be a dependency to
// audit, and the pattern set is short and known.
//
// The result matches the strings the JavaScript RegExp (flag i, no u) does,
// see ADR 0169: literals become explicit classes of the code units that
// JavaScript's case-insensitive canonicalisation makes equal, rather than
// RE2's (?i) folding; `.` excludes all four JavaScript line terminators; and
// `?` counts UTF-16 units, so it matches half of an astral character.
func GlobToRegExp(pattern string) *regexp.Regexp {
	var out strings.Builder
	var run []globToken // wildcard tokens since the last literal
	flush := func() {
		out.WriteString(runRegexp(run))
		run = run[:0]
	}
	runes := []rune(pattern)
	for i := 0; i < len(runes); i++ {
		char := runes[i]
		if char == '*' {
			if i+1 < len(runes) && runes[i+1] == '*' {
				// `**/` should also match zero directories, so `**/x` matches `x`.
				if i+2 < len(runes) && runes[i+2] == '/' {
					run = append(run, tokDirs)
					i += 2
				} else {
					run = append(run, tokAny)
					i++
				}
			} else {
				run = append(run, tokSegment)
			}
			continue
		}
		if char == '?' {
			run = append(run, tokOne)
			continue
		}
		flush()
		out.WriteString(literal(char))
	}
	flush()
	// Paths from git are posix-style and repo-relative; match the whole path.
	// Without the m flag, RE2's $ matches only at the end of the text, as
	// JavaScript's does.
	return regexp.MustCompile(`^` + out.String() + `$`)
}

// globToken is one wildcard of a glob.
type globToken int

const (
	tokSegment globToken = iota // `*`: [^/]*
	tokOne                      // `?`: [^/]
	tokAny                      // `**`: .*
	tokDirs                     // `**/`: (?:.*/)?
)

// JavaScript without the u flag matches UTF-16 units, so an astral
// character is two units and `?` can consume either half. RE2 matches code
// points. A run of wildcards is therefore translated through two states:
// aligned (a) and half (h), where the high surrogate of an astral character
// has been consumed and its low one is owed. Literals, the start and the end
// are always aligned, since no literal begins with a low surrogate.
const (
	stA = iota
	stH
)

// trans[x][y] is the regex taking state x to state y; nil when impossible.
type trans [2][2]*string

const (
	astral   = `[\x{10000}-\x{10FFFF}]`
	bmpNoSep = `[^/\x{10000}-\x{10FFFF}]`
)

func re(s string) *string { return &s }

func tokenTrans(t globToken) trans {
	var m trans
	switch t {
	case tokOne:
		m[stA][stA] = re(bmpNoSep)
		m[stA][stH] = re(astral)
		m[stH][stA] = re(``) // the owed low surrogate
	case tokSegment, tokAny:
		c := `[^/]`
		if t == tokAny {
			c = jsDot
		}
		m[stA][stA] = re(c + `*`)
		m[stA][stH] = re(c + `*` + astral)
		m[stH][stA] = re(c + `*`)
		m[stH][stH] = re(`(?:` + c + `*` + astral + `)?`)
	case tokDirs:
		m[stA][stA] = re(`(?:` + jsDot + `*/)?`)
		m[stH][stA] = re(jsDot + `*/`)
		m[stH][stH] = re(``)
	}
	return m
}

// runRegexp is the aligned-to-aligned regex for a run of wildcards.
func runRegexp(run []globToken) string {
	if len(run) == 0 {
		return ``
	}
	hasOne := false
	for _, t := range run {
		hasOne = hasOne || t == tokOne
	}
	if !hasOne {
		// Every star accepts a whole astral character, so splitting one
		// between two stars adds nothing: the aligned path is the language.
		var b strings.Builder
		for _, t := range run {
			b.WriteString(*tokenTrans(t)[stA][stA])
		}
		return b.String()
	}
	// Composing by halves keeps the regex polynomial in the run length;
	// composing left to right would double it per token.
	return *composeRun(run)[stA][stA]
}

func composeRun(run []globToken) trans {
	if len(run) == 1 {
		return tokenTrans(run[0])
	}
	l, r := composeRun(run[:len(run)/2]), composeRun(run[len(run)/2:])
	var m trans
	for x := 0; x < 2; x++ {
		for z := 0; z < 2; z++ {
			var alts []string
			for y := 0; y < 2; y++ {
				if l[x][y] != nil && r[y][z] != nil {
					alts = append(alts, *l[x][y]+*r[y][z])
				}
			}
			switch len(alts) {
			case 0:
			case 1:
				m[x][z] = re(`(?:` + alts[0] + `)`)
			default:
				m[x][z] = re(`(?:` + strings.Join(alts, `|`) + `)`)
			}
		}
	}
	return m
}

// literal is the regex for one pattern character under the JavaScript i
// flag: every code unit whose canonical form equals the character's.
func literal(c rune) string {
	if c > 0xFFFF {
		// Without the u flag JavaScript sees a surrogate pair, and surrogates
		// canonicalise to themselves: the character matches only itself.
		return regexp.QuoteMeta(string(c))
	}
	var members []rune
	if c < 0x80 {
		// No unit at or above 128 canonicalises below it, so an ASCII
		// character only ever matches its ASCII cases.
		members = []rune{c}
		if l, u := unicode.ToLower(c), unicode.ToUpper(c); l != c {
			members = append(members, l)
		} else if u != c {
			members = append(members, u)
		}
	} else {
		members = caseClasses()[jsCanonicalize(c)]
	}
	if len(members) <= 1 {
		return regexp.QuoteMeta(string(c))
	}
	var b strings.Builder
	b.WriteByte('[')
	for _, m := range members {
		fmt.Fprintf(&b, `\x{%X}`, m)
	}
	b.WriteByte(']')
	return b.String()
}

// multiUnitUpper lists the BMP code units whose JavaScript toUpperCase() is
// longer than one unit (SpecialCasing: ß, ŉ, the Greek iota-subscript forms,
// the Latin and Armenian ligatures, ...). Canonicalize keeps them as they are.
// Generated with Node (Unicode 17.0).
var multiUnitUpper = &unicode.RangeTable{R16: []unicode.Range16{
	{0xDF, 0xDF, 1},
	{0x149, 0x149, 1},
	{0x1F0, 0x1F0, 1},
	{0x390, 0x390, 1},
	{0x3B0, 0x3B0, 1},
	{0x587, 0x587, 1},
	{0x1E96, 0x1E9A, 1},
	{0x1F50, 0x1F56, 2},
	{0x1F80, 0x1FAF, 1},
	{0x1FB2, 0x1FB4, 1},
	{0x1FB6, 0x1FB7, 1},
	{0x1FBC, 0x1FBC, 1},
	{0x1FC2, 0x1FC4, 1},
	{0x1FC6, 0x1FC7, 1},
	{0x1FCC, 0x1FCC, 1},
	{0x1FD2, 0x1FD3, 1},
	{0x1FD6, 0x1FD7, 1},
	{0x1FE2, 0x1FE4, 1},
	{0x1FE6, 0x1FE7, 1},
	{0x1FF2, 0x1FF4, 1},
	{0x1FF6, 0x1FF7, 1},
	{0x1FFC, 0x1FFC, 1},
	{0xFB00, 0xFB06, 1},
	{0xFB13, 0xFB17, 1},
}}

// jsCanonicalize is the ECMAScript Canonicalize(ch) for a non-unicode,
// ignoreCase regex: the single-unit upper case, unless the upper case is
// longer than one unit or would take a non-ASCII unit into ASCII.
func jsCanonicalize(u rune) rune {
	if unicode.Is(multiUnitUpper, u) {
		return u
	}
	up := unicode.ToUpper(u)
	if up > 0xFFFF || (u >= 0x80 && up < 0x80) {
		return u
	}
	return up
}

var (
	caseClassesOnce sync.Once
	caseClassMap    map[rune][]rune
)

// caseClasses maps each canonical form to the BMP code units that have it,
// in code unit order. Surrogates are left out: a Go string cannot hold one.
func caseClasses() map[rune][]rune {
	caseClassesOnce.Do(func() {
		caseClassMap = make(map[rune][]rune)
		for u := rune(0); u <= 0xFFFF; u++ {
			if u >= 0xD800 && u <= 0xDFFF {
				continue
			}
			k := jsCanonicalize(u)
			caseClassMap[k] = append(caseClassMap[k], u)
		}
	})
	return caseClassMap
}

// IsProtected reports whether path matches any of patterns, after turning
// Windows separators into forward slashes, as isProtected does.
func IsProtected(path string, patterns []string) bool {
	normalized := strings.ReplaceAll(path, `\`, "/")
	for _, pattern := range patterns {
		if GlobToRegExp(pattern).MatchString(normalized) {
			return true
		}
	}
	return false
}

// ProtectedAmong returns the protected paths among paths, in their input
// order, as protectedAmong does. It is never nil.
func ProtectedAmong(paths, patterns []string) []string {
	out := []string{}
	if len(patterns) == 0 {
		return out
	}
	for _, path := range paths {
		if IsProtected(path, patterns) {
			out = append(out, path)
		}
	}
	return out
}

// ProtectedPathsCallout is the block appended to the review prompt when a
// task touches protected files, as protectedPathsCallout builds it.
//
// Worded to counter the observed failure mode specifically: the reviewer's
// mistake was accepting an argument, not missing a diff. So it is told to
// verify the claim, and told that a convincing explanation is not evidence.
func ProtectedPathsCallout(paths []string) string {
	lines := []string{
		``,
		`## This diff modifies protected files`,
		``,
	}
	for _, p := range paths {
		lines = append(lines, "- `"+p+"`")
	}
	lines = append(lines,
		``,
		`These are tests or checks — the things that are supposed to be judging the`,
		`work, not moving with it. Treat every change to them as suspect until you`,
		`have checked it yourself:`,
		``,
		`1. Read the actual change. Was an assertion removed, loosened, skipped, or`,
		`   its tolerance widened? Quote the before and after.`,
		`2. If the worker justified it — in the diff, in a decision record, or in a`,
		`   comment — **verify the justification independently**. Do not accept it`,
		`   because it is well argued. A convincing explanation for weakening a test`,
		`   is exactly what a wrong change looks like, and reviewers have been`,
		`   talked into passing one before.`,
		`3. A test changed to match the implementation, rather than the`,
		`   implementation changed to match the test, is a blocker unless the test`,
		`   was demonstrably wrong — and "demonstrably" means you followed the`,
		`   reasoning and it held, not that it sounded right.`,
		``,
		`Legitimate reasons exist: a new test for new behaviour, a test that encoded`,
		`a bug, an interface that genuinely changed. Say which one applies and how`,
		`you confirmed it.`,
	)
	return strings.Join(lines, "\n")
}
