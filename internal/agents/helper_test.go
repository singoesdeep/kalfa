package agents

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// helperEnv selects what the re-executed test binary does instead of running
// the tests. Fake CLIs and leaky children inherit it from the test process,
// so a test sets it with t.Setenv before spawning.
const helperEnv = "KALFA_AGENTS_TEST_HELPER"

// testBinary is os.Args[0] made absolute, so a helper started in another
// working directory still finds it.
var testBinary string

func TestMain(m *testing.M) {
	abs, err := filepath.Abs(os.Args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	testBinary = abs
	// Dispatched before m.Run, so a fake CLI's flags never reach the
	// testing flag parser.
	mode := os.Getenv(helperEnv)
	if mode == "" {
		os.Exit(m.Run())
	}
	// A taskkill started by KillTree is the real one; nothing else here
	// re-executes the binary with /PID, but keep it inert if it ever does.
	if len(os.Args) > 1 && os.Args[1] == "/PID" {
		os.Exit(1)
	}
	os.Exit(runHelper(mode))
}

// claudeLine is JSON.stringify of a stream line.
func claudeLine(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(data)
}

var (
	initLine        = claudeLine(map[string]any{"type": "system", "subtype": "init", "session_id": "s1"})
	halfDoneLines   = claudeLine(map[string]any{"type": "system", "subtype": "init"}) + "\n" + claudeLine(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "text", "text": "half done"}}}}) + "\n"
	successLine     = claudeLine(map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": "done", "total_cost_usd": 0.5})
	codexBudgetTurn = claudeLine(map[string]any{"type": "turn.completed", "usage": map[string]any{"input_tokens": 1_000_000, "cached_input_tokens": 0, "output_tokens": 1_000_000, "reasoning_output_tokens": 7}})
)

// argAfter is the argument after flag, or "".
func argAfter(flag string) string {
	for i, arg := range os.Args[1:] {
		if arg == flag && i+2 < len(os.Args) {
			return os.Args[i+2]
		}
	}
	return ""
}

// artistSaw is what the "artist" helper was started with.
type artistSaw struct {
	PromptFile, Width, Height, Cwd, Env, Stdin string
}

func runHelper(mode string) int {
	switch mode {
	case "claude-half":
		_, _ = io.Copy(io.Discard, os.Stdin)
		fmt.Print(halfDoneLines)
		return 0
	case "claude-init":
		_, _ = io.Copy(io.Discard, os.Stdin)
		fmt.Print(initLine + "\n")
		return 0
	case "claude-success":
		_, _ = io.Copy(io.Discard, os.Stdin)
		fmt.Print(successLine + "\n")
		return 0
	case "claude-env":
		// Answers with the lane variables it was started with.
		_, _ = io.Copy(io.Discard, os.Stdin)
		answer := "KALFA_LANES=" + os.Getenv("KALFA_LANES") + " GOFLAGS=" + os.Getenv("GOFLAGS")
		fmt.Print(claudeLine(map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": answer, "total_cost_usd": 0}) + "\n")
		return 0
	case "claude-files":
		// Answers with what its scratch files and stdin held.
		stdin, _ := io.ReadAll(os.Stdin)
		settings, _ := os.ReadFile(argAfter("--settings"))
		system, _ := os.ReadFile(argAfter("--append-system-prompt-file"))
		answer := claudeLine(map[string]string{"settings": string(settings), "system": string(system), "stdin": string(stdin)})
		fmt.Print(claudeLine(map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": answer, "total_cost_usd": 0}) + "\n")
		return 0
	case "codex-budget":
		fmt.Print(codexBudgetTurn + "\n")
		time.Sleep(60 * time.Second)
		return 0
	case "codex-stderr":
		// Prints a recorded stderr and fails, as codex does when its call fails.
		_, _ = io.Copy(io.Discard, os.Stdin)
		data, err := os.ReadFile(os.Getenv("KALFA_AGENTS_TEST_STDERR"))
		if err != nil {
			return 2
		}
		_, _ = os.Stderr.Write(data)
		return 1
	case "codex-prompt":
		// Writes its stdin as the last message, and nothing on stdout.
		stdin, _ := io.ReadAll(os.Stdin)
		schema, _ := os.ReadFile(argAfter("--output-schema"))
		answer := claudeLine(map[string]string{"schema": string(schema), "stdin": string(stdin)})
		if err := os.WriteFile(argAfter("--output-last-message"), []byte(answer), 0o666); err != nil {
			return 2
		}
		return 0
	case "leaky-exit", "leaky-hang":
		// Hands stdio to a grandchild that outlives it, then exits.
		child := exec.Command(testBinary)
		child.Env = append(os.Environ(), helperEnv+"=sleep")
		child.Stdout = os.Stdout
		child.Stderr = os.Stderr
		if err := child.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		fmt.Fprintf(os.Stderr, "grandchild %d\n", child.Process.Pid)
		fmt.Println("parent done")
		if mode == "leaky-hang" {
			time.Sleep(30 * time.Second)
		}
		return 0
	case "artist":
		// A command agent: <prompt file> <output dir> <width> <height>. It
		// copies the prompt and its arguments into the output directory.
		if len(os.Args) != 5 {
			fmt.Fprintf(os.Stderr, "arguments: %q\n", os.Args[1:])
			return 2
		}
		stdin, _ := io.ReadAll(os.Stdin)
		prompt, err := os.ReadFile(os.Args[1])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		cwd, _ := os.Getwd()
		seen, _ := json.Marshal(artistSaw{PromptFile: os.Args[1], Width: os.Args[3], Height: os.Args[4], Cwd: cwd, Env: os.Getenv("KALFA_LANES"), Stdin: string(stdin)})
		// Not MkdirAll: Kalfa creates the directory.
		if os.WriteFile(filepath.Join(os.Args[2], "prompt.txt"), prompt, 0o666) != nil ||
			os.WriteFile(filepath.Join(os.Args[2], "seen.json"), seen, 0o666) != nil {
			return 3
		}
		fmt.Println("drawn")
		return 0
	case "artist-fail":
		fmt.Println("on stdout")
		fmt.Fprintln(os.Stderr, strings.Repeat("x", 3000)+" out of memory")
		return 7
	case "laneenv":
		fmt.Print("KALFA_LANES=" + os.Getenv("KALFA_LANES") + " GOMAXPROCS=" + os.Getenv("GOMAXPROCS"))
		return 0
	case "sleep":
		time.Sleep(30 * time.Second)
		return 0
	case "split":
		euro := []byte("€")
		s := []byte("ş")
		_, _ = os.Stdout.Write(append([]byte("a"), euro[:1]...))
		_, _ = os.Stderr.Write(append([]byte("b"), s[:1]...))
		time.Sleep(300 * time.Millisecond)
		_, _ = os.Stdout.Write(append(append([]byte(nil), euro[1:]...), "z\n"...))
		_, _ = os.Stderr.Write(append(append([]byte(nil), s[1:]...), 'y'))
		return 0
	case "argv":
		data, err := json.Marshal(os.Args[1:])
		if err != nil {
			return 2
		}
		_, _ = os.Stdout.Write(data)
		return 0
	}
	return 2
}

// tempDir is os.MkdirTemp with best-effort removal: a finished or killed
// child can still hold the directory briefly on Windows.
func tempDir(t *testing.T, pattern string) string {
	t.Helper()
	dir, err := os.MkdirTemp("", pattern)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// installFake puts a fake `name` CLI in dir that re-executes the test binary
// with its arguments: a #!/bin/sh script on POSIX, a .cmd shim on Windows.
func installFake(t *testing.T, dir, name string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		body := `@"` + testBinary + `" %*` + "\r\n"
		if err := os.WriteFile(filepath.Join(dir, name+".cmd"), []byte(body), 0o666); err != nil {
			t.Fatal(err)
		}
		return
	}
	body := "#!/bin/sh\nexec \"" + testBinary + "\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

// prependPath puts dir first on PATH for the test.
func prependPath(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

var grandchildLine = regexp.MustCompile(`grandchild (\d+)`)

// killGrandchild ends the grandchild a leaky helper reported on stderr.
func killGrandchild(stderr string) {
	m := grandchildLine.FindStringSubmatch(stderr)
	if m == nil {
		return
	}
	pid, err := strconv.Atoi(m[1])
	if err != nil {
		return
	}
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
}
