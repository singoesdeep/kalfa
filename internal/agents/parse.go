package agents

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/types"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// ClaudeResult is the outcome of one `claude -p` run (src/agents/provider.ts).
type ClaudeResult struct {
	// Nil when the run reported no provider failure.
	ProviderFailure *types.ProviderFailure
	Text            string
	CostUsd         float64
	// "" when the run reported no session id.
	SessionID string
	// SDK result subtype: "success", "error_max_turns",
	// "error_during_execution", or "unparseable" when there was no result
	// object.
	Subtype string
	// True when the run did not complete its work — including running out of
	// turns or context. `claude -p` exits zero when it aborts this way, so the
	// exit code alone cannot say.
	Aborted bool
	// The run stopped at its --max-budget-usd.
	BudgetExceeded bool
}

// resultFields are the fields of the legacy non-stream result object, any
// one of which marks an object without a `type` as a result.
var resultFields = []string{"result", "structured_output", "subtype", "is_error", "total_cost_usd"}

// isResultObject: the stream's `type: "result"` line, or the legacy
// non-stream object, which has no `type` but carries at least one result
// field. A key counts as present even when its value is null.
func isResultObject(value any) bool {
	fields, ok := value.(map[string]any)
	if !ok {
		return false
	}
	typ, hasType := fields["type"]
	if hasType {
		return typ == "result"
	}
	for _, key := range resultFields {
		if _, ok := fields[key]; ok {
			return true
		}
	}
	return false
}

func unparseableResult(stdout string) ClaudeResult {
	// Keep the raw text rather than losing the worker's output entirely — but
	// without a result object the run did not finish normally, so it is an
	// abort, and its cost (the 0 here) is not known.
	return ClaudeResult{Text: jsstr.Trim(stdout), CostUsd: 0, Subtype: "unparseable", Aborted: true}
}

// ParseClaudeResult is parseClaudeResult: the one object `claude -p
// --output-format json` returns, or the result line of a stream-json
// transcript.
//
// Under --json-schema the answer is in structured_output, which is preferred
// over result and re-serialised as JSON.stringify does. A non-string result
// counts as "" and a non-number total_cost_usd as 0 (ADR 0176).
func ParseClaudeResult(stdout string) ClaudeResult {
	parsed, ok := parseJSON(stdout)
	if !ok || !isResultObject(parsed) {
		return unparseableResult(stdout)
	}
	fields := parsed.(map[string]any)

	// parsed.subtype ?? 'success'
	subtype := "success"
	subtypeIsSuccess := true
	if raw, ok := fields["subtype"]; ok && raw != nil {
		s, isString := raw.(string)
		subtypeIsSuccess = isString && s == "success"
		subtype = jsString(raw)
	}
	isError := fields["is_error"] == true

	var providerFailure *types.ProviderFailure
	if isError {
		messages := []any{fields["result"]}
		if errs, ok := fields["errors"].([]any); ok {
			messages = append(messages, errs...)
		}
		messages = append(messages, fields["terminal_reason"])
		providerFailure = ClassifyProviderFailure(messages...)
	}
	// A Claude terminal reason is a machine code for the associated result text.
	if providerFailure != nil {
		reason, reasonIsString := fields["terminal_reason"].(string)
		result, resultIsString := fields["result"].(string)
		if reasonIsString && providerFailure.Message == reason && resultIsString && jsstr.Trim(result) != "" {
			providerFailure = &types.ProviderFailure{Kind: providerFailure.Kind, Message: result}
		}
	}

	text := ""
	if s, ok := fields["result"].(string); ok {
		text = s
	}
	if raw, ok := fields["structured_output"]; ok && raw != nil {
		var top map[string]json.RawMessage
		if err := json.Unmarshal([]byte(stdout), &top); err == nil {
			if structured, err := jsstr.Stringify(top["structured_output"]); err == nil {
				text = structured
			}
		}
	}

	cost := 0.0
	if n, ok := fields["total_cost_usd"].(json.Number); ok {
		// JSON.parse reads an out-of-range literal as ±Infinity, as ParseFloat does.
		cost, _ = strconv.ParseFloat(string(n), 64)
	}

	sessionID := ""
	if s, ok := fields["session_id"].(string); ok {
		sessionID = s
	}

	return ClaudeResult{
		ProviderFailure: providerFailure,
		Text:            text,
		CostUsd:         cost,
		SessionID:       sessionID,
		Subtype:         subtype,
		Aborted:         isError || !subtypeIsSuccess,
		BudgetExceeded:  subtype == "error_max_budget_usd" && isStringValue(fields["subtype"]),
	}
}

func isStringValue(v any) bool {
	_, ok := v.(string)
	return ok
}

// jsString is JavaScript's String(value) for a value JSON.parse produced.
func jsString(value any) string {
	switch v := value.(type) {
	case nil:
		return "null"
	case string:
		return v
	case bool:
		if v {
			return "true"
		}
		return "false"
	case json.Number:
		f, _ := strconv.ParseFloat(string(v), 64)
		return validation.FormatNumber(f)
	case []any:
		parts := make([]string, len(v))
		for i, item := range v {
			// Array.prototype.join writes null and undefined as "".
			if item != nil {
				parts[i] = jsString(item)
			}
		}
		return strings.Join(parts, ",")
	default:
		return "[object Object]"
	}
}

// ToolEventsFromLine is toolEventsFromLine: the tool calls of one
// `--output-format stream-json` line, each with its name and one line
// describing what it was pointed at. Tool output and thinking blocks are
// never recorded.
func ToolEventsFromLine(line string) []types.ToolEvent {
	parsed, ok := parseJSON(line)
	if !ok {
		return []types.ToolEvent{}
	}
	if parsed == nil {
		// TODO(port): the TypeScript reads `(parsed).type` without a guard, so
		// a line of JSON `null` throws a TypeError out of the stream's line
		// handler. Ported as a panic (ADR 0177).
		panic("Cannot read properties of null (reading 'type')")
	}
	fields, ok := parsed.(map[string]any)
	if !ok || fields["type"] != "assistant" {
		return []types.ToolEvent{}
	}
	message, ok := fields["message"].(map[string]any)
	if !ok {
		return []types.ToolEvent{}
	}
	content, ok := message["content"].([]any)
	if !ok {
		return []types.ToolEvent{}
	}

	at := jsstr.ISOString(time.Now())
	events := []types.ToolEvent{}
	for _, item := range content {
		block, ok := item.(map[string]any)
		if !ok || block["type"] != "tool_use" {
			continue
		}
		name, ok := block["name"].(string)
		if !ok {
			continue
		}
		event := types.ToolEvent{At: at, Name: name}
		if detail := describeToolInput(block["input"]); detail != "" {
			event.Detail = &detail
		}
		events = append(events, event)
	}
	return events
}

// jsWhitespaceRun is JavaScript's /\s+/ (jsSpace is its \s).
var jsWhitespaceRun = regexp.MustCompile(jsSpace + `+`)

// describeToolInput: one line describing what a tool call was aimed at,
// never its result. "" when nothing describes it.
func describeToolInput(input any) string {
	fields, ok := input.(map[string]any)
	if !ok {
		// Arrays are objects in JavaScript too, but carry none of the keys.
		return ""
	}
	for _, key := range []string{"command", "file_path", "path", "pattern", "url", "description"} {
		value, ok := fields[key].(string)
		if ok && jsstr.Trim(value) != "" {
			oneLine := jsstr.Trim(jsWhitespaceRun.ReplaceAllString(value, " "))
			if jsstr.Len(oneLine) > 200 {
				return jsstr.Slice(oneLine, 0, 200) + "…"
			}
			return oneLine
		}
	}
	return ""
}

// ParseClaudeStream is parseClaudeStream: the result object out of a
// stream-json transcript. The last `type: "result"` line is parsed; without
// one the whole output is parsed as before.
func ParseClaudeStream(stdout string) ClaudeResult {
	lines := strings.Split(stdout, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := jsstr.Trim(lines[i])
		if !strings.HasPrefix(line, "{") {
			continue
		}
		parsed, ok := parseJSON(line)
		if !ok {
			// Not the result line; keep walking backwards.
			continue
		}
		if fields, ok := parsed.(map[string]any); ok && fields["type"] == "result" {
			return ParseClaudeResult(line)
		}
	}
	return ParseClaudeResult(stdout)
}

// DescribeAbort is describeAbort: an abort subtype in words the retry prompt
// can act on.
func DescribeAbort(subtype string) string {
	switch subtype {
	case "unparseable":
		return "the claude CLI ended without a result object, so the work cannot be taken as complete. " +
			"Its cost is unknown."
	case "error_max_turns":
		return "the worker ran out of turns before finishing — its work is incomplete. " +
			"Either the task is too large for one task, or max_turns is too low."
	case "error_during_execution":
		return "the worker hit an error partway through — its work is incomplete."
	case "error_max_budget_usd":
		return "the agent reached the cost budget it was given (--max-budget-usd) and was stopped — " +
			"its work is incomplete. The run or task cost ceiling is what set that budget."
	case "error_max_structured_output_retries":
		return "the agent could not produce output matching the required JSON schema, " +
			"and gave up after retrying."
	default:
		return `the worker ended with subtype "` + subtype + `" rather than completing.`
	}
}

// CodexMessageFromJsonl is codexMessageFromJsonl: the agent's final message
// out of a `codex exec --json` event log, and false when there is none. Only
// a fallback for when --output-last-message was not written.
func CodexMessageFromJsonl(stdout string) (string, bool) {
	text, found := "", false
	for _, line := range strings.Split(stdout, "\n") {
		if !strings.HasPrefix(jsstr.Trim(line), "{") {
			continue
		}
		parsed, ok := parseJSON(line)
		if !ok {
			// Not an event; skip it.
			continue
		}
		event, ok := parsed.(map[string]any)
		if !ok || event["type"] != "item.completed" {
			continue
		}
		item, ok := event["item"].(map[string]any)
		if !ok || (item["type"] != "agent_message" && item["item_type"] != "assistant_message") {
			continue
		}
		if s, ok := item["text"].(string); ok {
			text, found = s, true
		}
	}
	return text, found
}
