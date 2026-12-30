package git

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestChangedPathsAndIgnoredFiles(t *testing.T) {
	dir := newRepo(t)
	git := func(args ...string) { t.Helper(); gitIn(t, dir, args...) }
	write := func(name, content string) {
		t.Helper()
		file := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(what string, got []string, err error, want ...string) {
		t.Helper()
		slices.Sort(got)
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("%s: got %q (%v), want %q", what, got, err, want)
		}
	}
	for _, name := range []string{"moved.txt", "back.txt", "edited.txt", "gone.txt", "same.txt"} {
		write(name, name+" with enough text to be found as a rename\n")
	}
	write(".gitignore", "*.log\n")
	git("add", ".")
	git("-c", "commit.gpgsign=false", "commit", "-q", "-m", "seed")

	git("mv", "moved.txt", "new name.txt")
	git("rm", "-q", "--cached", "back.txt")
	git("rm", "-q", "gone.txt")
	write("edited.txt", "other\n")
	write("ä/untracked.txt", "x\n")
	write("ä/x.log", "x\n")
	want := []string{"edited.txt", "gone.txt", "moved.txt", "new name.txt", "ä/untracked.txt"}
	got, err := ChangedPaths(dir, "HEAD")
	expect("since HEAD", got, err, want...)

	tree, err := TreeHash(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, err = ChangedPaths(dir, tree)
	expect("since the tree as it is", got, err)
	write("same.txt", "changed\n")
	got, err = ChangedPaths(dir, tree)
	expect("since that tree", got, err, "same.txt")

	got, err = IgnoredFiles(dir, "ä")
	expect("ignored", got, err, "ä/x.log")
	got, err = IgnoredFiles(dir, "same.txt")
	expect("ignored elsewhere", got, err)
}
