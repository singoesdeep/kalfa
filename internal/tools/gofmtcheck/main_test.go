package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const formatted = "package p\n\nfunc F() int { return 1 }\n"

// unformatted is written at run time: a committed unformatted file would
// fail the check on this repository.
const unformatted = "package p\nfunc   F( ) int {return 1}\n"

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRun(t *testing.T) {
	t.Run("exits 1 and names an unformatted file under internal/", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "cmd", "x", "main.go"), formatted)
		writeFile(t, filepath.Join(root, "internal", "p", "p.go"), unformatted)
		var stderr bytes.Buffer
		if code := run(root, &stderr); code != 1 {
			t.Fatalf("exit %d, want 1 (stderr %q)", code, stderr.String())
		}
		if !strings.Contains(filepath.ToSlash(stderr.String()), "internal/p/p.go") {
			t.Errorf("stderr does not name the file: %q", stderr.String())
		}
	})

	t.Run("exits 1 on an unformatted file under cmd/", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "cmd", "x", "main.go"), unformatted)
		var stderr bytes.Buffer
		if code := run(root, &stderr); code != 1 {
			t.Fatalf("exit %d, want 1 (stderr %q)", code, stderr.String())
		}
	})

	t.Run("ignores Go files outside cmd/ and internal/", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "internal", "p", "p.go"), formatted)
		writeFile(t, filepath.Join(root, "node_modules", "m", "m.go"), unformatted)
		var stderr bytes.Buffer
		if code := run(root, &stderr); code != 0 {
			t.Fatalf("exit %d, want 0 (stderr %q)", code, stderr.String())
		}
	})

	t.Run("exits 1 when gofmt cannot parse a file", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "internal", "p", "p.go"), "package p\nfunc {\n")
		var stderr bytes.Buffer
		if code := run(root, &stderr); code != 1 {
			t.Fatalf("exit %d, want 1 (stderr %q)", code, stderr.String())
		}
	})

	t.Run("exits 0 with no Go trees", func(t *testing.T) {
		var stderr bytes.Buffer
		if code := run(t.TempDir(), &stderr); code != 0 {
			t.Fatalf("exit %d, want 0 (stderr %q)", code, stderr.String())
		}
	})

	t.Run("exits 0 on this repository", func(t *testing.T) {
		var stderr bytes.Buffer
		if code := run(filepath.Join("..", "..", ".."), &stderr); code != 0 {
			t.Fatalf("exit %d, want 0 (stderr %q)", code, stderr.String())
		}
	})
}

// TestCommand builds the program and runs it the way the gate does, from the
// directory it checks, so the exit status of the binary itself is covered.
func TestCommand(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "gofmtcheck")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.Command("go", "build", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	root := t.TempDir()
	writeFile(t, filepath.Join(root, "internal", "p", "p.go"), unformatted)
	cmd := exec.Command(bin)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("unformatted tree: err %v, want exit 1\n%s", err, out)
	}

	writeFile(t, filepath.Join(root, "internal", "p", "p.go"), formatted)
	cmd = exec.Command(bin)
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("formatted tree: %v\n%s", err, out)
	}
}
