package git

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// Port of tests/git-status.test.ts. The restoreTree and uncommittedWarning
// describe blocks drive src/runner/lanes.ts and src/runner/workspace.ts:
// they are runner code and are ported with the runner (G3), not here.

const odd = "türkçe dosya.txt"

// newStatusRepo is the beforeEach of tests/git-status.test.ts.
func newStatusRepo(t *testing.T) string {
	t.Helper()
	dir := newRepo(t)
	// Git's default, set so a user's global `core.quotePath false` cannot
	// hide the octal-escaped C strings that porcelain output without -z
	// carries.
	gitIn(t, dir, "config", "core.quotePath", "true")
	writeFile(t, filepath.Join(dir, "docs", "SPEC.md"), "# spec\n")
	writeFile(t, filepath.Join(dir, "src.txt"), "original\n")
	writeFile(t, filepath.Join(dir, "zz.txt"), "original\n")
	writeFile(t, filepath.Join(dir, odd), "original\n")
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-q", "-m", "initial")
	return dir
}

func TestStatusEntries(t *testing.T) {
	t.Parallel()
	t.Run("keeps the leading status column of the first line", func(t *testing.T) {
		t.Parallel()
		dir := newStatusRepo(t)
		writeFile(t, filepath.Join(dir, "src.txt"), "changed\n")

		if got := must(StatusEntries(dir, nil)); !reflect.DeepEqual(got, []StatusEntry{{Code: " M", Path: "src.txt"}}) {
			t.Fatalf("StatusEntries = %#v", got)
		}
		if got := must(StatusLines(dir)); !equalStrings(got, []string{" M src.txt"}) {
			t.Fatalf("StatusLines = %q", got)
		}
		if must(IsClean(dir)) {
			t.Fatal("IsClean = true, want false")
		}
	})

	t.Run("is empty for a clean tree", func(t *testing.T) {
		t.Parallel()
		dir := newStatusRepo(t)
		if got := must(StatusEntries(dir, nil)); len(got) != 0 {
			t.Fatalf("StatusEntries = %#v, want empty", got)
		}
		if !must(IsClean(dir)) {
			t.Fatal("IsClean = false, want true")
		}
	})
}

func TestStatusEntriesNoOptionalLocks(t *testing.T) {
	t.Parallel()
	dir := newStatusRepo(t)
	writeFile(t, filepath.Join(dir, "src.txt"), "changed\n")
	f := false
	if got := must(StatusEntries(dir, &f)); !reflect.DeepEqual(got, []StatusEntry{{Code: " M", Path: "src.txt"}}) {
		t.Fatalf("StatusEntries = %#v", got)
	}
}

func TestPendingFiles(t *testing.T) {
	t.Parallel()
	t.Run("reports the full path of an unstaged modification that sorts first", func(t *testing.T) {
		t.Parallel()
		dir := newStatusRepo(t)
		writeFile(t, filepath.Join(dir, "src.txt"), "changed\n")
		writeFile(t, filepath.Join(dir, "zz.txt"), "changed\n")

		if got := must(PendingFiles(dir)); !equalStrings(got, []string{"src.txt", "zz.txt"}) {
			t.Fatalf("PendingFiles = %q", got)
		}
	})

	t.Run("returns a path with a space and non-ASCII characters as it is on disk", func(t *testing.T) {
		t.Parallel()
		dir := newStatusRepo(t)
		writeFile(t, filepath.Join(dir, odd), "changed\n")

		files := must(PendingFiles(dir))
		if !equalStrings(files, []string{odd}) {
			t.Fatalf("PendingFiles = %q", files)
		}
		if _, err := os.Stat(filepath.Join(dir, files[0])); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("reports the new path of a rename", func(t *testing.T) {
		t.Parallel()
		dir := newStatusRepo(t)
		gitIn(t, dir, "mv", "zz.txt", "renamed.txt")

		if got := must(PendingFiles(dir)); !equalStrings(got, []string{"renamed.txt"}) {
			t.Fatalf("PendingFiles = %q", got)
		}
		want := []StatusEntry{{Code: "R ", Path: "renamed.txt", OrigPath: "zz.txt"}}
		if got := must(StatusEntries(dir, nil)); !reflect.DeepEqual(got, want) {
			t.Fatalf("StatusEntries = %#v", got)
		}
	})

	// Review finding 20261203-124337:R2:3: the plain rename above passed with
	// the old line-slicing parser too; a quoted destination does not.
	t.Run("reports the new path of a rename whose destination has a space and non-ASCII characters", func(t *testing.T) {
		t.Parallel()
		dir := newStatusRepo(t)
		gitIn(t, dir, "mv", "zz.txt", "renamed "+odd)

		files := must(PendingFiles(dir))
		if !equalStrings(files, []string{"renamed " + odd}) {
			t.Fatalf("PendingFiles = %q", files)
		}
		if _, err := os.Stat(filepath.Join(dir, files[0])); err != nil {
			t.Fatal(err)
		}
		want := []StatusEntry{{Code: "R ", Path: "renamed " + odd, OrigPath: "zz.txt"}}
		if got := must(StatusEntries(dir, nil)); !reflect.DeepEqual(got, want) {
			t.Fatalf("StatusEntries = %#v", got)
		}
	})
}

func TestFormatStatusLine(t *testing.T) {
	t.Parallel()
	t.Run("prints ordinary paths, spaces and non-ASCII included, as they are", func(t *testing.T) {
		t.Parallel()
		if got := FormatStatusLine(StatusEntry{Code: "??", Path: odd}); got != "?? "+odd {
			t.Fatalf("got %q", got)
		}
		if got := FormatStatusLine(StatusEntry{Code: "R ", Path: "b.txt", OrigPath: "a.txt"}); got != "R  a.txt -> b.txt" {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("quotes a path with a line break, so one entry never reads as two lines", func(t *testing.T) {
		t.Parallel()
		one := []string{FormatStatusLine(StatusEntry{Code: "??", Path: "one\n?? two"})}
		two := []string{FormatStatusLine(StatusEntry{Code: "??", Path: "one"}), FormatStatusLine(StatusEntry{Code: "??", Path: "two"})}
		if !equalStrings(one, []string{`?? "one\n?? two"`}) {
			t.Fatalf("one = %q", one)
		}
		if one[0] == two[0]+"\n"+two[1] {
			t.Fatal("one entry reads as two lines")
		}
	})

	t.Run("quotes a path holding the rename separator, so the boundary stays unambiguous", func(t *testing.T) {
		t.Parallel()
		a := FormatStatusLine(StatusEntry{Code: "R ", Path: "c", OrigPath: "a -> b"})
		b := FormatStatusLine(StatusEntry{Code: "R ", Path: "b -> c", OrigPath: "a"})
		if a != `R  "a -> b" -> c` {
			t.Fatalf("a = %q", a)
		}
		if b != `R  a -> "b -> c"` {
			t.Fatalf("b = %q", b)
		}
	})

	t.Run("quotes a path that could make the rename separator straddle the boundary", func(t *testing.T) {
		t.Parallel()
		a := FormatStatusLine(StatusEntry{Code: "R ", Path: " b", OrigPath: "a ->"})
		b := FormatStatusLine(StatusEntry{Code: "R ", Path: "->  b", OrigPath: "a"})
		if a == b {
			t.Fatal("a == b")
		}
		if a != `R  "a ->" ->  b` {
			t.Fatalf("a = %q", a)
		}
		if b != `R  a -> "->  b"` {
			t.Fatalf("b = %q", b)
		}
	})

	t.Run("escapes quotes, backslashes and other control bytes the way git does", func(t *testing.T) {
		t.Parallel()
		if got := FormatStatusLine(StatusEntry{Code: "??", Path: "q\"b\\t\x01"}); got != `?? "q\"b\\t\001"` {
			t.Fatalf("got %q", got)
		}
	})
}
