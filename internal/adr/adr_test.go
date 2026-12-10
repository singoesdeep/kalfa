package adr

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// newProject is the TypeScript beforeEach: a temp project with docs/adr.
func newProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, Dir), 0o777); err != nil {
		t.Fatal(err)
	}
	return dir
}

func writeAdr(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, Dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readIndex(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, Dir, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func strPtr(s string) *string { return &s }

func TestParseAdr(t *testing.T) {
	t.Run("reads number, title, status and task from a well-formed record", func(t *testing.T) {
		entry, ok := ParseAdr(
			"0003-use-token-bucket.md",
			"# 0003. Use a token bucket for rate limiting\n\n- **Status:** accepted\n- **Task:** T2\n",
		)
		want := AdrEntry{
			Number: 3,
			Title:  "Use a token bucket for rate limiting",
			Status: "accepted",
			Task:   strPtr("T2"),
			File:   "0003-use-token-bucket.md",
		}
		if !ok || !reflect.DeepEqual(entry, want) {
			t.Fatalf("got %+v (ok %v), want %+v", entry, ok, want)
		}
	})

	t.Run("falls back to the filename when the heading is missing", func(t *testing.T) {
		entry, ok := ParseAdr("0007-some-choice.md", "no heading here")
		if !ok {
			t.Fatal("not parsed")
		}
		if entry.Title != "some choice" {
			t.Errorf("title = %q", entry.Title)
		}
		if entry.Status != "unknown" {
			t.Errorf("status = %q", entry.Status)
		}
	})

	t.Run("ignores files that are not numbered records", func(t *testing.T) {
		if _, ok := ParseAdr("README.md", "# Index"); ok {
			t.Error("README.md parsed as a record")
		}
		if _, ok := ParseAdr("notes.md", "# Notes"); ok {
			t.Error("notes.md parsed as a record")
		}
	})
}

func TestReadAdrsNextAdrNumber(t *testing.T) {
	t.Run("starts at 1 in an empty project", func(t *testing.T) {
		dir := newProject(t)
		n, err := NextAdrNumber(dir)
		if err != nil || n != 1 {
			t.Fatalf("NextAdrNumber = %d, %v", n, err)
		}
	})

	t.Run("sorts records by number and continues after the highest", func(t *testing.T) {
		dir := newProject(t)
		writeAdr(t, dir, "0002-b.md", "# 0002. B\n\n- **Status:** accepted\n")
		writeAdr(t, dir, "0001-a.md", "# 0001. A\n\n- **Status:** accepted\n")
		writeAdr(t, dir, "0010-c.md", "# 0010. C\n\n- **Status:** accepted\n")

		adrs, err := ReadAdrs(dir)
		if err != nil {
			t.Fatal(err)
		}
		var numbers []int
		for _, a := range adrs {
			numbers = append(numbers, a.Number)
		}
		if !reflect.DeepEqual(numbers, []int{1, 2, 10}) {
			t.Errorf("numbers = %v", numbers)
		}
		// Continues past the highest rather than filling the gap, so numbers are
		// never reused and links in older records stay valid.
		n, err := NextAdrNumber(dir)
		if err != nil || n != 11 {
			t.Errorf("NextAdrNumber = %d, %v", n, err)
		}
	})

	t.Run("never counts the index itself as a record", func(t *testing.T) {
		dir := newProject(t)
		if _, err := RefreshAdrIndex(dir); err != nil {
			t.Fatal(err)
		}
		adrs, err := ReadAdrs(dir)
		if err != nil || len(adrs) != 0 {
			t.Errorf("ReadAdrs = %v, %v", adrs, err)
		}
		n, err := NextAdrNumber(dir)
		if err != nil || n != 1 {
			t.Errorf("NextAdrNumber = %d, %v", n, err)
		}
	})
}

func TestRefreshAdrIndex(t *testing.T) {
	t.Run("regenerates the index from the files on disk", func(t *testing.T) {
		dir := newProject(t)
		writeAdr(t, dir, "0001-first.md", "# 0001. First choice\n\n- **Status:** accepted\n- **Task:** T1\n")
		writeAdr(t, dir, "0002-second.md", "# 0002. Second choice\n\n- **Status:** superseded by 0003\n")

		if _, err := RefreshAdrIndex(dir); err != nil {
			t.Fatal(err)
		}
		index := readIndex(t, dir)

		for _, want := range []string{"First choice", "superseded by 0003", "[0001](./0001-first.md)"} {
			if !strings.Contains(index, want) {
				t.Errorf("index does not contain %q:\n%s", want, index)
			}
		}
	})

	t.Run("is idempotent, so it can run after every task", func(t *testing.T) {
		dir := newProject(t)
		writeAdr(t, dir, "0001-a.md", "# 0001. A\n\n- **Status:** accepted\n")
		if _, err := RefreshAdrIndex(dir); err != nil {
			t.Fatal(err)
		}
		once := readIndex(t, dir)
		if _, err := RefreshAdrIndex(dir); err != nil {
			t.Fatal(err)
		}
		if twice := readIndex(t, dir); twice != once {
			t.Errorf("second refresh changed the index:\n%s\n---\n%s", once, twice)
		}
	})

	t.Run("creates the directory when the project has none", func(t *testing.T) {
		bare := t.TempDir()
		entries, err := RefreshAdrIndex(bare)
		if err != nil {
			t.Fatal(err)
		}
		if entries == nil || len(entries) != 0 {
			t.Errorf("entries = %#v, want an empty list", entries)
		}
		if index := readIndex(t, bare); !strings.Contains(index, "No decisions recorded yet") {
			t.Errorf("index:\n%s", index)
		}
	})
}

func TestRenderAdrIndex(t *testing.T) {
	t.Run("explains superseding rather than inviting edits to accepted records", func(t *testing.T) {
		text := RenderAdrIndex(nil)
		if !regexp.MustCompile(`Do not edit an accepted record`).MatchString(text) {
			t.Error("missing: Do not edit an accepted record")
		}
		if !regexp.MustCompile(`superseded by NNNN`).MatchString(text) {
			t.Error("missing: superseded by NNNN")
		}
	})
}

func TestAdrInstructions(t *testing.T) {
	t.Run("hands the worker the exact next filename, so it never has to look", func(t *testing.T) {
		text := AdrInstructions(7, "T3")
		for _, want := range []string{"0007-<short-kebab-slug>.md", "# 0007.", "**Task:** T3"} {
			if !strings.Contains(text, want) {
				t.Errorf("missing %q", want)
			}
		}
	})

	t.Run("gives the following number for a second decision in the same task", func(t *testing.T) {
		if !strings.Contains(AdrInstructions(7, "T3"), "use `0008`") {
			t.Error("missing: use `0008`")
		}
	})

	t.Run("tells the worker not to touch the index, which Kalfa owns", func(t *testing.T) {
		if !regexp.MustCompile(`Do not update the index`).MatchString(AdrInstructions(1, "T1")) {
			t.Error("missing: Do not update the index")
		}
	})

	t.Run("draws the line at architectural decisions, not naming", func(t *testing.T) {
		text := AdrInstructions(1, "T1")
		if !regexp.MustCompile(`Do NOT write a record for naming, formatting`).MatchString(text) {
			t.Error("missing: Do NOT write a record for naming, formatting")
		}
	})

	t.Run("requires the downsides, not just the benefits", func(t *testing.T) {
		if !regexp.MustCompile(`honest about the downsides`).MatchString(AdrInstructions(1, "T1")) {
			t.Error("missing: honest about the downsides")
		}
	})
}

// The five cases of describe('applyAdrRenumbering') in
// tests/adr-renumber.test.ts. Its describe('rewriteAdrReferences ...') tests
// src/runner/lanes.ts and belongs with the lanes port.
func TestApplyAdrRenumbering(t *testing.T) {
	mapping := []AdrRenumbering{{From: "0007-cache.md", To: "0009-cache.md"}}
	check := func(t *testing.T, text string, m []AdrRenumbering, want string) {
		t.Helper()
		if got := ApplyAdrRenumbering(text, m); got != want {
			t.Errorf("ApplyAdrRenumbering(%q) = %q, want %q", text, got, want)
		}
	}

	t.Run("rewrites each reference form the spec names", func(t *testing.T) {
		check(t, "see ADR 0007.", mapping, "see ADR 0009.")
		check(t, "// (ADR-0007)", mapping, "// (ADR-0009)")
		check(t, "docs/adr/0007-cache.md", mapping, "docs/adr/0009-cache.md")
		check(t, "[why](./0007-cache.md)", mapping, "[why](./0009-cache.md)")
		check(t, "[why](0007-cache.md#context)", mapping, "[why](0009-cache.md#context)")
		check(t, "[why](../docs/adr/0007-cache.md)", mapping, "[why](../docs/adr/0009-cache.md)")
		// Sentence punctuation after a path is not part of the slug.
		check(t, "See docs/adr/0007-cache.md.", mapping, "See docs/adr/0009-cache.md.")
		check(t, "In adr/0007-cache, then.", mapping, "In adr/0009-cache, then.")
		check(t, "In adr/0007-cache.", mapping, "In adr/0009-cache.")
	})

	t.Run("leaves bare four-digit numbers and longer numbers alone", func(t *testing.T) {
		code := "const port = 0007;\nconst year = \"0007\";\nADR 00071\nissue #0007\n"
		check(t, code, mapping, code)
	})

	t.Run("does not chain when one new number is another old one", func(t *testing.T) {
		chain := []AdrRenumbering{
			{From: "0001-a.md", To: "0002-a.md"},
			{From: "0002-b.md", To: "0003-b.md"},
		}
		check(t, "ADR 0001 then ADR 0002, [a](adr/0001-a.md)", chain, "ADR 0002 then ADR 0003, [a](adr/0002-a.md)")
	})

	t.Run("leaves a path or link to a different record with the same number", func(t *testing.T) {
		text := "[other](0007-queue.md) and adr/0007-queue.md"
		check(t, text, mapping, text)
	})

	t.Run("accepts bare numbers as the map, and an empty map changes nothing", func(t *testing.T) {
		check(t, "ADR 0007 and adr/0007-x.md", []AdrRenumbering{{From: "0007", To: "0009"}}, "ADR 0009 and adr/0009-x.md")
		check(t, "ADR 0007", []AdrRenumbering{}, "ADR 0007")
	})
}

// readFileSync(..., 'utf8') decodes a record as Buffer.toString does: one
// U+FFFD per invalid sequence, so the index never carries raw invalid bytes.
func TestRefreshAdrIndexDecodesInvalidUTF8LikeNode(t *testing.T) {
	dir := newProject(t)
	writeAdr(t, dir, "0001-latin1.md", "# 0001. Caf\xe9\xe9 choice\n\n- **Status:** accepted\n- **Task:** T\xe2\x82!\n")

	entries, err := RefreshAdrIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Title != "Caf\uFFFD\uFFFD choice" {
		t.Fatalf("entries = %#v", entries)
	}
	index := readIndex(t, dir)
	for _, want := range []string{"Caf\uFFFD\uFFFD choice", "T\uFFFD!"} {
		if !strings.Contains(index, want) {
			t.Errorf("index does not contain %q:\n%s", want, index)
		}
	}
}
