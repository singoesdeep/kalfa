package research

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

const good = `# Which limits apply

The API allows 100 requests a minute [1], and
bursts of 20 [2].

The limits differ by plan:

- Free: 100 requests
  a minute [1]
- Paid:
  - 1000 requests a minute [1, 2]

| Plan | Price |
|------|-------|
| Free | 0 [1] |
| Paid | 10 [2] |

The documentation says:

> "Requests over the limit
> get status 429." [1]

` + "```\ncurl https://a.com\n```" + `

## Notes

One page asked for a login. Its text is not used.

> not a checked quotation

## Sources

[1] Rate limits — https://a.com/limits (retrieved 2026-01-02)
[2] Plans - prices — https://b.com/plans (retrieved 2026-01-02)
`

func goodSnapshots() []Snapshot {
	return []Snapshot{
		{N: 1, URL: "https://a.com/limits", Text: "Limits.\nRequests over the limit get\n status 429. Wait a minute."},
		{N: 2, URL: "https://b.com/plans", Text: "Free 0, Paid 10"},
	}
}

func TestGoodDocumentPasses(t *testing.T) {
	if got := ParseDocument(good).Check(goodSnapshots()); len(got) != 0 {
		t.Errorf("got %q", got)
	}
}

func TestCRLFIsTheSameAsLF(t *testing.T) {
	bad := strings.Replace(strings.Replace(good, "[1, 2]", "", 1), "429", "430", 1)
	for _, text := range []string{good, bad} {
		lf := ParseDocument(text)
		crlf := ParseDocument("\uFEFF" + strings.ReplaceAll(text, "\n", "\r\n"))
		if !reflect.DeepEqual(lf, crlf) {
			t.Errorf("LF %+v\nCRLF %+v", lf, crlf)
		}
		if a, b := lf.Check(goodSnapshots()), crlf.Check(goodSnapshots()); !reflect.DeepEqual(a, b) {
			t.Errorf("LF %q\nCRLF %q", a, b)
		}
	}
}

// check checks a body that cites source 1 somewhere, with that source under it
// and text as what it says.
func check(body, text string) []string {
	return ParseDocument(body + "\n\n## Sources\n\n[1] A — https://a.com (retrieved 2026-01-02)\n").
		Check([]Snapshot{{N: 1, URL: "https://a.com", Text: text}})
}

// expect wants one problem for each want, which holds the texts it must have.
func expect(t *testing.T, got []string, want ...[]string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d problems, want %d:\n%s", len(got), len(want), strings.Join(got, "\n"))
	}
	for i := range want {
		for _, part := range want[i] {
			if !strings.Contains(got[i], part) {
				t.Errorf("problem %d is %q, want %q in it", i, got[i], part)
			}
		}
	}
}

func TestMissingCitations(t *testing.T) {
	for _, test := range []struct {
		name, body string
		want       [][]string
	}{
		{"paragraph", "A [1].\n\nB is\nso.", [][]string{{"line 3: ", "paragraph has no citation", "“B is so.”"}}},
		{"items", "- a [1]\n- b\n  c\n  1. d", [][]string{{"line 2: ", "list item has no", "“b c”"}, {"line 4: ", "“d”"}}},
		{"continuation has it", "- a\n  b [1]", nil},
		{"table row", "| a | b |\n|---|---|\n| c | d |\n| e | f [1] |", [][]string{{"line 3: ", "table row has no", "“| c | d |”"}}},
		{"link and code", "A [1].\n\nB [1](https://a.com).\n\nC `[1]`.\n\n```\n[1]\n```", [][]string{{"line 3: ", "“B"}, {"line 5: ", "“C"}}},
		{"heading, rule, comment and code", "# T [1]\n\n---\n\n<!-- c -->\n\n    code", nil},
		{"notes reach to the next heading of level 2", "## Notes\n\na\n\n### b\n\n- c\n\n## D\n\ne\n\nf [1]", [][]string{{"line 11: ", "“e”"}}},
		{"introductions", "a:\n\n- b [1]\n\nc:\n\n> d [1]\n\ne:\n\n    f\n\ng:\n<!-- h -->\n1. i [1]", nil},
		{"introduction of nothing", "a [1]\n\nb:\n\nc [1]", [][]string{{"line 3: ", "“b:”"}}},
		{"a sibling is no list under an item", "- a:\n- b [1]", [][]string{{"line 1: ", "“a:”"}}},
		{"an item before a list under it", "- a:\n\n  - b [1]", nil},
		{"last block", "a [1]\n\nb:", [][]string{{"line 3: ", "“b:”"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			expect(t, check(test.body, "d"), test.want...)
		})
	}
}

func TestExcerptIsCutAtARune(t *testing.T) {
	got := check("A [1].\n\n"+strings.Repeat("é", 200), "")
	expect(t, got, []string{"“" + strings.Repeat("é", 80) + "…”"})
	if !utf8.ValidString(got[0]) || strings.Contains(got[0], "\n") {
		t.Errorf("got %q", got[0])
	}
	if got := excerpt("a\xff\n b"); got != "a\uFFFD b" {
		t.Errorf("got %q", got)
	}
}

func TestSourcesAndCitationsMatch(t *testing.T) {
	two := "\n\n## Sources\n\n[1] A — https://a.com (retrieved 2026-01-02)\n[2] B — https://b.com (retrieved 2026-01-02)\n"
	ok := []Snapshot{{N: 1}, {N: 2}}

	expect(t, ParseDocument("A [1].\n\nB [2]\nand [3][3]."+two).Check(ok),
		[]string{"line 4: ", "[3] has no source", "“B [2] and"})
	expect(t, ParseDocument("A [1]."+two).Check(ok), []string{"line 6: ", "source [2] is never cited"})
	// Notes cite too, and need a source.
	expect(t, ParseDocument("A [1].\n\n## Notes\n\nB [2] [4]."+two).Check(ok), []string{"line 5: ", "[4] has no source"})
	expect(t, ParseDocument("A [1][2][99999999999999999999]."+two).Check(ok), []string{"[99999999999999999999] has no source"})

	expect(t, ParseDocument("A [1][2]."+two).Check([]Snapshot{{N: 1, Problem: "HTTP 404"}}),
		[]string{"line 5: ", "[1]", "https://a.com", "HTTP 404"},
		[]string{"line 6: ", "[2]", "no snapshot", "https://b.com"})
}

func TestForm(t *testing.T) {
	const source = "[1] A — https://a.com (retrieved 2026-01-02)\n"
	snapshots := []Snapshot{{N: 1, Text: "a"}, {N: 2}}
	for _, test := range []struct {
		name, text string
		want       [][]string
	}{
		{"no section", "# A", [][]string{{"no `## Sources` section"}}},
		{"other level", "# A\n\n### Sources", [][]string{{"no `## Sources` section"}}},
		{"hidden by a fence", "# A\n\n```\n\n## Sources\n" + source, [][]string{{"no `## Sources` section", "opened on line 3 is never closed"}}},
		{"empty section", "# A\n\n## Sources\n\n", [][]string{{"line 3: ", "is empty"}}},
		{"underlined", "A [1].\n\nSources\n-------\n\n" + source, nil},
		// The citation is not reported: its source is there, but malformed.
		{"malformed", "A [1].\n\n## Sources\n\n[1] https://a.com", [][]string{{"line 5: ", "not a source", "“[1] https://a.com”"}}},
		{"used twice", "A [1].\n\n## Sources\n\n" + source + source, [][]string{{"line 6: ", "[1] is already used on line 5"}}},
		{"heading after", "A [1].\n\n## Sources\n\n" + source + "\n## More\n\nB [1].\n\n## Again\n", [][]string{{"line 7: ", "“More” comes after `## Sources`"}}},
		{"underlined heading after", "A [1].\n\n## Sources\n\n" + source + "\nMore\n====\n\nB [1].", [][]string{{"line 7: ", "“More” comes after `## Sources`"}}},
		{"heading in the section", "A [1].\n\n## Sources\n\n### Web\n\n" + source, [][]string{{"line 5: ", "“Web” comes after"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			expect(t, ParseDocument(test.text).Check(snapshots), test.want...)
		})
	}
	for _, text := range []string{"", "\uFEFF", " \r\n\t\u00A0\n"} {
		expect(t, ParseDocument(text).Check(snapshots), []string{"document is empty"})
	}
}

func TestQuotations(t *testing.T) {
	const page = "Intro. It’s “fast” — up\u00A0to  10\u201320\u00ADx, he\u200Bsaid. End."
	for _, test := range []struct {
		name, body string
		want       []string
	}{
		{"verbatim", "> It’s “fast” — up to 10–20x, hesaid. [1]", nil},
		{"white space, quotes and dashes", "> \"It's  \"fast\" - up\n> to 10-20x, hesaid.\" [1]", nil},
		{"marks of the other language", "> « It's „fast“ − up » [1]", nil},
		{"citation on its own line", "> It's\n>\n> [1][1]", nil},
		{"in a list item", "- Fast [1]:\n\n  > up to 10 [1]", []string{"“up to 10”"}},
		{"changed word", "> It's slow [1]", []string{"line 1: ", "not in the text of source [1]", "“It's slow”"}},
		{"case", "> it's [1]", []string{"not in the text"}},
		{"ellipsis", "> It's ... End. [1]", []string{"not in the text"}},
		{"no citation", "A [1].\n\n> It's", []string{"line 3: ", "quotation has no citation", "“It's”"}},
		{"citation in the middle", "> It's [1] fast", []string{"does not end with its citation"}},
		{"empty", "> \"\" [1]", []string{"quotation is empty"}},
		{"only a citation", "> [1]", []string{"quotation is empty"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			text := page
			if test.name == "in a list item" {
				text = "up to 11"
			}
			if test.want == nil {
				expect(t, check(test.body, text))
			} else {
				expect(t, check(test.body, text), test.want)
			}
		})
	}
}

func TestQuotationsByTheirSources(t *testing.T) {
	const sources = "\n\n## Sources\n\n[1] A — https://a.com (retrieved 2026-01-02)\n[2] B — https://b.com (retrieved 2026-01-02)\n"
	text := func(n int, s string) Snapshot { return Snapshot{N: n, Text: s} }
	pdf := func(n int) Snapshot { return Snapshot{N: n, Binary: true, ContentType: "application/pdf"} }
	failed := func(n int) Snapshot { return Snapshot{N: n, Problem: "timeout", Text: "words"} }
	for _, test := range []struct {
		name      string
		snapshots []Snapshot
		want      [][]string
	}{
		{"in the second", []Snapshot{text(1, "a"), text(2, "the words")}, nil},
		{"in neither", []Snapshot{text(1, "a"), text(2, "b")}, [][]string{{"line 1: ", "source [1][2]"}}},
		{"both binary", []Snapshot{pdf(1), pdf(2)}, [][]string{{"line 1: ", "cannot be checked", "“words”", "[1][2]", "without quoting"}}},
		{"one binary", []Snapshot{pdf(1), text(2, "b")}, [][]string{{"line 1: ", "not in the text of source [2]"}}},
		{"one failed, in the other", []Snapshot{failed(1), text(2, "words")}, [][]string{{"line 5: ", "timeout"}}},
		{"one failed, not in the other", []Snapshot{failed(1), text(2, "b")}, [][]string{{"line 5: ", "timeout"}}},
		{"one without a snapshot", []Snapshot{pdf(1)}, [][]string{{"line 6: ", "no snapshot"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			expect(t, ParseDocument("> words [1, 2]"+sources).Check(test.snapshots), test.want...)
		})
	}
}
