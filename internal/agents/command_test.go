package agents

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/types"
)

// commandInvoker is a command agent that runs the test binary in helper mode
// with the four placeholders, in that order.
func commandInvoker(t *testing.T, mode string, timeoutMs int) *AgentInvoker {
	t.Helper()
	t.Setenv(helperEnv, mode)
	return NewAgentInvoker(config.Agent{
		Provider: "command", TimeoutMs: timeoutMs, Capabilities: []string{"image_gen"},
		Command: ptrTo(`"` + testBinary + `" {prompt_file} {output_dir} {width} {height}`),
	}, nil)
}

// wantFailed checks what every failed command run has in common.
func wantFailed(t *testing.T, run types.AgentRun, err error, message string) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if run.Ok || run.Error == nil || !strings.Contains(*run.Error, message) {
		t.Errorf("ok = %v, error = %v, want one with %q", run.Ok, deref(run.Error), message)
	}
	if run.Quality() != types.CostUnknown || run.CostKnown == nil || *run.CostKnown {
		t.Errorf("cost quality = %s", run.Quality())
	}
	if run.ProviderFailure != nil {
		t.Errorf("provider failure = %+v", *run.ProviderFailure)
	}
}

func TestCommandAgentRuns(t *testing.T) {
	const prompt = "Draw \"a\" 'hammer' at 100% of %PATH% for $HOME `id` $(id) & | > {width}\r\nsecond ✓ line\n\n"
	// Every character here is legal in a file name on both platforms.
	for _, name := range []string{"plain", "with a space", "it's {width} & 50% %PATH% ^(x) $HOME"} {
		t.Run(name, func(t *testing.T) {
			cwd := tempDir(t, "kalfa command ")
			out := filepath.Join(cwd, "made here", name)
			invoker := commandInvoker(t, "artist", 60_000)
			var mu sync.Mutex
			var spawned SpawnInfo
			var stdout string
			run, err := invoker.Invoke(context.Background(), prompt, InvokeOptions{
				Cwd: cwd,
				// Relative to Cwd, and with a trailing slash.
				OutputDir: "made here/" + name + "/",
				Width:     512, Height: 256,
				Env:     []string{"KALFA_LANES=3"},
				OnSpawn: func(info SpawnInfo) { spawned = info },
				OnOutput: func(stream, chunk string) {
					mu.Lock()
					defer mu.Unlock()
					if stream == "stdout" {
						stdout += chunk
					}
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if !run.Ok || run.Error != nil {
				t.Fatalf("run failed: %v", deref(run.Error))
			}
			got, err := os.ReadFile(filepath.Join(out, "prompt.txt"))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != prompt {
				t.Errorf("prompt = %q", got)
			}
			var saw artistSaw
			data, err := os.ReadFile(filepath.Join(out, "seen.json"))
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &saw); err != nil {
				t.Fatal(err)
			}
			if saw.Width != "512" || saw.Height != "256" || saw.Env != "3" || saw.Stdin != "" {
				t.Errorf("the command saw %+v", saw)
			}
			a, errA := os.Stat(saw.Cwd)
			b, errB := os.Stat(cwd)
			if errA != nil || errB != nil || !os.SameFile(a, b) {
				t.Errorf("cwd = %s, want %s", saw.Cwd, cwd)
			}
			if _, err := os.Stat(filepath.Dir(saw.PromptFile)); !os.IsNotExist(err) {
				t.Errorf("the scratch directory is still there: %v", err)
			}
			if run.CommandLine == nil || spawned.CommandLine != *run.CommandLine || !strings.Contains(spawned.CommandLine, "prompt.txt") {
				t.Errorf("command line = %q", spawned.CommandLine)
			}
			for _, part := range []string{"Draw", "hammer", "second"} {
				if strings.Contains(spawned.CommandLine, part) {
					t.Errorf("the prompt is on the command line: %s", spawned.CommandLine)
				}
			}
			if spawned.Pid == 0 || run.Pid == nil || *run.Pid != spawned.Pid {
				t.Errorf("pid = %d, run %v", spawned.Pid, deref(run.Pid))
			}
			if !strings.Contains(stdout, "drawn") || run.Text != stdout {
				t.Errorf("stdout = %q, text = %q", stdout, run.Text)
			}
			if run.Quality() != types.CostUnknown || run.CostKnown == nil || *run.CostKnown || run.CostUsd != 0 {
				t.Errorf("cost = %v, quality = %s", run.CostUsd, run.Quality())
			}
		})
	}
}

func TestCommandAgentSystemPromptFirst(t *testing.T) {
	out := tempDir(t, "kalfa-command-")
	run, err := commandInvoker(t, "artist", 60_000).Invoke(context.Background(), "the prompt",
		InvokeOptions{Cwd: out, OutputDir: out, SystemPrompt: "the contract"})
	if err != nil || !run.Ok {
		t.Fatalf("err = %v, error = %v", err, deref(run.Error))
	}
	got, err := os.ReadFile(filepath.Join(out, "prompt.txt"))
	if err != nil || string(got) != "the contract\n\n---\n\nthe prompt" {
		t.Errorf("prompt = %q, %v", got, err)
	}
}

func TestCommandAgentNonZeroExit(t *testing.T) {
	dir := tempDir(t, "kalfa-command-")
	run, err := commandInvoker(t, "artist-fail", 60_000).Invoke(context.Background(), "p", InvokeOptions{Cwd: dir, OutputDir: dir})
	wantFailed(t, run, err, "command exited 7: x")
	if run.Error != nil && (!strings.HasSuffix(*run.Error, " out of memory") || len(*run.Error) > 2100) {
		t.Errorf("error is not the end of stderr: %d bytes", len(*run.Error))
	}
}

// stopped runs a command whose child would outlive it by far, calls started
// once that child exists, and checks that both are gone.
func stopped(t *testing.T, ctx context.Context, timeoutMs int, message string, started func()) {
	t.Helper()
	dir := tempDir(t, "kalfa-command-")
	var mu sync.Mutex
	stderr, child := "", 0
	begin := time.Now()
	run, err := commandInvoker(t, "leaky-hang", timeoutMs).Invoke(ctx, "p", InvokeOptions{
		Cwd: dir, OutputDir: dir,
		OnOutput: func(stream, chunk string) {
			mu.Lock()
			defer mu.Unlock()
			if stream != "stderr" || child != 0 {
				return
			}
			stderr += chunk
			if m := grandchildLine.FindStringSubmatch(stderr); m != nil && strings.HasSuffix(stderr, "\n") {
				child, _ = strconv.Atoi(m[1])
				started()
			}
		},
	})
	t.Cleanup(func() { killGrandchild(stderr) })
	wantFailed(t, run, err, message)
	if elapsed := time.Since(begin); elapsed >= 20*time.Second {
		t.Errorf("took %v", elapsed)
	}
	if child == 0 {
		t.Fatal("the command never started its child")
	}
	if !gone(child, 5*time.Second) {
		t.Errorf("child %d is still running", child)
	}
}

func TestCommandAgentTimeoutEndsTheTree(t *testing.T) {
	stopped(t, context.Background(), 5000, "timed out after 5000ms", func() {})
}

func TestCommandAgentCancelEndsTheTree(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopped(t, ctx, 60_000, "aborted", cancel)
}

func TestCommandAgentNeverStarted(t *testing.T) {
	dir := tempDir(t, "kalfa-command-")
	spawned := func(SpawnInfo) { t.Error("the command was started") }

	t.Run("no output directory", func(t *testing.T) {
		run, err := commandInvoker(t, "artist", 60_000).Invoke(context.Background(), "p", InvokeOptions{Cwd: dir, OnSpawn: spawned})
		wantFailed(t, run, err, "no output directory")
	})
	t.Run("a context already cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		run, err := commandInvoker(t, "artist", 60_000).Invoke(ctx, "p", InvokeOptions{Cwd: dir, OutputDir: dir, OnSpawn: spawned})
		wantFailed(t, run, err, "aborted")
	})
	t.Run("a missing working directory is not created", func(t *testing.T) {
		cwd := filepath.Join(dir, "gone")
		if _, err := commandInvoker(t, "artist", 60_000).Invoke(context.Background(), "p", InvokeOptions{Cwd: cwd, OutputDir: "out", OnSpawn: spawned}); err == nil {
			t.Error("no error")
		}
		if _, err := os.Stat(cwd); !os.IsNotExist(err) {
			t.Errorf("stat = %v", err)
		}
	})
}

func TestCommandAgentLabel(t *testing.T) {
	for model, want := range map[string]string{"": "command", "sdxl": "command:sdxl"} {
		if got := NewAgentInvoker(config.Agent{Provider: "command", Model: &model}, nil).Label(); got != want {
			t.Errorf("label = %q, want %q", got, want)
		}
	}
}

func TestQuotePath(t *testing.T) {
	if got, want := quoteForSh(`/a b/it's $x`), `'/a b/it'\''s $x'`; got != want {
		t.Errorf("sh: %s, want %s", got, want)
	}
	for path, want := range map[string]string{
		`C:\a b`:       `"C:\a b"`,
		`C:\`:          `"C:\\"`,
		`C:\%PATH%\x&`: `"C:\\"^%"PATH"^%"\x&"`,
	} {
		if got := quotePathForCmd(path); got != want {
			t.Errorf("cmd: %s, want %s", got, want)
		}
	}
}
