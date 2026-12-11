package agents

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/singoesdeep/kalfa/internal/types"
)

// stubInvoker shows the seam: a test stub is any value implementing Invoker.
type stubInvoker struct{ run types.AgentRun }

func (stubInvoker) Provider() string { return "claude" }
func (stubInvoker) Label() string    { return "claude" }
func (s stubInvoker) Invoke(_ context.Context, _ string, opts InvokeOptions) (types.AgentRun, error) {
	if opts.OnSpawn != nil {
		opts.OnSpawn(SpawnInfo{CommandLine: "claude -p"})
	}
	return s.run, nil
}

func TestInvokerStub(t *testing.T) {
	var invoker Invoker = stubInvoker{run: types.AgentRun{Text: "done", Ok: true}}
	var spawned SpawnInfo
	run, err := invoker.Invoke(context.Background(), "prompt", InvokeOptions{
		Cwd:          t.TempDir(),
		OutputSchema: json.RawMessage(`{"type":"object"}`),
		OnSpawn:      func(info SpawnInfo) { spawned = info },
	})
	if err != nil || run.Text != "done" || !run.Ok {
		t.Fatalf("Invoke = %+v, %v", run, err)
	}
	if spawned.CommandLine != "claude -p" || spawned.Pid != 0 {
		t.Fatalf("OnSpawn got %+v", spawned)
	}
}

const oauth = "Failed to authenticate: OAuth session expired and could not be refreshed"

var examples = map[string]string{
	"authentication": oauth,
	"missing-cli":    "'claude' is not recognized as an internal or external command",
	"usage-limit":    "You've hit your usage limit",
	"rate-limit":     "rate_limit_error: Rate limit reached for requests",
	"overload":       "overloaded_error: Overloaded",
	"api-status":     "API Error: 503 Service Unavailable",
	"network":        "fetch failed: read ECONNRESET",
}

func failure(kind, message string) *types.ProviderFailure {
	return &types.ProviderFailure{Kind: kind, Message: message}
}

func TestProviderDiagnostics(t *testing.T) {
	if got, want := len(ProviderFailurePatterns), len(examples); got != want {
		t.Fatalf("%d patterns, %d examples", got, want)
	}
	wantOrder := []string{"authentication", "missing-cli", "usage-limit", "rate-limit", "overload", "api-status", "network"}
	for i, p := range ProviderFailurePatterns {
		if p.ID != wantOrder[i] {
			t.Fatalf("pattern %d is %s, want %s", i, p.ID, wantOrder[i])
		}
	}
	for _, p := range ProviderFailurePatterns {
		t.Run("recognises "+p.ID, func(t *testing.T) {
			message := examples[p.ID]
			if !p.Pattern.MatchString(message) {
				t.Fatalf("pattern does not match %q", message)
			}
			if got := ClassifyProviderFailure(message); !reflect.DeepEqual(got, failure(p.Kind, message)) {
				t.Fatalf("ClassifyProviderFailure = %+v", got)
			}
		})
	}

	// 'uses the Claude terminal reason only on an error result' tests
	// parseClaudeStream from src/agents/provider.ts, which a later task
	// ports with the real invoker.

	t.Run("reads Codex error events and stderr, unless a turn completed", func(t *testing.T) {
		message := "unexpected status 429 Too Many Requests"
		failed := `{"type":"turn.failed","error":{"message":"` + message + `"}}`
		completed := `{"type":"turn.completed"}`
		quoted := `{"type":"item.completed","item":{"type":"agent_message","text":"` + message + `"}}`
		if got := CodexProviderFailure(failed, ""); !reflect.DeepEqual(got, failure("transient", message)) {
			t.Fatalf("failed event: %+v", got)
		}
		if got := CodexProviderFailure("", "unexpected status 502 Bad Gateway"); got == nil || got.Kind != "transient" {
			t.Fatalf("stderr 502: %+v", got)
		}
		if got := CodexProviderFailure(quoted, ""); got != nil {
			t.Fatalf("quoted: %+v", got)
		}
		if got := CodexProviderFailure(failed+"\n"+completed, message); got != nil {
			t.Fatalf("completed: %+v", got)
		}
	})
}

// Cases from the runner-level tests at tests/provider-unavailable.test.ts:
// 255-307, with expectations taken from the TypeScript codexProviderFailure.
func TestCodexProviderFailure(t *testing.T) {
	rateLimit := `{"type":"error","message":"Rate limit reached"}`
	reconnect := `{"type":"error","message":"Reconnecting..."}`
	// The runner reports FirstLine of the message; reported is that line
	// for the cases the runner tests check.
	cases := []struct {
		name, stdout, stderr string
		want                 *types.ProviderFailure
		reported             string
	}{
		{"a fatal stderr line beats a JSONL rate limit", rateLimit, "Invalid API key", failure("fatal", "Invalid API key"), "Invalid API key"},
		{"an unrelated earlier stderr line is skipped", rateLimit, "Reconnecting...\nInvalid API key", failure("fatal", "Invalid API key"), "Invalid API key"},
		{"the reset hint after a matching stderr line is kept", reconnect, "Reconnecting...\nUsage limit reached.\nResets at 2026-12-05T16:04:00Z.",
			failure("transient", "Usage limit reached.\nResets at 2026-12-05T16:04:00Z."), "Usage limit reached."},
		{"a status that wraps across lines starts at its first line", reconnect, "Reconnecting...\nHTTP error\n503\nRetry after 2 minutes",
			failure("transient", "HTTP error\n503\nRetry after 2 minutes"), "HTTP error"},
		{"a bare status line keeps the lines after it", reconnect, "Reconnecting...\n503 Service Unavailable\nRetry after 2 minutes\nHTTP error 503",
			failure("transient", "503 Service Unavailable\nRetry after 2 minutes\nHTTP error 503"), "503 Service Unavailable"},
		// \s takes the \n itself here, so the match begins with the line break.
		{"a match that begins with the line break starts on the next line", "", "x\ncodex: command not found", failure("fatal", "codex: command not found"), ""},
		{"a match that begins with a space starts on its own line", "", "x\n codex: command not found", failure("fatal", "codex: command not found"), ""},
		{"a non-string error.message stops the ?? chain", `{"type":"error","error":{"message":5},"message":"Rate limit reached"}`, "", nil, ""},
		{"a string error is the message", `{"type":"error","error":"rate limited"}`, "", failure("transient", "rate limited"), ""},
		{"a null error.message falls through to message", `{"type":"turn.failed","error":{"message":null},"message":"Rate limit reached"}`, "", failure("transient", "Rate limit reached"), ""},
		{"a line with trailing data is not JSON", rateLimit + " x", "", nil, ""},
		{"a number beyond float64 still parses", `{"type":"error","n":1e400,"message":"Rate limit reached"}`, "", failure("transient", "Rate limit reached"), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := CodexProviderFailure(c.stdout, c.stderr); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("CodexProviderFailure = %+v, want %+v", got, c.want)
			}
			if c.reported != "" {
				if got := FirstLine(c.want.Message); got != c.reported {
					t.Fatalf("FirstLine = %q, want %q", got, c.reported)
				}
			}
		})
	}
}

func TestClassifyProviderFailure(t *testing.T) {
	if got := ClassifyProviderFailure(nil, 42, "   ", "\ufeff"); got != nil {
		t.Fatalf("blank and non-strings: %+v", got)
	}
	// Pattern order decides, not argument order.
	if got := ClassifyProviderFailure("rate limited", "Invalid API key"); !reflect.DeepEqual(got, failure("fatal", "Invalid API key")) {
		t.Fatalf("order: %+v", got)
	}
	if got := MissingProviderCli("spawn codex ENOENT"); !reflect.DeepEqual(got, failure("fatal", "spawn codex ENOENT")) {
		t.Fatalf("MissingProviderCli = %+v", got)
	}
	if got := MissingProviderCli("rate limited"); got != nil {
		t.Fatalf("MissingProviderCli = %+v", got)
	}
	// JavaScript's \s includes U+00A0 and U+FEFF.
	if got := MissingProviderCli("codex:\u00a0\ufeffcommand not found"); got == nil {
		t.Fatal("JavaScript whitespace not matched")
	}
	// JavaScript's dot stops at CR and U+2028.
	if got := ClassifyProviderFailure("OAuth token\rexpired", "OAuth token\u2028expired"); got != nil {
		t.Fatalf("dot crossed a line terminator: %+v", got)
	}
}

func TestFirstLine(t *testing.T) {
	for in, want := range map[string]string{
		"  one\r\ntwo": "one",
		"one\rtwo":     "one",
		"\n one\ntwo":  "one",
		"one":          "one",
		"":             "",
	} {
		if got := FirstLine(in); got != want {
			t.Errorf("FirstLine(%q) = %q, want %q", in, got, want)
		}
	}
	if ProviderUnavailablePrefix != "provider unavailable: " {
		t.Fatal(ProviderUnavailablePrefix)
	}
}
