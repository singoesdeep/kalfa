package state

// Redaction for everything Kalfa writes down.
//
// The price of a transparent run is that Kalfa now persists whole subprocess
// transcripts to disk — builder output, gate stdout, reviewer payloads. Those
// are exactly the places a token leaks: a test that prints an env var, a curl
// that echoes an Authorization header, a stack trace carrying a connection
// string. Artifacts are meant to be read, attached to issues and pasted into
// chat, so anything Kalfa writes is filtered on the way out.
//
// Two sources, both cheap:
//
//   - the values of this process's own secret-looking environment variables,
//     which is what a leaking child most often echoes back
//   - patterns for the well-known credential shapes, plus whatever the user
//     configures
//
// This is a safety net, not a guarantee, and it is deliberately biased towards
// over-redacting: a mangled log line costs a minute, a leaked key costs a day.

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// secretWords are the words of SECRET_NAME,
// /(KEY|TOKEN|SECRET|PASSWORD|PASSWD|CREDENTIAL|AUTH|SESSION)/i: env var
// names containing one, in any case, have values assumed to be secret.
var secretWords = []string{"KEY", "TOKEN", "SECRET", "PASSWORD", "PASSWD", "CREDENTIAL", "AUTH", "SESSION"}

// isSecretName is SECRET_NAME.test(name). JavaScript's non-unicode /i folds
// a character onto an ASCII letter only when it is one itself, so the
// Kelvin sign or the long s never match; Go's (?i) would fold them. Upper-
// casing ASCII letters alone is exact.
func isSecretName(name string) bool {
	upper := []byte(name)
	for i, c := range upper {
		if c >= 'a' && c <= 'z' {
			upper[i] = c - 'a' + 'A'
		}
	}
	for _, word := range secretWords {
		if strings.Contains(string(upper), word) {
			return true
		}
	}
	return false
}

// minSecretLength: values too short or too common to redact without
// wrecking the output. Measured in UTF-16 code units, as JavaScript does.
const minSecretLength = 8

// builtInPatterns are credential shapes worth catching even when they never
// touched the env. Every one is valid RE2 as written and matches what the
// JavaScript original matches; none needed rewriting.
var builtInPatterns = []*regexp.Regexp{
	regexp.MustCompile(`sk-[A-Za-z0-9_-]{16,}`),                                                      // OpenAI / Anthropic style
	regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{16,}`),                                                 // GitHub
	regexp.MustCompile(`AKIA[0-9A-Z]{16}`),                                                           // AWS access key id
	regexp.MustCompile(`xox[abposr]-[A-Za-z0-9-]{10,}`),                                              // Slack
	regexp.MustCompile(`eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`),              // JWT
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`), // PEM private key
}

// RedactionResult is what Redact returns.
type RedactionResult struct {
	Text string
	// Redacted is true when anything was replaced — recorded alongside the
	// artifact.
	Redacted bool
}

// CoverageResult is what RedactWithCoverage returns.
type CoverageResult struct {
	RedactionResult
	// Covered holds [start, end) offsets into the original text, in UTF-16
	// code units as the TypeScript reports them, one range per non-empty
	// replacement (see ADR 0187).
	Covered [][2]int
}

type secretLiteral struct {
	value string
	label string
}

// Redactor masks secrets in text Kalfa is about to write.
type Redactor struct {
	literals []secretLiteral
	patterns []*regexp.Regexp
}

// NewRedactor builds a Redactor from user-configured regular expressions (as
// JavaScript source strings) and the environment to harvest secret values
// from, as "NAME=value" entries in os.Environ's form and order. Callers that
// want this process's environment pass os.Environ().
//
// A user pattern that is not usable — see InvalidPatterns — is skipped: an
// unusable pattern must not take the run down. It is reported by `kalfa
// validate`, which is where a config mistake belongs.
func NewRedactor(extraPatterns []string, env []string) *Redactor {
	r := &Redactor{}
	for _, entry := range env {
		name, value := splitEnv(entry)
		if isSecretName(name) && jsstr.Len(value) >= minSecretLength {
			r.literals = append(r.literals, secretLiteral{value: value, label: name})
		}
	}
	// Longest first, so a secret that contains another is masked whole. Stable,
	// as Array.prototype.sort is, so equal lengths keep environment order.
	sort.SliceStable(r.literals, func(i, j int) bool {
		return jsstr.Len(r.literals[i].value) > jsstr.Len(r.literals[j].value)
	})

	r.patterns = append(r.patterns, builtInPatterns...)
	for _, source := range extraPatterns {
		if re, ok := compileUserPattern(source); ok {
			r.patterns = append(r.patterns, re)
		}
	}
	return r
}

// splitEnv splits an os.Environ entry at its first `=` after the first
// character, so Windows' per-drive entries ("=C:=C:\x") keep their name.
func splitEnv(entry string) (string, string) {
	if i := strings.Index(entry[min(1, len(entry)):], "="); i >= 0 {
		i += min(1, len(entry))
		return entry[:i], entry[i+1:]
	}
	return entry, ""
}

// compileUserPattern compiles a user pattern for Go. A pattern is usable
// only when JavaScript would compile it (so Go does not run a pattern the
// TypeScript Kalfa skipped) and RE2 can compile it.
//
// TODO(port): JavaScript-valid patterns RE2 cannot express (lookaround,
// backreferences, `\u` escapes, `[^]`) and patterns both dialects compile
// with different meanings (`\z`, `\p{L}`, `[[:alpha:]]`, `[]a]`, astral
// characters, `\400`, a `\10` that V8 reads as a backreference) are skipped and
// reported by InvalidPatterns instead of being applied; the remaining
// patterns run with RE2's meaning (`\s` is ASCII-only, `.` matches `\r`). See
// ADR 0187.
func compileUserPattern(source string) (*regexp.Regexp, bool) {
	if config.CheckRegExp(source) != nil || !sameMeaningInRE2(source) {
		return nil, false
	}
	re, err := regexp.Compile(source)
	if err != nil {
		return nil, false
	}
	return re, true
}

// posixClass is RE2's `[:alpha:]` inside a bracket expression, which
// JavaScript reads as the characters `[`, `:`, `a`, ... instead.
var posixClass = regexp.MustCompile(`^\[:\^?[a-z]+:\]`)

// sameMeaningInRE2 rejects the syntax both dialects compile with different
// meanings: an escaped letter JavaScript's non-unicode mode treats as the
// letter itself (Annex B identity escapes) but RE2 treats as an operator —
// `\A`, `\z`, `\a`, `\Q…\E`, `\p{L}`, `\x{41}` — and RE2's POSIX classes.
// JavaScript's own letter escapes \d \D \w \W \s \S \b \B \f \n \r \t \v mean
// the same in RE2 (`\s` aside, see ADR 0187); \c, \u and \k do not compile in
// RE2 at all. A class opening with `]` (`[]a]`, `[^]a]`) is the empty or
// any-character class in JavaScript but a class holding `]` in RE2. A
// character outside the BMP is two code units to JavaScript's non-unicode
// mode, so `😀{2}` repeats only its low surrogate and `[😀]` matches either
// half; RE2 reads it as one character. A digit escape is checked by
// sameDigitEscape.
func sameMeaningInRE2(source string) bool {
	for _, r := range source {
		if r > 0xFFFF {
			return false
		}
	}
	for i := 0; i < len(source); i++ {
		switch source[i] {
		case '\\':
			if i+1 >= len(source) {
				return true
			}
			c := source[i+1]
			isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
			if isLetter && !strings.ContainsRune("dDwWsSbBfnrtvcuxk", rune(c)) {
				return false
			}
			if c == 'x' && i+2 < len(source) && source[i+2] == '{' {
				return false
			}
			if c >= '1' && c <= '9' && !sameDigitEscape(source, i+1) {
				return false
			}
			i++
		case '[':
			if strings.HasPrefix(strings.TrimPrefix(source[i+1:], "^"), "]") {
				return false
			}
			// Matched at every `[`, so a top-level `[:alpha:]` (a plain class in
			// both dialects) is rejected too: conservative, never wrong-meaning.
			if posixClass.MatchString(source[i:]) {
				return false
			}
		}
	}
	return true
}

// sameDigitEscape reports whether the escape `\` + source[at:] that starts
// with a digit 1-9 means the same in both dialects. `\0…` always does: both
// read up to three octal digits.
//
//   - V8 reads every digit that follows as one decimal number, and that is a
//     backreference when the pattern has at least that many capture groups;
//     RE2 has no backreferences and reads octal. Groups are counted as every
//     unescaped `(`, an over-count that rejects some patterns needlessly
//     (inside a class, `\10` is octal in both) but never lets one through.
//   - Otherwise V8's Annex B reads a legacy octal escape of at most two digits
//     when the first is 4-7 (`\400` is `\40` then `0`); RE2 reads three
//     (`\400` is U+0100).
//
// The other digit escapes RE2 compiles read the same octal value as V8;
// those it does not compile (`\1`, `\8`, `\18`) are skipped anyway.
func sameDigitEscape(source string, at int) bool {
	end := at
	for end < len(source) && source[end] >= '0' && source[end] <= '9' {
		end++
	}
	if n, err := strconv.Atoi(source[at:end]); err != nil || n <= captureGroupBound(source) {
		return false
	}
	isOctal := func(i int) bool { return i < len(source) && source[i] >= '0' && source[i] <= '7' }
	return !(source[at] >= '4' && source[at] <= '7' && isOctal(at+1) && isOctal(at+2))
}

// captureGroupBound is an upper bound on source's capture groups: every `(`
// not escaped by a backslash.
func captureGroupBound(source string) int {
	n := 0
	for i := 0; i < len(source); i++ {
		switch source[i] {
		case '\\':
			i++
		case '(':
			n++
		}
	}
	return n
}

// Redact replaces every secret in text.
func (r *Redactor) Redact(text string) RedactionResult {
	if text == "" {
		return RedactionResult{Text: text}
	}
	out := text
	for _, lit := range r.literals {
		if !strings.Contains(out, lit.value) {
			continue
		}
		out = strings.ReplaceAll(out, lit.value, "[redacted:"+lit.label+"]")
	}
	for _, re := range r.patterns {
		out = re.ReplaceAllLiteralString(out, "[redacted]")
	}
	return RedactionResult{Text: out, Redacted: out != text}
}

type redactMatch struct{ index, length int }

// RedactWithCoverage is Redact, plus the ranges of the original text that
// any replacement covered. Substitutions run in sequence on
// already-substituted text, so a later match may include an earlier
// placeholder: each placeholder stands for the whole original range it
// replaced, and the reported ranges are always offsets into text, in UTF-16
// code units. The returned text equals Redact(text).Text.
//
// Only the journal needs this (ADR 0093). It costs two offsets per byte, so
// Redact stays the path for transcripts.
func (r *Redactor) RedactWithCoverage(text string) CoverageResult {
	covered := [][2]int{}
	if text == "" {
		return CoverageResult{RedactionResult: RedactionResult{Text: text}, Covered: covered}
	}
	out := text
	// out[i] stands for text[from[i], to[i]).
	from := make([]int, len(text))
	to := make([]int, len(text))
	for i := range from {
		from[i] = i
		to[i] = i + 1
	}

	substitute := func(matches []redactMatch, marker string) {
		if len(matches) == 0 {
			return
		}
		var b strings.Builder
		nextFrom := make([]int, 0, len(out))
		nextTo := make([]int, 0, len(out))
		cursor := 0
		for _, m := range matches {
			nextFrom = append(nextFrom, from[cursor:m.index]...)
			nextTo = append(nextTo, to[cursor:m.index]...)
			b.WriteString(out[cursor:m.index])
			var start, end int
			if m.length > 0 {
				start, end = from[m.index], to[m.index]
				for i := m.index + 1; i < m.index+m.length; i++ {
					start = min(start, from[i])
					end = max(end, to[i])
				}
				covered = append(covered, [2]int{start, end})
			} else if m.index < len(out) {
				start, end = from[m.index], from[m.index]
			} else {
				start, end = len(text), len(text)
			}
			for range len(marker) {
				nextFrom = append(nextFrom, start)
				nextTo = append(nextTo, end)
			}
			b.WriteString(marker)
			cursor = m.index + m.length
		}
		nextFrom = append(nextFrom, from[cursor:]...)
		nextTo = append(nextTo, to[cursor:]...)
		b.WriteString(out[cursor:])
		out = b.String()
		from, to = nextFrom, nextTo
	}

	for _, lit := range r.literals {
		var matches []redactMatch
		for at := strings.Index(out, lit.value); at != -1; {
			matches = append(matches, redactMatch{at, len(lit.value)})
			next := strings.Index(out[at+len(lit.value):], lit.value)
			if next == -1 {
				break
			}
			at += len(lit.value) + next
		}
		substitute(matches, "[redacted:"+lit.label+"]")
	}
	for _, re := range r.patterns {
		var matches []redactMatch
		for _, loc := range re.FindAllStringIndex(out, -1) {
			matches = append(matches, redactMatch{loc[0], loc[1] - loc[0]})
		}
		substitute(matches, "[redacted]")
	}

	// The maps above index bytes; every match starts and ends on a character
	// boundary, so each byte offset has a UTF-16 offset.
	for i, c := range covered {
		covered[i] = [2]int{jsstr.Len(text[:c[0]]), jsstr.Len(text[:c[1]])}
	}
	return CoverageResult{RedactionResult: RedactionResult{Text: out, Redacted: out != text}, Covered: covered}
}

// InvalidPatterns returns the user-supplied patterns a Redactor would skip,
// without building one, in input order. It is wider than
// config.InvalidPatterns, which ports invalidPatterns as `kalfa validate`
// reports it (only what JavaScript rejects): this also returns the patterns
// JavaScript accepts but the Go Redactor cannot run with the same meaning
// (ADR 0187).
func InvalidPatterns(patterns []string) []string {
	out := []string{}
	for _, source := range patterns {
		if _, ok := compileUserPattern(source); !ok {
			out = append(out, source)
		}
	}
	return out
}
