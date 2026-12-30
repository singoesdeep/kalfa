package research

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// kinds is the blocks of a document, one "kind@line" each.
func kinds(d Document) string {
	var out []string
	for _, b := range d.Blocks {
		out = append(out, string(b.Kind)+"@"+string(rune('0'+b.Line)))
	}
	return strings.Join(out, ", ")
}

func TestParseDocumentBlocks(t *testing.T) {
	for _, test := range []struct{ name, text, want string }{
		{"wrapped paragraph", "a\nb\n\nc", "paragraph@1, paragraph@4"},
		{"atx heading ends a paragraph", "a\n## H ##\nb", "paragraph@1, heading@2, paragraph@3"},
		{"no space is no heading", "#tag", "paragraph@1"},
		{"underlined heading", "Title\n===\n\nb", "heading@1, paragraph@4"},
		{"a rule under two lines is a rule", "a\nb\n---\nc", "paragraph@1, break@3, paragraph@4"},
		{"a rule under a list", "- a\n---", "list item@1, break@2"},
		{"a rule of stars is no list", "* * *\n\n* a", "break@1, list item@3"},
		{"nested and lazy items", "- a\nlazy\n  - b\n    more\n1. c", "list item@1, list item@3, list item@5"},
		{"paragraph in an item", "- a\n\n  b\n\nc", "list item@1, paragraph@3, paragraph@5"},
		{"a year is no list marker", "It began in\n1984. It ended.", "paragraph@1"},
		{"list markers on one line", "- 1. a", "list item@1, list item@1"},
		{"fenced code", "```go\n# x\n\n- y\n```\nz", "code@1, paragraph@6"},
		{"fence of tildes with backticks in it", "~~~~\n```\n~~~\n~~~~\nz", "code@1, paragraph@5"},
		{"fence ends with its item", "- ```\n  x\nz", "list item@1, code@1, paragraph@3"},
		{"inline code is no fence", "```x``` y\nz", "paragraph@1"},
		{"indented code", "a\n\n    b\n\n    c\n\nd", "paragraph@1, code@3, paragraph@7"},
		{"indented text goes on a paragraph", "a\n    b", "paragraph@1"},
		{"tab after a marker", "-\ta\n\n\tb", "list item@1, paragraph@3"},
		{"comment", "<!-- a\n\n# b\n-->\nc", "paragraph@5"},
		{"comment on a line of its own", "<!-- a -->\nc", "paragraph@2"},
		{"text after a comment", "<!--\na --> b", "paragraph@2"},
		{"table", "| a | b |\n|---|:-:|\n| c | d |\ne | f\n\ng", "table header@1, table row@3, table row@4, paragraph@6"},
		{"table after its introduction", "Costs:\na | b\n- | -\nc | d", "paragraph@1, table header@2, table row@4"},
		{"table in an item", "- a | b\n  --|--\n  c | d\ne", "list item@1, table header@1, table row@3, paragraph@4"},
		{"quotation with a lazy line", "> a\n>\n> b\nc\n\n> d", "quotation@1, quotation@6"},
		{"link definitions show nothing", "[1]: https://a.com\n[go]: <https://go.dev> \"Go\"", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := kinds(ParseDocument(test.text)); got != test.want {
				t.Errorf("got  %s\nwant %s", got, test.want)
			}
		})
	}
}

func TestCitations(t *testing.T) {
	for _, test := range []struct {
		text string
		want []string
	}{
		{"a [1].", []string{"1"}},
		{"a [1][2]", []string{"1", "2"}},
		{"a [1, 2] and [3,4]", []string{"1", "2", "3", "4"}},
		{"see [1]: it says so", []string{"1"}},
		{"a [1](https://a.com)", nil},
		{"a [1](https://a.com) [2]", []string{"2"}},
		{"[1]: https://a.com", nil},
		{"a\n[1]: https://a.com", nil},
		{"`[1]` and `` ` [2] `` [3]", []string{"3"}},
		{"` [1]", []string{"1"}},
		{"\\`[1]\\`", []string{"1"}},
		{"`a\\` [1]", []string{"1"}},
		{"a <!-- [1] --> <!--> [2]", []string{"2"}},
		{"```\n[1]\n```", nil},
		{"    [1]", nil},
		{"> ```\n> [1]\n> ```", nil},
		{"[0] [] [,] [1,] [1, 0] [-1] [a1] [1-3] [^1] [1", nil},
		{"[007]", []string{"007"}},
	} {
		var got []string
		for _, b := range ParseDocument(test.text).Blocks {
			for _, c := range b.Citations {
				got = append(got, c.Label)
			}
		}
		if !reflect.DeepEqual(got, test.want) {
			t.Errorf("%q: got %q, want %q", test.text, got, test.want)
		}
	}
}

func TestSources(t *testing.T) {
	d := ParseDocument("\uFEFFA [1].\n\n## Sources\n\n" +
		"[1] Go — the language — https://go.dev/doc (retrieved 2026-01-02)\n" +
		"- [2] A - B – <http://b.com/a-b?c=(d)> (retrieved 2026-01-03)\n\n" +
		"* [3] C -- https://c.com (retrieved 2026-01-04)\n" +
		"[4] D - http://d.com (retrieved 2026-01-05)\n")
	want := []Source{
		{1, "Go — the language", "https://go.dev/doc", "2026-01-02", 5},
		{2, "A - B", "http://b.com/a-b?c=(d)", "2026-01-03", 6},
		{3, "C", "https://c.com", "2026-01-04", 8},
		{4, "D", "http://d.com", "2026-01-05", 9},
	}
	if !reflect.DeepEqual(d.Sources, want) || len(d.Problems) > 0 {
		t.Errorf("got %+v\nproblems %v", d.Sources, d.Problems)
	}
}

func TestMalformedSources(t *testing.T) {
	for _, test := range []struct{ line, want string }{
		{"Go — https://go.dev (retrieved 2026-01-02)", "does not start with its number"},
		{"[1]: https://go.dev", "does not start with its number"},
		{"[0] Go — https://go.dev (retrieved 2026-01-02)", "zero or too large"},
		{"[99999999999999999999] Go — https://go.dev (retrieved 2026-01-02)", "zero or too large"},
		{"[1] Go — https://go.dev", "does not end with `(retrieved"},
		{"[1] Go — https://go.dev (retrieved 2 Jan 2026)", "does not end with `(retrieved"},
		{"[1] Go — https://go.dev (retrieved 2026-02-30)", "its date does not exist"},
		{"[1] Go — ftp://go.dev (retrieved 2026-01-02)", "no http or https URL"},
		{"[1] Go — https:///doc (retrieved 2026-01-02)", "no http or https URL"},
		{"[1] Go https://go.dev (retrieved 2026-01-02)", "no ` — ` between"},
		{"[1] Go— https://go.dev (retrieved 2026-01-02)", "no ` — ` between"},
		{"[1] — https://go.dev (retrieved 2026-01-02)", "has no title"},
	} {
		d := ParseDocument("A [1].\n\n## Sources\n" + test.line)
		if len(d.Problems) != 1 || d.Problems[0].Line != 4 || !strings.Contains(d.Problems[0].Text, test.want) || len(d.Sources) != 0 {
			t.Errorf("%s: %v", test.line, d.Problems)
		}
	}
}

// oddInputs would show a panic, or work that grows with the square of the
// input.
func oddInputs(n int) map[string]string {
	backticks := &strings.Builder{}
	for i := 1; backticks.Len() < n; i++ {
		backticks.WriteString(strings.Repeat("`", i) + " ")
	}
	return map[string]string{
		"unclosed fence":     "```\n" + strings.Repeat("a\n", n),
		"unclosed comment":   "<!--" + strings.Repeat("a\n", n),
		"brackets":           strings.Repeat("[", n),
		"open citations":     strings.Repeat("[1,", n),
		"missing citations":  strings.Repeat("[1]", n),
		"long number":        "[" + strings.Repeat("9", n) + "]",
		"backtick runs":      backticks.String(),
		"comment starts":     "a " + strings.Repeat("<!--", n),
		"list markers":       strings.Repeat("- ", n) + "a",
		"quotation marks":    strings.Repeat(">", n),
		"quotation lines":    strings.Repeat("> \"\n", n),
		"lazy lines":         strings.Repeat("- ", 90) + strings.Repeat("a\n", n),
		"definitions":        strings.Repeat("[1]: a\n", n),
		"table rows":         "a|b\n-|-\n" + strings.Repeat("|\n", n),
		"delimiter":          "a|b\n" + strings.Repeat("-|", n),
		"source lines":       "## Sources\n" + strings.Repeat("[1] a — https://a.com (retrieved 2026-01-01)\n", n/10),
		"broken source line": "## Sources\n[1] " + strings.Repeat("— ", n),
		"spaces":             "a" + strings.Repeat(" ", n) + "b" + strings.Repeat("\n ", n),
		"not UTF-8":          strings.Repeat("\xff\x00[\xe2", n),
	}
}

func TestOddInputs(t *testing.T) {
	for name, text := range oddInputs(200_000) {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			if len(ParseDocument(text).Check(nil)) == 0 {
				t.Error("passes")
			}
			// Linear work takes well under a second.
			if took := time.Since(start); took > 20*time.Second {
				t.Errorf("took %s", took)
			}
		})
	}
}

func FuzzCheck(f *testing.F) {
	f.Add(good)
	for _, text := range oddInputs(20) {
		f.Add(text)
	}
	f.Fuzz(func(t *testing.T, text string) {
		snapshots := []Snapshot{{N: 1, Text: text}, {N: 2, Binary: true}, {N: 3, Problem: "HTTP 404"}}
		got := ParseDocument(text).Check(snapshots)
		if again := ParseDocument(text).Check(snapshots); !reflect.DeepEqual(got, again) {
			t.Errorf("%q, then %q", got, again)
		}
		crlf := strings.ReplaceAll(strings.ReplaceAll(text, "\r", ""), "\n", "\r\n")
		if a, b := ParseDocument(crlf).Check(nil), ParseDocument(strings.ReplaceAll(crlf, "\r", "")).Check(nil); !reflect.DeepEqual(a, b) {
			t.Errorf("CRLF gives %q, LF %q", a, b)
		}
	})
}
