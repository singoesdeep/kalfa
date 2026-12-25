package git

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestFileAtCommit(t *testing.T) {
	repo := newRepo(t)
	// What a text path would alter: NUL, invalid UTF-8, CRLF, outer white space.
	data := []byte("\r\n \x00\xff\xfe\r\nend \n\n")
	write := func(name string, data []byte) {
		t.Helper()
		path := filepath.Join(repo, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("out/ü [a].bin", data)
	write("-dash", data)
	link := gitIn(t, repo, "hash-object", "-w", "--", "-dash")
	gitIn(t, repo, "add", "--all")
	gitIn(t, repo, "update-index", "--add", "--cacheinfo", "120000,"+link+",link")
	gitIn(t, repo, "commit", "-q", "-m", "files")
	sha := gitIn(t, repo, "rev-parse", "HEAD")
	write("out/ü [a].bin", []byte("later"))

	for _, cwd := range []string{repo, filepath.Join(repo, "out")} {
		for _, name := range []string{"out/ü [a].bin", "-dash"} {
			got, err := FileAtCommit(cwd, sha, name, int64(len(data)))
			if err != nil || !bytes.Equal(got, data) {
				t.Errorf("%s from %s = %q, %v", name, cwd, got, err)
			}
		}
	}
	for _, name := range []string{"out", "out/", "out/*", "missing", "../out", "", "link", ":(glob)out/*"} {
		if got, err := FileAtCommit(repo, sha, name, 1000); err == nil {
			t.Errorf("%q gave %q", name, got)
		}
	}
	if _, err := FileAtCommit(repo, sha, "missing", 1000); !errors.Is(err, ErrNoFile) {
		t.Errorf("missing file: %v", err)
	}
	var tooLarge *FileTooLargeError
	if _, err := FileAtCommit(repo, sha, "-dash", int64(len(data))-1); !errors.As(err, &tooLarge) || tooLarge.Size != int64(len(data)) {
		t.Errorf("over the limit: %v", err)
	}
	if _, err := FileAtCommit(repo, "HEAD", "-dash", 1000); err == nil {
		t.Error("took a name for a sha")
	}
	var gitErr *GitError
	if _, err := FileAtCommit(repo, "0123456789012345678901234567890123456789", "-dash", 1000); !errors.As(err, &gitErr) {
		t.Errorf("unknown commit: %v", err)
	}
}
