package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/runner"
	"github.com/singoesdeep/kalfa/internal/types"
)

// renderAt is RENDER_AT of scripts/parity.mjs: the `at` the render goldens
// carry in place of the clock.
var renderAt = time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)

// ev builds a runner event from key, value pairs, in order.
func ev(typ string, kv ...any) runner.Event {
	e := runner.Event{Type: typ}
	for i := 0; i+1 < len(kv); i += 2 {
		e.Fields = append(e.Fields, journal.Field{Key: kv[i].(string), Value: kv[i+1]})
	}
	return e
}

func strp(s string) *string { return &s }

// collect is the TypeScript test's collect(events, verbose, jsonl).
func collect(events []runner.Event, verbose, jsonl bool) string {
	var out strings.Builder
	render := createRenderer(renderOptions{verbose: verbose, jsonl: jsonl, write: func(text string) { out.WriteString(text) }})
	for _, event := range events {
		render(event)
	}
	return out.String()
}

// The 'renderer' describe of tests/observability.test.ts.
func TestRenderer(t *testing.T) {
	t.Run("names the exact gate command before it runs, in every mode", func(t *testing.T) {
		out := collect([]runner.Event{ev("command_start", "taskId", "T5", "attempt", 2, "phase", "gate",
			"name", "test", "command", "godot --headless --run-tests")}, false, false)
		mustContain(t, out, "godot --headless --run-tests")
	})

	t.Run("reports the active phase, which used to be silence", func(t *testing.T) {
		out := collect([]runner.Event{ev("phase", "taskId", "T5", "attempt", 1, "phase", "builder", "detail", "claude:sonnet")}, false, false)
		mustContain(t, out, "builder running")
		mustContain(t, out, "claude:sonnet")
	})

	t.Run("points a failing gate at its untruncated output", func(t *testing.T) {
		out := collect([]runner.Event{ev("gates_done", "taskId", "T5", "attempt", 1, "results", []types.GateResult{{
			Name: "test", Ok: false, ExitCode: 1, Output: "boom", DurationMs: 6668,
			StdoutPath: strp(".kalfa/runs/r1/artifacts/T5/1/gates/test.stdout.log"),
		}})}, false, false)
		mustContain(t, out, "FAIL")
		mustContain(t, out, ".kalfa/runs/r1/artifacts/T5/1/gates/test.stdout.log")
	})

	t.Run("makes a retry cause point at the attempt that caused it", func(t *testing.T) {
		out := collect([]runner.Event{ev("retrying", "taskId", "T5", "attempt", 2, "reason", "test: 3 failing",
			"causedBy", ".kalfa/runs/r1/artifacts/T5/1")}, false, false)
		mustContain(t, out, "test: 3 failing")
		mustContain(t, out, "evidence .kalfa/runs/r1/artifacts/T5/1/")
	})

	t.Run("links a blocking review to its complete findings", func(t *testing.T) {
		out := collect([]runner.Event{ev("review_done", "taskId", "T5", "attempt", 3, "findings", 3, "blocking", 2,
			"findingsPath", ".kalfa/runs/r1/artifacts/T5/3/review.findings.json",
			"details", []types.ReviewFinding{{Severity: "blocker", Summary: "the test file was modified", File: strp("tests/a.test.ts")}})},
			false, false)
		mustContain(t, out, "2 blocking")
		mustContain(t, out, "review.findings.json")
		mustContain(t, out, "the test file was modified")
	})

	t.Run("keeps tool calls and raw output for --verbose only", func(t *testing.T) {
		events := []runner.Event{ev("tool_event", "taskId", "T1", "attempt", 1,
			"tool", types.ToolEvent{At: "now", Name: "Bash", Detail: strp("npm test")})}
		if out := collect(events, false, false); out != "" {
			t.Errorf("plain output = %q, want empty", out)
		}
		mustContain(t, collect(events, true, false), "Bash")
	})

	t.Run("emits one JSON object per event under --jsonl, and no prose", func(t *testing.T) {
		out := collect([]runner.Event{
			ev("phase", "taskId", "T1", "attempt", 1, "phase", "builder"),
			ev("task_done", "taskId", "T1", "status", "done", "commit", "abcdef1234"),
		}, false, true)
		var kinds []any
		var firstAt any
		for i, line := range strings.Split(strings.TrimSpace(out), "\n") {
			var obj map[string]any
			if err := json.Unmarshal([]byte(line), &obj); err != nil {
				t.Fatalf("line %d is not JSON: %v: %q", i, err, line)
			}
			kinds = append(kinds, obj["type"])
			if i == 0 {
				firstAt = obj["at"]
			}
		}
		if len(kinds) != 2 || kinds[0] != "phase" || kinds[1] != "task_done" {
			t.Errorf("types = %v, want [phase task_done]", kinds)
		}
		if s, _ := firstAt.(string); s == "" {
			t.Errorf("first line's at = %v, want a timestamp", firstAt)
		}
	})

	t.Run("keeps the output firehose out of --jsonl unless asked for it", func(t *testing.T) {
		event := ev("output", "taskId", "T1", "attempt", 1, "phase", "gate", "name", "test", "stream", "stdout", "chunk", "noise\n")
		if out := collect([]runner.Event{event}, false, true); out != "" {
			t.Errorf("jsonl output = %q, want empty", out)
		}
		mustContain(t, collect([]runner.Event{event}, true, true), `"type":"output"`)
	})
}

// The createRenderer case of tests/parallel.test.ts 'parallel:
// configuration and display'.
func TestParallelConfigurationAndDisplay(t *testing.T) {
	t.Run("tags every task line with its task when lanes are on, and only then", func(t *testing.T) {
		text := collect([]runner.Event{
			ev("run_start", "total", 2, "parallel", 2),
			ev("phase", "taskId", "T1", "attempt", 1, "phase", "builder", "detail", "stub"),
			ev("phase", "taskId", "T2", "attempt", 1, "phase", "gate"),
			ev("landed", "taskId", "T1", "attempt", 1, "commit", "abcdef1234", "over", []string{"T2"}, "gatesRerun", true),
		}, false, false)
		mustContain(t, text, "[T1]   · builder running — stub")
		mustContain(t, text, "[T2]   · running gate")
		mustContain(t, text, "[T1]   landed   abcdef12 — rebased onto T2, gates re-run on the result")

		plain := collect([]runner.Event{
			ev("run_start", "total", 2),
			ev("phase", "taskId", "T1", "attempt", 1, "phase", "builder"),
		}, false, false)
		mustContain(t, plain, "\n  · builder running\n")
		mustNotContain(t, plain, "[T1]")
	})
}

// TestRenderGoldens renders each stream of testdata/parity/render in each
// mode and compares it byte for byte with what the TypeScript renderer
// wrote for it.
func TestRenderGoldens(t *testing.T) {
	root := filepath.Join(parityRoot, "..", "render")
	raw, err := os.ReadFile(filepath.Join(root, "events.json"))
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := jsstr.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	streams := parsed.(*jsstr.Object)
	goldenRaw, err := os.ReadFile(filepath.Join(root, "expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	var golden map[string]map[string]string
	if err := json.Unmarshal(goldenRaw, &golden); err != nil {
		t.Fatal(err)
	}
	modes := map[string][2]bool{
		"plain":        {false, false},
		"verbose":      {true, false},
		"jsonl":        {false, true},
		"jsonlVerbose": {true, true},
	}
	for _, stream := range streams.Keys() {
		list, _ := streams.Get(stream)
		var events []runner.Event
		for _, item := range list.([]any) {
			obj := item.(*jsstr.Object)
			typ, _ := obj.Get("type")
			event := runner.Event{Type: typ.(string)}
			for _, key := range obj.Keys() {
				if key == "type" {
					continue
				}
				v, _ := obj.Get(key)
				event.Fields = append(event.Fields, journal.Field{Key: key, Value: v})
			}
			events = append(events, event)
		}
		for mode, flags := range modes {
			t.Run(stream+"/"+mode, func(t *testing.T) {
				want, ok := golden[stream][mode]
				if !ok {
					t.Fatalf("no golden for %s/%s", stream, mode)
				}
				var out strings.Builder
				render := createRenderer(renderOptions{
					verbose: flags[0], jsonl: flags[1],
					write: func(text string) { out.WriteString(text) },
					now:   func() time.Time { return renderAt },
				})
				for _, event := range events {
					render(event)
				}
				if got := out.String(); got != want {
					t.Errorf("render differs from the TypeScript\n--- got\n%s\n--- want\n%s", got, want)
				}
			})
		}
	}
}

func TestIndentAndPrefixLines(t *testing.T) {
	if got := indent("a\n b \n\n", "    | "); got != "    | a\n    |  b\n" {
		t.Errorf("indent = %q", got)
	}
	if got := prefixLines("a\r\n\nb\u2028c", "[x] "); got != "[x] a\r\n\n[x] b\u2028[x] c" {
		t.Errorf("prefixLines = %q", got)
	}
}
