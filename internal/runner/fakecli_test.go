package runner

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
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
	// A gate command of the parallel tests (parallel_test.go).
	if len(os.Args) > 1 && os.Args[1] == helperArg {
		os.Exit(runHelper(os.Args[2:]))
	}
	// Dispatched before m.Run, so a fake CLI's flags never reach the testing
	// flag parser.
	if os.Getenv(fakeCLIEnv) == "" {
		code := m.Run()
		removeRepoTemplates()
		removeFakeBins()
		os.Exit(code)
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
	dir := fakeBinDir(t, provider)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(fakeCLIEnv, "1")
	t.Setenv(fakeStdoutEnv, stdout)
	t.Setenv(fakeStderrEnv, stderr)
	t.Setenv(fakeExitEnv, strconv.Itoa(code))
}

// fakeBin is the directory holding one provider's fake CLI.
type fakeBin struct {
	once sync.Once
	dir  string
	err  error
}

var (
	fakeBinsMu sync.Mutex
	fakeBins   = map[string]*fakeBin{}
)

// fakeBinDir is a directory holding the test binary as provider's CLI,
// installed once per test binary and shared by every test that scripts that
// provider (ADR 0299). The installed file is the same for all of them: what
// the fake prints comes from the environment fakeProvider sets, so one copy
// of the test binary per provider replaces one per test.
func fakeBinDir(t *testing.T, provider string) string {
	t.Helper()
	fakeBinsMu.Lock()
	bin, ok := fakeBins[provider]
	if !ok {
		bin = &fakeBin{}
		fakeBins[provider] = bin
	}
	fakeBinsMu.Unlock()
	bin.once.Do(func() {
		dir, err := os.MkdirTemp("", "kalfa-runner-fake-"+provider+"-")
		if err != nil {
			bin.err = err
			return
		}
		bin.dir = dir
		name := provider
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		bin.err = installBinary(filepath.Join(dir, name))
	})
	if bin.err != nil {
		t.Fatal(bin.err)
	}
	return bin.dir
}

// removeFakeBins deletes the fake CLI directories this binary installed.
func removeFakeBins() {
	fakeBinsMu.Lock()
	defer fakeBinsMu.Unlock()
	for _, bin := range fakeBins {
		if bin.dir != "" {
			_ = os.RemoveAll(bin.dir)
		}
	}
}

// installBinary puts the test binary at path: a hard link where the volume
// allows one, a copy otherwise.
func installBinary(path string) error {
	// Windows refuses to delete a hard link to an image that is running (the
	// test binary itself), so removing the directory fails there with
	// "Access is denied"; a copy is a file of its own.
	if runtime.GOOS != "windows" {
		if err := os.Link(testBinary, path); err == nil {
			return nil
		}
	}
	src, err := os.Open(testBinary)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		return err
	}
	return dst.Close()
}
