package runner

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
)

// The fake provider CLIs of tests/provider-unavailable.test.ts (fakeProvider).
// The TypeScript writes a Node script and a shim on PATH; the port copies (or
// hard-links) this test binary as `claude` / `codex` into a temp dir put first
// on PATH, and TestMain turns the re-executed binary into the fake when
// fakeCLIEnv is set. What the fake prints comes from the environment too, so
// a test scripts it with t.Setenv before running the Runner.

const (
	// fakeCLIEnv, when set, makes the test binary act as a provider CLI.
	fakeCLIEnv = "KALFA_RUNNER_FAKE_CLI"
	// What the fake writes to stdout and stderr, verbatim, and its exit code.
	fakeStdoutEnv = "KALFA_RUNNER_FAKE_STDOUT"
	fakeStderrEnv = "KALFA_RUNNER_FAKE_STDERR"
	fakeExitEnv   = "KALFA_RUNNER_FAKE_EXIT"
)

// testBinary is os.Args[0] made absolute, so a fake started in another
// working directory still finds it.
var testBinary string

func TestMain(m *testing.M) {
	abs, err := filepath.Abs(os.Args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	testBinary = abs
	// Dispatched before m.Run, so a fake CLI's flags never reach the testing
	// flag parser.
	if os.Getenv(fakeCLIEnv) == "" {
		os.Exit(m.Run())
	}
	os.Exit(runFakeCLI())
}

// runFakeCLI is the body of the TypeScript fake: read stdin to its end, then
// write the scripted output.
func runFakeCLI() int {
	_, _ = io.Copy(io.Discard, os.Stdin)
	_, _ = os.Stdout.WriteString(os.Getenv(fakeStdoutEnv))
	_, _ = os.Stderr.WriteString(os.Getenv(fakeStderrEnv))
	code, err := strconv.Atoi(os.Getenv(fakeExitEnv))
	if err != nil {
		return 0
	}
	return code
}

// fakeProvider is fakeProvider of tests/provider-unavailable.test.ts: a fake
// `provider` CLI first on PATH that prints stdout and stderr and exits with
// code. stdout is printed as given; a console.log in the TypeScript is a
// trailing "\n" here.
func fakeProvider(t *testing.T, provider, stdout, stderr string, code int) {
	t.Helper()
	dir := t.TempDir()
	name := provider
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	installBinary(t, filepath.Join(dir, name))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(fakeCLIEnv, "1")
	t.Setenv(fakeStdoutEnv, stdout)
	t.Setenv(fakeStderrEnv, stderr)
	t.Setenv(fakeExitEnv, strconv.Itoa(code))
}

// installBinary puts the test binary at path: a hard link where the volume
// allows one, a copy otherwise.
func installBinary(t *testing.T, path string) {
	t.Helper()
	// Windows refuses to delete a hard link to an image that is running (the
	// test binary itself), so t.TempDir cleanup fails there with "Access is
	// denied"; a copy is a file of its own.
	if runtime.GOOS != "windows" {
		if err := os.Link(testBinary, path); err == nil {
			return
		}
	}
	src, err := os.Open(testBinary)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		t.Fatal(err)
	}
	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}
}
