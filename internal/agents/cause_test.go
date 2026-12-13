package agents

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/types"
)

// Recorded codex stderr in the two shapes of the 2026-12-07 outage
// (testdata/fixtures/codex-stderr, ADR 0317).
func codexStderr(t *testing.T, name string) (path, text string) {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("..", "..", "testdata", "fixtures", "codex-stderr", name))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return path, string(data)
}

const (
	rmcpCause  = "2026-12-07T09:12:44.531917Z ERROR rmcp::transport::worker: worker quit with fatal: Transport channel closed, when Client(error sending request for url (https://chatgpt.com/backend-api/ps/mcp))"
	codexCause = "2026-12-07T09:12:51.007341Z ERROR codex_exec: stream disconnected before completion: error sending request for url (https://chatgpt.com/backend-api/codex/responses)"
)

func TestCodexCause(t *testing.T) {
	one := 1

	t.Run("prefers codex's own last ERROR line to an rmcp line", func(t *testing.T) {
		_, stderr := codexStderr(t, "rmcp-and-error.txt")
		found := CodexProviderFailure("", stderr)
		if found == nil || FirstLine(found.Message) != rmcpCause {
			t.Fatalf("CodexProviderFailure = %+v, want the rmcp line first", found)
		}
		got := CodexCause(found, stderr, &one)
		if got.Kind != types.ProviderTransient {
			t.Errorf("kind = %q", got.Kind)
		}
		if FirstLine(got.Message) != codexCause {
			t.Errorf("cause line = %q, want %q", FirstLine(got.Message), codexCause)
		}
		// The original message follows, reset hints and all.
		if !strings.HasSuffix(got.Message, "\n"+found.Message) {
			t.Errorf("message = %q", got.Message)
		}
	})

	t.Run("falls back to the exit status when only rmcp logged an ERROR", func(t *testing.T) {
		_, stderr := codexStderr(t, "rmcp-only.txt")
		found := CodexProviderFailure("", stderr)
		if found == nil || FirstLine(found.Message) != rmcpCause {
			t.Fatalf("CodexProviderFailure = %+v, want the rmcp line first", found)
		}
		if got := FirstLine(CodexCause(found, stderr, &one).Message); got != "codex exited 1" {
			t.Errorf("cause line = %q", got)
		}
		if got := FirstLine(CodexCause(found, stderr, nil).Message); got != "codex exited null" {
			t.Errorf("cause line for a signal = %q", got)
		}
	})

	t.Run("sees through the colour codes of a terminal's log lines", func(t *testing.T) {
		colour := func(level, rest string) string {
			return "2026-12-07T09:12:51Z \x1b[31m" + level + "\x1b[0m \x1b[2m" + rest + "\x1b[0m"
		}
		stderr := colour("ERROR", "rmcp::transport::worker: error sending request for url (https://chatgpt.com/backend-api/ps/mcp)") + "\n" +
			colour("ERROR", "codex_exec: stream disconnected before completion") + "\n"
		found := CodexProviderFailure("", stderr)
		if found == nil {
			t.Fatal("no failure")
		}
		want := "2026-12-07T09:12:51Z ERROR codex_exec: stream disconnected before completion"
		if got := FirstLine(CodexCause(found, stderr, &one).Message); got != want {
			t.Errorf("cause line = %q, want %q", got, want)
		}
	})

	t.Run("leaves a failure that is not an rmcp line alone", func(t *testing.T) {
		found := &types.ProviderFailure{Kind: types.ProviderFatal, Message: "Invalid API key"}
		if got := CodexCause(found, "ERROR codex_exec: something else\n", &one); got != found {
			t.Errorf("CodexCause = %+v", got)
		}
		if got := CodexCause(nil, "", &one); got != nil {
			t.Errorf("CodexCause(nil) = %+v", got)
		}
	})
}

// The cause line on the real invoker path: a fake codex prints the recorded
// stderr and exits 1.
func TestAgentInvokerCodexCauseLine(t *testing.T) {
	for _, c := range []struct{ fixture, want string }{
		{"rmcp-and-error.txt", codexCause},
		{"rmcp-only.txt", "codex exited 1"},
	} {
		t.Run(c.fixture, func(t *testing.T) {
			path, _ := codexStderr(t, c.fixture)
			dir := fakeCli(t, "kalfa-fake-codex-", "codex", "codex-stderr")
			t.Setenv("KALFA_AGENTS_TEST_STDERR", path)
			agent := mustAgent(t, map[string]any{"provider": "codex", "timeout_ms": 30_000})
			run, err := NewAgentInvoker(agent, nil).Invoke(context.Background(), "do the task", InvokeOptions{Cwd: dir})
			if err != nil {
				t.Fatal(err)
			}
			if run.Ok || run.ProviderFailure == nil || run.ProviderFailure.Kind != types.ProviderTransient {
				t.Fatalf("run = %+v", run)
			}
			if got := FirstLine(run.ProviderFailure.Message); got != c.want {
				t.Errorf("cause line = %q, want %q", got, c.want)
			}
			if run.Error == nil || FirstLine(*run.Error) != c.want {
				t.Errorf("error = %v", deref(run.Error))
			}
		})
	}
}
