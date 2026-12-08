package agents

import (
	"encoding/json"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/types"
)

// The JSON inputs below are what JSON.stringify writes for the TypeScript
// tests' object literals, key order included.

// tests/provider.test.ts: describe('parseClaudeResult').
func TestParseClaudeResult(t *testing.T) {
	t.Run("reads text, cost and session id from a successful run", func(t *testing.T) {
		result := ParseClaudeResult(`{"result":"did the thing","total_cost_usd":0.42,"session_id":"abc","subtype":"success","is_error":false}`)
		if result.Text != "did the thing" || result.CostUsd != 0.42 || result.SessionID != "abc" || result.Aborted {
			t.Fatalf("got %+v", result)
		}
	})

	t.Run("treats running out of turns as an abort, not a success", func(t *testing.T) {
		result := ParseClaudeResult(`{"result":"partial","subtype":"error_max_turns","is_error":true}`)
		if !result.Aborted || result.Subtype != "error_max_turns" {
			t.Fatalf("got %+v", result)
		}
	})

	t.Run("treats an error subtype as an abort even when is_error is absent", func(t *testing.T) {
		if result := ParseClaudeResult(`{"result":"x","subtype":"error_during_execution"}`); !result.Aborted {
			t.Fatalf("got %+v", result)
		}
	})

	t.Run("treats is_error as an abort even when the subtype says success", func(t *testing.T) {
		if result := ParseClaudeResult(`{"result":"x","subtype":"success","is_error":true}`); !result.Aborted {
			t.Fatalf("got %+v", result)
		}
	})

	t.Run("defaults a missing subtype to success rather than failing the task", func(t *testing.T) {
		if result := ParseClaudeResult(`{"result":"x"}`); result.Aborted {
			t.Fatalf("got %+v", result)
		}
	})

	t.Run("keeps unparseable output as text instead of losing the work", func(t *testing.T) {
		result := ParseClaudeResult("not json")
		if result.Text != "not json" || result.Subtype != "unparseable" {
			t.Fatalf("got %+v", result)
		}
		// An abort: without a result object the run did not finish normally (R5).
		if !result.Aborted {
			t.Fatalf("got %+v", result)
		}
	})
}

const (
	streamInit      = `{"type":"system","subtype":"init","session_id":"s1"}`
	streamAssistant = `{"type":"assistant","message":{"content":[{"type":"text","text":"working on it"}]}}`
)

// tests/provider.test.ts: describe('parseClaudeStream').
func TestParseClaudeStream(t *testing.T) {
	t.Run("keeps the text of a transcript with no result line, as an abort", func(t *testing.T) {
		stdout := streamInit + "\n" + streamAssistant + "\n"
		result := ParseClaudeStream(stdout)
		if !result.Aborted || result.Subtype != "unparseable" || result.Text != strings.TrimSpace(stdout) {
			t.Fatalf("got %+v", result)
		}
	})

	t.Run("treats a transcript of only a system/init event as an abort of unknown cost", func(t *testing.T) {
		result := ParseClaudeStream(streamInit + "\n")
		if !result.Aborted || result.Subtype != "unparseable" || result.Text != streamInit || result.CostUsd != 0 {
			t.Fatalf("got %+v", result)
		}
	})

	t.Run("still accepts the legacy non-stream { result } object", func(t *testing.T) {
		got := ParseClaudeStream(`{"result":"legacy","total_cost_usd":0.1}`)
		want := ClaudeResult{Text: "legacy", CostUsd: 0.1, Subtype: "success", Aborted: false}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("handles a normal result line exactly as before", func(t *testing.T) {
		resultLine := `{"type":"result","subtype":"success","is_error":false,"result":"done","total_cost_usd":0.25,"session_id":"s1"}`
		got := ParseClaudeStream(streamInit + "\n" + streamAssistant + "\n" + resultLine + "\n")
		want := ClaudeResult{Text: "done", CostUsd: 0.25, SessionID: "s1", Subtype: "success", Aborted: false}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})
}

// tests/provider.test.ts: describe('AgentInvoker: a claude run with no
// result object') runs a stand-in CLI through AgentInvoker, which is not
// ported yet; its parsing half is covered by TestParseClaudeStream.

// tests/provider.test.ts: describe('describeAbort').
func TestDescribeAbort(t *testing.T) {
	t.Run("explains max turns in terms the retry can act on", func(t *testing.T) {
		text := DescribeAbort("error_max_turns")
		if !strings.Contains(text, "incomplete") || !regexp.MustCompile(`too large|max_turns`).MatchString(text) {
			t.Fatalf("got %q", text)
		}
	})

	t.Run("says a run with no result object is incomplete and of unknown cost, in two sentences", func(t *testing.T) {
		want := "the claude CLI ended without a result object, so the work cannot be taken as complete. " +
			"Its cost is unknown."
		if got := DescribeAbort("unparseable"); got != want {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("falls back to naming an unrecognised subtype", func(t *testing.T) {
		if got := DescribeAbort("error_something_new"); !strings.Contains(got, "error_something_new") {
			t.Fatalf("got %q", got)
		}
	})
}

// The remaining texts, byte for byte from src/agents/provider.ts.
func TestDescribeAbortTexts(t *testing.T) {
	cases := map[string]string{
		"error_max_turns":                     "the worker ran out of turns before finishing — its work is incomplete. Either the task is too large for one task, or max_turns is too low.",
		"error_during_execution":              "the worker hit an error partway through — its work is incomplete.",
		"error_max_budget_usd":                "the agent reached the cost budget it was given (--max-budget-usd) and was stopped — its work is incomplete. The run or task cost ceiling is what set that budget.",
		"error_max_structured_output_retries": "the agent could not produce output matching the required JSON schema, and gave up after retrying.",
		"error_something_new":                 `the worker ended with subtype "error_something_new" rather than completing.`,
	}
	for subtype, want := range cases {
		if got := DescribeAbort(subtype); got != want {
			t.Errorf("DescribeAbort(%q) = %q, want %q", subtype, got, want)
		}
	}
}

// tests/claude-args.test.ts: describe('parseClaudeResult: structured output').
func TestParseClaudeResultStructuredOutput(t *testing.T) {
	findings := `{"findings":[{"severity":"major","summary":"off by one","file":"a.ts","line":3,"suggestion":null,"claim":"other"}]}`

	t.Run("prefers structured_output over the prose in result", func(t *testing.T) {
		parsed := ParseClaudeResult(`{"type":"result","subtype":"success","result":"Here is my review.","structured_output":` + findings + `}`)
		var got, want any
		if err := json.Unmarshal([]byte(parsed.Text), &got); err != nil {
			t.Fatalf("text %q is not JSON: %v", parsed.Text, err)
		}
		if err := json.Unmarshal([]byte(findings), &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %s, want %s", parsed.Text, findings)
		}
		// The TypeScript also feeds the text to parseReviewPayload; the review
		// package is not ported yet, so that half cannot apply here.
	})

	t.Run("keeps result when there is no structured output", func(t *testing.T) {
		if got := ParseClaudeResult(`{"result":"plain"}`).Text; got != "plain" {
			t.Fatalf("got %q", got)
		}
		if got := ParseClaudeResult(`{"result":"plain","structured_output":null}`).Text; got != "plain" {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("finds it in a stream-json transcript too", func(t *testing.T) {
		stdout := `{"type":"system","subtype":"init"}` + "\n" +
			`{"type":"result","subtype":"success","result":"","structured_output":{"findings":[]},"total_cost_usd":0.01}`
		parsed := ParseClaudeStream(stdout)
		if parsed.Text != `{"findings":[]}` || parsed.CostUsd != 0.01 {
			t.Fatalf("got %+v", parsed)
		}
	})

	t.Run("recognises the budget stop and says what set the budget", func(t *testing.T) {
		parsed := ParseClaudeResult(`{"subtype":"error_max_budget_usd","is_error":true,"total_cost_usd":0.5}`)
		if !parsed.Aborted || !parsed.BudgetExceeded {
			t.Fatalf("got %+v", parsed)
		}
		if !strings.Contains(DescribeAbort("error_max_budget_usd"), "budget") {
			t.Fatal("budget text does not mention the budget")
		}
		if !strings.Contains(DescribeAbort("error_max_structured_output_retries"), "schema") {
			t.Fatal("structured output text does not mention the schema")
		}
	})
}

// Values the TypeScript leaves open or that fall out of JSON.parse; see ADR
// 0176. Expected texts were printed by node.
func TestParseClaudeResultEdges(t *testing.T) {
	t.Run("structured output keeps its key order", func(t *testing.T) {
		if got := ParseClaudeResult(`{"structured_output":{"b":1,"a":[2]}}`).Text; got != `{"b":1,"a":[2]}` {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("structured output is re-serialised as JSON.stringify does", func(t *testing.T) {
		got := ParseClaudeResult(` {"structured_output": {"x": 1.0, "2": "\u0001", "1": true}} `).Text
		if got != `{"1":true,"2":"\u0001","x":1}` {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("a null type is not a legacy result object", func(t *testing.T) {
		if got := ParseClaudeResult(`{"type":null,"result":"x"}`); got.Subtype != "unparseable" || !got.Aborted {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("a null field still marks a legacy result object", func(t *testing.T) {
		got := ParseClaudeResult(`{"result":null}`)
		want := ClaudeResult{Text: "", CostUsd: 0, Subtype: "success"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})
	t.Run("a null subtype is success", func(t *testing.T) {
		if got := ParseClaudeResult(`{"subtype":null}`); got.Aborted || got.Subtype != "success" {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("an empty subtype is kept and is an abort", func(t *testing.T) {
		if got := ParseClaudeResult(`{"subtype":""}`); !got.Aborted || got.Subtype != "" {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("a non-string subtype is its String() and an abort", func(t *testing.T) {
		if got := ParseClaudeResult(`{"subtype":5}`); !got.Aborted || got.Subtype != "5" {
			t.Fatalf("got %+v", got)
		}
		if got := ParseClaudeResult(`{"subtype":["success"]}`); !got.Aborted || got.Subtype != "success" {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("a non-string result and a non-number cost count as empty and zero", func(t *testing.T) {
		got := ParseClaudeResult(`{"result":7,"total_cost_usd":"0.5","session_id":3}`)
		want := ClaudeResult{Subtype: "success"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})
	t.Run("an empty session id is absent", func(t *testing.T) {
		if got := ParseClaudeResult(`{"result":"x","session_id":""}`); got.SessionID != "" {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("an array or a primitive is not a result object", func(t *testing.T) {
		for _, in := range []string{`[{"result":"x"}]`, `"x"`, `null`, `5`} {
			if got := ParseClaudeResult(in); got.Subtype != "unparseable" {
				t.Errorf("%s: got %+v", in, got)
			}
		}
	})
	t.Run("unparseable text is trimmed as JavaScript trims", func(t *testing.T) {
		if got := ParseClaudeResult("\u00a0 oops \ufeff\n").Text; got != "oops" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("the provider failure is classified only on an error result", func(t *testing.T) {
		got := ParseClaudeResult(`{"subtype":"error_during_execution","is_error":true,"result":"x","errors":["API Error: 529 overloaded"]}`)
		want := &types.ProviderFailure{Kind: types.ProviderTransient, Message: "API Error: 529 overloaded"}
		if !reflect.DeepEqual(got.ProviderFailure, want) {
			t.Fatalf("got %+v", got.ProviderFailure)
		}
	})
}

// tests/observability.test.ts: describe('claude stream parsing'). The
// file's other describes (Redactor, ArtifactStore, renderer) test the
// journal and state packages: G3/state material, not ported here.
func TestClaudeStreamParsing(t *testing.T) {
	t.Run("pulls tool calls out of an assistant line", func(t *testing.T) {
		events := ToolEventsFromLine(`{"type":"assistant","message":{"content":[{"type":"text","text":"let me check"},{"type":"tool_use","name":"Bash","input":{"command":"npm test"}},{"type":"tool_use","name":"Edit","input":{"file_path":"src/a.ts"}}]}}`)
		var got []string
		for _, e := range events {
			detail := ""
			if e.Detail != nil {
				detail = *e.Detail
			}
			got = append(got, e.Name+" "+detail)
		}
		if want := []string{"Bash npm test", "Edit src/a.ts"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("reports nothing for lines that are not assistant turns", func(t *testing.T) {
		if got := ToolEventsFromLine(`{"type":"system","subtype":"init"}`); len(got) != 0 || got == nil {
			t.Fatalf("got %#v", got)
		}
		if got := ToolEventsFromLine("not json at all"); len(got) != 0 || got == nil {
			t.Fatalf("got %#v", got)
		}
	})

	t.Run("takes cost and result from the final result line", func(t *testing.T) {
		stdout := `{"type":"system","subtype":"init"}` + "\n" +
			`{"type":"assistant","message":{"content":[]}}` + "\n" +
			`{"type":"result","subtype":"success","result":"done","total_cost_usd":0.42}`
		parsed := ParseClaudeStream(stdout)
		if parsed.Text != "done" || parsed.CostUsd != 0.42 || parsed.Aborted {
			t.Fatalf("got %+v", parsed)
		}
	})

	t.Run("still detects an aborted run in the stream", func(t *testing.T) {
		if got := ParseClaudeStream(`{"type":"result","subtype":"error_max_turns","result":"partial"}`); !got.Aborted {
			t.Fatalf("got %+v", got)
		}
	})

	t.Run("falls back to whole-output parsing when no result line arrived", func(t *testing.T) {
		// An older CLI, or a stream cut off mid-flight. Losing the run entirely
		// would be worse than reading what is there.
		if got := ParseClaudeStream(`{"result":"plain json output"}`).Text; got != "plain json output" {
			t.Fatalf("got %q", got)
		}
	})
}

func TestToolEventsFromLineDetails(t *testing.T) {
	line := func(input string) string {
		return `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"T","input":` + input + `}]}}`
	}
	detail := func(t *testing.T, input string) *string {
		t.Helper()
		events := ToolEventsFromLine(line(input))
		if len(events) != 1 {
			t.Fatalf("got %d events", len(events))
		}
		return events[0].Detail
	}

	t.Run("collapses JavaScript whitespace runs and trims", func(t *testing.T) {
		// node: 'a\u00a0 \t\nb\ufeffc\u0085d'.replace(/\s+/g, ' ') is
		// "a b c\u0085d": U+0085 is not JavaScript whitespace.
		got := detail(t, `{"command":" a\u00a0 \t\nb\ufeffc\u0085d "}`)
		if got == nil || *got != "a b c\u0085d" {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("takes the first describing key in order", func(t *testing.T) {
		got := detail(t, `{"description":"d","path":"p","command":"  "}`)
		if got == nil || *got != "p" {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("cuts past 200 UTF-16 units and adds an ellipsis", func(t *testing.T) {
		got := detail(t, `{"command":"`+strings.Repeat("x", 201)+`"}`)
		if got == nil || *got != strings.Repeat("x", 200)+"…" {
			t.Fatalf("got %v", got)
		}
		exact := detail(t, `{"command":"`+strings.Repeat("x", 200)+`"}`)
		if exact == nil || *exact != strings.Repeat("x", 200) {
			t.Fatalf("got %v", exact)
		}
	})
	t.Run("an astral character across the cut leaves half a pair", func(t *testing.T) {
		// node: ('a'.repeat(199) + '😀b').slice(0, 200) ends in a lone high
		// surrogate, which Node writes as U+FFFD (ADR 0159).
		got := detail(t, `{"command":"`+strings.Repeat("a", 199)+`😀b"}`)
		if got == nil || *got != strings.Repeat("a", 199)+"\uFFFD…" {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("no detail without a describing string", func(t *testing.T) {
		for _, input := range []string{`null`, `"npm test"`, `["npm test"]`, `{"command":5}`, `{}`} {
			if got := detail(t, input); got != nil {
				t.Errorf("%s: got %q", input, *got)
			}
		}
	})
	t.Run("skips blocks that are not named tool uses", func(t *testing.T) {
		got := ToolEventsFromLine(`{"type":"assistant","message":{"content":[null,"x",{"type":"tool_use"},{"type":"tool_use","name":1},{"type":"thinking","name":"T"}]}}`)
		if len(got) != 0 {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("a JSON null line throws, as the TypeScript does", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Fatal("did not panic")
			}
		}()
		ToolEventsFromLine("null")
	})
}

// tests/provider-unavailable.test.ts: describe('provider diagnostics').
func TestParseClaudeStreamProviderFailure(t *testing.T) {
	t.Run("uses the Claude terminal reason only on an error result", func(t *testing.T) {
		got := ParseClaudeStream(`{"type":"result","terminal_reason":"rate_limit","result":"Try again later","is_error":true}`).ProviderFailure
		want := &types.ProviderFailure{Kind: "transient", Message: "Try again later"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
		if got := ParseClaudeStream(`{"type":"result","terminal_reason":"rate_limit","result":"Try again later","is_error":false}`).ProviderFailure; got != nil {
			t.Fatalf("got %+v", got)
		}
	})
}

// tests/codex-cost.test.ts: describe('codex exec --json').
func TestCodexMessageFromJsonl(t *testing.T) {
	t.Run("can recover the final message from the event log when no answer file exists", func(t *testing.T) {
		log := strings.Join([]string{
			`{"type":"item.completed","item":{"id":"1","type":"agent_message","text":"first"}}`,
			`{"type":"item.completed","item":{"id":"2","type":"command_execution","command":"ls"}}`,
			`{"type":"item.completed","item":{"id":"3","type":"agent_message","text":"{\"findings\":[]}"}}`,
			`{"type":"turn.completed","usage":{"input_tokens":1,"cached_input_tokens":0,"output_tokens":1,"reasoning_output_tokens":7}}`,
		}, "\n")
		if got, ok := CodexMessageFromJsonl(log); !ok || got != `{"findings":[]}` {
			t.Fatalf("got %q, %v", got, ok)
		}
		if got, ok := CodexMessageFromJsonl("plain text"); ok {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("an empty message is still a message", func(t *testing.T) {
		got, ok := CodexMessageFromJsonl(`{"type":"item.completed","item":{"item_type":"assistant_message","text":""}}`)
		if !ok || got != "" {
			t.Fatalf("got %q, %v", got, ok)
		}
	})
}
