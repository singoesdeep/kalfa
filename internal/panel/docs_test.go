package panel

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Both cases of tests/panel-docs-adr-read.test.ts: an ADR candidate that is
// a link out of the allowed root must not be opened at all, not merely
// dropped from the listing after it was read (20261204-171053:P2:6).
//
// The TypeScript spies on readFileSync and openSync; here the panel's
// openFile seam records every path it opens (ADR 0276). Swapping it makes
// these tests non-parallel.

// recordOpens replaces openFile for the rest of the test and returns the
// paths opened through it.
func recordOpens(t *testing.T) func() []string {
	t.Helper()
	var mu sync.Mutex
	opened := []string{}
	original := openFile
	openFile = func(name string) (*os.File, error) {
		mu.Lock()
		opened = append(opened, filepath.Clean(name))
		mu.Unlock()
		return original(name)
	}
	t.Cleanup(func() { openFile = original })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), opened...)
	}
}

func docPaths(body any) []string {
	out := []string{}
	for _, p := range listed(at(body, "docs"), "path") {
		out = append(out, p.(string))
	}
	return out
}

func wantListed(t *testing.T, paths []string, path string, want bool) {
	t.Helper()
	found := false
	for _, p := range paths {
		found = found || p == path
	}
	if found != want {
		t.Fatalf("%s listed = %v, want %v (%v)", path, found, want, paths)
	}
}

func TestPanelDocsAdrRead(t *testing.T) {
	// Not parallel: it replaces openFile.
	t.Run("does not open an ADR-named link that points outside the repository", func(t *testing.T) {
		f := fabricate(t)
		outside := t.TempDir()
		put(t, outside, "secret.md", "# 0009. SECRET\n")
		junction(t, outside, filepath.Join(f.cwd, "docs", "adr", "0009-evil.md"))
		opened := recordOpens(t)

		p := startPanel(t, f.cwd, DataDeps{})
		docs := p.get("/api/docs")
		wantStatus(t, docs, 200, "/api/docs")
		wantListed(t, docPaths(docs.body), "docs/adr/0009-evil.md", false)
		wantListed(t, docPaths(docs.body), "docs/adr/0001-use-a-thing.md", true)
		wantStatus(t, p.get("/api/docs/file?root=repo&path=docs%2Fadr%2F0009-evil.md"), 404, "evil ADR")
		wantStatus(t, p.get("/api/findings"), 200, "/api/findings")

		sawADR := false
		for _, path := range opened() {
			if strings.Contains(path, "0009-evil") {
				t.Fatalf("opened %s", path)
			}
			sawADR = sawADR || strings.Contains(path, "0001-use-a-thing")
		}
		if !sawADR {
			t.Fatal("the seam saw no ADR read; it is not on the path the listing takes")
		}
	})

	t.Run("does not open an ADR file symlink or its external Markdown target", func(t *testing.T) {
		f := fabricate(t)
		outside := t.TempDir()
		target := put(t, outside, "secret.md", "# 0010. SECRET\n\n- **Status:** accepted\n")
		adrPath := "docs/adr/0010-external.md"
		link := filepath.Join(f.cwd, filepath.FromSlash(adrPath))
		symlinkOrSkip(t, target, link)
		info, err := os.Lstat(link)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("%s is not a symbolic link: %v", link, err)
		}
		realTarget, err := realpath(target)
		if err != nil {
			t.Fatal(err)
		}
		opened := recordOpens(t)

		p := startPanel(t, f.cwd, DataDeps{})
		docs := p.get("/api/docs")
		wantStatus(t, docs, 200, "/api/docs")
		wantListed(t, docPaths(docs.body), adrPath, false)
		wantListed(t, docPaths(docs.body), "docs/adr/0001-use-a-thing.md", true)
		wantStatus(t, p.get("/api/docs/file?root=repo&path="+url.QueryEscape(adrPath)), 404, "external ADR")
		wantStatus(t, p.get("/api/findings"), 200, "/api/findings")

		for _, path := range opened() {
			if path == filepath.Clean(link) || path == filepath.Clean(realTarget) || path == filepath.Clean(target) {
				t.Fatalf("opened %s", path)
			}
		}
	})
}
