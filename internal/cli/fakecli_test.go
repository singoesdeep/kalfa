package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/process"
)

// The stand-ins of tests/operator-docs.test.ts and
// tests/provider-unavailable.test.ts. The TypeScript writes Node scripts and
// shims on PATH; the port installs this test binary under the name the CLI
// runs — `claude` for the provider, `notify-hook` for the notify command —
// and TestMain turns a re-executed binary into that stand-in, chosen by the
// name it was started as. What the fake claude does comes from the
// environment, set with t.Setenv (ADR 0260).

const (
	// What the fake claude writes to stdout, verbatim, and its exit code.
	fakeClaudeStdoutEnv = "KALFA_CLI_FAKE_CLAUDE_STDOUT"
	fakeClaudeExitEnv   = "KALFA_CLI_FAKE_CLAUDE_EXIT"
	// A file, relative to the fake's working directory, the fake claude
	// writes fakeClaudeTextEnv to; appended to when fakeClaudeAppendEnv is set.
	fakeClaudeFileEnv   = "KALFA_CLI_FAKE_CLAUDE_FILE"
	fakeClaudeTextEnv   = "KALFA_CLI_FAKE_CLAUDE_TEXT"
	fakeClaudeAppendEnv = "KALFA_CLI_FAKE_CLAUDE_APPEND"
)

// testBinary is os.Args[0] made absolute, so a stand-in started in another
// working directory still finds it.
var testBinary string

func TestMain(m *testing.M) {
	// The runs these tests start, in this process or in a kalfa binary that
	// inherits this environment, take no machine-wide gate slot: they would
	// wait on each other and on every real Kalfa run of this user (ADR 0331).
	_ = os.Setenv(process.InGateSlotEnv, "test")
	abs, err := filepath.Abs(os.Args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	testBinary = abs
	// Dispatched before m.Run, so a stand-in's arguments never reach the
	// testing flag parser.
	switch strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") {
	case "claude":
		os.Exit(runFakeClaude())
	case "notify-hook":
		os.Exit(runNotifyHook())
	case "notify-block":
		os.Exit(runNotifyBlock())
	case "notify-dirty":
		os.Exit(runNotifyDirty())
	case "snap-browser":
		os.Exit(runSnapBrowser())
	}
	code := m.Run()
	removeTestTemplates()
	os.Exit(code)
}

// runFakeClaude reads stdin to its end, does the scripted file write, then
// prints the scripted output.
func runFakeClaude() int {
	_, _ = io.Copy(io.Discard, os.Stdin)
	if name := os.Getenv(fakeClaudeFileEnv); name != "" {
		flags := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
		if os.Getenv(fakeClaudeAppendEnv) != "" {
			flags = os.O_CREATE | os.O_WRONLY | os.O_APPEND
		}
		f, err := os.OpenFile(name, flags, 0o644)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		_, _ = f.WriteString(os.Getenv(fakeClaudeTextEnv))
		_ = f.Close()
	}
	_, _ = os.Stdout.WriteString(os.Getenv(fakeClaudeStdoutEnv))
	code, err := strconv.Atoi(os.Getenv(fakeClaudeExitEnv))
	if err != nil {
		return 0
	}
	return code
}

// runNotifyHook is the TypeScript's notify.cjs: stdin copied to the file
// named by its one argument.
func runNotifyHook() int {
	if len(os.Args) < 2 {
		return 2
	}
	data, err := io.ReadAll(os.Stdin)
	if err != nil {
		return 1
	}
	if err := os.WriteFile(os.Args[1], data, 0o644); err != nil {
		return 1
	}
	return 0
}

// runNotifyBlock is the hook.cjs of tests/auto-cli.test.ts: on auto_end it
// waits until the file named by its one argument exists.
func runNotifyBlock() int {
	_, _ = io.Copy(io.Discard, os.Stdin)
	if os.Getenv("KALFA_EVENT") != "auto_end" || len(os.Args) < 2 {
		return 0
	}
	for {
		if _, err := os.Stat(os.Args[1]); err == nil {
			return 0
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// runNotifyDirty is the dirty.cjs of tests/auto-cli.test.ts: on auto_end it
// leaves an uncommitted file in the run's worktree.
func runNotifyDirty() int {
	_, _ = io.Copy(io.Discard, os.Stdin)
	if os.Getenv("KALFA_EVENT") != "auto_end" {
		return 0
	}
	if err := os.WriteFile(filepath.Join(os.Getenv("KALFA_WORKTREE"), "uncommitted.txt"), []byte("only here"), 0o644); err != nil {
		return 1
	}
	return 0
}

// fakeClaudeScript is what one fake claude does.
type fakeClaudeScript struct {
	stdout string
	exit   int
	file   string
	text   string
	append bool
}

// fakeClaude puts a fake `claude` first on PATH that follows script. It
// uses t.Setenv, so the tests that call it stay sequential.
func fakeClaude(t *testing.T, script fakeClaudeScript) {
	t.Helper()
	dir := t.TempDir()
	installBinary(t, filepath.Join(dir, exeName("claude")))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(fakeClaudeStdoutEnv, script.stdout)
	t.Setenv(fakeClaudeExitEnv, strconv.Itoa(script.exit))
	t.Setenv(fakeClaudeFileEnv, script.file)
	t.Setenv(fakeClaudeTextEnv, script.text)
	appendFlag := ""
	if script.append {
		appendFlag = "1"
	}
	t.Setenv(fakeClaudeAppendEnv, appendFlag)
}

// notifyHook installs the notify stand-in and returns the notify.command
// that runs it and the file the payload lands in.
func notifyHook(t *testing.T) (command, payload string) {
	t.Helper()
	dir := t.TempDir()
	hook := filepath.Join(dir, exeName("notify-hook"))
	installBinary(t, hook)
	payload = filepath.Join(dir, "notify.json")
	return `"` + hook + `" "` + payload + `"`, payload
}

func exeName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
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
