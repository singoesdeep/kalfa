package journal

import (
	"math"
	"strings"

	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// Describe is describe(event) from src/cli/watch.ts: one line for an event,
// or false where the TypeScript returns undefined because the event adds no
// information. event is a journal line decoded by encoding/json into
// map[string]any, so its numbers are float64.
//
// Every line matches the TypeScript byte for byte, including its oddities
// ("autopilot undefined started" for a missing chainId). The helpers below
// reproduce the JavaScript semantics the template literals rely on. Where
// the TypeScript throws on a mistyped field, Describe panics with V8's
// message (ADR 0196).
func Describe(event map[string]any) (string, bool) {
	e := jsEvent(event)
	where := ""
	if truthy(e.get("taskId")) {
		where = valueString(e.get("taskId"))
		if truthy(e.get("attempt")) {
			where += "/" + valueString(e.get("attempt"))
		}
	}
	typ, ok := event["type"].(string)
	if !ok {
		// switch (event.type) compares with ===, so no case matches.
		return "", false
	}

	switch typ {
	case "auto_start":
		return "autopilot " + e.text("chainId") + " started", true
	case "auto_round":
		line := "autopilot " + e.text("chainId") + " round " + valueString(e.get("round")) +
			" · run " + valueString(e.get("runId")) + " on " + e.text("branch")
		if p, ok := e.field("parentRunId"); ok && p != "" {
			line += " · follows " + p
		}
		return line, true
	case "auto_followup":
		return "autopilot " + e.text("chainId") + " planned " + valueString(e.get("tasksPlanned")) +
			" follow-up task(s) for " + valueString(e.get("runId")), true
	case "auto_end":
		line := "autopilot " + e.text("chainId") + " ended · " + e.text("reason")
		if b, ok := e.field("finalBranch"); ok && b != "" {
			line += " · " + b
		}
		return line, true
	case "auto_recovered":
		// kalfa auto --resume --if-needed (ADR 0319). Not in the TypeScript.
		line := "autopilot recovery · nothing to resume"
		if kind, ok := e.field("kind"); ok && kind != "" {
			id, _ := e.field(kind + "Id")
			line = "autopilot recovery · " + kind + " " + id + " " + e.fieldOr("found", "")
			if resumed, _ := event["resumed"].(bool); resumed {
				line += " · resuming"
			} else {
				line += " · nothing to resume"
			}
		}
		return line, true
	case "queue_start":
		return "queue " + e.text("queueId") + " started · " + valueString(e.get("goals")) + " pending goal(s)", true
	case "queue_goal":
		line := "queue " + e.text("queueId") + " · goal " + e.text("goalId") + " · " + e.text("phase")
		if r, ok := e.field("reason"); ok && r != "" {
			line += " — " + firstLine(r)
		}
		return line, true
	case "queue_end":
		return "queue " + e.text("queueId") + " ended · " + e.text("reason") + " · " +
			valueString(coalesce(e.get("done"), 0.0)) + " done, " +
			valueString(coalesce(e.get("failed"), 0.0)) + " failed · " + e.fieldOr("finalBranch", "no branch"), true
	case "run_start":
		line := "run started — " + valueString(coalesce(e.get("total"), "?")) + " tasks"
		if truthy(e.get("branch")) {
			line += " on " + valueString(e.get("branch"))
		}
		if w, ok := e.field("worktree"); ok && w != "" {
			line += " in " + w
		}
		return line, true
	case "setup_started":
		return "setup $ " + e.fieldOr("command", ""), true
	case "setup_failed":
		return "SETUP FAILED — " + firstLine(e.fieldOr("error", "")), true
	case "task_start":
		return where + " start — " + e.fieldOr("title", ""), true
	case "attempt_start":
		return where + " attempt " + valueString(coalesce(e.get("attempt"), 1.0)), true
	case "phase":
		line := where + " " + phaseLabel(e.get("phase"))
		if d, ok := e.field("detail"); ok && d != "" {
			line += " — " + d
		}
		return line, true
	case "command_started":
		command, ok := e.field("command")
		if !ok {
			command = e.fieldOr("name", "")
		}
		return where + " $ " + command, true
	case "command_finished":
		return where + " " + e.fieldOr("name", "") + " " + okWord(e.get("ok")), true
	case "agent_done":
		return where + " builder " + okWord(e.get("ok")), true
	case "gates_done":
		failed := failedGates(coalesce(e.get("results"), []any{}))
		if len(failed) == 0 {
			return where + " gates pass", true
		}
		return where + " gates FAIL — " + joinValues(failed, ", "), true
	case "review_done":
		if errText, ok := e.field("error"); ok && errText != "" {
			return where + " review ERROR " + jsstr.Slice(errText, 0, 80), true
		}
		return where + " review " + valueString(coalesce(e.get("blocking"), 0.0)) + " blocking", true
	case "review_claims_discarded":
		findings := coalesce(e.get("findings"), []any{})
		return where + " review " + valueString(lengthOf(findings)) + " finding(s) discarded — not supported by the diff", true
	case "agent_note":
		return where + " ! " + e.fieldOr("name", "") + ": " + e.fieldOr("note", ""), true
	case "chain_ancestor_missing":
		return where + " warning: ancestor run " + e.fieldOr("ancestor", "") +
			" has no readable state — counted as $0 toward the chain cap", true
	case "retry_decision":
		line := where + " retrying"
		if truthy(e.get("causedBy")) {
			line += " — evidence " + valueString(e.get("causedBy")) + "/"
		}
		return line, true
	case "task_done":
		line := where + " DONE"
		if truthy(e.get("commit")) {
			line += " " + jsstr.Slice(valueString(e.get("commit")), 0, 8)
		}
		return line, true
	case "task_blocked":
		return where + " BLOCKED — " + e.fieldOr("reason", ""), true
	case "task_skipped":
		return where + " SKIPPED — " + e.fieldOr("reason", ""), true
	case "plan_revised":
		changes := coalesce(e.get("changes"), []any{})
		return where + " plan revised (rev " + valueString(coalesce(e.get("revision"), "?")) + ") — " +
			valueString(lengthOf(changes)) + " change(s)", true
	case "replan_failed":
		return where + " replanning failed — dependents will be skipped", true
	// Parallel lanes. Every one names its task, so interleaved lines stay legible.
	case "task_worktree":
		return where + " worktree " + e.fieldOr("worktree", ""), true
	case "task_landed":
		over := coalesce(e.get("over"), []any{})
		line := where + " LANDED"
		if truthy(e.get("commit")) {
			line += " " + jsstr.Slice(valueString(e.get("commit")), 0, 8)
		}
		if toNumber(lengthOf(over)) > 0 {
			line += " on top of " + join(over, ", ", "over.join is not a function")
			if truthy(e.get("gatesRerun")) {
				line += " (gates re-run)"
			}
		}
		return line, true
	case "landing_conflict":
		with := join(coalesce(e.get("with"), []any{}), ", ", "(event.with ?? []).join is not a function")
		if with == "" {
			with = "landed work"
		}
		return where + " landing CONFLICT with " + with + " — retrying from the tip", true
	case "landing_reverted":
		return where + " landing REVERTED — gates failed on top of " +
			join(coalesce(e.get("with"), []any{}), ", ", "(event.with ?? []).join is not a function"), true
	case "task_interrupted":
		return where + " interrupted — left for a resume", true
	case "task_restarted":
		line := where + " restarted from the run tip — it was interrupted mid-task"
		if b, ok := e.field("parkedBranch"); ok && b != "" {
			line += "; its work is on " + b
		}
		return line, true
	// A lane waiting for one of policy.gate_slots before a heavy gate
	// (ADR 0312). Not in the TypeScript, which had no gate slots.
	case "gate_slot_wait":
		return prefixWhere(where) + "waiting for a gate slot for " + e.fieldOr("name", "") + " — " +
			validation.FormatNumber(toNumber(e.get("inUse"))) + " of " +
			validation.FormatNumber(toNumber(e.get("slots"))) + " in use", true
	case "gate_slot_acquired":
		waited := validation.FormatNumber(math.Round(toNumber(e.get("waitedMs"))/100) / 10)
		if !truthy(e.get("acquired")) {
			return prefixWhere(where) + "gave up waiting for a gate slot for " + e.fieldOr("name", "") +
				" after " + waited + "s", true
		}
		return prefixWhere(where) + "gate slot for " + e.fieldOr("name", "") + " after " + waited + "s", true
	// A heavy gate waiting for one of policy.machine_gate_slots, which every
	// Kalfa process of the user shares (ADR 0331). Not in the TypeScript.
	case "machine_slot_wait":
		return prefixWhere(where) + "waiting for a machine-wide gate slot for " + e.fieldOr("name", "") +
			" — held by " + e.fieldOr("heldBy", "an unknown holder"), true
	case "machine_slot_acquired":
		waited := validation.FormatNumber(math.Round(toNumber(e.get("waitedMs"))/100) / 10)
		if !truthy(e.get("acquired")) {
			return prefixWhere(where) + "gave up waiting for a machine-wide gate slot for " + e.fieldOr("name", "") +
				" after " + waited + "s", true
		}
		return prefixWhere(where) + "machine-wide gate slot for " + e.fieldOr("name", "") + " after " + waited + "s", true
	// A new lane or a heavy gate held while the machine has no room for it
	// (ADR 0314). Not in the TypeScript.
	case "load_wait":
		return prefixWhere(where) + loadSubject(e) + " waits for the machine: " + e.fieldOr("reason", ""), true
	case "load_admitted":
		waited := validation.FormatNumber(math.Round(toNumber(e.get("waitedMs"))/100) / 10)
		if !truthy(e.get("admitted")) {
			return prefixWhere(where) + loadSubject(e) + " gave up waiting for the machine after " + waited + "s", true
		}
		if truthy(e.get("underLoad")) {
			// ADR 0333: the bounded wait ran out and the gate started anyway.
			return prefixWhere(where) + loadSubject(e) + " started under load after waiting " + waited +
				"s (policy.gate_load_wait_max_ms): " + e.fieldOr("reason", ""), true
		}
		return prefixWhere(where) + loadSubject(e) + " admitted after " + waited + "s", true
	case "lane_failed":
		return where + " KALFA ERROR — " + e.fieldOr("error", ""), true
	case "provider_wait":
		line := prefixWhere(where) + "provider wait: " + e.text("provider") + ": " + e.text("message") +
			" — " + validation.FormatNumber(toNumber(e.get("waitMs"))/1000) + "s"
		if r, ok := e.field("retryAt"); ok && r != "" {
			line += ", retry at " + r
		}
		return line, true
	case "provider_unavailable":
		return prefixWhere(where) + e.text("reason"), true
	case "run_end":
		return "run finished", true
	}
	return "", false
}

// undefinedValue stands for JavaScript's undefined: a missing key, or a
// property a value does not have. It is distinct from nil, which is null.
type undefinedValue struct{}

var undefined = undefinedValue{}

// jsEvent reads an event's keys as JavaScript reads its properties.
type jsEvent map[string]any

// get is event[name]: the value, or undefined when the key is missing.
func (e jsEvent) get(name string) any {
	if v, ok := e[name]; ok {
		return v
	}
	return undefined
}

// field is the TypeScript's field(name): the value only when it is a
// string; ok is false where field returns undefined.
func (e jsEvent) field(name string) (string, bool) {
	s, ok := e[name].(string)
	return s, ok
}

// fieldOr is field(name) ?? fallback. An empty string is kept: only a
// non-string falls through.
func (e jsEvent) fieldOr(name, fallback string) string {
	if s, ok := e.field(name); ok {
		return s
	}
	return fallback
}

// text is `${field(name)}`: the string, or "undefined".
func (e jsEvent) text(name string) string {
	return e.fieldOr(name, "undefined")
}

// truthy is JavaScript truthiness for a decoded JSON value: "", 0, NaN,
// null, false and undefined are falsy; everything else, including an empty
// array or object, is truthy.
func truthy(v any) bool {
	switch x := v.(type) {
	case undefinedValue, nil:
		return false
	case bool:
		return x
	case float64:
		return x != 0 && !math.IsNaN(x)
	case string:
		return x != ""
	}
	return true
}

// coalesce is v ?? fallback: only null and undefined fall through.
func coalesce(v, fallback any) any {
	switch v.(type) {
	case undefinedValue, nil:
		return fallback
	}
	return v
}

// valueString is String(v) for a decoded JSON value. A number prints as
// JavaScript prints it; an array is its elements' String joined by ",",
// with null and undefined elements empty; an object is "[object Object]".
func valueString(v any) string {
	switch x := v.(type) {
	case undefinedValue:
		return "undefined"
	case nil:
		return "null"
	case bool:
		if x {
			return "true"
		}
		return "false"
	case float64:
		return validation.FormatNumber(x)
	case string:
		return x
	case []any:
		return joinValues(x, ",")
	}
	return "[object Object]"
}

// joinValues is Array.prototype.join: each element's String, with null and
// undefined written as "".
func joinValues(items []any, sep string) string {
	parts := make([]string, len(items))
	for i, item := range items {
		switch item.(type) {
		case undefinedValue, nil:
		default:
			parts[i] = valueString(item)
		}
	}
	return strings.Join(parts, sep)
}

// join is v.join(sep). Only an array has join; for anything else the
// TypeScript throws a TypeError with the given message, and so does this.
func join(v any, sep, message string) string {
	items, ok := v.([]any)
	if !ok {
		// TODO(port): the TypeScript throws here (ADR 0196).
		panic("TypeError: " + message)
	}
	return joinValues(items, sep)
}

// toNumber is Number(v): a number is itself; a string is read as
// JavaScript's Number reads it (jsstr.Number); true and false are 1 and 0;
// null is 0; undefined and an object are NaN; an array is the Number of its
// String.
func toNumber(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case string:
		return jsstr.Number(x)
	case bool:
		if x {
			return 1
		}
		return 0
	case nil:
		return 0
	case []any:
		return jsstr.Number(valueString(x))
	}
	return math.NaN()
}

// lengthOf is v.length for a value that is not null or undefined: an
// array's length, a string's length in UTF-16 units, an object's "length"
// key, and undefined for a number or boolean.
func lengthOf(v any) any {
	switch x := v.(type) {
	case []any:
		return float64(len(x))
	case string:
		return float64(jsstr.Len(x))
	case map[string]any:
		return jsEvent(x).get("length")
	}
	return undefined
}

// firstLine is s.split('\n')[0].
func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// okWord is `event['ok'] ? 'ok' : 'FAILED'`.
func okWord(v any) string {
	if truthy(v) {
		return "ok"
	}
	return "FAILED"
}

// prefixWhere is the provider lines' `${where ? `${where} ` : ""}`.
func prefixWhere(where string) string {
	if where == "" {
		return ""
	}
	return where + " "
}

// phaseLabel is PHASE_LABEL[phase] ?? String(phase). The label table is
// read by its own keys only, not Object.prototype names such as
// "constructor", as PriceFor does (ADR 0175).
func phaseLabel(phase any) string {
	key := valueString(phase)
	if label, ok := state.PhaseLabel[state.Phase(key)]; ok {
		return label
	}
	return key
}

// failedGates is results.filter((g) => !g.ok && !g.skipped).map((g) =>
// g.name). Only an array has filter, and reading a property of a null
// element throws; both panic as the TypeScript throws (ADR 0196).
func failedGates(results any) []any {
	items, ok := results.([]any)
	if !ok {
		// TODO(port): the TypeScript throws here (ADR 0196).
		panic("TypeError: results.filter is not a function")
	}
	var names []any
	for _, g := range items {
		if g == nil {
			// TODO(port): the TypeScript throws here (ADR 0196).
			panic("TypeError: Cannot read properties of null (reading 'ok')")
		}
		// A string, number, boolean or array has no ok, skipped or name.
		obj, _ := g.(map[string]any)
		gate := jsEvent(obj)
		if !truthy(gate.get("ok")) && !truthy(gate.get("skipped")) {
			names = append(names, gate.get("name"))
		}
	}
	return names
}

// loadSubject is what a load_wait or load_admitted held: "lane" or
// "gate <name>".
func loadSubject(e jsEvent) string {
	if e.fieldOr("kind", "") == "gate" {
		return "gate " + e.fieldOr("name", "")
	}
	return "lane"
}
