// Command gofmtcheck fails when any Go source under cmd/ or internal/ is not
// gofmt-formatted. It replaces scripts/gofmt-check.mjs (ADR 0307), so the
// check needs no Node:
//
//	go run ./internal/tools/gofmtcheck
//
// It runs `gofmt -l` on the cmd and internal directories of the current
// directory that exist, and exits 1 when gofmt lists a file or fails.
package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func main() {
	os.Exit(run(".", os.Stderr))
}

// run checks the Go trees under root and returns the exit code.
func run(root string, stderr io.Writer) int {
	var dirs []string
	for _, d := range []string{"cmd", "internal"} {
		if info, err := os.Stat(filepath.Join(root, d)); err == nil && info.IsDir() {
			dirs = append(dirs, d)
		}
	}
	if len(dirs) == 0 {
		return 0
	}
	gofmt, err := findGofmt()
	if err != nil {
		fmt.Fprintf(stderr, "gofmtcheck: %v\n", err)
		return 1
	}
	var out, errOut bytes.Buffer
	cmd := exec.Command(gofmt, append([]string{"-l"}, dirs...)...)
	cmd.Dir = root
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	if err := cmd.Run(); err != nil {
		fmt.Fprintf(stderr, "gofmtcheck: gofmt -l failed: %v\n%s", err, errOut.String())
		return 1
	}
	if listed := strings.TrimSpace(out.String()); listed != "" {
		fmt.Fprintf(stderr, "not gofmt-formatted (run gofmt -w on them):\n%s\n", listed)
		return 1
	}
	return 0
}

// findGofmt prefers the gofmt of the toolchain running this program, then
// the one on PATH.
func findGofmt() (string, error) {
	name := "gofmt"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if goroot := runtime.GOROOT(); goroot != "" {
		candidate := filepath.Join(goroot, "bin", name)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	path, err := exec.LookPath("gofmt")
	if err != nil {
		return "", fmt.Errorf("gofmt not found in GOROOT/bin or on PATH: %w", err)
	}
	return path, nil
}
