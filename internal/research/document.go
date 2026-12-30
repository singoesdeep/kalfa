// Package research reads a research document, fetches the sources it cites and
// checks its citations (docs/RESEARCH.md R1, R3 and R4). It touches no disk and
// no model. Only Fetch reaches the network; the check itself is pure and
// deterministic, and the caller hands it the sources as snapshots.
//
// # Citations
//
// `[1]`, `[1][2]` and `[1, 2]` are citations. `[1](url)` is a link and
// `[1]: url`, alone on its line, a link definition: neither is a citation.
// Text in inline code, fenced code and HTML comments has no citations.
// Numbers are positive integers.
//
// # The Sources section
//
// A level 2 heading `## Sources`, the last heading of the document. Each
// non-empty line in it is
//
//	[n] <title> — <url> (retrieved <date>)
//
// optionally after a list marker, `-` or `*`. Between title and URL stands an
// em dash, an en dash, `--` or `-` with spaces around it; the last one before
// the URL counts, since titles contain dashes. The URL may be in angle
// brackets and is http or https with a host. The date is YYYY-MM-DD. It is a
// problem when there is no Sources section, when it is empty, when a line
// does not have this shape, and when a number is used twice.
//
// # What needs a citation
//
// Every prose paragraph, every list item with its continuation lines, and
// every body row of a table needs at least one citation. A paragraph set off
// by a blank line inside a list item is a paragraph of its own. Exempt are
// headings, the header and delimiter rows of a table, fenced and indented
// code, thematic breaks, HTML comments, link definitions, everything under a
// `## Notes` heading up to the next heading of level 1 or 2, the Sources
// section, and a paragraph or list item ending in `:` directly followed by a
// list, table, quotation or code block. A list that follows a list item is
// one nested in it, not the item's next sibling. Where citations are
// optional, one that is there must still have a source, and cites it.
//
// # Quotations
//
// A `> ` block outside Notes and code is one quotation; its lines are joined
// with spaces. It must end with its citation or citations. The quoted text is
// what comes before them, with one pair of surrounding quotation marks
// removed if present; it may not be empty. It passes when it appears,
// case-sensitively, in the text of at least one source it cites, after
// normalizing both sides:
//
//   - every run of Unicode white space, U+00A0 included, becomes one space;
//   - U+00AD, U+200B, U+200C, U+200D, U+2060 and U+FEFF are removed;
//   - curly and low single quotes and U+2032 become ';
//   - curly, low and angle double quotes and U+2033 become ";
//   - U+2010 to U+2015 and U+2212 become -;
//   - the ends are trimmed.
//
// There is no support for an ellipsis: a quotation is verbatim. A quotation
// whose only cited sources are binary files fails with a reason of its own.
//
// # Other problems
//
// A citation whose number has no source; a source never cited; a source whose
// snapshot has a Problem; a source with no snapshot; an empty document, which
// is reported alone. What one mistake causes is reported once: a quotation is
// not reported as missing from a source that was not fetched, nor a citation
// as lacking a source whose line is malformed.
package research

import (
	"cmp"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Source is one entry of the Sources section.
type Source struct {
	N          int
	Title, URL string
	// Retrieved is the date, YYYY-MM-DD.
	Retrieved string
	// Line is where the entry is in the document, from 1.
	Line int
}

// Kind is what a Block is.
type Kind string

// The kinds of block.
const (
	Paragraph   Kind = "paragraph"
	Item        Kind = "list item"
	TableHeader Kind = "table header"
	TableRow    Kind = "table row"
	Quotation   Kind = "quotation"
	Heading     Kind = "heading"
	Code        Kind = "code"
	Break       Kind = "break"
)

// Citation is one number in a citation: `[1, 2]` is two.
type Citation struct {
	// N is 0 for a number too large to be a source's.
	N int
	// Label is the number as it is written.
	Label string
	// Line is where the citation is in the document, from 1.
	Line int

	// Where its brackets are in the block's text.
	start, end int
}

// Block is a piece of the document outside the Sources section. HTML comments
// are no blocks.
type Block struct {
	Kind Kind
	// Line is the first line of the block, from 1.
	Line int
	// Text is the block without its marker, its lines joined by "\n". It is
	// empty for code and breaks.
	Text string
	// Notes is whether the block is under a `## Notes` heading.
	Notes     bool
	Citations []Citation

	lines []string
	// Text with what is not prose blotted out byte by byte: code by 'x',
	// comments and link definitions by a NUL.
	masked string
	// The column of a list item's marker, or of the marker of the item a
	// block is in; topLevel for a block in no item.
	marker int
}

// Problem is something to change in the document.
type Problem struct {
	// Line is 0 when the problem is not at any line.
	Line int
	Text string
}

// String is the problem as the researcher is told it.
func (p Problem) String() string {
	if p.Line == 0 {
		return p.Text
	}
	return fmt.Sprintf("line %d: %s", p.Line, p.Text)
}

// Document is a research document as ParseDocument read it.
type Document struct {
	// Sources are the well-formed entries; of two with one number, the first.
	Sources []Source
	Blocks  []Block
	// Problems are the problems of form, in document order.
	Problems []Problem

	empty bool
	// Numbers of source lines that are there but malformed.
	malformed map[int]bool
}

const (
	topLevel = -2
	// Deeper nested list items are read as text, which bounds the work a line
	// full of list markers makes.
	maxDepth = 100
	// The most digits a source's number may have.
	maxDigits = 9

	// What a masked text may end in and still show nothing.
	unseen = " \t\n\x00"

	sourceShape = "`[n] <title> — <url> (retrieved YYYY-MM-DD)`"
)

type section int

const (
	inBody section = iota
	inNotes
	inSources
)

var delimiterRow = regexp.MustCompile(`^\|?[ \t]*:?-+:?[ \t]*(?:\|[ \t]*:?-+:?[ \t]*)*\|?$`)

// container is a list item that is open around the current line.
type container struct{ marker, content int }

type parser struct {
	doc     Document
	section section
	stack   []container
	// The block that takes further lines, as an index in doc.Blocks, or -1. A
	// list item just begun has no lines yet.
	open int
	// Whether the lines that follow are rows of a table.
	table bool
	// A line already read as the underline of the heading above it.
	underline int

	// The fenced code or HTML comment that is open; line 0 for none.
	fence struct {
		mark       string
		line, base int
	}
	comment struct{ line, base int }

	sources struct {
		// The first Sources heading, and whether anything stood under it.
		line    int
		entries bool
		// Whether a later heading was already reported.
		notLast bool
		numbers map[int]int
	}
}

// ParseDocument reads a research document. It accepts CRLF and a leading byte
// order mark, and any text at all.
func ParseDocument(text string) Document {
	text = strings.TrimPrefix(text, "\uFEFF")
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\x00", "\uFFFD").Replace(text)
	p := parser{open: -1}
	p.doc.malformed = map[int]bool{}
	p.sources.numbers = map[int]int{}
	if strings.TrimSpace(text) == "" {
		p.doc.empty = true
		p.problem(0, "the document is empty: write the answer, with its citations and a `## Sources` section")
		return p.doc
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		next := ""
		if i+1 < len(lines) {
			next = lines[i+1]
		}
		p.line(i+1, line, next)
	}
	p.close()
	p.finish()
	return p.doc
}

func (p *parser) problem(line int, format string, args ...any) {
	p.doc.Problems = append(p.doc.Problems, Problem{Line: line, Text: fmt.Sprintf(format, args...)})
}

// finish reports what only the end of the document shows.
func (p *parser) finish() {
	switch {
	case p.sources.line == 0:
		hidden := ""
		if p.fence.line > 0 {
			hidden = fmt.Sprintf(" (the code block opened on line %d is never closed, so all that follows it is code)", p.fence.line)
		} else if p.comment.line > 0 {
			hidden = fmt.Sprintf(" (the HTML comment opened on line %d is never closed, so all that follows it is hidden)", p.comment.line)
		}
		p.problem(0, "there is no `## Sources` section%s: end the document with that level 2 heading and one line per source, %s", hidden, sourceShape)
	case !p.sources.entries:
		p.problem(p.sources.line, "the `## Sources` section is empty: list every source under it, one per line, as %s", sourceShape)
	}
	sortProblems(p.doc.Problems)
}

// sortProblems puts problems in document order. One at no line is about the
// end of the document.
func sortProblems(problems []Problem) {
	place := func(p Problem) int {
		if p.Line == 0 {
			return math.MaxInt
		}
		return p.Line
	}
	slices.SortStableFunc(problems, func(a, b Problem) int { return cmp.Compare(place(a), place(b)) })
}

// indent splits a line into the column its text starts at, when the line
// itself starts at column col, and that text.
func indent(col int, line string) (int, string) {
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case ' ':
			col++
		case '\t':
			col += 4 - col%4
		default:
			return col, line[i:]
		}
	}
	return col, ""
}

// line reads line number n. next is the line after it.
func (p *parser) line(n int, line, next string) {
	line = strings.TrimRightFunc(line, unicode.IsSpace)
	col, rest := indent(0, line)

	// Code and comments in a list item end with the item.
	if p.fence.line > 0 {
		if rest == "" || col >= p.fence.base {
			if col-p.fence.base < 4 && closesFence(rest, p.fence.mark) {
				p.fence.line = 0
			}
			return
		}
		p.fence.line = 0
	}
	if p.comment.line > 0 {
		if rest == "" || col >= p.comment.base {
			_, after, found := strings.Cut(rest, "-->")
			if !found {
				return
			}
			p.comment.line = 0
			if after = strings.TrimSpace(after); after != "" {
				p.text(n, after)
			}
			return
		}
		p.comment.line = 0
	}
	if rest == "" {
		p.close()
		return
	}
	if n == p.underline {
		return
	}
	if p.section == inSources {
		p.sourceLine(n, col, rest, next)
		return
	}
	for {
		var again bool
		if col, rest, again = p.block(n, col, rest); !again {
			return
		}
	}
}

// block reads the text of a line, which starts at column col. After a list
// marker, what follows the marker is to be read the same way.
func (p *parser) block(n, col int, rest string) (int, string, bool) {
	depth := len(p.stack)
	for depth > 0 && col < p.stack[depth-1].content {
		depth--
	}
	base := 0
	if depth > 0 {
		base = p.stack[depth-1].content
	}
	same := depth == len(p.stack)
	var open *Block
	if p.open >= 0 && len(p.doc.Blocks[p.open].lines) > 0 {
		open = &p.doc.Blocks[p.open]
	}
	prose := open != nil && open.Kind != Quotation
	// leave ends the open block and the list items the line is not in.
	leave := func() {
		p.close()
		p.stack = p.stack[:depth]
	}

	if col-base >= 4 {
		if open != nil || p.table {
			p.text(n, rest)
			return 0, "", false
		}
		leave()
		if last := len(p.doc.Blocks) - 1; last < 0 || p.doc.Blocks[last].Kind != Code {
			p.add(Code, n)
		}
		return 0, "", false
	}
	if prose && same {
		if level := underline(rest); level > 0 && open.Kind == Paragraph && len(open.lines) == 1 {
			open.Kind = Heading
			heading := *open
			p.close()
			p.heading(n-1, level, heading.lines[0])
			return 0, "", false
		}
		header := open.lines[len(open.lines)-1]
		if strings.Contains(rest, "|") && strings.Contains(header, "|") && delimiterRow.MatchString(rest) {
			p.startTable(n-1, header)
			return 0, "", false
		}
	}
	if isBreak(rest) {
		leave()
		p.add(Break, n)
		return 0, "", false
	}
	if level, title := atxHeading(rest); level > 0 {
		leave()
		p.add(Heading, n)
		p.append(title)
		p.seal(len(p.doc.Blocks) - 1)
		p.heading(n, level, title)
		return 0, "", false
	}
	if mark := opensFence(rest); mark != "" {
		leave()
		p.add(Code, n)
		p.fence.mark, p.fence.line, p.fence.base = mark, n, base
		return 0, "", false
	}
	if rest[0] == '>' {
		if open == nil || open.Kind != Quotation || !same {
			leave()
			p.open = p.add(Quotation, n)
		}
		p.append(strings.TrimPrefix(rest[1:], " "))
		return 0, "", false
	}
	if strings.HasPrefix(rest, "<!--") {
		if !strings.Contains(rest[2:], "-->") {
			leave()
			p.comment.line, p.comment.base = n, base
			return 0, "", false
		}
		// Otherwise there is text beside the comment.
		if !shows(mask(rest)) {
			leave()
			return 0, "", false
		}
	}
	if width, first := listMarker(rest); width > 0 && depth < maxDepth {
		contentCol, content := indent(col+width, rest[width:])
		// In the middle of a paragraph, "1984. " is the wrapped end of a
		// sentence.
		if !prose || !same || first && content != "" {
			leave()
			if content == "" || contentCol-(col+width) > 4 {
				p.stack = append(p.stack, container{col, col + width + 1})
			} else {
				p.stack = append(p.stack, container{col, contentCol})
			}
			p.open = p.add(Item, n)
			if content == "" {
				p.close()
				return 0, "", false
			}
			return contentCol, content, true
		}
	}
	if p.open < 0 && !(p.table && same) {
		leave()
	}
	p.text(n, rest)
	return 0, "", false
}

// text reads a line that begins nothing: it continues what is open or is the
// start of a paragraph.
func (p *parser) text(n int, line string) {
	if p.table {
		p.add(TableRow, n)
		p.append(line)
		p.seal(len(p.doc.Blocks) - 1)
		return
	}
	if p.open < 0 {
		p.open = p.add(Paragraph, n)
	}
	p.append(line)
}

// add appends a block. It takes no lines after this one unless it is made the
// open block.
func (p *parser) add(kind Kind, line int) int {
	marker := topLevel
	if len(p.stack) > 0 {
		marker = p.stack[len(p.stack)-1].marker
	}
	p.doc.Blocks = append(p.doc.Blocks, Block{Kind: kind, Line: line, Notes: p.section == inNotes, marker: marker})
	return len(p.doc.Blocks) - 1
}

// append gives the last block another line.
func (p *parser) append(line string) {
	b := &p.doc.Blocks[len(p.doc.Blocks)-1]
	b.lines = append(b.lines, line)
}

// close ends the open block and the table.
func (p *parser) close() {
	p.table = false
	if p.open >= 0 {
		p.seal(p.open)
		p.open = -1
	}
}

// seal reads the text of a block that has all its lines.
func (p *parser) seal(i int) {
	b := &p.doc.Blocks[i]
	b.Text = strings.Join(b.lines, "\n")
	visible := b.Text
	if b.Kind == Quotation {
		visible = strings.Join(withoutFences(b.lines), "\n")
	}
	b.lines = nil
	b.masked = mask(visible)
	b.Citations = citations(b.masked, b.Line)
	// Only link definitions: nothing stands between its neighbours.
	if b.Kind == Paragraph && !shows(b.masked) {
		p.doc.Blocks = p.doc.Blocks[:i]
	}
}

// startTable makes the last line of the open block the header of a table.
func (p *parser) startTable(n int, header string) {
	b := &p.doc.Blocks[p.open]
	b.lines = b.lines[:len(b.lines)-1]
	if len(b.lines) == 0 && b.Kind == Paragraph {
		p.doc.Blocks = p.doc.Blocks[:p.open]
		p.open = -1
	}
	p.close()
	p.add(TableHeader, n)
	p.append(header)
	p.seal(len(p.doc.Blocks) - 1)
	p.table = true
}

// heading enters the section a heading begins.
func (p *parser) heading(n, level int, title string) {
	if p.sources.line > 0 && !p.sources.notLast {
		p.sources.notLast = true
		p.problem(n, "the heading “%s” comes after `## Sources`, which must be the last heading of the document: move this part above it", excerpt(title))
	}
	if level > 2 {
		return
	}
	p.section = inBody
	if level == 2 {
		switch title {
		case "Notes":
			p.section = inNotes
		case "Sources":
			p.section = inSources
			if p.sources.line == 0 {
				p.sources.line = n
			}
		}
	}
}

// sourceLine reads a line of the Sources section.
func (p *parser) sourceLine(n, col int, line, next string) {
	level, title := atxHeading(line)
	if level == 0 && !strings.ContainsRune("[-*", rune(line[0])) {
		if _, below := indent(0, strings.TrimRightFunc(next, unicode.IsSpace)); underline(below) > 0 {
			level, title = underline(below), line
			p.underline = n + 1
		}
	}
	if level > 0 && col < 4 {
		p.stack = nil
		p.add(Heading, n)
		p.append(title)
		p.seal(len(p.doc.Blocks) - 1)
		p.heading(n, level, title)
		return
	}
	p.sources.entries = true
	source, reason := parseSource(line)
	if reason != "" {
		if source.N > 0 {
			p.doc.malformed[source.N] = true
		}
		p.problem(n, "this line of `## Sources` is not a source, %s: “%s”. Write it as %s, on one line", reason, excerpt(line), sourceShape)
		return
	}
	if first := p.sources.numbers[source.N]; first > 0 {
		p.problem(n, "source number [%d] is already used on line %d: “%s”. Give this source a number of its own, and cite it by that", source.N, first, excerpt(line))
		return
	}
	source.Line = n
	p.sources.numbers[source.N] = n
	p.doc.Sources = append(p.doc.Sources, source)
}

var (
	sourceNumber = regexp.MustCompile(`^(?:[-*][ \t]+)?\[([0-9]+)\][ \t]+`)
	retrievedOn  = regexp.MustCompile(`[ \t]\(retrieved ([0-9]{4}-[0-9]{2}-[0-9]{2})\)$`)
	separator    = regexp.MustCompile(`[ \t](?:—|–|--|-)$`)
)

// parseSource reads a line of the Sources section from both its ends. reason
// is why it is malformed; the number is set when it could be read.
func parseSource(line string) (s Source, reason string) {
	m := sourceNumber.FindStringSubmatchIndex(line)
	if m == nil {
		return s, "it does not start with its number, such as `[1] `"
	}
	if s.N = number(line[m[2]:m[3]]); s.N == 0 {
		return s, "its number is zero or too large"
	}
	// The space stays, so that an empty title is seen as one.
	rest := line[m[1]-1:]
	m = retrievedOn.FindStringSubmatchIndex(rest)
	if m == nil {
		return s, "it does not end with `(retrieved YYYY-MM-DD)`"
	}
	s.Retrieved = rest[m[2]:m[3]]
	if _, err := time.Parse(time.DateOnly, s.Retrieved); err != nil {
		return s, "its date does not exist"
	}
	rest = strings.TrimRight(rest[:m[0]], " \t")
	cut := strings.LastIndexAny(rest, " \t") + 1
	s.URL = rest[cut:]
	if strings.HasPrefix(s.URL, "<") && strings.HasSuffix(s.URL, ">") {
		s.URL = s.URL[1 : len(s.URL)-1]
	}
	u, err := url.Parse(s.URL)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" {
		return s, "there is no http or https URL before its date"
	}
	rest = strings.TrimRight(rest[:cut], " \t")
	at := separator.FindStringIndex(rest)
	if at == nil {
		return s, "there is no ` — ` between its title and its URL"
	}
	if s.Title = strings.TrimSpace(rest[:at[0]]); s.Title == "" {
		return s, "it has no title"
	}
	return s, ""
}

// number is a positive integer a source can have, or 0.
func number(digits string) int {
	if digits = strings.TrimLeft(digits, "0"); digits == "" || len(digits) > maxDigits {
		return 0
	}
	n, err := strconv.Atoi(digits)
	if err != nil {
		return 0
	}
	return n
}

// atxHeading is the level and the title of a `# ` heading; level 0 for any
// other line.
func atxHeading(line string) (int, string) {
	title := strings.TrimLeft(line, "#")
	level := len(line) - len(title)
	if level == 0 || level > 6 || title != "" && title[0] != ' ' && title[0] != '\t' {
		return 0, ""
	}
	title = strings.TrimSpace(title)
	// Closing marks count only after a space.
	if bare := strings.TrimRight(title, "#"); bare == "" || strings.HasSuffix(bare, " ") || strings.HasSuffix(bare, "\t") {
		title = strings.TrimSpace(bare)
	}
	return level, title
}

// underline is the level of the heading that line makes of the one above it,
// or 0.
func underline(line string) int {
	switch {
	case line == "":
		return 0
	case strings.Trim(line, "=") == "":
		return 1
	case strings.Trim(line, "-") == "":
		return 2
	}
	return 0
}

// isBreak is whether the line is a thematic break.
func isBreak(line string) bool {
	if !strings.ContainsRune("-*_", rune(line[0])) {
		return false
	}
	marks := 0
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case line[0]:
			marks++
		case ' ', '\t':
		default:
			return false
		}
	}
	return marks >= 3
}

// opensFence is the marks of the fenced code block the line opens, or "".
func opensFence(line string) string {
	if line == "" || line[0] != '`' && line[0] != '~' {
		return ""
	}
	info := strings.TrimLeft(line, line[:1])
	mark := line[:len(line)-len(info)]
	if len(mark) < 3 || mark[0] == '`' && strings.Contains(info, "`") {
		return ""
	}
	return mark
}

func closesFence(line, mark string) bool {
	return strings.HasPrefix(line, mark) && strings.Trim(line, mark[:1]) == ""
}

// listMarker is the length of the list marker the line starts with, or 0, and
// whether a list can begin with it in the middle of a paragraph.
func listMarker(line string) (width int, first bool) {
	switch {
	case strings.ContainsRune("-*+", rune(line[0])):
		width, first = 1, true
	default:
		for width < len(line) && width < 9 && line[width] >= '0' && line[width] <= '9' {
			width++
		}
		if width == 0 || width == len(line) || line[width] != '.' && line[width] != ')' {
			return 0, false
		}
		first = line[:width] == "1"
		width++
	}
	if width < len(line) && line[width] != ' ' && line[width] != '\t' {
		return 0, false
	}
	return width, first
}

// withoutFences is the lines of a quotation with those in fenced code blotted
// out.
func withoutFences(lines []string) []string {
	kept := make([]string, len(lines))
	fence := ""
	for i, line := range lines {
		_, text := indent(0, strings.TrimRight(line, " \t"))
		kept[i] = line
		if fence == "" {
			if fence = opensFence(text); fence == "" {
				continue
			}
		} else if closesFence(text, fence) {
			fence = ""
		}
		kept[i] = strings.Repeat("x", len(line))
	}
	return kept
}

// linkDefinition matches a line that only defines what a label links to. It
// shows nothing. `[^1]: text` is a footnote, which does.
var linkDefinition = regexp.MustCompile(`^[ \t]*\[([^\[\]^][^\[\]]*)\]:[ \t]*[^ \t]+(?:[ \t]+(?:"[^"]*"|'[^']*'|\([^()]*\)))?[ \t]*$`)

// mask blots out the inline code, the comments and the link definitions of a
// block, and keeps every other byte, and every line break, where it was.
func mask(text string) string {
	out := []byte(text)
	blot := func(from, to int, with byte) {
		for i := from; i < to; i++ {
			if out[i] != '\n' {
				out[i] = with
			}
		}
	}
	// Where the runs of backticks of each length start. Positions already
	// passed are dropped, so a run that nothing closes costs no search.
	runs := map[int][]int{}
	for i := 0; i < len(text); {
		if text[i] != '`' {
			i++
			continue
		}
		start := i
		for i < len(text) && text[i] == '`' {
			i++
		}
		runs[i-start] = append(runs[i-start], start)
	}
	comments := true
	for i := 0; i < len(text); {
		switch {
		case text[i] == '\\':
			i += 2
		case text[i] == '`':
			end := i
			for end < len(text) && text[end] == '`' {
				end++
			}
			length := end - i
			closers := runs[length]
			for len(closers) > 0 && closers[0] < end {
				closers = closers[1:]
			}
			runs[length] = closers
			if len(closers) > 0 {
				end = closers[0] + length
				blot(i, end, 'x')
			}
			i = end
		case comments && text[i] == '<' && strings.HasPrefix(text[i:], "<!--"):
			// `<!-->` is a whole comment.
			length := strings.Index(text[i+2:], "-->")
			if length < 0 {
				comments = false
				i++
				continue
			}
			end := i + 2 + length + 3
			blot(i, end, 0)
			i = end
		default:
			i++
		}
	}
	// A definition cannot stand in the middle of a paragraph, but a number
	// that looks like one there is still no citation.
	start, onlyDefinitions := 0, true
	for _, line := range strings.Split(string(out), "\n") {
		m := linkDefinition.FindStringSubmatch(line)
		if m != nil && (onlyDefinitions || strings.Trim(m[1], "0123456789") == "") {
			blot(start, start+len(line), 0)
		} else {
			onlyDefinitions = false
		}
		start += len(line) + 1
	}
	return string(out)
}

// shows is whether anything of a masked text is visible.
func shows(masked string) bool {
	return strings.Trim(masked, unseen) != ""
}

// citations finds the citations in the masked text of a block that starts on
// line.
func citations(text string, line int) []Citation {
	var found []Citation
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			line++
		}
		if text[i] != '[' {
			continue
		}
		labels, end := citationAt(text, i)
		if end == 0 || end < len(text) && text[end] == '(' {
			continue
		}
		for _, label := range labels {
			found = append(found, Citation{N: number(label), Label: label, Line: line, start: i, end: end})
		}
	}
	return found
}

// citationAt reads the numbers in the brackets that open at i. end is 0 when
// they hold anything else.
func citationAt(text string, i int) (labels []string, end int) {
	space := func() {
		for i < len(text) && (text[i] == ' ' || text[i] == '\t' || text[i] == '\n') {
			i++
		}
	}
	for i++; ; i++ {
		space()
		start := i
		for i < len(text) && text[i] >= '0' && text[i] <= '9' {
			i++
		}
		label := text[start:i]
		if strings.Trim(label, "0") == "" {
			return nil, 0
		}
		labels = append(labels, label)
		space()
		if i == len(text) || text[i] != ',' && text[i] != ']' {
			return nil, 0
		}
		if text[i] == ']' {
			return labels, i + 1
		}
	}
}

// excerpt is the start of a text on one line, to find it by.
func excerpt(text string) string {
	const most = 80
	var b strings.Builder
	length, space := 0, false
	for _, r := range text {
		if unicode.IsSpace(r) {
			space = length > 0
			continue
		}
		if space && length < most {
			b.WriteByte(' ')
			length++
		}
		space = false
		if length >= most {
			b.WriteString("…")
			break
		}
		b.WriteRune(r)
		length++
	}
	return b.String()
}
