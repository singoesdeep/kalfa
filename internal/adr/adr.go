// Package adr ports src/adr/adr.ts: Architecture Decision Records, the index
// Kalfa regenerates from them, the instruction block handed to a worker, and
// the renumbering of references when a lane's records take new numbers.
//
// Agents write the records; Kalfa regenerates docs/adr/README.md by scanning
// the directory, so the index cannot drift from what is on disk.
package adr

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// Dir is ADR_DIR: docs/adr, relative to the project root.
var Dir = filepath.Join("docs", "adr")

// AdrEntry is one record's header.
type AdrEntry struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Status string `json:"status"`
	// Task is the task id that produced it, when the record names one. A
	// Task line holding only whitespace gives a present, empty task.
	Task *string `json:"task,omitempty"`
	File string  `json:"file"`
}

// JavaScript's `.` (anything but a line terminator) and `\s`, spelled out:
// Go's own classes are narrower.
const (
	jsDot   = `[^\n\r\x{2028}\x{2029}]`
	jsSpace = `[\t\n\x{0B}\f\r \x{A0}\x{1680}\x{2000}-\x{200A}\x{2028}\x{2029}\x{202F}\x{205F}\x{3000}\x{FEFF}]`
	// lineStart is /m's `^`: the start of the text or just after any of the
	// four line terminators. The terminator is consumed, so the capture
	// groups below are what matters, never the whole match.
	lineStart = `(?:\A|[\n\r\x{2028}\x{2029}])`
)

var (
	// /^(\d{4})-(.+)\.md$/
	adrFile = regexp.MustCompile(`\A([0-9]{4})-(` + jsDot + `+)\.md\z`)
	// /^#\s+(?:\d{4}[.\s-]+)?(.+)$/m. With `.` unable to cross a line, the
	// greedy (.+) always ends at a terminator or the end, so `$` holds.
	headingRe = regexp.MustCompile(lineStart + `#` + jsSpace + `+(?:[0-9]{4}(?:[.\-]|` + jsSpace + `)+)?(` + jsDot + `+)`)
	// /^-\s*\*\*Status:\*\*\s*(.+)$/m
	statusRe = regexp.MustCompile(lineStart + `-` + jsSpace + `*\*\*Status:\*\*` + jsSpace + `*(` + jsDot + `+)`)
	// /^-\s*\*\*Task:\*\*\s*(.+)$/m
	taskRe = regexp.MustCompile(lineStart + `-` + jsSpace + `*\*\*Task:\*\*` + jsSpace + `*(` + jsDot + `+)`)
	// RENUMBER_SIDE: /^(\d{4})(?:-(.+?))?(?:\.md)?$/
	renumberSide = regexp.MustCompile(`\A([0-9]{4})(?:-(` + jsDot + `+?))?(?:\.md)?\z`)
	// The /\.md$/i in target.
	mdSuffix = regexp.MustCompile(`(?i)\.md\z`)
)

// EnsureAdrDir creates <cwd>/docs/adr and returns it.
func EnsureAdrDir(cwd string) (string, error) {
	dir := filepath.Join(cwd, Dir)
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return "", err
	}
	return dir, nil
}

// ParseAdr parses one record's header. Tolerant: a malformed ADR still gets
// indexed. ok is false when fileName is not a numbered record.
func ParseAdr(fileName, content string) (AdrEntry, bool) {
	match := adrFile.FindStringSubmatch(fileName)
	if match == nil {
		return AdrEntry{}, false
	}
	number, _ := strconv.Atoi(match[1])
	entry := AdrEntry{Number: number, File: fileName}

	if heading := headingRe.FindStringSubmatch(content); heading != nil {
		entry.Title = jsstr.Trim(heading[1])
	} else {
		entry.Title = strings.ReplaceAll(match[2], "-", " ")
	}
	if status := statusRe.FindStringSubmatch(content); status != nil {
		// strings.ToLower stands in for toLowerCase, as elsewhere in the port.
		entry.Status = strings.ToLower(jsstr.Trim(status[1]))
	} else {
		entry.Status = "unknown"
	}
	if task := taskRe.FindStringSubmatch(content); task != nil {
		trimmed := jsstr.Trim(task[1])
		entry.Task = &trimmed
	}
	return entry, true
}

// ReadAdrs reads every record in <cwd>/docs/adr, sorted by number. A missing
// directory gives no records; a record that cannot be read is skipped. Only
// listing the directory can fail.
func ReadAdrs(cwd string) ([]AdrEntry, error) {
	dir := filepath.Join(cwd, Dir)
	if _, err := os.Stat(dir); err != nil {
		// existsSync is false for any error, not only ENOENT.
		return []AdrEntry{}, nil
	}
	names, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	entries := []AdrEntry{}
	for _, name := range names {
		if !adrFile.MatchString(name.Name()) {
			continue
		}
		content, err := os.ReadFile(filepath.Join(dir, name.Name()))
		if err != nil {
			continue
		}
		// readFileSync(..., 'utf8'): invalid bytes become U+FFFD as Node decodes them.
		if entry, ok := ParseAdr(name.Name(), jsstr.DecodeUTF8(content)); ok {
			entries = append(entries, entry)
		}
	}
	// os.ReadDir lists by name; readdirSync's order is the platform's. Both
	// then sort stably by number.
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Number < entries[j].Number })
	return entries, nil
}

// NextAdrNumber is the number an agent should use for its next record: one
// past the highest, never filling a gap.
func NextAdrNumber(cwd string) (int, error) {
	adrs, err := ReadAdrs(cwd)
	if err != nil {
		return 0, err
	}
	if len(adrs) == 0 {
		return 1, nil
	}
	highest := adrs[0].Number
	for _, a := range adrs[1:] {
		highest = max(highest, a.Number)
	}
	return highest + 1, nil
}

// pad4 is String(n).padStart(4, '0'), which pads "-1" to "00-1" and never
// truncates.
func pad4(n int) string {
	s := strconv.Itoa(n)
	if len(s) < 4 {
		s = strings.Repeat("0", 4-len(s)) + s
	}
	return s
}

// RenderAdrIndex renders docs/adr/README.md.
func RenderAdrIndex(entries []AdrEntry) string {
	lines := []string{
		"# Architecture Decisions",
		"",
		"Index regenerated by Kalfa from the files in this directory — edits here",
		"are lost. Edit the records themselves.",
		"",
		"Each record is a decision that was made instead of stopping to ask. Read",
		"this index before starting work; open only the records that bear on it.",
		"",
	}

	if len(entries) == 0 {
		lines = append(lines, "No decisions recorded yet.", "")
	} else {
		lines = append(lines, "| # | Decision | Status | Task |", "|---|---|---|---|")
		for _, entry := range entries {
			task := "—"
			if entry.Task != nil {
				task = *entry.Task
			}
			lines = append(lines,
				"| ["+pad4(entry.Number)+"](./"+entry.File+") | "+entry.Title+" "+
					"| "+entry.Status+" | "+task+" |")
		}
		lines = append(lines, "")
	}

	lines = append(lines,
		"## Superseding a decision",
		"",
		"Do not edit an accepted record to change its decision — the history is the",
		"point. Write a new record, set the old one's Status to",
		"`superseded by NNNN`, and say in the new one which it replaces.",
		"",
	)
	return strings.Join(lines, "\n")
}

// RefreshAdrIndex rescans the directory and rewrites the index. Safe to call
// repeatedly.
func RefreshAdrIndex(cwd string) ([]AdrEntry, error) {
	path, err := git.CheckedTreePath(cwd, filepath.Join(Dir, "README.md"), "file")
	if err != nil {
		return nil, err
	}
	if _, err := EnsureAdrDir(cwd); err != nil {
		return nil, err
	}
	entries, err := ReadAdrs(cwd)
	if err != nil {
		return nil, err
	}
	checked, err := git.CheckedTreePath(cwd, path, "file")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(checked, []byte(RenderAdrIndex(entries)), 0o666); err != nil {
		return nil, err
	}
	return entries, nil
}

// AdrInstructions is the instruction block handed to a worker. It carries the
// next free number so the agent never has to list the directory to find it.
// With parallel lanes two tasks can be handed the same number; the later
// one's records are renumbered when it lands.
//
// TODO(port): the TypeScript joins ADR_DIR (path.join, so `docs\adr` on
// Windows) to the file name with '/', giving `docs\adr/0007-…` there. Ported
// as written; see ADR 0208.
func AdrInstructions(nextNumber int, taskID string) string {
	padded := pad4(nextNumber)
	return "When you make a decision instead of asking, record it as an ADR:\n" +
		"create `" + Dir + "/" + padded + "-<short-kebab-slug>.md` with exactly this shape:\n" +
		"\n" +
		"```markdown\n" +
		"# " + padded + ". <the decision, as a statement — \"Use a token bucket for rate limiting\">\n" +
		"\n" +
		"- **Status:** accepted\n" +
		"- **Task:** " + taskID + "\n" +
		"- **Reversal cost:** trivial | moderate | expensive\n" +
		"\n" +
		"## Context\n" +
		"What forced a choice here. What in the repository or the task was ambiguous.\n" +
		"\n" +
		"## Decision\n" +
		"What you did, specifically enough that someone could implement it the same way.\n" +
		"\n" +
		"## Consequences\n" +
		"What this makes easy, what it makes hard, and what later work now has to\n" +
		"assume. Be honest about the downsides — a record listing only benefits is\n" +
		"not useful to the person who has to live with it.\n" +
		"\n" +
		"## Alternatives considered\n" +
		"What else you weighed, and why you rejected it.\n" +
		"```\n" +
		"\n" +
		"If you make a second decision in this task, use `" + pad4(nextNumber+1) + "`, and so on.\n" +
		"Do not update the index — it is regenerated from the files.\n" +
		"\n" +
		"Record a decision when the choice is architectural: a data model, a protocol,\n" +
		"a dependency, an interface, an error-handling strategy, a persistence choice.\n" +
		"Do NOT write a record for naming, formatting, or which of two equivalent\n" +
		"spellings to use. Those are just work."
}

// AdrRenumbering is one renumbered record: `0007-slug.md` -> `0009-slug.md`,
// as the lanes' renumbering returns it and as the `adrs_renumbered` journal
// event and `decision.json` record it. A bare `0007` -> `0009` is accepted
// too: both are strings in the same two fields (ADR 0207).
type AdrRenumbering struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// adrReference is one match of ADR_REFERENCE:
//
//	/(\]\(<?(?:[^)\s]*[\\/])?)(\d{4})(-[^)\s\\/#>]+?\.md)
//	|(\badr[\\/])(\d{4})(-(?:[\w-]|\.(?=\w))*)
//	|(\bADR[ -])(\d{4})(?!\d)/gi
//
// Go's RE2 has no lookahead, so the matcher is written by hand. kind is 1, 2
// or 3 for the alternative that matched; pre, num and slug are its groups
// (slug is empty for the third). start and end bound the whole match.
type adrReference struct {
	kind           int
	pre, num, slug string
	start, end     int
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isWord(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || isDigit(c) || c == '_'
}

func fourDigits(s string, i int) bool {
	if i+4 > len(s) {
		return false
	}
	for k := i; k < i+4; k++ {
		if !isDigit(s[k]) {
			return false
		}
	}
	return true
}

// runeAt decodes the character at i; an invalid byte counts as one
// character that is neither a space nor a terminator.
func runeAt(s string, i int) (rune, int) {
	return utf8.DecodeRuneInString(s[i:])
}

// boundaryBefore is \b before a word character at i.
func boundaryBefore(s string, i int) bool {
	return i == 0 || !isWord(s[i-1])
}

func foldEq(s string, i int, lit string) bool {
	return i+len(lit) <= len(s) && strings.EqualFold(s[i:i+len(lit)], lit)
}

// matchLink tries the first alternative at i.
func matchLink(s string, i int) (adrReference, bool) {
	if !strings.HasPrefix(s[i:], "](") {
		return adrReference{}, false
	}
	afterParen := i + 2
	// <? is greedy: with the '<' first, then without it.
	starts := []int{afterParen}
	if afterParen < len(s) && s[afterParen] == '<' {
		starts = []int{afterParen + 1, afterParen}
	}
	for _, p := range starts {
		// (?:[^)\s]*[\\/])? : every end of a run of [^)\s] that follows a
		// slash, longest first, then the group left out.
		var ends []int
		for q := p; q < len(s); {
			r, size := runeAt(s, q)
			if r == ')' || jsstr.IsSpace(r) {
				break
			}
			q += size
			if r == '/' || r == '\\' {
				ends = append(ends, q)
			}
		}
		candidates := make([]int, 0, len(ends)+1)
		for k := len(ends) - 1; k >= 0; k-- {
			candidates = append(candidates, ends[k])
		}
		candidates = append(candidates, p)
		for _, n := range candidates {
			if !fourDigits(s, n) {
				continue
			}
			if end, ok := linkSlug(s, n+4); ok {
				return adrReference{
					kind: 1, pre: s[i:n], num: s[n : n+4], slug: s[n+4 : end],
					start: i, end: end,
				}, true
			}
		}
	}
	return adrReference{}, false
}

// linkSlug matches -[^)\s\\/#>]+?\.md (the .md case-insensitive) at i and
// returns its end.
func linkSlug(s string, i int) (int, bool) {
	if i >= len(s) || s[i] != '-' {
		return 0, false
	}
	q := i + 1
	inClass := func(r rune) bool {
		return r != ')' && r != '\\' && r != '/' && r != '#' && r != '>' && !jsstr.IsSpace(r)
	}
	// At least one character before .md is tried.
	for first := true; q < len(s); first = false {
		if !first && foldEq(s, q, ".md") {
			return q + 3, true
		}
		r, size := runeAt(s, q)
		if !inClass(r) {
			return 0, false
		}
		q += size
	}
	return 0, false
}

// matchPath tries the second alternative at i.
func matchPath(s string, i int) (adrReference, bool) {
	if !boundaryBefore(s, i) || !foldEq(s, i, "adr") || i+3 >= len(s) || (s[i+3] != '/' && s[i+3] != '\\') {
		return adrReference{}, false
	}
	n := i + 4
	if !fourDigits(s, n) || n+4 >= len(s) || s[n+4] != '-' {
		return adrReference{}, false
	}
	// (?:[\w-]|\.(?=\w))* : greedy, and nothing follows it to backtrack for.
	q := n + 5
	for q < len(s) {
		c := s[q]
		if isWord(c) || c == '-' || c == '.' && q+1 < len(s) && isWord(s[q+1]) {
			q++
			continue
		}
		break
	}
	return adrReference{kind: 2, pre: s[i:n], num: s[n : n+4], slug: s[n+4 : q], start: i, end: q}, true
}

// matchProse tries the third alternative at i.
func matchProse(s string, i int) (adrReference, bool) {
	if !boundaryBefore(s, i) || !foldEq(s, i, "adr") || i+3 >= len(s) || (s[i+3] != ' ' && s[i+3] != '-') {
		return adrReference{}, false
	}
	n := i + 4
	if !fourDigits(s, n) || n+4 < len(s) && isDigit(s[n+4]) {
		return adrReference{}, false
	}
	return adrReference{kind: 3, pre: s[i:n], num: s[n : n+4], start: i, end: n + 4}, true
}

// adrReferences is every match of ADR_REFERENCE in s, as a global regexp
// finds them: leftmost first, alternatives in order, resuming after each.
func adrReferences(s string) []adrReference {
	var out []adrReference
	for i := 0; i < len(s); {
		var m adrReference
		ok := false
		switch s[i] {
		case ']':
			m, ok = matchLink(s, i)
		case 'a', 'A':
			if m, ok = matchPath(s, i); !ok {
				m, ok = matchProse(s, i)
			}
		}
		if ok {
			out = append(out, m)
			i = m.end
			continue
		}
		i++
	}
	return out
}

// renumberTarget is one map entry under its old number. RENUMBER_SIDE's slug
// is never empty, so hasSlug is whether the map named one.
type renumberTarget struct {
	slug    string
	hasSlug bool
	to      string
}

// ApplyAdrRenumbering rewrites ADR references in a piece of text through a
// renumber map.
//
// Only what reads as a reference to a record is rewritten, never a bare
// four-digit number: `ADR 0007` and `ADR-0007` in prose and comments,
// `adr/0007-slug` as a path, and `[text](./0007-slug.md)` as a link. It is
// one pass, so a map 0007 -> 0008, 0008 -> 0009 can never chain.
//
// Where the reference names the record's slug (a path or a link) and the map
// knows the slug, the slug must match: `adr/0007-other.md` is someone else's
// 0007 and stays. Where it does not (`ADR 0007`), the number alone decides.
func ApplyAdrRenumbering(text string, mapping []AdrRenumbering) string {
	byNumber := map[string][]renumberTarget{}
	for _, pair := range mapping {
		from := renumberSide.FindStringSubmatch(jsstr.Trim(pair.From))
		to := renumberSide.FindStringSubmatch(jsstr.Trim(pair.To))
		if from == nil || to == nil {
			continue
		}
		t := renumberTarget{to: to[1]}
		if from[2] != "" {
			t.slug, t.hasSlug = from[2], true
		}
		byNumber[from[1]] = append(byNumber[from[1]], t)
	}
	if len(byNumber) == 0 {
		return text
	}

	target := func(num, rawSlug string, hasRawSlug bool) (string, bool) {
		entries, ok := byNumber[num]
		if !ok {
			return "", false
		}
		if hasRawSlug {
			slug := mdSuffix.ReplaceAllLiteralString(strings.TrimPrefix(rawSlug, "-"), "")
			if slug != "" {
				for _, e := range entries {
					if e.hasSlug && e.slug == slug {
						return e.to, true
					}
				}
				// The map names its slugs and none is this one: a different record.
				for _, e := range entries {
					if e.hasSlug {
						return "", false
					}
				}
			}
		}
		return entries[0].to, true
	}

	var b strings.Builder
	last := 0
	for _, m := range adrReferences(text) {
		to, ok := target(m.num, m.slug, m.kind != 3)
		if !ok {
			continue
		}
		b.WriteString(text[last:m.start])
		b.WriteString(m.pre)
		b.WriteString(to)
		b.WriteString(m.slug)
		last = m.end
	}
	if last == 0 {
		return text
	}
	b.WriteString(text[last:])
	return b.String()
}

// CitesAdr reports whether text cites the record numbered num (`0007`), by
// the same rule as ApplyAdrRenumbering: `ADR 0007`, `ADR-0007`, `adr/0007-…`
// or a link to `0007-….md`. A bare four-digit number is not a citation.
func CitesAdr(text, num string) bool {
	for _, m := range adrReferences(text) {
		if m.num == num {
			return true
		}
	}
	return false
}
