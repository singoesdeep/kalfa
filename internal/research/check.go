package research

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
)

// Snapshot is what Kalfa got for a source. It belongs to the source with its
// number.
type Snapshot struct {
	N   int
	URL string
	// Text is the visible text only, without any header.
	Text string
	// Binary is whether the source is a file without text to compare with.
	Binary      bool
	ContentType string
	// Problem is a one-line reason the fetch failed, empty when it worked.
	Problem string
}

// Check is every problem of the document, in document order, each to be given
// to the researcher word for word. None means that the document passes.
func (d Document) Check(snapshots []Snapshot) []string {
	problems := slices.Clone(d.Problems)
	if !d.empty {
		c := checker{doc: d, snapshots: map[int]Snapshot{}, sources: map[int]bool{}, cited: map[int]bool{}, texts: map[int]string{}}
		for _, s := range snapshots {
			c.snapshots[s.N] = s
		}
		for _, s := range d.Sources {
			c.sources[s.N] = true
		}
		for i := range d.Blocks {
			c.block(i)
		}
		for _, s := range d.Sources {
			c.source(s)
		}
		problems = append(problems, c.problems...)
	}
	sortProblems(problems)
	var out []string
	for _, p := range problems {
		out = append(out, p.String())
	}
	return out
}

type checker struct {
	doc       Document
	snapshots map[int]Snapshot
	// The numbers that have a source, and those that are cited.
	sources, cited map[int]bool
	// The normalized texts of the snapshots that were needed so far.
	texts    map[int]string
	problems []Problem
}

func (c *checker) problem(line int, format string, args ...any) {
	c.problems = append(c.problems, Problem{Line: line, Text: fmt.Sprintf(format, args...)})
}

func (c *checker) block(i int) {
	b := &c.doc.Blocks[i]
	switch {
	case b.Notes:
	case b.Kind == Quotation:
		c.quotation(b)
	case len(b.Citations) == 0 && c.needsCitation(i):
		c.problem(b.Line, "this %s has no citation: “%s”. Add the number of the source that supports it, such as [1], or remove it",
			b.Kind, excerpt(b.Text))
	}
	reported := map[string]bool{}
	for _, cite := range b.Citations {
		if c.sources[cite.N] {
			c.cited[cite.N] = true
			continue
		}
		if reported[cite.Label] || c.doc.malformed[cite.N] {
			continue
		}
		reported[cite.Label] = true
		c.problem(cite.Line, "the citation [%s] has no source: “%s”. Add source [%s] to `## Sources`, or cite one that is there",
			excerpt(cite.Label), excerpt(b.Text), excerpt(cite.Label))
	}
}

// needsCitation is whether a block that is no quotation states something.
func (c *checker) needsCitation(i int) bool {
	b := &c.doc.Blocks[i]
	if b.Kind != Paragraph && b.Kind != Item && b.Kind != TableRow {
		return false
	}
	if !shows(b.masked) {
		return false
	}
	shown := strings.TrimRight(b.masked, unseen)
	if b.Kind == TableRow || !strings.HasSuffix(shown, ":") || i+1 == len(c.doc.Blocks) {
		return true
	}
	switch next := &c.doc.Blocks[i+1]; next.Kind {
	case TableHeader, Quotation, Code:
		return false
	case Item:
		// One further left, or beside this item, is no list under it.
		return next.marker < b.marker+2
	}
	return true
}

// quotation checks a quotation against the sources it cites.
func (c *checker) quotation(b *Block) {
	end := len(strings.TrimRight(b.masked, unseen))
	first := len(b.Citations)
	for first > 0 {
		cite := b.Citations[first-1]
		// The numbers of one pair of brackets share their place.
		together := first < len(b.Citations) && cite.start == b.Citations[first].start
		if !together && cite.end != end {
			break
		}
		first--
		end = len(strings.TrimRight(b.masked[:cite.start], unseen))
	}
	quoted := unquote(normalize(b.Text[:end]))
	switch {
	case quoted == "":
		c.problem(b.Line, "this quotation is empty: “%s”. Put the words of the source before the citation, or remove the `>` block", excerpt(b.Text))
		return
	case len(b.Citations) == 0:
		c.problem(b.Line, "this quotation has no citation: “%s”. End it with the number of its source, such as [1]", excerpt(b.Text))
		return
	case first == len(b.Citations):
		c.problem(b.Line, "this quotation does not end with its citation: “%s”. Put the citation last, with nothing after it", excerpt(b.Text))
		return
	}

	var searched, binary []string
	unavailable := false
	seen := map[int]bool{}
	for _, cite := range b.Citations[first:] {
		snapshot, fetched := c.snapshots[cite.N]
		switch {
		case !c.sources[cite.N] || !fetched || snapshot.Problem != "":
			unavailable = true
		case seen[cite.N]:
		case snapshot.Binary:
			binary = append(binary, fmt.Sprintf("[%d]", cite.N))
		case strings.Contains(c.text(snapshot), quoted):
			return
		default:
			searched = append(searched, fmt.Sprintf("[%d]", cite.N))
		}
		seen[cite.N] = true
	}
	switch {
	case unavailable:
		// It may be in the source that is missing, which is reported itself.
	case len(searched) == 0:
		c.problem(b.Line, "this quotation cannot be checked: “%s”. Quotations from a binary file such as source %s cannot be checked: state the fact in your own words and cite it without quoting",
			excerpt(quoted), strings.Join(binary, ""))
	default:
		c.problem(b.Line, "this quotation is not in the text of source %s: “%s”. Quote the source word for word, without leaving anything out, or state the fact in your own words",
			strings.Join(searched, ""), excerpt(quoted))
	}
}

// text is the normalized text of a snapshot.
func (c *checker) text(s Snapshot) string {
	text, ok := c.texts[s.N]
	if !ok {
		text = normalize(s.Text)
		c.texts[s.N] = text
	}
	return text
}

// source checks that a source is used and was fetched.
func (c *checker) source(s Source) {
	if !c.cited[s.N] {
		c.problem(s.Line, "source [%d] is never cited: “%s”. Cite it where it supports something, or remove it", s.N, excerpt(s.Title))
	}
	snapshot, ok := c.snapshots[s.N]
	switch {
	case !ok:
		c.problem(s.Line, "source [%d] has no snapshot: %s was not fetched, so nothing it is cited for can be checked. Check its URL, or replace the source", s.N, s.URL)
	case snapshot.Problem != "":
		c.problem(s.Line, "source [%d] could not be fetched: %s: %s. Correct its URL, or replace it by a source that can be fetched",
			s.N, s.URL, strings.Join(strings.Fields(snapshot.Problem), " "))
	}
}

// normalize evens out the differences between a page and a quotation of it
// that are no differences in wording. The package comment has the rules.
func normalize(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	space := false
	for _, r := range text {
		switch r {
		case '\u00AD', '\u200B', '\u200C', '\u200D', '\u2060', '\uFEFF':
			continue
		case '\u2018', '\u2019', '\u201A', '\u201B', '\u2032':
			r = '\''
		case '\u201C', '\u201D', '\u201E', '\u201F', '\u00AB', '\u00BB', '\u2033':
			r = '"'
		case '\u2010', '\u2011', '\u2012', '\u2013', '\u2014', '\u2015', '\u2212':
			r = '-'
		}
		if unicode.IsSpace(r) {
			space = b.Len() > 0
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

// unquote removes one pair of quotation marks around a normalized text.
func unquote(text string) string {
	if n := len(text); n >= 2 && (text[0] == '"' || text[0] == '\'') && text[n-1] == text[0] {
		return strings.TrimSpace(text[1 : n-1])
	}
	return text
}
