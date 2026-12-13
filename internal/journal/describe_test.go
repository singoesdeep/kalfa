package journal

import (
	"encoding/json"
	"strings"
	"testing"
)

// decode reads an event the way the journal is read: encoding/json into a
// map, so numbers are float64.
func decode(t *testing.T, line string) map[string]any {
	t.Helper()
	var event map[string]any
	if err := json.Unmarshal([]byte(line), &event); err != nil {
		t.Fatalf("decode %s: %v", line, err)
	}
	return event
}

func describeLine(t *testing.T, line string) (string, bool) {
	t.Helper()
	return Describe(decode(t, line))
}

// The 'event descriptions' cases of tests/watch.test.ts.
func TestDescribeEventDescriptions(t *testing.T) {
	t.Run("names the active phase in the operator's words", func(t *testing.T) {
		got, ok := describeLine(t, `{"at":"now","runId":"r1","type":"phase","taskId":"T5","attempt":2,"phase":"builder"}`)
		if !ok || !strings.Contains(got, "builder running") {
			t.Errorf("got %q, %v; want it to contain %q", got, ok, "builder running")
		}
	})

	t.Run("prints the command a gate is about to run", func(t *testing.T) {
		got, ok := describeLine(t, `{"at":"now","runId":"r1","type":"command_started","taskId":"T5","attempt":2,"name":"test","command":"godot --headless --run-tests"}`)
		if !ok || !strings.Contains(got, "godot --headless --run-tests") {
			t.Errorf("got %q, %v; want it to contain the command", got, ok)
		}
	})

	t.Run("renders a queue's start, goal phases and end", func(t *testing.T) {
		cases := []struct{ line, want string }{
			{`{"at":"now","runId":"q1","type":"queue_start","queueId":"q1","goals":3}`, "queue q1 started · 3 pending goal(s)"},
			{`{"at":"now","runId":"q1","type":"queue_goal","queueId":"q1","goalId":"G2","phase":"running"}`, "queue q1 · goal G2 · running"},
			{`{"at":"now","runId":"q1","type":"queue_goal","queueId":"q1","goalId":"G3","phase":"failed","reason":"the plan did not validate"}`,
				"queue q1 · goal G3 · failed — the plan did not validate"},
			{`{"at":"now","runId":"q1","type":"queue_end","queueId":"q1","reason":"no_pending","done":2,"failed":1,"costUsd":1.5,"finalBranch":"kalfa/20261207-120000"}`,
				"queue q1 ended · no_pending · 2 done, 1 failed · kalfa/20261207-120000"},
		}
		for _, c := range cases {
			if got, ok := describeLine(t, c.line); !ok || got != c.want {
				t.Errorf("Describe(%s) = %q, %v; want %q", c.line, got, ok, c.want)
			}
		}
	})

	t.Run("says nothing for events that add nothing", func(t *testing.T) {
		if got, ok := describeLine(t, `{"at":"now","runId":"r1","type":"artifact_failed"}`); ok {
			t.Errorf("got %q, want no line", got)
		}
	})
}

// TestDescribeJavaScriptSemantics pins mistyped and edge-case fields to what
// the TypeScript describe prints for them (each expectation was produced by
// running src/cli/watch.ts under tsx).
func TestDescribeJavaScriptSemantics(t *testing.T) {
	cases := []struct {
		line string
		want string // "" with none true means no line
		none bool
	}{
		{line: `{"type":"auto_start"}`, want: "autopilot undefined started"},
		{line: `{"type":"auto_round","chainId":5,"round":[1,null,2],"runId":null,"branch":"b","parentRunId":""}`, want: "autopilot undefined round 1,,2 · run null on b"},
		{line: `{"type":"auto_followup","tasksPlanned":{"a":1}}`, want: "autopilot undefined planned [object Object] follow-up task(s) for undefined"},
		{line: `{"type":"queue_start","queueId":"q","goals":1.5e21}`, want: "queue q started · 1.5e+21 pending goal(s)"},
		{line: `{"type":"queue_end","reason":"r","done":null,"failed":false,"finalBranch":""}`, want: "queue undefined ended · r · 0 done, false failed · "},
		{line: `{"type":"run_start","total":null,"branch":[],"worktree":""}`, want: "run started — ? tasks on "},
		{line: `{"type":"run_start","total":0,"branch":0}`, want: "run started — 0 tasks"},
		{line: `{"type":"attempt_start","taskId":"T1","attempt":0}`, want: "T1 attempt 0"},
		{line: `{"type":"attempt_start","taskId":[],"attempt":3}`, want: "/3 attempt 3"},
		{line: `{"type":"attempt_start","taskId":true,"attempt":"x"}`, want: "true/x attempt x"},
		{line: `{"type":"phase","taskId":"T1","phase":["builder"]}`, want: "T1 builder running"},
		{line: `{"type":"phase","taskId":"T1"}`, want: "T1 undefined"},
		{line: `{"type":"phase","taskId":"T1","phase":null,"detail":7}`, want: "T1 null"},
		// The one deliberate difference: the TypeScript prints the source of
		// Object.prototype.constructor here; the label table is read by its
		// own keys only (ADR 0175).
		{line: `{"type":"phase","taskId":"T1","phase":"constructor"}`, want: "T1 constructor"},
		{line: `{"type":"command_started","taskId":"T","command":"","name":"n"}`, want: "T $ "},
		{line: `{"type":"command_started","taskId":"T","command":3,"name":"n"}`, want: "T $ n"},
		{line: `{"type":"command_finished","taskId":"T","ok":[]}`, want: "T  ok"},
		{line: `{"type":"gates_done","results":[{"name":"a"},"str",5,{"name":null},{"name":["x","y"],"ok":0},{"name":{},"skipped":""}]}`, want: " gates FAIL — a, , , , x,y, [object Object]"},
		{line: `{"type":"gates_done","results":null}`, want: " gates pass"},
		{line: `{"type":"review_done","blocking":null,"error":""}`, want: " review 0 blocking"},
		{line: `{"type":"review_claims_discarded","findings":"héllo😀"}`, want: " review 7 finding(s) discarded — not supported by the diff"},
		{line: `{"type":"review_claims_discarded","findings":{"length":"7"}}`, want: " review 7 finding(s) discarded — not supported by the diff"},
		{line: `{"type":"review_claims_discarded","findings":5}`, want: " review undefined finding(s) discarded — not supported by the diff"},
		{line: `{"type":"plan_revised","revision":null,"changes":{}}`, want: " plan revised (rev ?) — undefined change(s)"},
		{line: `{"type":"retry_decision","taskId":"T","causedBy":0}`, want: "T retrying"},
		{line: `{"type":"task_done","commit":123456789012}`, want: " DONE 12345678"},
		{line: `{"type":"task_done","commit":true}`, want: " DONE true"},
		{line: `{"type":"task_landed","over":{"length":0},"commit":""}`, want: " LANDED"},
		{line: `{"type":"task_landed","over":"","gatesRerun":true}`, want: " LANDED"},
		{line: `{"type":"task_landed","over":[null,1,"z"],"gatesRerun":1}`, want: " LANDED on top of , 1, z (gates re-run)"},
		{line: `{"type":"landing_conflict","with":[null]}`, want: " landing CONFLICT with landed work — retrying from the tip"},
		{line: `{"type":"landing_conflict","with":null}`, want: " landing CONFLICT with landed work — retrying from the tip"},
		{line: `{"type":"landing_reverted"}`, want: " landing REVERTED — gates failed on top of "},
		{line: `{"type":"provider_wait"}`, want: "provider wait: undefined: undefined — NaNs"},
		{line: `{"type":"provider_wait","waitMs":" 1500 "}`, want: "provider wait: undefined: undefined — 1.5s"},
		{line: `{"type":"provider_wait","waitMs":""}`, want: "provider wait: undefined: undefined — 0s"},
		{line: `{"type":"provider_wait","waitMs":true,"retryAt":""}`, want: "provider wait: undefined: undefined — 0.001s"},
		{line: `{"type":"provider_wait","waitMs":null}`, want: "provider wait: undefined: undefined — 0s"},
		{line: `{"type":"provider_wait","waitMs":[2500]}`, want: "provider wait: undefined: undefined — 2.5s"},
		{line: `{"type":"provider_wait","waitMs":"0x10"}`, want: "provider wait: undefined: undefined — 0.016s"},
		{line: `{"type":"provider_wait","waitMs":"abc"}`, want: "provider wait: undefined: undefined — NaNs"},
		{line: `{"type":"provider_wait","waitMs":0.00001}`, want: "provider wait: undefined: undefined — 1e-8s"},
		{line: `{"type":"provider_unavailable","taskId":0}`, want: "undefined"},
		{line: `{"type":"queue_goal","reason":"\nrest"}`, want: "queue undefined · goal undefined · undefined — "},
		{line: `{"type":5}`, none: true},
		{line: `{"type":"run_end","taskId":"x"}`, want: "run finished"},
		{line: `{"type":"constructor"}`, none: true},
	}
	for _, c := range cases {
		got, ok := describeLine(t, c.line)
		if c.none {
			if ok {
				t.Errorf("Describe(%s) = %q, want no line", c.line, got)
			}
			continue
		}
		if !ok || got != c.want {
			t.Errorf("Describe(%s) = %q, %v; want %q", c.line, got, ok, c.want)
		}
	}
}

// TestDescribePanicsWhereTypeScriptThrows pins ADR 0196: a field the
// TypeScript calls an array method on, or reads a property of null in,
// panics with V8's TypeError message.
func TestDescribePanicsWhereTypeScriptThrows(t *testing.T) {
	cases := []struct{ line, want string }{
		{`{"type":"gates_done","results":"x"}`, "TypeError: results.filter is not a function"},
		{`{"type":"gates_done","results":[null]}`, "TypeError: Cannot read properties of null (reading 'ok')"},
		{`{"type":"task_landed","over":"ab"}`, "TypeError: over.join is not a function"},
		{`{"type":"task_landed","over":{"length":2}}`, "TypeError: over.join is not a function"},
		{`{"type":"landing_conflict","with":"x"}`, "TypeError: (event.with ?? []).join is not a function"},
		{`{"type":"landing_reverted","with":{}}`, "TypeError: (event.with ?? []).join is not a function"},
	}
	for _, c := range cases {
		func() {
			defer func() {
				if r := recover(); r != c.want {
					t.Errorf("Describe(%s) panicked with %v, want %q", c.line, r, c.want)
				}
			}()
			got, ok := describeLine(t, c.line)
			t.Errorf("Describe(%s) = %q, %v; want a panic", c.line, got, ok)
		}()
	}
}

// describedTypes is every event type Describe has a case for. Until the
// cutover (ADR 0307) a test read describe() in src/cli/watch.ts and required
// its case labels to equal this list; they did at commit 6a692f3, the last
// commit with the TypeScript, so the list is now the frozen record of them.
var describedTypes = []string{
	"auto_start", "auto_round", "auto_followup", "auto_end",
	"queue_start", "queue_goal", "queue_end",
	"run_start", "setup_started", "setup_failed",
	"task_start", "attempt_start", "phase",
	"command_started", "command_finished", "agent_done", "gates_done",
	"review_done", "review_claims_discarded", "agent_note", "chain_ancestor_missing",
	"retry_decision", "task_done", "task_blocked", "task_skipped",
	"plan_revised", "replan_failed",
	"task_worktree", "task_landed", "landing_conflict", "landing_reverted",
	"task_interrupted", "task_restarted", "lane_failed",
	"provider_wait", "provider_unavailable", "run_end",
}

func TestDescribeHandlesEveryTypeScriptEventType(t *testing.T) {
	seen := map[string]bool{}
	for _, typ := range describedTypes {
		if seen[typ] {
			t.Errorf("describedTypes lists %q twice", typ)
		}
		seen[typ] = true
	}
	if got, ok := Describe(map[string]any{"type": "no_such_event"}); ok {
		t.Errorf("Describe returned %q for an unknown event type", got)
	}
	// The TypeScript-generated golden still pins the list: the generator
	// failed unless every type describe() handled had an event in
	// events.jsonl, so the types the golden gives a line are exactly those.
	golden := goldenDescribedTypes(t)
	for typ := range golden {
		if !seen[typ] {
			t.Errorf("the journal golden describes %q, which describedTypes does not list", typ)
		}
	}
	for typ := range seen {
		if !golden[typ] {
			t.Errorf("describedTypes lists %q, which the journal golden does not describe", typ)
		}
	}
	for _, typ := range describedTypes {
		if _, ok := Describe(map[string]any{"type": typ}); !ok {
			t.Errorf("describedTypes lists %q but Describe returns no line for it", typ)
		}
	}
}

// auto_recovered is Go's own event (ADR 0319): `kalfa auto --resume
// --if-needed` saying what it found.
func TestDescribeAutoRecovered(t *testing.T) {
	for _, c := range []struct {
		event map[string]any
		want  string
	}{
		{map[string]any{"type": "auto_recovered", "kind": "chain", "chainId": "c1", "found": "crashed", "resumed": true},
			"autopilot recovery · chain c1 crashed · resuming"},
		{map[string]any{"type": "auto_recovered", "kind": "queue", "queueId": "q1", "found": "ended", "resumed": false},
			"autopilot recovery · queue q1 ended · nothing to resume"},
		{map[string]any{"type": "auto_recovered", "found": "none", "resumed": false},
			"autopilot recovery · nothing to resume"},
	} {
		if got, ok := Describe(c.event); !ok || got != c.want {
			t.Errorf("Describe(%v) = %q, %v, want %q", c.event, got, ok, c.want)
		}
	}
}
