package e2e

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMain declares the package's real inputs to go test's cache before any
// test runs (ADR 0324). The scenarios build cmd/kalfa at run time with
// go build, so go test's own build hash does not cover the binary's sources:
// without this, an edit to internal/cli replays a cached pass. go test
// records every file a test opens inside the module and keys the cached
// result on each file's size and modification time, so opening them here is
// enough: any edit (or even a touch) makes the next run miss the cache.
func TestMain(m *testing.M) {
	if err := declareInputs(filepath.Join("..", "..")); err != nil {
		fmt.Fprintf(os.Stderr, "internal/e2e: declaring the test's inputs: %v\n", err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

// declareInputs opens and reads every file the kalfa binary is built from
// (go.mod, go.sum, and every non-test file under cmd/ and internal/ outside
// testdata directories, which covers go:embed assets) and every file under
// testdata/parity/e2e, which the scenarios and the fake providers use.
func declareInputs(root string) error {
	inputs, err := buildInputs(root)
	if err != nil {
		return err
	}
	for _, path := range inputs {
		if err := readAll(path); err != nil {
			return err
		}
	}
	return nil
}

// buildInputs lists the files declareInputs reads, under root.
func buildInputs(root string) ([]string, error) {
	inputs := []string{filepath.Join(root, "go.mod"), filepath.Join(root, "go.sum")}
	sourceFile := func(path string, d fs.DirEntry) bool {
		return !strings.HasSuffix(d.Name(), "_test.go")
	}
	for _, dir := range []string{"cmd", "internal"} {
		found, err := walkFiles(filepath.Join(root, dir), true, sourceFile)
		if err != nil {
			return nil, err
		}
		inputs = append(inputs, found...)
	}
	found, err := walkFiles(filepath.Join(root, "testdata", "parity", "e2e"), false,
		func(string, fs.DirEntry) bool { return true })
	if err != nil {
		return nil, err
	}
	return append(inputs, found...), nil
}

// walkFiles lists the regular files under dir that keep accepts, skipping
// testdata directories when skipTestdata is set.
func walkFiles(dir string, skipTestdata bool, keep func(string, fs.DirEntry) bool) ([]string, error) {
	var files []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skipTestdata && d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() && keep(path, d) {
			files = append(files, path)
		}
		return nil
	})
	return files, err
}

func readAll(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(io.Discard, f)
	return err
}

func TestBuildInputsCoverTheBinarysSources(t *testing.T) {
	inputs, err := buildInputs(moduleRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	has := map[string]bool{}
	for _, p := range inputs {
		rel, err := filepath.Rel(moduleRoot(t), p)
		if err != nil {
			t.Fatal(err)
		}
		rel = filepath.ToSlash(rel)
		if strings.HasSuffix(rel, "_test.go") || strings.Contains(rel, "/testdata/") && !strings.HasPrefix(rel, "testdata/parity/e2e/") {
			t.Errorf("input %s is not part of the binary or the scenarios", rel)
		}
		has[rel] = true
	}
	for _, want := range []string{
		"go.mod",
		"cmd/kalfa/main.go",
		"internal/panelui/ui/index.html",
		"testdata/parity/e2e/fake-provider.cjs",
	} {
		if !has[want] {
			t.Errorf("inputs miss %s", want)
		}
	}
}
