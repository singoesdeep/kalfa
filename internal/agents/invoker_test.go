package agents

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/prompts"
	"github.com/singoesdeep/kalfa/internal/types"
)

// fakeCli installs a fake `name` CLI first on PATH that runs the test binary
// in mode, and returns its directory, which the run also uses as its cwd.
func fakeCli(t *testing.T, pattern, name, mode string) string {
	t.Helper()
	dir := tempDir(t, pattern)
	installFake(t, dir, name)
	prependPath(t, dir)
	t.Setenv(helperEnv, mode)
	return dir
}

func quality(run types.AgentRun) types.CostQuality {
	if run.CostQuality == nil {
		return ""
	}
	return *run.CostQuality
}

func deref[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

// tests/provider.test.ts: 'AgentInvoker: a claude run with no result object'.
func TestAgentInvokerClaudeNoResultObject(t *testing.T) {
	agent := func(t *testing.T) *AgentInvoker {
		return NewAgentInvoker(mustAgent(t, map[string]any{"provider": "claude", "timeout_ms": 30_000}), nil)
	}

	t.Run("is aborted, keeps the text and reports its cost as unknown", func(t *testing.T) {
		dir := fakeCli(t, "kalfa-fake-claude-", "claude", "claude-half")
		run, err := agent(t).Invoke(context.Background(), "do the task", InvokeOptions{Cwd: dir})
		if err != nil {
			t.Fatal(err)
		}
		if run.Ok {
			t.Error("ok = true")
		}
		if deref(run.CostKnown) != false {
			t.Errorf("costKnown = %v", deref(run.CostKnown))
		}
		if quality(run) != types.CostUnknown {
			t.Errorf("costQuality = %q", quality(run))
		}
		if !strings.Contains(run.Text, "half done") {
			t.Errorf("text = %q", run.Text)
		}
		if deref(run.Error) != DescribeAbort("unparseable") {
			t.Errorf("error = %v", deref(run.Error))
		}
		if run.Error == nil || !regexp.MustCompile(`without a result object`).MatchString(*run.Error) {
			t.Errorf("error = %v", deref(run.Error))
		}
	})

	t.Run("is aborted with unknown cost when the transcript is only a system/init event", func(t *testing.T) {
		dir := fakeCli(t, "kalfa-fake-claude-", "claude", "claude-init")
		run, err := agent(t).Invoke(context.Background(), "do the task", InvokeOptions{Cwd: dir})
		if err != nil {
			t.Fatal(err)
		}
		if run.Ok {
			t.Error("ok = true")
		}
		if deref(run.CostKnown) != false {
			t.Errorf("costKnown = %v", deref(run.CostKnown))
		}
		if quality(run) != types.CostUnknown {
			t.Errorf("costQuality = %q", quality(run))
		}
		if run.Text != initLine {
			t.Errorf("text = %q", run.Text)
		}
		if deref(run.Error) != DescribeAbort("unparseable") {
			t.Errorf("error = %v", deref(run.Error))
		}
		// Spelled out, not taken from the helper.
		want := "the claude CLI ended without a result object, so the work cannot be taken as complete. " +
			"Its cost is unknown."
		if deref(run.Error) != want {
			t.Errorf("error = %v", deref(run.Error))
		}
	})

	t.Run("reports a normal result line as before", func(t *testing.T) {
		dir := fakeCli(t, "kalfa-fake-claude-", "claude", "claude-success")
		run, err := agent(t).Invoke(context.Background(), "do the task", InvokeOptions{Cwd: dir})
		if err != nil {
			t.Fatal(err)
		}
		if !run.Ok {
			t.Errorf("ok = false, error %v", deref(run.Error))
		}
		if run.Text != "done" {
			t.Errorf("text = %q", run.Text)
		}
		if run.CostUsd != 0.5 {
			t.Errorf("costUsd = %v", run.CostUsd)
		}
		if quality(run) != types.CostReported {
			t.Errorf("costQuality = %q", quality(run))
		}
		if deref(run.CostKnown) != true {
			t.Errorf("costKnown = %v", deref(run.CostKnown))
		}
	})
}

// tests/codex-cost.test.ts: 'AgentInvoker: a codex run over its budget is
// killed'. The fake prints one turn of 1M input and 1M output tokens and
// hangs for 60s.
func TestAgentInvokerCodexBudgetKill(t *testing.T) {
	t.Run("kills on the estimate and reports the estimated cost", func(t *testing.T) {
		dir := fakeCli(t, "kalfa-fake-codex-", "codex", "codex-budget")
		agent := mustAgent(t, map[string]any{"provider": "codex", "timeout_ms": 45_000})
		started := time.Now()
		run, err := NewAgentInvoker(agent, nil).Invoke(context.Background(), "review this", InvokeOptions{Cwd: dir, MaxBudgetUsd: ptrTo(1.0)})
		if err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(started); elapsed >= 20*time.Second {
			t.Errorf("took %v", elapsed)
		}
		if run.Ok {
			t.Error("ok = true")
		}
		if deref(run.BudgetExceeded) != true {
			t.Errorf("budgetExceeded = %v", deref(run.BudgetExceeded))
		}
		if quality(run) != types.CostEstimated {
			t.Errorf("costQuality = %q", quality(run))
		}
		// 1M input at 1.25 + 1M output at 10, from the built-in codex estimate
		if math.Abs(run.CostUsd-11.25) >= 5e-7 {
			t.Errorf("costUsd = %v", run.CostUsd)
		}
		if run.Error == nil || !strings.Contains(*run.Error, "estimated cost") {
			t.Errorf("error = %v", deref(run.Error))
		}
	})

	t.Run("is never killed for cost without a ceiling, and still reports an estimate", func(t *testing.T) {
		dir := fakeCli(t, "kalfa-fake-codex-", "codex", "codex-budget")
		agent := mustAgent(t, map[string]any{"provider": "codex", "timeout_ms": 1500})
		run, err := NewAgentInvoker(agent, nil).Invoke(context.Background(), "review this", InvokeOptions{Cwd: dir})
		if err != nil {
			t.Fatal(err)
		}
		if run.BudgetExceeded != nil {
			t.Errorf("budgetExceeded = %v", *run.BudgetExceeded)
		}
		if quality(run) != types.CostEstimated {
			t.Errorf("costQuality = %q", quality(run))
		}
		if math.Abs(run.CostUsd-11.25) >= 5e-7 {
			t.Errorf("costUsd = %v", run.CostUsd)
		}
	})
}

// tests/provider-scratch.test.ts: 'removeScratch'.
func TestRemoveScratch(t *testing.T) {
	t.Run("removes the directory", func(t *testing.T) {
		dir, err := os.MkdirTemp("", "kalfa-scratch-")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "last-message.txt"), []byte("x"), 0o666); err != nil {
			t.Fatal(err)
		}
		RemoveScratch(dir, os.RemoveAll)
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("stat after removal: %v", err)
		}
	})

	t.Run("does not throw when removal fails (EPERM on Windows while a file is still held open)", func(t *testing.T) {
		calls := 0
		failing := func(string) error {
			calls++
			return errors.New(`EPERM, Permission denied: 'C:\Temp\kalfa-x'`)
		}
		RemoveScratch(`C:\Temp\kalfa-x`, failing)
		// The TypeScript counts 1 because rmSync retries inside that one
		// call (maxRetries: 5). Here the retries are RemoveScratch's own, so
		// the same policy is 1 attempt plus 5 retries (ADR 0179).
		if calls != 1+scratchRetries {
			t.Errorf("calls = %d", calls)
		}
	})
}

// Go-only: the label, and the CLI that is not installed.
func TestAgentInvokerGo(t *testing.T) {
	t.Run("labels the agent provider:model, or the provider alone", func(t *testing.T) {
		withModel := NewAgentInvoker(mustAgent(t, map[string]any{"provider": "codex", "model": "gpt-5"}), nil)
		if withModel.Label() != "codex:gpt-5" || withModel.Provider() != "codex" {
			t.Errorf("label = %q, provider = %q", withModel.Label(), withModel.Provider())
		}
		bare := NewAgentInvoker(mustAgent(t, map[string]any{"provider": "claude"}), nil)
		if bare.Label() != "claude" {
			t.Errorf("label = %q", bare.Label())
		}
	})

	t.Run("reports a missing claude CLI as a fatal provider failure", func(t *testing.T) {
		dir := tempDir(t, "kalfa-no-claude-")
		t.Setenv("PATH", dir)
		agent := mustAgent(t, map[string]any{"provider": "claude", "timeout_ms": 30_000})
		run, err := NewAgentInvoker(agent, nil).Invoke(context.Background(), "do the task", InvokeOptions{Cwd: dir})
		if err != nil {
			t.Fatal(err)
		}
		if run.Ok || run.ProviderFailure == nil || run.ProviderFailure.Kind != types.ProviderFatal {
			t.Fatalf("run = %+v", run)
		}
		if runtime.GOOS != "windows" {
			if deref(run.Error) != "spawn claude ENOENT" || run.ProviderFailure.Message != "spawn claude ENOENT" {
				t.Errorf("error = %v", deref(run.Error))
			}
			if deref(run.CostKnown) != true || run.CostUsd != 0 || run.ToolEventsSupported {
				t.Errorf("run = %+v", run)
			}
		}
	})

	// Review finding 20261208-172111 T8. LookPath says not found for a
	// claude that is on PATH but not executable; Node's spawn says EACCES
	// there, and the TypeScript rethrows instead of reporting a missing CLI.
	t.Run("returns the error when claude is on PATH but not executable", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("on Windows the shell reports a missing program on stderr")
		}
		dir := tempDir(t, "kalfa-noexec-claude-")
		if err := os.WriteFile(filepath.Join(dir, "claude"), []byte("#!/bin/sh\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir)
		agent := mustAgent(t, map[string]any{"provider": "claude", "timeout_ms": 30_000})
		run, err := NewAgentInvoker(agent, nil).Invoke(context.Background(), "do the task", InvokeOptions{Cwd: dir})
		if err == nil {
			t.Fatalf("no error: run = %+v", run)
		}
	})

	t.Run("returns the error when the cwd is gone", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("on Windows the shell reports a missing program on stderr")
		}
		dir := tempDir(t, "kalfa-no-claude-")
		t.Setenv("PATH", dir)
		agent := mustAgent(t, map[string]any{"provider": "claude", "timeout_ms": 30_000})
		_, err := NewAgentInvoker(agent, nil).Invoke(context.Background(), "do the task", InvokeOptions{Cwd: filepath.Join(dir, "gone")})
		if err == nil {
			t.Fatal("no error")
		}
	})

	t.Run("hands claude its system prompt and deny settings as files, and the prompt on stdin", func(t *testing.T) {
		dir := fakeCli(t, "kalfa-fake-claude-", "claude", "claude-files")
		agent := mustAgent(t, map[string]any{"provider": "claude", "timeout_ms": 30_000})
		run, err := NewAgentInvoker(agent, nil).Invoke(context.Background(), "do the task", InvokeOptions{
			Cwd:          dir,
			SystemPrompt: "line one\nline two & <three>",
			DenyCommands: []string{"Bash(git push:*)"},
		})
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]string
		if err := json.Unmarshal([]byte(run.Text), &got); err != nil {
			t.Fatalf("text %q: %v", run.Text, err)
		}
		want := map[string]string{
			"settings": "{\n  \"permissions\": {\n    \"deny\": [\n      \"Bash(git push:*)\"\n    ]\n  }\n}",
			"system":   "line one\nline two & <three>",
			"stdin":    "do the task",
		}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("%s = %q, want %q", k, got[k], v)
			}
		}
	})

	// JSON.stringify(x, null, 2) writes U+2028, U+2029, '<' and '&' raw.
	t.Run("writes the deny settings and the codex schema as JSON.stringify does", func(t *testing.T) {
		rule := "Bash(echo a\u2028b\u2029c & <d>:*)"
		dir := fakeCli(t, "kalfa-fake-claude-", "claude", "claude-files")
		agent := mustAgent(t, map[string]any{"provider": "claude", "timeout_ms": 30_000})
		run, err := NewAgentInvoker(agent, nil).Invoke(context.Background(), "do the task", InvokeOptions{
			Cwd:          dir,
			DenyCommands: []string{rule},
		})
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]string
		if err := json.Unmarshal([]byte(run.Text), &got); err != nil {
			t.Fatalf("text %q: %v", run.Text, err)
		}
		if want := "{\n  \"permissions\": {\n    \"deny\": [\n      \"" + rule + "\"\n    ]\n  }\n}"; got["settings"] != want {
			t.Errorf("settings = %q, want %q", got["settings"], want)
		}

		dir = fakeCli(t, "kalfa-fake-codex-", "codex", "codex-prompt")
		agent = mustAgent(t, map[string]any{"provider": "codex", "timeout_ms": 30_000})
		run, err = NewAgentInvoker(agent, nil).Invoke(context.Background(), "review this", InvokeOptions{
			Cwd:          dir,
			OutputSchema: json.RawMessage(`{"p":"a\u2028b\u003c"}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		got = nil
		if err := json.Unmarshal([]byte(run.Text), &got); err != nil {
			t.Fatalf("text %q: %v", run.Text, err)
		}
		if want := "{\n  \"p\": \"a\u2028b<\"\n}"; got["schema"] != want {
			t.Errorf("schema = %q, want %q", got["schema"], want)
		}
	})

	t.Run("still kills codex on its budget when the context was cancelled before the call", func(t *testing.T) {
		dir := fakeCli(t, "kalfa-fake-codex-", "codex", "codex-budget")
		agent := mustAgent(t, map[string]any{"provider": "codex", "timeout_ms": 45_000})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		started := time.Now()
		run, err := NewAgentInvoker(agent, nil).Invoke(ctx, "review this", InvokeOptions{Cwd: dir, MaxBudgetUsd: ptrTo(1.0)})
		if err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(started); elapsed >= 20*time.Second {
			t.Errorf("took %v", elapsed)
		}
		if deref(run.BudgetExceeded) != true || run.ProviderFailure != nil {
			t.Errorf("run = %+v", run)
		}
	})

	t.Run("hands codex the system prompt ahead of the prompt and the schema as a file", func(t *testing.T) {
		dir := fakeCli(t, "kalfa-fake-codex-", "codex", "codex-prompt")
		agent := mustAgent(t, map[string]any{"provider": "codex", "timeout_ms": 30_000})
		run, err := NewAgentInvoker(agent, nil).Invoke(context.Background(), "review this", InvokeOptions{
			Cwd:          dir,
			SystemPrompt: "contract",
			OutputSchema: json.RawMessage(`{"b":1,"a":"<&>"}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		if !run.Ok || run.ToolEventsSupported || quality(run) != types.CostUnknown {
			t.Errorf("run = %+v", run)
		}
		var got map[string]string
		if err := json.Unmarshal([]byte(run.Text), &got); err != nil {
			t.Fatalf("text %q: %v", run.Text, err)
		}
		if got["stdin"] != "contract\n\n---\n\nreview this" {
			t.Errorf("stdin = %q", got["stdin"])
		}
		if got["schema"] != "{\n  \"b\": 1,\n  \"a\": \"<&>\"\n}" {
			t.Errorf("schema = %q", got["schema"])
		}
	})
}

// HANDOFF H3c: InvokeOptions.Env reaches the claude CLI (ADR 0312).
func TestAgentInvokerClaudeEnv(t *testing.T) {
	dir := fakeCli(t, "kalfa-fake-claude-", "claude", "claude-env")
	t.Setenv("GOFLAGS", "-mod=mod")
	agent := NewAgentInvoker(mustAgent(t, map[string]any{"provider": "claude", "timeout_ms": 30_000}), nil)
	run, err := agent.Invoke(context.Background(), "do the task", InvokeOptions{
		Cwd: dir, Env: []string{"KALFA_LANES=2", "GOFLAGS=-mod=mod -p=3"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := "KALFA_LANES=2 GOFLAGS=-mod=mod -p=3"; run.Text != want {
		t.Fatalf("text = %q, want %q (error %v)", run.Text, want, deref(run.Error))
	}
}

// agentArgv runs the agent against a fake CLI that prints its arguments.
func agentArgv(t *testing.T, provider string, opts func(cwd string) InvokeOptions) []string {
	t.Helper()
	return configuredArgv(t, map[string]any{"provider": provider, "timeout_ms": 30_000}, opts)
}

func configuredArgv(t *testing.T, raw map[string]any, opts func(cwd string) InvokeOptions) []string {
	t.Helper()
	provider := raw["provider"].(string)
	cwd := fakeCli(t, "kalfa-fake-"+provider+"-", provider, "argv")
	agent := NewAgentInvoker(mustAgent(t, raw), nil)
	o := opts(cwd)
	o.Cwd = cwd
	run, err := agent.Invoke(context.Background(), "look at this", o)
	if err != nil {
		t.Fatal(err)
	}
	var argv []string
	if err := json.Unmarshal([]byte(run.Text), &argv); err != nil {
		t.Fatalf("text %q: %v", run.Text, err)
	}
	return argv
}

func TestAgentInvokerCodexSearch(t *testing.T) {
	argv := func(raw map[string]any, place types.CodexSearch) []string {
		t.Helper()
		raw["timeout_ms"] = 30_000
		got := configuredArgv(t, raw, func(string) InvokeOptions { return InvokeOptions{CodexSearch: place} })
		if raw["provider"] == "codex" {
			// The last one is a temporary file.
			got = got[:len(got)-1]
		}
		return got
	}
	codex := func(sandbox string) map[string]any { return map[string]any{"provider": "codex", "sandbox": sandbox} }
	exec := func(sandbox string, more ...string) []string {
		out := append([]string{"exec", "-", "--json", "--sandbox", sandbox, "--skip-git-repo-check"}, more...)
		return append(out, "--output-last-message")
	}
	for _, tc := range []struct {
		name      string
		got, want []string
	}{
		{"exec", argv(codex("read-only"), types.CodexSearchExec), exec("read-only", "--search")},
		{"top level", argv(codex("read-only"), types.CodexSearchTopLevel),
			append([]string{"--search"}, exec("read-only", "-c", "web_search=live")...)},
		{"none, read-only", argv(codex("read-only"), types.CodexSearchNone), exec("read-only")},
		{"none, writing", argv(codex("workspace-write"), types.CodexSearchNone), exec("workspace-write")},
		{"claude", argv(map[string]any{"provider": "claude"}, types.CodexSearchTopLevel),
			argv(map[string]any{"provider": "claude"}, types.CodexSearchNone)},
	} {
		if !reflect.DeepEqual(tc.got, tc.want) {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, tc.got, tc.want)
		}
	}
}

func TestAgentInvokerImages(t *testing.T) {
	outside := tempDir(t, "kalfa shots-")
	image := filepath.Join(outside, "a b.png")
	noImages := func(string) InvokeOptions { return InvokeOptions{ImageFlag: true} }

	t.Run("claude is let into the directory of an image outside its own", func(t *testing.T) {
		argv := agentArgv(t, "claude", func(cwd string) InvokeOptions {
			return InvokeOptions{
				Images: []string{filepath.Join(cwd, "in.png"), image}, ImageFlag: true,
				ReadDirs: []string{filepath.Join(outside, "docs")},
				// Its verdicts hold spaces, which must survive cmd.exe.
				OutputSchema: prompts.CriteriaReviewOutputSchema,
			}
		})
		agent := mustAgent(t, map[string]any{"provider": "claude", "timeout_ms": 30_000})
		want := ClaudeArgs(agent, ClaudeArgExtras{
			JSONSchema: prompts.CriteriaReviewOutputSchema, AddDirs: []string{outside, filepath.Join(outside, "docs")},
		})
		if !reflect.DeepEqual(argv, want) {
			t.Errorf("\n got %q\nwant %q", argv, want)
		}
		if i := slices.Index(argv, "--add-dir"); i < 0 || argv[i+1] != outside {
			t.Errorf("no --add-dir for the image: %q", argv)
		}
	})

	t.Run("claude without images has the same arguments as before", func(t *testing.T) {
		agent := mustAgent(t, map[string]any{"provider": "claude", "timeout_ms": 30_000})
		if argv := agentArgv(t, "claude", noImages); !reflect.DeepEqual(argv, ClaudeArgs(agent, ClaudeArgExtras{})) {
			t.Errorf("got %q", argv)
		}
	})

	t.Run("codex gets each image by a flag that cannot take the prompt's -", func(t *testing.T) {
		inside := ""
		argv := agentArgv(t, "codex", func(cwd string) InvokeOptions {
			inside = filepath.Join(cwd, "in.png")
			return InvokeOptions{Images: []string{inside, image}, ImageFlag: true, ReadDirs: []string{outside}}
		})
		first := slices.Index(argv, "--image")
		if first < 0 || len(argv) < first+5 || !reflect.DeepEqual(argv[first:first+4], []string{"--image", inside, "--image", image}) {
			t.Fatalf("got %q", argv)
		}
		if dash := slices.Index(argv, "-"); dash != 1 || dash > first {
			t.Errorf("`-` is at %d and the first image at %d", dash, first)
		}
		if next := argv[first+4]; !strings.HasPrefix(next, "--") {
			t.Errorf("the last image is followed by %q, not a flag", next)
		}
		if slices.Contains(argv, "--add-dir") {
			t.Errorf("codex was given a writable directory: %q", argv)
		}
	})

	t.Run("codex without the flag, or without images, has the same arguments as before", func(t *testing.T) {
		agent := mustAgent(t, map[string]any{"provider": "codex", "timeout_ms": 30_000})
		want := append(CodexArgs(agent, ""), "--output-last-message")
		for name, opts := range map[string]func(string) InvokeOptions{
			"no flag":   func(string) InvokeOptions { return InvokeOptions{Images: []string{image}} },
			"no images": noImages,
		} {
			argv := agentArgv(t, "codex", opts)
			if len(argv) != len(want)+1 || !reflect.DeepEqual(argv[:len(want)], want) {
				t.Errorf("%s: got %q", name, argv)
			}
		}
	})
}
