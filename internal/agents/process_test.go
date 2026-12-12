package agents

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// tests/provider.test.ts: 'runProcess: a lingering grandchild must not hold
// the run'. The leaky child is the test binary in helper mode; it hands its
// stdio to a grandchild that sleeps 30s.
func TestRunProcessLingeringGrandchild(t *testing.T) {
	t.Run("settles when the child exits, without waiting for pipes it no longer owns", func(t *testing.T) {
		dir := tempDir(t, "kalfa-proc-")
		t.Setenv(helperEnv, "leaky-exit")
		started := time.Now()
		result, err := RunProcess(context.Background(), testBinary, nil, "", RunOptions{Cwd: dir, Timeout: 60 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { killGrandchild(result.Stderr) })

		// The grandchild holds the pipes for 30s. Settling on the pipes alone
		// would have waited out all of it.
		if elapsed := time.Since(started); elapsed >= 15*time.Second {
			t.Errorf("took %v", elapsed)
		}
		if result.TimedOut {
			t.Error("timedOut = true")
		}
		if !strings.Contains(result.Stdout, "parent done") {
			t.Errorf("stdout = %q", result.Stdout)
		}
	})

	t.Run("still honours the timeout when the child itself will not exit", func(t *testing.T) {
		dir := tempDir(t, "kalfa-proc-")
		t.Setenv(helperEnv, "leaky-hang")
		started := time.Now()
		result, err := RunProcess(context.Background(), testBinary, nil, "", RunOptions{Cwd: dir, Timeout: 1500 * time.Millisecond})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { killGrandchild(result.Stderr) })

		if !result.TimedOut {
			t.Error("timedOut = false")
		}
		if elapsed := time.Since(started); elapsed >= 15*time.Second {
			t.Errorf("took %v", elapsed)
		}
	})
}

// tests/provider.test.ts: 'runProcess: a multi-byte character split across
// chunks'.
func TestRunProcessSplitMultiByte(t *testing.T) {
	t.Run("arrives intact on stdout, stderr and onLine", func(t *testing.T) {
		dir := tempDir(t, "kalfa-utf8-")
		t.Setenv(helperEnv, "split")
		var mu sync.Mutex
		var lines []string
		result, err := RunProcess(context.Background(), testBinary, nil, "", RunOptions{
			Cwd:     dir,
			Timeout: 30 * time.Second,
			OnLine: func(line string) {
				mu.Lock()
				defer mu.Unlock()
				lines = append(lines, line)
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if result.Stdout != "a€z\n" {
			t.Errorf("stdout = %q", result.Stdout)
		}
		if result.Stderr != "bşy" {
			t.Errorf("stderr = %q", result.Stderr)
		}
		if !reflect.DeepEqual(lines, []string{"a€z"}) {
			t.Errorf("lines = %q", lines)
		}
		if strings.Contains(result.Stdout+result.Stderr, "\uFFFD") {
			t.Error("output holds U+FFFD")
		}
	})
}

// claudeArgsSent is `sent` from tests/claude-args.test.ts.
var claudeArgsSent = []string{
	"--json-schema",
	reviewOutputSchema,
	"--allowed-tools",
	"Read",
	"Bash(git diff:*)",
	"--settings",
	`C:\Users\John Smith\settings.json`,
	"--after",
}

// argvOf parses the argv helper's JSON output.
func argvOf(t *testing.T, stdout string) []string {
	t.Helper()
	var got []string
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("stdout %q: %v", stdout, err)
	}
	return got
}

// tests/claude-args.test.ts: 'quoteForCmd: round trip through cmd.exe'. The
// TypeScript describe runs on Windows only; the native-program case also
// runs elsewhere, where the arguments are passed without a shell.
func TestQuoteForCmdRoundTrip(t *testing.T) {
	t.Run("arrives intact at a native program", func(t *testing.T) {
		dir := tempDir(t, "kalfa-argv-")
		t.Setenv(helperEnv, "argv")
		res, err := RunProcess(context.Background(), testBinary, claudeArgsSent, "", RunOptions{Cwd: dir, Timeout: 20 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		if got := argvOf(t, res.Stdout); !reflect.DeepEqual(got, claudeArgsSent) {
			t.Errorf("argv = %q", got)
		}
	})

	t.Run("arrives intact through a .cmd shim", func(t *testing.T) {
		if runtime.GOOS != "windows" {
			t.Skip("a .cmd shim is a Windows concept; the TypeScript runs this on win32 only")
		}
		dir := tempDir(t, "kalfa-argv-")
		t.Setenv(helperEnv, "argv")
		shim := filepath.Join(dir, "shim.cmd")
		if err := os.WriteFile(shim, []byte(`@"`+testBinary+`" %*`+"\r\n"), 0o666); err != nil {
			t.Fatal(err)
		}
		res, err := RunProcess(context.Background(), shim, claudeArgsSent, "", RunOptions{Cwd: dir, Timeout: 20 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		if got := argvOf(t, res.Stdout); !reflect.DeepEqual(got, claudeArgsSent) {
			t.Errorf("argv = %q", got)
		}
	})

	t.Run("refuses a multi-line argument instead of silently truncating the line", func(t *testing.T) {
		if runtime.GOOS != "windows" {
			t.Skip("only cmd.exe truncates at a line break; on POSIX there is no shell and nothing is refused")
		}
		dir := tempDir(t, "kalfa-argv-")
		t.Setenv(helperEnv, "argv")
		_, err := RunProcess(context.Background(), testBinary, []string{"one\ntwo", "--after"}, "", RunOptions{Cwd: dir, Timeout: 20 * time.Second})
		if err == nil || !strings.Contains(err.Error(), "multi-line") {
			t.Fatalf("err = %v", err)
		}
		if err.Error() != "refusing to pass a multi-line argument through cmd.exe — use a file" {
			t.Errorf("err = %q", err.Error())
		}
	})
}

// Go-only: what RunProcess reports beyond the output.
func TestRunProcessReport(t *testing.T) {
	t.Run("reports the command line, the pid, the exit code and the last output time", func(t *testing.T) {
		dir := tempDir(t, "kalfa-proc-")
		t.Setenv(helperEnv, "argv")
		var spawned SpawnInfo
		var chunks []string
		res, err := RunProcess(context.Background(), testBinary, []string{"a b"}, "", RunOptions{
			Cwd:      dir,
			Timeout:  20 * time.Second,
			OnSpawn:  func(info SpawnInfo) { spawned = info },
			OnOutput: func(stream, chunk string) { chunks = append(chunks, stream+":"+chunk) },
		})
		if err != nil {
			t.Fatal(err)
		}
		want := QuoteForCmd(testBinary) + ` "a b"`
		if res.CommandLine != want || spawned.CommandLine != want {
			t.Errorf("command line = %q / %q, want %q", res.CommandLine, spawned.CommandLine, want)
		}
		if res.Pid == 0 || spawned.Pid != res.Pid {
			t.Errorf("pid = %d / %d", res.Pid, spawned.Pid)
		}
		if res.Code == nil || *res.Code != 0 {
			t.Errorf("code = %v", res.Code)
		}
		if res.LastOutputAt == "" {
			t.Error("lastOutputAt is empty")
		}
		if strings.Join(chunks, "") != `stdout:["a b"]` {
			t.Errorf("chunks = %q", chunks)
		}
	})

	t.Run("kills the process when the context is cancelled", func(t *testing.T) {
		dir := tempDir(t, "kalfa-proc-")
		t.Setenv(helperEnv, "sleep")
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(500*time.Millisecond, cancel)
		started := time.Now()
		res, err := RunProcess(ctx, testBinary, nil, "", RunOptions{Cwd: dir, Timeout: 60 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(started); elapsed >= 15*time.Second {
			t.Errorf("took %v", elapsed)
		}
		if res.TimedOut {
			t.Error("timedOut = true")
		}
	})

	t.Run("returns the start error", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("on Windows the shell starts and reports a missing program on stderr")
		}
		dir := tempDir(t, "kalfa-proc-")
		_, err := RunProcess(context.Background(), filepath.Join(dir, "no-such-program"), nil, "", RunOptions{Cwd: dir, Timeout: 20 * time.Second})
		if err == nil || !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("err = %v", err)
		}
	})
}

// Go-only: the incremental decoder holds back a split character and
// replaces an invalid byte once.
func TestProcWriterDecodes(t *testing.T) {
	run := &procRun{opts: &RunOptions{}}
	w := &procWriter{run: run, stream: "stdout"}
	euro := []byte("€")
	_, _ = w.Write(euro[:2])
	_, _ = w.Write(append(euro[2:], 0xFF, 'x', 0xE2))
	w.flush()
	if got := run.stdout.String(); got != "€\uFFFDx\uFFFD" {
		t.Errorf("decoded %q", got)
	}
}

// docs/HANDOFF.md H3c 'Processes outlive their attempt' (ADR 0311). The CLI
// starts a grandchild and exits 0; once RunProcess returns, the grandchild
// is gone with the rest of the CLI's job object or process group.
func TestRunProcessEndsWhatTheCLILeftRunning(t *testing.T) {
	dir := tempDir(t, "kalfa-proc-")
	t.Setenv(helperEnv, "leaky-exit")
	result, err := RunProcess(context.Background(), testBinary, nil, "", RunOptions{Cwd: dir, Timeout: 60 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { killGrandchild(result.Stderr) })
	if result.Code == nil || *result.Code != 0 {
		t.Fatalf("code = %v, want 0\nstderr: %s", result.Code, result.Stderr)
	}
	m := grandchildLine.FindStringSubmatch(result.Stderr)
	if m == nil {
		t.Fatalf("no grandchild pid in stderr %q", result.Stderr)
	}
	pid, err := strconv.Atoi(m[1])
	if err != nil {
		t.Fatal(err)
	}
	if !gone(pid, 10*time.Second) {
		t.Errorf("grandchild %d outlived the run", pid)
	}
}

// HANDOFF H3c: RunOptions.Env reaches the agent's process on top of
// Kalfa's own environment, and nil leaves it as it was (ADR 0312).
func TestRunProcessEnv(t *testing.T) {
	t.Parallel()
	dir := tempDir(t, "kalfa-proc-")
	res, err := RunProcess(context.Background(), testBinary, nil, "", RunOptions{
		Cwd: dir, Timeout: 20 * time.Second,
		Env: []string{helperEnv + "=laneenv", "KALFA_LANES=3", "GOMAXPROCS=4"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := "KALFA_LANES=3 GOMAXPROCS=4"; res.Stdout != want {
		t.Fatalf("stdout = %q, want %q", res.Stdout, want)
	}
}
