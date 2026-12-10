package config

import (
	"errors"
	"math"
	"unicode"
	"unicode/utf16"
)

// CheckRegExp reports whether `new RegExp(source, 'g')` would throw in the
// Node the TypeScript Kalfa runs on, and with which message. It returns nil
// for a pattern V8 accepts, and otherwise an error whose text is V8's
// SyntaxError message: "Invalid regular expression: /<source>/g: <reason>".
//
// Go's regexp package speaks a different dialect (no lookaround, no
// backreferences, different escapes), so it can say neither what JavaScript
// accepts nor what V8 says; this is a syntax checker for V8's non-unicode
// grammar with Annex B, regexp modifiers and duplicate named groups, written
// against Node 26 (ADR 0157). It checks syntax only: it does not compile or
// run the pattern.
func CheckRegExp(source string) error {
	p := &reParser{src: utf16.Encode([]rune(source))}
	p.hasNamed = p.scanNamedCaptures()
	if reason := p.parse(); reason != "" {
		return errors.New("Invalid regular expression: /" + source + "/g: " + reason)
	}
	return nil
}

// InvalidPatterns ports invalidPatterns in src/state/redact.ts: the
// patterns `new RegExp(source, 'g')` rejects, in order.
func InvalidPatterns(patterns []string) []string {
	var out []string
	for _, source := range patterns {
		if CheckRegExp(source) != nil {
			out = append(out, source)
		}
	}
	return out
}

// V8's reasons (src/regexp/regexp-error.h).
const (
	reUnterminatedGroup    = "Unterminated group"
	reUnmatchedParen       = "Unmatched ')'"
	reEscapeAtEnd          = "\\ at end of pattern"
	reNothingToRepeat      = "Nothing to repeat"
	reRangeOutOfOrder      = "numbers out of order in {} quantifier"
	reInvalidGroup         = "Invalid group"
	reMultipleFlagDashes   = "Multiple dashes in flag group"
	reRepeatedFlag         = "Repeated flag in flag group"
	reInvalidFlagGroup     = "Invalid flag group"
	reInvalidQuantifier    = "Invalid quantifier"
	reInvalidGroupName     = "Invalid capture group name"
	reInvalidUnicodeEscape = "Invalid Unicode escape"
	reDuplicateGroupName   = "Duplicate capture group name"
	reInvalidNamedRef      = "Invalid named reference"
	reInvalidNamedCapture  = "Invalid named capture referenced"
	reInvalidEscape        = "Invalid escape"
	reUnterminatedClass    = "Unterminated character class"
	reClassRangeOutOfOrder = "Range out of order in character class"
)

// altStep is one level of a named group's position: which group (0 is the
// whole pattern) and which of its alternatives.
type altStep struct{ group, alt int }

type namedGroup struct {
	name string
	path []altStep
}

type reGroup struct {
	id         int
	alt        int
	lookbehind bool
}

type reParser struct {
	src      []uint16
	pos      int
	hasNamed bool
	nextID   int
	stack    []reGroup
	rootAlt  int
	names    []namedGroup
	refs     []string
}

const reEnd = -1

func (p *reParser) at(i int) int {
	if i < len(p.src) {
		return int(p.src[i])
	}
	return reEnd
}

func (p *reParser) cur() int  { return p.at(p.pos) }
func (p *reParser) next() int { return p.at(p.pos + 1) }

// scanNamedCaptures is V8's ScanForCaptures: does the pattern define a
// named group anywhere? That decides what `\k` means.
func (p *reParser) scanNamedCaptures() bool {
	inClass := false
	for i := 0; i < len(p.src); i++ {
		switch p.src[i] {
		case '\\':
			i++
		case '[':
			inClass = true
		case ']':
			inClass = false
		case '(':
			if !inClass && p.at(i+1) == '?' && p.at(i+2) == '<' && p.at(i+3) != '=' && p.at(i+3) != '!' {
				return true
			}
		}
	}
	return false
}

// path is where a group defined now sits.
func (p *reParser) path() []altStep {
	out := []altStep{{0, p.rootAlt}}
	for _, g := range p.stack {
		out = append(out, altStep{g.id, g.alt})
	}
	return out
}

// canBothParticipate reports whether two groups can both take part in one
// match: true unless some disjunction holds them in different alternatives.
func canBothParticipate(a, b []altStep) bool {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i].group != b[i].group {
			return true
		}
		if a[i].alt != b[i].alt {
			return false
		}
	}
	return true
}

// atom kinds after which a quantifier may or may not follow.
const (
	atomNone = iota
	atomQuantifiable
	atomLookbehind
)

func (p *reParser) parse() string {
	for {
		last := atomNone
		c := p.cur()
		if c == reEnd {
			if len(p.stack) > 0 {
				return reUnterminatedGroup
			}
			break
		}
		switch c {
		case '|':
			p.pos++
			if n := len(p.stack); n > 0 {
				p.stack[n-1].alt++
			} else {
				p.rootAlt++
			}
			continue
		case ')':
			n := len(p.stack)
			if n == 0 {
				return reUnmatchedParen
			}
			g := p.stack[n-1]
			p.stack = p.stack[:n-1]
			p.pos++
			last = atomQuantifiable
			if g.lookbehind {
				last = atomLookbehind
			}
		case '^', '$':
			p.pos++
			continue
		case '(':
			if reason := p.openGroup(); reason != "" {
				return reason
			}
			continue
		case '*', '+', '?':
			return reNothingToRepeat
		case '{':
			save := p.pos
			if _, _, ok := p.interval(); ok {
				return reNothingToRepeat
			}
			p.pos = save + 1
			last = atomQuantifiable
		case '[':
			if reason := p.class(); reason != "" {
				return reason
			}
			last = atomQuantifiable
		case '\\':
			switch p.next() {
			case reEnd:
				return reEscapeAtEnd
			case 'b', 'B':
				p.pos += 2
				continue
			case 'k':
				p.pos += 2
				if p.hasNamed {
					if p.cur() != '<' {
						return reInvalidNamedRef
					}
					p.pos++
					name, reason := p.groupName()
					if reason != "" {
						return reason
					}
					p.refs = append(p.refs, name)
				}
			default:
				p.pos += 2
			}
			last = atomQuantifiable
		default:
			p.pos++
			last = atomQuantifiable
		}
		if reason := p.quantifier(last); reason != "" {
			return reason
		}
	}
	for _, ref := range p.refs {
		found := false
		for _, g := range p.names {
			if g.name == ref {
				found = true
				break
			}
		}
		if !found {
			return reInvalidNamedCapture
		}
	}
	return ""
}

// quantifier parses an optional quantifier after an atom of kind last.
func (p *reParser) quantifier(last int) string {
	switch c := p.cur(); c {
	case '*', '+', '?':
		p.pos++
	case '{':
		save := p.pos
		lo, hi, ok := p.interval()
		if !ok {
			p.pos = save
			return ""
		}
		if hi < lo {
			return reRangeOutOfOrder
		}
	default:
		return ""
	}
	if p.cur() == '?' {
		p.pos++
	}
	if last == atomLookbehind {
		return reInvalidQuantifier
	}
	return ""
}

// interval is V8's ParseIntervalQuantifier at a '{': {n}, {n,} or {n,m},
// numbers saturating at the largest int32. ok is false, with the position
// unspecified, when the text is not a quantifier.
func (p *reParser) interval() (lo, hi int, ok bool) {
	p.pos++
	if !isDigit(p.cur()) {
		return 0, 0, false
	}
	lo = p.digits()
	switch p.cur() {
	case '}':
		p.pos++
		return lo, lo, true
	case ',':
		p.pos++
		if p.cur() == '}' {
			p.pos++
			return lo, math.MaxInt32, true
		}
		if !isDigit(p.cur()) {
			return 0, 0, false
		}
		hi = p.digits()
		if p.cur() != '}' {
			return 0, 0, false
		}
		p.pos++
		return lo, hi, true
	}
	return 0, 0, false
}

func (p *reParser) digits() int {
	n := 0
	for isDigit(p.cur()) {
		d := p.cur() - '0'
		if n > (math.MaxInt32-d)/10 {
			n = math.MaxInt32
		} else {
			n = n*10 + d
		}
		p.pos++
	}
	return n
}

func isDigit(c int) bool { return c >= '0' && c <= '9' }

func isHex(c int) bool {
	return isDigit(c) || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func hexValue(c int) int {
	switch {
	case isDigit(c):
		return c - '0'
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10
	}
	return c - 'A' + 10
}

// openGroup parses a '(' and what follows it up to the group's body.
func (p *reParser) openGroup() string {
	p.pos++ // (
	g := reGroup{}
	if p.cur() == '?' {
		switch p.next() {
		case ':', '=', '!':
			p.pos += 2
		case '<':
			p.pos += 2
			switch p.cur() {
			case '=', '!':
				p.pos++
				g.lookbehind = true
			default:
				where := p.path()
				name, reason := p.groupName()
				if reason != "" {
					return reason
				}
				for _, other := range p.names {
					if other.name == name && canBothParticipate(other.path, where) {
						return reDuplicateGroupName
					}
				}
				p.names = append(p.names, namedGroup{name: name, path: where})
			}
		case '-', 'i', 'm', 's':
			p.pos++
			if reason := p.modifiers(); reason != "" {
				return reason
			}
		default:
			return reInvalidGroup
		}
	}
	p.nextID++
	g.id = p.nextID
	p.stack = append(p.stack, g)
	return ""
}

// modifiers parses `(?ims-ims:` after the '?'.
func (p *reParser) modifiers() string {
	seen := map[int]bool{}
	dash := false
	for {
		switch c := p.cur(); c {
		case 'i', 'm', 's':
			if seen[c] {
				return reRepeatedFlag
			}
			seen[c] = true
		case '-':
			if dash {
				return reMultipleFlagDashes
			}
			dash = true
		case ':':
			p.pos++
			if len(seen) == 0 {
				return reInvalidFlagGroup
			}
			return ""
		default:
			return reInvalidGroup
		}
		p.pos++
	}
}

// groupName parses a capture group name after its '<', through the '>'.
// On failure it returns V8's reason.
func (p *reParser) groupName() (string, string) {
	var name []rune
	for {
		c := p.cur()
		if c == '>' {
			p.pos++
			break
		}
		r, reason := p.nameChar()
		if reason != "" {
			return "", reason
		}
		if len(name) == 0 {
			if !isIDStart(r) {
				return "", reInvalidGroupName
			}
		} else if !isIDContinue(r) {
			return "", reInvalidGroupName
		}
		name = append(name, r)
	}
	if len(name) == 0 {
		return "", reInvalidGroupName
	}
	return string(name), ""
}

// nameChar reads one code point of a group name: a literal (a surrogate
// pair combined) or a \uXXXX, \uXXXX\uXXXX or \u{...} escape.
func (p *reParser) nameChar() (rune, string) {
	c := p.cur()
	if c == reEnd {
		return 0, reInvalidGroupName
	}
	if c != '\\' {
		p.pos++
		if utf16.IsSurrogate(rune(c)) && c < 0xDC00 {
			if lo := p.cur(); lo >= 0xDC00 && lo <= 0xDFFF {
				p.pos++
				return utf16.DecodeRune(rune(c), rune(lo)), ""
			}
		}
		return rune(c), ""
	}
	if p.next() != 'u' {
		return 0, reInvalidGroupName
	}
	p.pos += 2
	if p.cur() == '{' {
		p.pos++
		v := 0
		n := 0
		for isHex(p.cur()) {
			v = v*16 + hexValue(p.cur())
			if v > unicode.MaxRune {
				return 0, reInvalidUnicodeEscape
			}
			n++
			p.pos++
		}
		if n == 0 || p.cur() != '}' {
			return 0, reInvalidUnicodeEscape
		}
		p.pos++
		return rune(v), ""
	}
	hi, ok := p.hex4()
	if !ok {
		return 0, reInvalidUnicodeEscape
	}
	if hi >= 0xD800 && hi < 0xDC00 && p.cur() == '\\' && p.next() == 'u' {
		save := p.pos
		p.pos += 2
		if lo, ok := p.hex4(); ok && lo >= 0xDC00 && lo <= 0xDFFF {
			return utf16.DecodeRune(rune(hi), rune(lo)), ""
		}
		p.pos = save
	}
	return rune(hi), ""
}

func (p *reParser) hex4() (int, bool) {
	v := 0
	for i := 0; i < 4; i++ {
		c := p.at(p.pos + i)
		if !isHex(c) {
			return 0, false
		}
		v = v*16 + hexValue(c)
	}
	p.pos += 4
	return v, true
}

// isIDStart is ECMAScript's IdentifierStartChar: ID_Start, $ or _.
func isIDStart(r rune) bool {
	if r == '$' || r == '_' {
		return true
	}
	if unicode.Is(unicode.Pattern_Syntax, r) || unicode.Is(unicode.Pattern_White_Space, r) {
		return false
	}
	return unicode.IsLetter(r) || unicode.Is(unicode.Nl, r) || unicode.Is(unicode.Other_ID_Start, r)
}

// isIDContinue is ECMAScript's IdentifierPartChar: ID_Continue, $, ZWNJ or
// ZWJ.
func isIDContinue(r rune) bool {
	if r == '$' || r == 0x200C || r == 0x200D || isIDStart(r) {
		return true
	}
	if unicode.Is(unicode.Pattern_Syntax, r) || unicode.Is(unicode.Pattern_White_Space, r) {
		return false
	}
	return unicode.In(r, unicode.Mn, unicode.Mc, unicode.Nd, unicode.Pc, unicode.Other_ID_Continue)
}

// class parses a character class from its '[' through its ']'.
func (p *reParser) class() string {
	p.pos++ // [
	if p.cur() == '^' {
		p.pos++
	}
	for p.cur() != reEnd && p.cur() != ']' {
		lo, loSet, reason := p.classAtom()
		if reason != "" {
			return reason
		}
		if p.cur() != '-' {
			continue
		}
		p.pos++
		if p.cur() == reEnd {
			break
		}
		if p.cur() == ']' {
			continue
		}
		hi, hiSet, reason := p.classAtom()
		if reason != "" {
			return reason
		}
		if loSet || hiSet {
			continue // [\d-z] is \d, '-' and z outside unicode mode
		}
		if lo > hi {
			return reClassRangeOutOfOrder
		}
	}
	if p.cur() == reEnd {
		return reUnterminatedClass
	}
	p.pos++ // ]
	return ""
}

// classAtom parses one class atom and returns its code unit, or set=true
// for a class escape (\d \D \s \S \w \W).
func (p *reParser) classAtom() (value int, set bool, reason string) {
	c := p.cur()
	if c != '\\' {
		p.pos++
		return c, false, ""
	}
	e := p.next()
	switch e {
	case reEnd:
		return 0, false, reEscapeAtEnd
	case 'd', 'D', 's', 'S', 'w', 'W':
		p.pos += 2
		return 0, true, ""
	case 'b':
		p.pos += 2
		return 0x08, false, ""
	case 'k':
		if p.hasNamed {
			return 0, false, reInvalidEscape
		}
		p.pos += 2
		return 'k', false, ""
	case 'f':
		p.pos += 2
		return 0x0C, false, ""
	case 'n':
		p.pos += 2
		return 0x0A, false, ""
	case 'r':
		p.pos += 2
		return 0x0D, false, ""
	case 't':
		p.pos += 2
		return 0x09, false, ""
	case 'v':
		p.pos += 2
		return 0x0B, false, ""
	case 'c':
		l := p.at(p.pos + 2)
		if (l >= 'a' && l <= 'z') || (l >= 'A' && l <= 'Z') || isDigit(l) || l == '_' {
			p.pos += 3
			return l % 32, false, ""
		}
		// Annex B: the backslash is itself, and the c is read next.
		p.pos++
		return '\\', false, ""
	case '0', '1', '2', '3', '4', '5', '6', '7':
		p.pos++
		v := p.cur() - '0'
		p.pos++
		if d := p.cur(); d >= '0' && d <= '7' {
			v = v*8 + d - '0'
			p.pos++
			if d2 := p.cur(); v < 32 && d2 >= '0' && d2 <= '7' {
				v = v*8 + d2 - '0'
				p.pos++
			}
		}
		return v, false, ""
	case 'x':
		if a, b := p.at(p.pos+2), p.at(p.pos+3); isHex(a) && isHex(b) {
			p.pos += 4
			return hexValue(a)*16 + hexValue(b), false, ""
		}
		p.pos += 2
		return 'x', false, ""
	case 'u':
		p.pos += 2
		if v, ok := p.hex4(); ok {
			return v, false, ""
		}
		return 'u', false, ""
	}
	p.pos += 2
	return e, false, ""
}
