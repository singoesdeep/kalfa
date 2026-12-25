package cli

// Turning the run's event stream into something a human reads
// (src/cli/render.ts).
//
// Three modes, one stream. The default answers "where is it now?" in a line
// per transition; --verbose adds the commands, the builder's tool calls and
// the gates' live output; --jsonl steps out of the way entirely and hands
// the raw events to whatever is consuming them.
//
// Everything that gets shortened here names the file holding the long
// version. A summary that cannot be checked is worse than no summary — a
// live run once reported `review 2 blocking` and a truncated cause, and the
// operator had no way to reach the reviewer's actual words.

import (
	"encoding/json"
	"os"
	"strings"
	"time"

	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/review"
	"github.com/singoesdeep/kalfa/internal/runner"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// renderOptions is RenderOptions. A nil write is process.stdout.write; a
// nil now is the clock, read only for the `at` of a --jsonl line.
type renderOptions struct {
	verbose bool
	jsonl   bool
	write   func(string)
	now     func() time.Time
}

func renderSeconds(ms float64) string { return jsstr.ToFixed(ms/1000, 1) + "s" }

// eventObject is `{type, ...fields}` in its JSON form: what the TypeScript
// event object is, so that the renderer reads the same values whichever Go
// types the runner built them from (ADR 0258).
func eventObject(event runner.Event) (*jsstr.Object, error) {
	obj := jsstr.NewObject()
	obj.Set("type", event.Type)
	for _, f := range event.Fields {
		v, err := jsstr.FromGo(f.Value)
		if err != nil {
			return nil, err
		}
		obj.Set(f.Key, v)
	}
	return obj, nil
}

// createRenderer is createRenderer: a function that prints each runner
// event as opts asks. An event whose fields encoding/json cannot marshal
// prints nothing; the runner has already failed writing it to the journal.
func createRenderer(opts renderOptions) func(runner.Event) {
	out := opts.write
	if out == nil {
		out = func(text string) { _, _ = os.Stdout.WriteString(text) }
	}
	now := opts.now
	if now == nil {
		now = time.Now
	}

	if opts.jsonl {
		return func(event runner.Event) {
			// Raw subprocess output is a firehose and is already on disk under
			// the attempt directory; it is only in the stream at all for
			// --verbose.
			if event.Type == "output" && !opts.verbose {
				return
			}
			line := jsstr.NewObject()
			line.Set("at", jsstr.ISOString(now()))
			obj, err := eventObject(event)
			if err != nil {
				return
			}
			for _, key := range obj.Keys() {
				v, _ := obj.Get(key)
				line.Set(key, v)
			}
			out(jsstr.Encode(line) + "\n")
		}
	}

	// With parallel lanes, lines from several tasks interleave, and an
	// indented "  gate  test  FAIL" no longer belongs to the task printed
	// above it. So every line a task event produces is tagged with the task.
	// One at a time, the output is exactly what it always was.
	lanes := false
	tag := ""
	write := func(text string) {
		if !lanes || tag == "" {
			out(text)
			return
		}
		out(prefixLines(text, "["+tag+"] "))
	}

	return func(event runner.Event) {
		if event.Type == "output" && !opts.verbose {
			return // prints nothing, and the next event sets its own tag
		}
		obj, err := eventObject(event)
		if err != nil {
			return
		}
		e := renderEvent{obj}
		tag = ""
		if id, ok := e.get("taskId"); ok {
			tag, _ = id.(string)
		}
		switch event.Type {
		case "run_start":
			lanes = e.numOr("parallel", 1) > 1
			text := e.text("total") + " tasks"
			if e.truthy("branch") {
				text += " on branch " + e.text("branch")
			}
			write(text + "\n")
			if lanes {
				write("up to " + e.text("parallel") + " at once, each in its own worktree — lines are tagged [task]\n")
			}
			if e.truthy("workDir") {
				write("working in " + e.text("workDir") + "\n")
			}
			if e.truthy("runDir") {
				write("artifacts in " + e.text("runDir") + "/\n")
			}
			write("\n")

		case "task_start":
			task := e.object("task")
			write("[" + validation.FormatNumber(e.num("index")+1) + "/" + e.text("total") + "] " +
				task.text("id") + ": " + task.text("title") + "\n")

		case "setup":
			if !e.has("ok") {
				write("setup [" + validation.FormatNumber(e.num("index")+1) + "/" + e.text("total") + "] $ " + e.text("command") + "\n")
				break
			}
			ok := e.truthy("ok")
			text := "setup    "
			if ok {
				text += "ok"
			} else {
				exit := "?"
				if e.present("exitCode") {
					exit = e.text("exitCode")
				}
				text += "FAILED (exit " + exit + ")"
			}
			if e.has("durationMs") {
				text += "  " + renderSeconds(e.num("durationMs"))
			}
			if !ok && e.truthy("stdoutPath") {
				text += "  " + e.text("stdoutPath")
			}
			write(text + "\n")

		case "attempt_start":
			if e.num("attempt") > 1 {
				write("  retry " + e.text("attempt") + "/" + e.text("max") + "\n")
			}

		case "phase":
			// The line that was missing entirely: between "builder ok" and the
			// first gate result there used to be minutes of silence in which a
			// watcher could not tell work from a hang.
			label := "undefined"
			if phase, ok := e.get("phase"); ok {
				if s, isString := phase.(string); isString {
					if l, known := state.PhaseLabel[state.Phase(s)]; known {
						label = l
					}
				}
			}
			text := "  · " + label
			if e.truthy("detail") {
				text += " — " + e.text("detail")
			}
			write(text + "\n")

		case "command_start":
			// Gate commands print always: "gate project-check FAIL" is useless
			// without the command, and the operator's first move is to run it.
			// Agent command lines are long and only interesting under --verbose.
			if e.str("phase") == "gate" || opts.verbose {
				text := "    $ " + e.text("command")
				if e.truthy("pid") {
					text += "  [pid " + e.text("pid") + "]"
				}
				write(text + "\n")
			}

		case "command_end":
			if opts.verbose && e.truthy("stdoutPath") {
				write("    output " + e.text("stdoutPath") + "\n")
			}

		case "tool_event":
			if opts.verbose {
				tool := e.object("tool")
				text := "    " + tool.text("name")
				if tool.truthy("detail") {
					text += "  " + tool.text("detail")
				}
				write(text + "\n")
			}

		case "output":
			if opts.verbose {
				write(indent(e.text("chunk"), "    | "))
			}

		case "agent_done":
			ok := e.truthy("ok")
			text := "  builder  " + okOr(ok, "ok", "FAILED") + "  " + renderSeconds(e.num("durationMs"))
			if e.num("costUsd") > 0 {
				text += "  " + statusUsd(e.num("costUsd"))
			}
			if e.num("toolCalls") > 0 {
				text += "  " + e.text("toolCalls") + " tool calls"
			}
			write(text + "\n")
			if !ok && e.truthy("error") {
				write("           " + firstLineOf(e.text("error")) + "\n")
			}
			// Said once, where it matters: silence from this provider is the
			// CLI's limitation and not evidence that the worker stalled.
			if !e.truthy("toolEventsSupported") && opts.verbose {
				where := "its stdout artifact"
				if e.present("stdoutPath") {
					where = e.text("stdoutPath")
				}
				write("           this provider reports no tool activity — see " + where + "\n")
			}

		case "gates_done":
			for _, gate := range e.objects("results") {
				if gate.truthy("skipped") {
					continue
				}
				ok := gate.truthy("ok")
				text := "  gate     " + padEnd(gate.text("name"), 10) + " " + okOr(ok, "pass", "FAIL") +
					"  " + renderSeconds(gate.num("durationMs"))
				if !ok && gate.truthy("stdoutPath") {
					text += "  " + gate.text("stdoutPath")
				}
				write(text + "\n")
			}

		// A held gate or lane used to be silent here: the wait was only in
		// the journal, and a run waiting on another Kalfa process's gate
		// looked like a hang.
		case "gate_slot_wait":
			write("  · waiting for a gate slot for " + e.text("name") + " — " + e.text("inUse") + " of " + e.text("slots") + " in use\n")

		case "machine_slot_wait":
			held := "an unknown holder"
			if e.truthy("heldBy") {
				held = e.text("heldBy")
			}
			write("  · waiting for the machine-wide gate slot for " + e.text("name") + " — held by " + held + "\n")

		case "machine_slot_acquired":
			if e.truthy("acquired") {
				write("  · got the machine-wide gate slot for " + e.text("name") + " after " + renderSeconds(e.num("waitedMs")) + "\n")
			}

		case "load_wait":
			subject := "lane"
			if e.str("kind") == "gate" {
				subject = "gate " + e.text("name")
			}
			write("  · " + subject + " waits for the machine: " + e.text("reason") + "\n")

		case "load_admitted":
			if e.truthy("underLoad") {
				write("  · gate " + e.text("name") + " started under load after " + renderSeconds(e.num("waitedMs")) + ": " + e.text("reason") + "\n")
			}

		case "worker_committed":
			write("  ! the worker committed its own work — undone so the gates and reviewer can see it\n")

		case "retrying":
			write("  cause    " + e.text("reason") + "\n")
			if e.truthy("causedBy") {
				write("           evidence " + e.text("causedBy") + "/\n")
			}

		case "protected_touched":
			write("  ! touched tests/checks: " + e.join("files", ", ") + " — flagged for review\n")

		// Printed before the review line it belongs to reads "clean", so the
		// absence of a blocker is never mistaken for the absence of a claim.
		case "claims_discarded":
			findings := e.findings("findings")
			write("  ! " + validation.FormatNumber(float64(len(findings))) +
				" review finding(s) discarded — git does not support them\n")
			for _, line := range review.FormatDiscarded(findings) {
				write("           " + line + "\n")
			}

		case "agent_note":
			write("  ! " + e.text("name") + ": " + e.text("note") + "\n")

		case "second_opinion":
			write("  review   blocking — asking once more before discarding the work\n")

		case "review_done":
			if e.truthy("error") {
				text := "  review   ERROR  " + jsstr.Slice(e.text("error"), 0, 120)
				if e.truthy("rawPath") {
					text += "\n           full response " + e.text("rawPath")
				}
				write(text + "\n")
			} else {
				text := "  review   "
				if e.num("blocking") > 0 {
					text += e.text("blocking") + " blocking"
				} else {
					text += "clean"
				}
				plural := "s"
				if f, ok := e.get("findings"); ok && isNumber(f, 1) {
					plural = ""
				}
				text += " (" + e.text("findings") + " finding" + plural + ")"
				if e.truthy("findingsPath") {
					text += "  " + e.text("findingsPath")
				}
				write(text + "\n")
			}
			for _, finding := range e.findings("details") {
				write(renderFinding(finding, opts.verbose))
			}

		case "task_done":
			if e.str("status") == "done" {
				// On a resume this is the only line a finished task prints, so
				// it has to name the task: a column of bare "-> done" tells you
				// nothing.
				text := "  -> " + e.text("taskId") + " done"
				if e.truthy("commit") {
					text += " " + jsstr.Slice(e.text("commit"), 0, 8)
				}
				write(text + "\n\n")
			} else {
				reason := ""
				if e.present("reason") {
					reason = e.text("reason")
				}
				write("  -> " + strings.ToUpper(e.text("status")) + ": " + reason + "\n")
				if e.truthy("artifactsDir") {
					write("     evidence " + e.text("artifactsDir") + "/\n")
				}
				write("\n")
			}

		case "plan_revised":
			write("  plan revised (rev " + e.text("revision") + ") after " + e.text("after") + " — " +
				e.text("total") + " tasks now\n")
			if e.truthy("summary") {
				write("     " + e.text("summary") + "\n")
			}
			for _, change := range e.objects("changes") {
				target := change.text("task")
				if into, ok := change.get("into"); ok {
					if items, isArray := into.([]any); isArray && len(items) > 0 {
						target = change.text("task") + " -> " + change.join("into", ", ")
					}
				}
				dep := ""
				if change.truthy("dep") {
					dep = " (dep " + change.text("dep") + ")"
				}
				write("     " + change.text("kind") + " " + target + dep + ": " + change.text("why") + "\n")
			}
			for _, line := range e.array("warnings") {
				write("     " + jsValueString(line) + "\n")
			}
			write("\n")

		case "chain_ancestor_missing":
			write("warning: ancestor run " + e.text("runId") +
				" has no readable state — it counts as $0 toward max_chain_cost_usd\n")

		case "replan_failed":
			write("  replanning after " + e.text("after") + " failed — dependents will be skipped\n")
			write("     " + firstLineOf(e.text("error")) + "\n\n")

		case "landed":
			text := "  landed   " + jsstr.Slice(e.text("commit"), 0, 8)
			if len(e.array("over")) > 0 {
				text += " — rebased onto " + e.join("over", ", ")
				if e.truthy("gatesRerun") {
					text += ", gates re-run on the result"
				}
			} else {
				text += " — fast-forward"
			}
			write(text + "\n")

		case "landing_failed":
			with := e.join("with", ", ")
			if with == "" {
				with = "work that landed"
			}
			if e.str("kind") == "conflict" {
				text := "  ! conflicts with " + with
				if files := e.array("files"); len(files) > 0 {
					text += " in " + e.join("files", ", ")
				}
				write(text + " — retrying from the new tip\n")
			} else {
				text := "  ! gates failed on top of " + with + " — reverted"
				if e.truthy("revert") {
					text += " (" + jsstr.Slice(e.text("revert"), 0, 8) + ")"
				}
				write(text + ", retrying from the new tip\n")
			}

		case "task_restarted":
			text := e.text("taskId") +
				" was interrupted mid-task — its worktree is discarded and it restarts from the run tip"
			if e.truthy("parkedBranch") {
				text += "\n  its unfinished work is on " + e.text("parkedBranch")
			}
			write(text + "\n")

		case "provider_wait":
			text := "provider wait: " + e.text("provider") + ": " + e.text("message") + " — " +
				validation.FormatNumber(e.num("waitMs")/1000) + "s"
			if e.truthy("retryAt") {
				text += ", retry at " + e.text("retryAt")
			} else {
				text += ", wait limit reached at end of wait"
			}
			write(text + "\n")

		case "provider_unavailable":
			write(e.text("reason") + "\n")

		case "run_end":
		}
	}
}

// renderFinding is renderFinding: a finding, at the length the mode allows.
//
// Truncating a reviewer's reasoning to one line is how a false blocker
// becomes unanswerable, so --verbose prints it whole and the default says
// where the whole thing is.
func renderFinding(finding types.ReviewFinding, verbose bool) string {
	where := ""
	if finding.File != nil && *finding.File != "" {
		where = " " + *finding.File
		if finding.Line != nil && *finding.Line != 0 {
			where += ":" + validation.FormatNumber(float64(*finding.Line))
		}
	}
	head := "           [" + finding.Severity + "]" + where + " "
	if !verbose {
		summary := collapseSpace(finding.Summary)
		if jsstr.Len(summary) > 100 {
			summary = jsstr.Slice(summary, 0, 100) + "…"
		}
		return head + summary + "\n"
	}
	var parts []string
	if finding.Summary != "" {
		parts = append(parts, finding.Summary)
	}
	if finding.Suggestion != nil && *finding.Suggestion != "" {
		parts = append(parts, "suggested fix: "+*finding.Suggestion)
	}
	return head + "\n" + indent(strings.Join(parts, "\n"), "             ") + "\n"
}

// indent is indent(text, prefix): trailing whitespace dropped, every line
// prefixed, and one newline at the end.
func indent(text, prefix string) string {
	lines := strings.Split(jsstr.TrimEnd(text), "\n")
	for i, line := range lines {
		lines[i] = prefix + line
	}
	return strings.Join(lines, "\n") + "\n"
}

// collapseSpace is s.replace(/\s+/g, ' ') with JavaScript's \s.
func collapseSpace(s string) string {
	var b strings.Builder
	inSpace := false
	for _, r := range s {
		if jsstr.IsSpace(r) {
			if !inSpace {
				b.WriteByte(' ')
			}
			inSpace = true
			continue
		}
		inSpace = false
		b.WriteRune(r)
	}
	return b.String()
}

// isLineTerminator is JavaScript's LineTerminator: what `.` does not match
// and what `^` follows under the m flag.
func isLineTerminator(r rune) bool {
	return r == '\n' || r == '\r' || r == ' ' || r == ' '
}

// prefixLines is text.replace(/^(?=.)/gm, prefix): prefix at the start of
// every line that is not empty.
func prefixLines(text, prefix string) string {
	var b strings.Builder
	lineStart := true
	for _, r := range text {
		if lineStart && !isLineTerminator(r) {
			b.WriteString(prefix)
		}
		b.WriteRune(r)
		lineStart = isLineTerminator(r)
	}
	return b.String()
}

// padEnd is s.padEnd(width) in UTF-16 code units.
func padEnd(s string, width int) string {
	if n := jsstr.Len(s); n < width {
		return s + strings.Repeat(" ", width-n)
	}
	return s
}

func okOr(ok bool, yes, no string) string {
	if ok {
		return yes
	}
	return no
}

// firstLineOf is s.split('\n')[0].
func firstLineOf(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// isNumber reports whether v is the JSON number n.
func isNumber(v any, n float64) bool {
	num, ok := v.(json.Number)
	if !ok {
		return false
	}
	f, err := num.Float64()
	return err == nil && f == n
}

// jsValueString is `${v}` for a value in jsstr.Parse's form.
func jsValueString(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		if x {
			return "true"
		}
		return "false"
	case json.Number:
		f, err := x.Float64()
		if err != nil {
			return x.String()
		}
		return validation.FormatNumber(f)
	case string:
		return x
	case []any:
		parts := make([]string, len(x))
		for i, item := range x {
			if item != nil {
				parts[i] = jsValueString(item)
			}
		}
		return strings.Join(parts, ",")
	}
	return "[object Object]"
}

// renderEvent reads an event, or an object nested in one, with JavaScript
// semantics: a missing key is undefined.
type renderEvent struct {
	obj *jsstr.Object
}

func (e renderEvent) get(key string) (any, bool) {
	if e.obj == nil {
		return nil, false
	}
	return e.obj.Get(key)
}

// has is `e[key] !== undefined`.
func (e renderEvent) has(key string) bool {
	_, ok := e.get(key)
	return ok
}

// present is `e[key] != null`: what `??` keeps.
func (e renderEvent) present(key string) bool {
	v, ok := e.get(key)
	return ok && v != nil
}

func (e renderEvent) truthy(key string) bool {
	v, ok := e.get(key)
	if !ok {
		return false
	}
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case json.Number:
		f, err := x.Float64()
		return err != nil || f != 0
	}
	return true
}

// text is `${e[key]}`.
func (e renderEvent) text(key string) string {
	v, ok := e.get(key)
	if !ok {
		return "undefined"
	}
	return jsValueString(v)
}

// str is e[key] when it is a string, for comparisons.
func (e renderEvent) str(key string) string {
	v, _ := e.get(key)
	s, _ := v.(string)
	return s
}

// num is e[key] as a number; NaN-free: anything else is 0.
func (e renderEvent) num(key string) float64 {
	v, _ := e.get(key)
	if n, ok := v.(json.Number); ok {
		f, _ := n.Float64()
		return f
	}
	return 0
}

// numOr is e[key] ?? fallback for a number.
func (e renderEvent) numOr(key string, fallback float64) float64 {
	if !e.present(key) {
		return fallback
	}
	return e.num(key)
}

func (e renderEvent) object(key string) renderEvent {
	v, _ := e.get(key)
	obj, _ := v.(*jsstr.Object)
	return renderEvent{obj}
}

func (e renderEvent) array(key string) []any {
	v, _ := e.get(key)
	items, _ := v.([]any)
	return items
}

func (e renderEvent) objects(key string) []renderEvent {
	items := e.array(key)
	out := make([]renderEvent, 0, len(items))
	for _, item := range items {
		obj, _ := item.(*jsstr.Object)
		out = append(out, renderEvent{obj})
	}
	return out
}

// join is e[key].join(sep).
func (e renderEvent) join(key, sep string) string {
	items := e.array(key)
	parts := make([]string, len(items))
	for i, item := range items {
		if item != nil {
			parts[i] = jsValueString(item)
		}
	}
	return strings.Join(parts, sep)
}

// findings reads e[key] as review findings. The runner emits them as
// []types.ReviewFinding, so the round trip loses nothing; a value that is
// not one reads as none.
func (e renderEvent) findings(key string) []types.ReviewFinding {
	v, ok := e.get(key)
	if !ok || v == nil {
		return nil
	}
	var findings []types.ReviewFinding
	if err := json.Unmarshal([]byte(jsstr.Encode(v)), &findings); err != nil {
		return nil
	}
	return findings
}
