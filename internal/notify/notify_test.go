package notify

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/config"
)

// The TypeScript writes each hook as a Node script. The port re-executes
// this test binary as the hook instead (ADR 0217's pattern): TestMain turns
// it into the hook when hookEnv names a mode. The hook inherits the test
// process's environment, so t.Setenv reaches it.

const (
	// hookEnv, when set, makes the test binary act as the hook; its value
	// is the mode.
	hookEnv = "KALFA_NOTIFY_TEST_HOOK"
	// hookOutEnv is the file the "record" mode writes what it received to.
	hookOutEnv = "KALFA_NOTIFY_TEST_OUT"
)

var testBinary string

func TestMain(m *testing.M) {
	abs, err := filepath.Abs(os.Args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	testBinary = abs
	mode := os.Getenv(hookEnv)
	if mode == "" {
		os.Exit(m.Run())
	}
	os.Exit(runHook(mode))
}

// kalfaVars are the variables Notify sets for the hook.
var kalfaVars = []string{
	"KALFA_EVENT", "KALFA_RUN_ID", "KALFA_BRANCH", "KALFA_DONE", "KALFA_BLOCKED",
	"KALFA_SKIPPED", "KALFA_COST_USD", "KALFA_RUN_DIR", "KALFA_WORKTREE",
}

// received is what the "record" hook writes: its stdin and its KALFA_*.
type received struct {
	Stdin string            `json:"stdin"`
	Env   map[string]string `json:"env"`
}

func runHook(mode string) int {
	switch mode {
	case "split":
		// 'ş' is two bytes; the first arrives with 'b', the second 300ms
		// later with 'y'.
		s := []byte("ş")
		_, _ = os.Stderr.Write([]byte{'b', s[0]})
		time.Sleep(300 * time.Millisecond)
		_, _ = os.Stderr.Write([]byte{s[1], 'y'})
		return 3
	case "record":
		stdin, _ := io.ReadAll(os.Stdin)
		r := received{Stdin: string(stdin), Env: map[string]string{}}
		for _, k := range kalfaVars {
			if v, ok := os.LookupEnv(k); ok {
				r.Env[k] = v
			}
		}
		data, _ := json.Marshal(r)
		if err := os.WriteFile(os.Getenv(hookOutEnv), data, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	case "boom":
		_, _ = os.Stderr.WriteString("boom\n")
		return 3
	case "quiet-ok":
		_, _ = os.Stdout.WriteString("ignored\n")
		_, _ = os.Stderr.WriteString("a warning nobody asked for\n")
		return 0
	case "long":
		_, _ = os.Stderr.WriteString("  " + strings.Repeat("x", 450) + "\n")
		return 5
	case "sleep":
		time.Sleep(60 * time.Second)
		return 0
	}
	fmt.Fprintln(os.Stderr, "unknown hook mode "+mode)
	return 2
}

// hookCommand is the shell command that runs the test binary as the hook.
func hookCommand(t *testing.T, mode string) *string {
	t.Helper()
	t.Setenv(hookEnv, mode)
	command := `"` + testBinary + `"`
	return &command
}

// notifyConfig is NotifySchema.parse({command, ...}) with its defaults.
func notifyConfig(command *string, on []string, timeoutMs int) config.Notify {
	if on == nil {
		on = []string{"completed", "blocked", "failed"}
	}
	if timeoutMs == 0 {
		timeoutMs = 30 * 1000
	}
	return config.Notify{Command: command, On: on, TimeoutMs: timeoutMs}
}

func readReceived(t *testing.T, path string) received {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the hook wrote nothing: %v", err)
	}
	var r received
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

const completedBody = `{
  "event": "completed",
  "runId": "r",
  "paths": {
    "tasks": "t",
    "blocked": "b",
    "journal": "j",
    "adrs": "a"
  }
}`

// SPEC R4. The hook's stderr ends up in the warning Kalfa prints. A
// character whose bytes arrive in two chunks must survive the trip intact.
func TestMultiByteCharacterSplitAcrossStderrChunks(t *testing.T) {
	t.Run("arrives intact in the warning", func(t *testing.T) {
		dir := t.TempDir()
		cfg := notifyConfig(hookCommand(t, "split"), nil, 0)
		warning := Notify(cfg, Env{Event: "completed", RunID: "r"}, completedBody, dir)
		if want := "notify command exited 3: bşy"; warning != want {
			t.Fatalf("warning = %q, want %q", warning, want)
		}
	})
}

// docs/QUEUE.md Q2: the queue's end always fires, like a chain's, whatever
// `on` lists.
func TestQueueEnd(t *testing.T) {
	t.Run("fires with KALFA_EVENT=queue_end even when on lists no queue event", func(t *testing.T) {
		dir := t.TempDir()
		out := filepath.Join(dir, "received.json")
		t.Setenv(hookOutEnv, out)
		cfg := notifyConfig(hookCommand(t, "record"), []string{"failed"}, 20_000)
		body := `{
  "event": "queue_end",
  "runId": "q1",
  "queueId": "q1",
  "reason": "no_pending",
  "done": 2,
  "failed": 1,
  "costUsd": 1.5,
  "finalBranch": "kalfa/q",
  "reportPath": ".kalfa/queue/q1/REPORT.md",
  "paths": {
    "tasks": "t",
    "blocked": "b",
    "journal": "j",
    "adrs": "a"
  }
}`
		warning := Notify(cfg, Env{Event: "queue_end", RunID: "q1", CostUsd: 1.5}, body, dir)

		if warning != "" {
			t.Fatalf("warning = %q, want none", warning)
		}
		r := readReceived(t, out)
		if r.Env["KALFA_EVENT"] != "queue_end" {
			t.Fatalf("KALFA_EVENT = %q, want queue_end", r.Env["KALFA_EVENT"])
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(r.Stdin), &payload); err != nil {
			t.Fatalf("stdin is not JSON: %v\n%s", err, r.Stdin)
		}
		want := map[string]any{
			"event": "queue_end", "queueId": "q1", "reason": "no_pending", "done": 2.0, "failed": 1.0, "costUsd": 1.5,
			"finalBranch": "kalfa/q", "reportPath": ".kalfa/queue/q1/REPORT.md",
		}
		for k, v := range want {
			if payload[k] != v {
				t.Errorf("payload[%q] = %#v, want %#v", k, payload[k], v)
			}
		}
		if r.Stdin != body {
			t.Errorf("stdin = %q, want the body unchanged: %q", r.Stdin, body)
		}
	})
}

func TestNotify(t *testing.T) {
	t.Run("returns nothing and starts nothing without a command", func(t *testing.T) {
		for _, command := range []*string{nil, new(string)} {
			dir := t.TempDir()
			out := filepath.Join(dir, "received.json")
			t.Setenv(hookOutEnv, out)
			t.Setenv(hookEnv, "record")
			warning := Notify(notifyConfig(command, nil, 0), Env{Event: "queue_end", RunID: "r"}, completedBody, dir)
			if warning != "" {
				t.Fatalf("warning = %q, want none", warning)
			}
			if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Fatalf("a hook ran (stat: %v)", err)
			}
		}
	})

	t.Run("returns nothing and starts nothing for an event not in on", func(t *testing.T) {
		dir := t.TempDir()
		out := filepath.Join(dir, "received.json")
		t.Setenv(hookOutEnv, out)
		cfg := notifyConfig(hookCommand(t, "record"), []string{"failed"}, 0)
		warning := Notify(cfg, Env{Event: "completed", RunID: "r"}, completedBody, dir)
		if warning != "" {
			t.Fatalf("warning = %q, want none", warning)
		}
		if _, err := os.Stat(out); !os.IsNotExist(err) {
			t.Fatalf("the hook ran (stat: %v)", err)
		}
	})

	t.Run("fires for auto_end whatever on lists", func(t *testing.T) {
		dir := t.TempDir()
		out := filepath.Join(dir, "received.json")
		t.Setenv(hookOutEnv, out)
		cfg := notifyConfig(hookCommand(t, "record"), []string{}, 0)
		if warning := Notify(cfg, Env{Event: "auto_end", RunID: "r"}, "{}", dir); warning != "" {
			t.Fatalf("warning = %q, want none", warning)
		}
		if got := readReceived(t, out).Env["KALFA_EVENT"]; got != "auto_end" {
			t.Fatalf("KALFA_EVENT = %q, want auto_end", got)
		}
	})

	t.Run("hands the hook every KALFA_ variable and the body on stdin", func(t *testing.T) {
		dir := t.TempDir()
		out := filepath.Join(dir, "received.json")
		t.Setenv(hookOutEnv, out)
		// Set in the parent environment, to show Notify's values win.
		t.Setenv("KALFA_BRANCH", "stale")
		cfg := notifyConfig(hookCommand(t, "record"), nil, 0)
		env := Env{
			Event: "blocked", RunID: "20261209-041334", Branch: "kalfa/x",
			RunDir: filepath.Join(dir, "run"), Worktree: filepath.Join(dir, "wt"),
			Done: 4, Blocked: 2, Skipped: 1, CostUsd: 1e-7,
		}
		body := "{\n  \"event\": \"blocked\",\n  \"note\": \"ş\"\n}"
		if warning := Notify(cfg, env, body, dir); warning != "" {
			t.Fatalf("warning = %q, want none", warning)
		}
		r := readReceived(t, out)
		want := map[string]string{
			"KALFA_EVENT":    "blocked",
			"KALFA_RUN_ID":   "20261209-041334",
			"KALFA_BRANCH":   "kalfa/x",
			"KALFA_DONE":     "4",
			"KALFA_BLOCKED":  "2",
			"KALFA_SKIPPED":  "1",
			"KALFA_COST_USD": "1e-7",
			"KALFA_RUN_DIR":  filepath.Join(dir, "run"),
			"KALFA_WORKTREE": filepath.Join(dir, "wt"),
		}
		for k, v := range want {
			if r.Env[k] != v {
				t.Errorf("%s = %q, want %q", k, r.Env[k], v)
			}
		}
		if r.Stdin != body {
			t.Errorf("stdin = %q, want %q", r.Stdin, body)
		}
	})

	t.Run("sets the TypeScript's zero values for missing fields", func(t *testing.T) {
		dir := t.TempDir()
		out := filepath.Join(dir, "received.json")
		t.Setenv(hookOutEnv, out)
		cfg := notifyConfig(hookCommand(t, "record"), nil, 0)
		if warning := Notify(cfg, Env{Event: "failed", RunID: "r"}, "{}", dir); warning != "" {
			t.Fatalf("warning = %q, want none", warning)
		}
		r := readReceived(t, out)
		for k, v := range map[string]string{
			"KALFA_BRANCH": "", "KALFA_DONE": "0", "KALFA_BLOCKED": "0", "KALFA_SKIPPED": "0",
			"KALFA_COST_USD": "0", "KALFA_RUN_DIR": "", "KALFA_WORKTREE": "",
		} {
			got, ok := r.Env[k]
			if !ok || got != v {
				t.Errorf("%s = %q (set: %v), want %q", k, got, ok, v)
			}
		}
	})

	t.Run("reports a nonzero exit with the trimmed stderr", func(t *testing.T) {
		cfg := notifyConfig(hookCommand(t, "boom"), nil, 0)
		warning := Notify(cfg, Env{Event: "completed", RunID: "r"}, completedBody, t.TempDir())
		if want := "notify command exited 3: boom"; warning != want {
			t.Fatalf("warning = %q, want %q", warning, want)
		}
	})

	t.Run("returns nothing when the hook exits 0, whatever it printed", func(t *testing.T) {
		cfg := notifyConfig(hookCommand(t, "quiet-ok"), nil, 0)
		if warning := Notify(cfg, Env{Event: "completed", RunID: "r"}, completedBody, t.TempDir()); warning != "" {
			t.Fatalf("warning = %q, want none", warning)
		}
	})

	t.Run("kills a hook that outlives timeout_ms and says so", func(t *testing.T) {
		const timeoutMs = 1000
		cfg := notifyConfig(hookCommand(t, "sleep"), nil, timeoutMs)
		started := time.Now()
		warning := Notify(cfg, Env{Event: "completed", RunID: "r"}, completedBody, t.TempDir())
		elapsed := time.Since(started)
		if want := "notify command timed out after " + strconv.Itoa(timeoutMs) + "ms"; warning != want {
			t.Fatalf("warning = %q, want %q", warning, want)
		}
		if limit := timeoutMs*time.Millisecond + 5*time.Second; elapsed > limit {
			t.Fatalf("Notify took %v, want under %v", elapsed, limit)
		}
	})

	t.Run("cuts the stderr in the warning to 400 UTF-16 code units", func(t *testing.T) {
		cfg := notifyConfig(hookCommand(t, "long"), nil, 0)
		warning := Notify(cfg, Env{Event: "completed", RunID: "r"}, completedBody, t.TempDir())
		if want := "notify command exited 5: " + strings.Repeat("x", 400); warning != want {
			t.Fatalf("warning = %q, want %q", warning, want)
		}
	})
}

// watchPayloadBody is JSON.stringify(payload(event), null, 2) of
// tests/watch.test.ts.
func watchPayloadBody(event string) string {
	return `{
  "event": "` + event + `",
  "runId": "r1",
  "paths": {
    "tasks": "TASKS.md",
    "blocked": "BLOCKED.md",
    "journal": ".kalfa/journal.jsonl",
    "adrs": "docs/adr/README.md"
  }
}`
}

// describe('notify') of tests/watch.test.ts. The hooks there are node
// one-liners; here the test binary is the hook, as above.
func TestWatchTestNotify(t *testing.T) {
	t.Run("does nothing when no command is configured", func(t *testing.T) {
		cfg := config.Notify{On: []string{"completed"}, TimeoutMs: 1000}
		if warning := Notify(cfg, Env{Event: "completed", RunID: "r1"}, watchPayloadBody("completed"), t.TempDir()); warning != "" {
			t.Fatalf("warning = %q, want none", warning)
		}
	})

	t.Run("does not fire for an event the user did not ask about", func(t *testing.T) {
		dir := t.TempDir()
		marker := filepath.Join(dir, "fired.txt")
		t.Setenv(hookOutEnv, marker)
		cfg := notifyConfig(hookCommand(t, "record"), []string{"failed"}, 5000)
		Notify(cfg, Env{Event: "completed", RunID: "r1"}, watchPayloadBody("completed"), dir)
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatalf("the hook fired (stat: %v)", err)
		}
	})

	t.Run("hands the run summary to the command on stdin", func(t *testing.T) {
		dir := t.TempDir()
		out := filepath.Join(dir, "payload.json")
		t.Setenv(hookOutEnv, out)
		cfg := notifyConfig(hookCommand(t, "record"), []string{"completed", "blocked", "failed"}, 10000)
		warning := Notify(cfg, Env{Event: "blocked", RunID: "r1"}, watchPayloadBody("blocked"), dir)
		if warning != "" {
			t.Fatalf("warning = %q, want none", warning)
		}
		var received map[string]any
		if err := json.Unmarshal([]byte(readReceived(t, out).Stdin), &received); err != nil {
			t.Fatal(err)
		}
		if received["event"] != "blocked" || received["runId"] != "r1" {
			t.Fatalf("received = %v", received)
		}
		if paths, _ := received["paths"].(map[string]any); paths["blocked"] != "BLOCKED.md" {
			t.Fatalf("paths = %v", received["paths"])
		}
	})

	t.Run("reports a failing hook without letting it change the run", func(t *testing.T) {
		command := "exit 3"
		cfg := notifyConfig(&command, []string{"completed"}, 5000)
		warning := Notify(cfg, Env{Event: "completed", RunID: "r1"}, watchPayloadBody("completed"), t.TempDir())
		if !strings.Contains(warning, "exited 3") {
			t.Fatalf("warning = %q", warning)
		}
	})

	t.Run("kills a hook that hangs", func(t *testing.T) {
		cfg := notifyConfig(hookCommand(t, "sleep"), []string{"completed"}, 50)
		warning := Notify(cfg, Env{Event: "completed", RunID: "r1"}, watchPayloadBody("completed"), t.TempDir())
		if !strings.Contains(warning, "timed out") {
			t.Fatalf("warning = %q", warning)
		}
	})
}

// nodeShell is the spawnfile of Node's spawn(command, {shell: true}): what
// its spawn errors name.
func nodeShell() string {
	if runtime.GOOS != "windows" {
		return "/bin/sh"
	}
	if comspec := os.Getenv("ComSpec"); comspec != "" {
		return comspec
	}
	return "cmd.exe"
}

// The TypeScript's two start-failure prefixes: Node reports a missing cwd
// or shell on the 'error' event ("failed"), and throws only for what its
// argument validation rejects ("could not be started"). ADR 0285.
func TestStartFailures(t *testing.T) {
	t.Run("a missing cwd fails on the error event, as spawn reports ENOENT", func(t *testing.T) {
		cfg := notifyConfig(hookCommand(t, "record"), nil, 5000)
		missing := filepath.Join(t.TempDir(), "missing")
		got := Notify(cfg, Env{Event: "completed", RunID: "r"}, "{}", missing)
		want := "notify command failed: spawn " + nodeShell() + " ENOENT"
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})

	t.Run("a missing shell fails on the error event, as spawn reports ENOENT", func(t *testing.T) {
		shell := filepath.Join(t.TempDir(), "no-shell")
		if runtime.GOOS == "windows" {
			t.Setenv("ComSpec", shell+".exe")
		} else {
			t.Skip("the POSIX shell is always /bin/sh")
		}
		cfg := notifyConfig(hookCommand(t, "record"), nil, 5000)
		got := Notify(cfg, Env{Event: "completed", RunID: "r"}, "{}", t.TempDir())
		want := "notify command failed: spawn " + shell + ".exe ENOENT"
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})

	t.Run("a NUL byte in the command could not be started, as spawn throws", func(t *testing.T) {
		command := "echo a\x00b"
		cfg := notifyConfig(&command, nil, 5000)
		got := Notify(cfg, Env{Event: "completed", RunID: "r"}, "{}", t.TempDir())
		if !strings.HasPrefix(got, "notify command could not be started: ") {
			t.Errorf("got %q, want the could-not-be-started prefix", got)
		}
	})
}
