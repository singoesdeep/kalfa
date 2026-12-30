package types

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

func ptr[T any](v T) *T { return &v }

func TestCostQualityOf(t *testing.T) {
	cases := []struct {
		name        string
		costQuality *CostQuality
		costKnown   *bool
		want        CostQuality
	}{
		{"costQuality wins when set", ptr(CostEstimated), ptr(false), CostEstimated},
		{"costQuality wins over costKnown true", ptr(CostUnknown), ptr(true), CostUnknown},
		{"costKnown false is unknown", nil, ptr(false), CostUnknown},
		{"costKnown true is reported", nil, ptr(true), CostReported},
		{"neither is reported", nil, nil, CostReported},
		{"an empty costQuality counts as absent", ptr(CostQuality("")), ptr(false), CostUnknown},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := CostQualityOf(c.costQuality, c.costKnown); got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
	run := AgentRun{CostKnown: ptr(false)}
	if run.Quality() != CostUnknown {
		t.Fatalf("AgentRun.Quality() = %q", run.Quality())
	}
	review := ReviewResult{CostQuality: ptr(CostEstimated)}
	if review.Quality() != CostEstimated {
		t.Fatalf("ReviewResult.Quality() = %q", review.Quality())
	}
}

// roundTrip marshals v, checks the exact bytes, unmarshals them into a fresh
// value of the same type and checks it equals v.
func roundTrip[T any](t *testing.T, v T, want string) {
	t.Helper()
	got, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("\n got: %s\nwant: %s", got, want)
	}
	var back T
	if err := json.Unmarshal(got, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, v) {
		t.Fatalf("round trip changed the value:\n got: %#v\nwant: %#v", back, v)
	}
}

func TestGateResultJSON(t *testing.T) {
	t.Run("only the required keys, in interface order", func(t *testing.T) {
		roundTrip(t, GateResult{Name: "typecheck", Ok: true, ExitCode: 0, Output: "", DurationMs: 12},
			`{"name":"typecheck","ok":true,"exitCode":0,"output":"","durationMs":12}`)
	})
	t.Run("every key, in interface order", func(t *testing.T) {
		roundTrip(t, GateResult{
			Name: "test", Ok: false, ExitCode: -1, Output: "tail", DurationMs: 1500,
			Skipped: ptr(false), Command: ptr("npm test"), StdoutPath: ptr("a/out"),
			StderrPath: ptr("a/err"), Truncated: ptr(true),
		}, `{"name":"test","ok":false,"exitCode":-1,"output":"tail","durationMs":1500,"skipped":false,`+
			`"command":"npm test","stdoutPath":"a/out","stderrPath":"a/err","truncated":true}`)
	})
	t.Run("the kept server output", func(t *testing.T) {
		roundTrip(t, GateResult{Name: "e2e", Ok: true, ServeLogPath: ptr("a/serve.log")},
			`{"name":"e2e","ok":true,"exitCode":0,"output":"","durationMs":0,"serveLogPath":"a/serve.log"}`)
	})
}

func TestAgentRunJSON(t *testing.T) {
	t.Run("absent optionals are omitted", func(t *testing.T) {
		roundTrip(t, AgentRun{Text: "done", Ok: true, CostUsd: 0.25, DurationMs: 900},
			`{"text":"done","ok":true,"costUsd":0.25,"durationMs":900,"toolEventsSupported":false}`)
	})
	t.Run("every key, in interface order", func(t *testing.T) {
		roundTrip(t, AgentRun{
			ProviderFailure: &ProviderFailure{Kind: ProviderTransient, Message: "rate limited"},
			Text:            "t", Ok: false, CostUsd: 0, CostQuality: ptr(CostUnknown), CostKnown: ptr(false),
			BudgetExceeded: ptr(false), DurationMs: 3, SessionID: ptr("s1"), Error: ptr("e"), Note: ptr("n"),
			CommandLine: ptr("claude -p"), Pid: ptr(0), StdoutPath: ptr("o"), StderrPath: ptr("r"),
			ToolEventsPath: ptr("te"), ToolEventsSupported: true, LastOutputAt: ptr("2026-01-02T03:04:05.006Z"),
		}, `{"providerFailure":{"kind":"transient","message":"rate limited"},"text":"t","ok":false,"costUsd":0,`+
			`"costQuality":"unknown","costKnown":false,"budgetExceeded":false,"durationMs":3,"sessionId":"s1",`+
			`"error":"e","note":"n","commandLine":"claude -p","pid":0,"stdoutPath":"o","stderrPath":"r",`+
			`"toolEventsPath":"te","toolEventsSupported":true,"lastOutputAt":"2026-01-02T03:04:05.006Z"}`)
	})
}

func TestReviewFindingJSON(t *testing.T) {
	t.Run("absent optionals are omitted", func(t *testing.T) {
		roundTrip(t, ReviewFinding{Severity: "major", Summary: "s"}, `{"severity":"major","summary":"s"}`)
	})
	t.Run("every key, in interface order, line 0 kept", func(t *testing.T) {
		roundTrip(t, ReviewFinding{
			Severity: "blocker", Summary: "s", File: ptr("a.go"), Line: ptr(0), Suggestion: ptr("x"),
			Claim: ptr(ClaimFileChanged), Check: &ClaimCheck{Status: "unsupported", Reason: ptr("not in diff")},
		}, `{"severity":"blocker","summary":"s","file":"a.go","line":0,"suggestion":"x","claim":"file_changed",`+
			`"check":{"status":"unsupported","reason":"not in diff"}}`)
	})
}

func TestReviewResultJSON(t *testing.T) {
	t.Run("the three lists are written as [] when empty", func(t *testing.T) {
		got, err := json.Marshal(ReviewResult{})
		if err != nil {
			t.Fatal(err)
		}
		want := `{"findings":[],"blocking":[],"discarded":[],"costUsd":0,"durationMs":0}`
		if string(got) != want {
			t.Fatalf("\n got: %s\nwant: %s", got, want)
		}
		// Through a pointer too, as a caller embedding it would marshal it.
		got, err = json.Marshal(&ReviewResult{})
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Fatalf("\n got: %s\nwant: %s", got, want)
		}
	})
	t.Run("every key, in interface order", func(t *testing.T) {
		f := ReviewFinding{Severity: "minor", Summary: "m"}
		roundTrip(t, ReviewResult{
			Findings: []ReviewFinding{f}, Blocking: []ReviewFinding{}, Discarded: []ReviewFinding{f},
			CostUsd: 1.5, CostQuality: ptr(CostReported), CostKnown: ptr(true), BudgetExceeded: ptr(true),
			DurationMs: 7, Error: ptr("e"), Note: ptr("n"), RawPath: ptr("raw"), FindingsPath: ptr("f.json"),
		}, `{"findings":[{"severity":"minor","summary":"m"}],"blocking":[],"discarded":[{"severity":"minor","summary":"m"}],`+
			`"costUsd":1.5,"costQuality":"reported","costKnown":true,"budgetExceeded":true,"durationMs":7,`+
			`"error":"e","note":"n","rawPath":"raw","findingsPath":"f.json"}`)
	})
}

func TestSmallShapesJSON(t *testing.T) {
	roundTrip(t, Feedback{Kind: "gate", Source: "typecheck", Detail: "d"},
		`{"kind":"gate","source":"typecheck","detail":"d"}`)
	roundTrip(t, ToolEvent{At: "now", Name: "Bash"}, `{"at":"now","name":"Bash"}`)
	roundTrip(t, ToolEvent{At: "now", Name: "Edit", Detail: ptr("a.go")}, `{"at":"now","name":"Edit","detail":"a.go"}`)
	roundTrip(t, ProviderFailure{Kind: ProviderFatal, Message: "m"}, `{"kind":"fatal","message":"m"}`)
}

// JSON.stringify writes '<', '>', '&', U+2028 and U+2029 raw, and so does
// MarshalJSON. An encoder that does not HTML-escape (the repository's
// convention for matching JSON.stringify) keeps '<', '>' and '&' raw; the
// encoding/json of this toolchain escapes U+2028 and U+2029 in a Marshaler's
// output whatever its settings, which jsstr.Stringify undoes.
func TestReviewResultJSONIsNotHTMLEscaped(t *testing.T) {
	r := ReviewResult{
		Findings: []ReviewFinding{{Severity: "minor", Summary: "a < b && c > d", Suggestion: ptr("x\u2028y\u2029z")}},
		Error:    ptr("<err> & more"), Note: ptr("note <n>"),
	}
	got, err := r.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	want := `{"findings":[{"severity":"minor","summary":"a < b && c > d","suggestion":"x` + "\u2028y\u2029z" + `"}],"blocking":[],"discarded":[],` +
		`"costUsd":0,"durationMs":0,"error":"<err> & more","note":"note <n>"}`
	if string(got) != want {
		t.Fatalf("\n got: %q\nwant: %q", got, want)
	}

	r.Findings[0].Suggestion = nil
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(r); err != nil {
		t.Fatal(err)
	}
	want = `{"findings":[{"severity":"minor","summary":"a < b && c > d"}],"blocking":[],"discarded":[],` +
		`"costUsd":0,"durationMs":0,"error":"<err> & more","note":"note <n>"}` + "\n"
	if got := buf.String(); got != want {
		t.Fatalf("\n got: %q\nwant: %q", got, want)
	}
}

func TestCriterionVerdictJSON(t *testing.T) {
	got, err := json.Marshal(CriterionVerdict{Criterion: "reads as a hammer", Verdict: VerdictNotMet, Saw: "a spoon", Files: []string{"a.png"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"criterion":"reads as a hammer","verdict":"not met","saw":"a spoon","files":["a.png"]}`; string(got) != want {
		t.Errorf("got %s, want %s", got, want)
	}
}
