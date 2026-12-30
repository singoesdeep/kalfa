package planning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// Replanning: consulting the planner again when a task blocks.
//
// Without it a blocked task takes every task that declared a dependency on it
// down with it, whether or not the dependency was real, and the plan that was
// wrong at task 4 is still wrong at task 5. The planner is the one agent that
// can say "this task was impossible as written, here it is rewritten" or "T6
// never needed T4".
//
// It is consulted with the same constraint as `kalfa plan` — read-only, its
// output validated before anything is written, errors fed back verbatim, at
// most three tries — plus the ones a mid-run revision needs:
//
//   - history is immutable. Done tasks cannot be changed, re-declared or
//     depended on differently; tasks that already ran in this run cannot be
//     edited; a rewritten task gets a NEW id, so `T4` in the journal always
//     means the task that blocked.
//   - nothing may depend on the task that blocked, or on one that was dropped.
//   - a revision changes the work, not the checks on it: `gates` and `review`
//     cannot be altered, so "rewrite T4 without the failing gate" is refused.
//     Neither can what a non-build task makes and is judged by: its kind,
//     output, criteria, size and headings (ADR 0339).
//   - every change carries a one-line reason, and Kalfa checks the list
//     against its own diff of the plan: a change the planner did not declare is
//     a validation error, not a silent edit.
//
// This file holds the pure half of src/plan/replan.ts. requestRevision is in
// request.go; ReplanHost and replanAfterBlock are in afterblock.go.

// ReplanChange is one line of a revision (src/types.ts), shared with the run
// record.
type ReplanChange = state.ReplanChange

// RetiredTask is a task a revision took out of the plan, shared with the run
// record.
type RetiredTask = state.RetiredTask

// changeKinds is ChangeSchema's kind enum, in order.
var changeKinds = []string{"rewrite", "split", "drop", "edit", "remove_dep", "add"}

var changeKeys = []string{"kind", "task", "into", "dep", "why"}
var payloadKeys = []string{"summary", "tasks", "changes"}

const missingWhy = "every change needs a one-line `why`"

// PayloadChange is one parsed entry of a revision payload's `changes`
// (ChangeSchema). Into and Dep are nil when absent; Why is already
// collapsed to one line.
type PayloadChange struct {
	Kind string
	Task string
	Into []string
	Dep  *string
	Why  string
}

// RevisionPayload is a parsed RevisionPayloadSchema: what the planner
// answers with.
type RevisionPayload struct {
	// One sentence: what the planner decided.
	Summary string
	// The revised REMAINING tasks — never the done ones.
	Tasks   []plan.Task
	Changes []PayloadChange
}

// oneLine is s.replace(/\s+/g, ' ').trim() with JavaScript's \s.
func oneLine(s string) string {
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
	return jsstr.Trim(b.String())
}

type payloadParser struct {
	issues []validation.Issue
}

func (p *payloadParser) add(issue validation.Issue) { p.issues = append(p.issues, issue) }

// str is z.string(), with an optional min length.
func (p *payloadParser) str(v any, present bool, path []string, minLen int) (string, bool) {
	if !present {
		p.add(validation.Required(path))
		return "", false
	}
	s, ok := v.(string)
	if !ok {
		p.add(validation.InvalidType(path, "string", validation.Kind(v)))
		return "", false
	}
	if minLen > 0 && validation.StringLength(s) < minLen {
		p.add(validation.StringTooShort(path, minLen))
	}
	return s, true
}

func (p *payloadParser) change(v any, path []string) PayloadChange {
	obj, ok := validation.AsObject(v)
	if !ok {
		p.add(validation.InvalidType(path, "object", validation.Kind(v)))
		return PayloadChange{}
	}
	var c PayloadChange

	kindPath := validation.Join(path, "kind")
	if kind, present := obj["kind"]; !present {
		p.add(validation.Required(kindPath))
	} else if s, ok := kind.(string); ok && slices.Contains(changeKinds, s) {
		c.Kind = s
	} else {
		p.add(validation.InvalidEnum(kindPath, changeKinds, kind))
	}

	task, present := obj["task"]
	c.Task, _ = p.str(task, present, validation.Join(path, "task"), 1)

	if into, present := obj["into"]; present {
		intoPath := validation.Join(path, "into")
		if arr, ok := into.([]any); !ok {
			p.add(validation.InvalidType(intoPath, "array", validation.Kind(into)))
		} else {
			c.Into = make([]string, 0, len(arr))
			for i, el := range arr {
				s, _ := p.str(el, true, validation.Join(intoPath, validation.Index(i)), 0)
				c.Into = append(c.Into, s)
			}
		}
	}

	if dep, present := obj["dep"]; present {
		if s, ok := p.str(dep, true, validation.Join(path, "dep"), 0); ok {
			c.Dep = &s
		}
	}

	// z.string().transform(collapse).pipe(z.string().min(1, missingWhy))
	whyPath := validation.Join(path, "why")
	why, present := obj["why"]
	if s, ok := p.str(why, present, whyPath, 0); ok {
		c.Why = oneLine(s)
		if validation.StringLength(c.Why) < 1 {
			p.add(validation.Custom(whyPath, missingWhy))
		}
	}

	if extra := validation.UnknownKeys(obj, changeKeys); len(extra) > 0 {
		p.add(validation.UnrecognizedKeys(path, extra))
	}
	return c
}

// ParseRevisionPayload validates a decoded reply as RevisionPayloadSchema
// does (a strict object; `summary` defaults to ""). It returns every issue
// zod would, in zod's order; the payload is only meaningful when there are
// none.
func ParseRevisionPayload(raw any) (RevisionPayload, []validation.Issue) {
	p := &payloadParser{}
	obj, ok := validation.AsObject(raw)
	if !ok {
		p.add(validation.InvalidType(nil, "object", validation.Kind(raw)))
		return RevisionPayload{}, p.issues
	}
	var payload RevisionPayload

	if summary, present := obj["summary"]; present {
		payload.Summary, _ = p.str(summary, true, []string{"summary"}, 0)
	}

	tasksPath := []string{"tasks"}
	if tasks, present := obj["tasks"]; !present {
		p.add(validation.Required(tasksPath))
	} else if arr, ok := tasks.([]any); !ok {
		p.add(validation.InvalidType(tasksPath, "array", validation.Kind(tasks)))
	} else {
		payload.Tasks = make([]plan.Task, 0, len(arr))
		for i, el := range arr {
			t, issues := plan.ParseTask(el, validation.Join(tasksPath, validation.Index(i)))
			p.issues = append(p.issues, issues...)
			payload.Tasks = append(payload.Tasks, t)
		}
	}

	changesPath := []string{"changes"}
	if changes, present := obj["changes"]; !present {
		p.add(validation.Required(changesPath))
	} else if arr, ok := changes.([]any); !ok {
		p.add(validation.InvalidType(changesPath, "array", validation.Kind(changes)))
	} else {
		payload.Changes = make([]PayloadChange, 0, len(arr))
		for i, el := range arr {
			payload.Changes = append(payload.Changes, p.change(el, validation.Join(changesPath, validation.Index(i))))
		}
	}

	if extra := validation.UnknownKeys(obj, payloadKeys); len(extra) > 0 {
		p.add(validation.UnrecognizedKeys(nil, extra))
	}
	if len(p.issues) > 0 {
		return RevisionPayload{}, p.issues
	}
	return payload, nil
}

// DoneTask is a done task with the commit that landed it. Commit is empty
// when there is none.
type DoneTask struct {
	ID     string
	Title  string
	Commit string
}

// ReplanInput is what the planner is told, and what its answer is checked
// against. Empty strings and nil slices are the TypeScript's absent
// optionals.
type ReplanInput struct {
	Plan plan.Plan
	// The task that just blocked.
	Trigger plan.Task
	Reason  string
	// BLOCKED.md's account: gates, last feedback, worker report, stash.
	Detail string
	// Done tasks with the commit that landed each. Immutable.
	Done []DoneTask
	// Tasks that already ran in this run and did not finish (blocked
	// earlier, skipped). Carried into the revised plan unchanged; nothing new
	// may depend on them.
	Settled []string
	// Tasks being built right now in other parallel lanes. Carried over
	// unchanged like done ones and, unlike settled ones, may be depended on:
	// they may yet land.
	Running []string
	// Every id this run has a record of, plus every id an earlier revision
	// retired. A new task may not reuse one: the history under that name
	// belongs to the old task.
	UsedIDs []string
	// The SPEC's non-goals, when there is a SPEC.
	NonGoals string
}

// Revision is a validated revision and the plan assembled from it.
type Revision struct {
	Plan    plan.Plan
	Summary string
	Changes []ReplanChange
	// Tasks taken out of the plan: the trigger, and anything dropped.
	Retired []RetiredTask
	// The dependency-shape advice on the revised plan, for the log.
	Warnings []string
}

// ReplanAgent is replanAgent: the read-only agent that revises a plan
// mid-run.
func ReplanAgent(cfg config.Config) config.Agent {
	if cfg.Agents.Planner != nil {
		// An override is honoured, except where it would let the planner
		// write. The run's tree must be exactly as the block left it when the
		// plan is written.
		return ConfiguredPlannerAgent(&cfg, nil)
	}
	// plannerAgent is claude-only; a codex builder's model id means nothing
	// to it.
	builder := cfg.Agents.Builder
	var model *string
	if builder.Provider == "claude" && builder.Model != nil {
		m := *builder.Model
		model = &m
	}
	return ConfiguredPlannerAgent(&cfg, model)
}

// ExtractNonGoals is extractNonGoals: the Non-goals section of a SPEC, or
// ok false when it has none.
//
// Only that section is handed over. The rest of the SPEC is what the plan was
// already made from; the non-goals are what stop a revision from "fixing" a
// blocked task by widening its scope.
func ExtractNonGoals(spec string) (string, bool) {
	// spec.split(/\r?\n/): only a \r before a \n is part of the separator.
	lines := strings.Split(spec, "\n")
	for i := 0; i < len(lines)-1; i++ {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}
	start := -1
	for i, l := range lines {
		if isNonGoalsHeading(l) {
			start = i
			break
		}
	}
	if start == -1 {
		return "", false
	}
	level := hashRun(lines[start])
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		if isHeading(lines[i], level) {
			end = i
			break
		}
	}
	body := jsstr.Trim(strings.Join(lines[start:end], "\n"))
	if body == "" {
		return "", false
	}
	return body, true
}

// hashRun is the length of the run of '#' a line starts with.
func hashRun(l string) int {
	n := 0
	for n < len(l) && l[n] == '#' {
		n++
	}
	return n
}

// isHeading is new RegExp(`^#{1,${level}}\\s`).test(l): one to level '#'
// followed by a JavaScript white space character.
func isHeading(l string, level int) bool {
	n := hashRun(l)
	if n < 1 || n > level {
		return false
	}
	r, size := firstRune(l[n:])
	return size > 0 && jsstr.IsSpace(r)
}

// isNonGoalsHeading is /^#{1,6}\s.*non-?goals?/i.test(l). Written by hand
// rather than in RE2: JavaScript's \s and line terminators differ from RE2's,
// and without the u flag JavaScript's i flag folds only ASCII letters to the
// ones in this pattern (RE2 would also fold U+017F into s).
func isNonGoalsHeading(l string) bool {
	if !isHeading(l, 6) {
		return false
	}
	rest := l[hashRun(l):]
	_, size := firstRune(rest)
	rest = rest[size:]
	// `.` stops at a line terminator; \n was split off already.
	if i := strings.IndexFunc(rest, func(r rune) bool { return r == '\r' || r == 0x2028 || r == 0x2029 }); i != -1 {
		rest = rest[:i]
	}
	lower := asciiLower(rest)
	for i := 0; i+3 <= len(lower); i++ {
		if lower[i:i+3] != "non" {
			continue
		}
		after := lower[i+3:]
		after = strings.TrimPrefix(after, "-")
		if strings.HasPrefix(after, "goal") {
			return true
		}
	}
	return false
}

func firstRune(s string) (rune, int) {
	for _, r := range s {
		return r, len(string(r))
	}
	return 0, 0
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

// RemainingTasks is remainingTasks: the tasks the planner may revise — in
// the plan, not done, not yet run — in topological order. It reads only
// Plan, Trigger, Done, Settled and Running. The result is never nil.
func RemainingTasks(input ReplanInput) []plan.Task {
	done := map[string]bool{}
	for _, t := range input.Done {
		done[t.ID] = true
	}
	settled := map[string]bool{}
	for _, id := range input.Settled {
		settled[id] = true
	}
	for _, id := range input.Running {
		settled[id] = true
	}
	out := []plan.Task{}
	for _, t := range plan.TopoOrder(input.Plan) {
		if t.ID != input.Trigger.ID && !done[t.ID] && !settled[t.ID] {
			out = append(out, t)
		}
	}
	return out
}

// jsonText is JSON.stringify(v, null, indent) for a Go value: the text
// encoding/json gives, rewritten as JavaScript writes it.
func jsonText(v any, indent string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		panic("planning: cannot encode JSON: " + err.Error())
	}
	text, err := jsstr.StringifyIndent(buf.Bytes(), indent)
	if err != nil {
		panic("planning: cannot encode JSON: " + err.Error())
	}
	return text
}

const bt = "`"

// ReplanPrompt is replanPrompt, byte for byte. An empty repair is the
// TypeScript's absent one.
func ReplanPrompt(input ReplanInput, repair string) string {
	remaining := RemainingTasks(input)
	done := "(none)"
	if len(input.Done) > 0 {
		lines := make([]string, len(input.Done))
		for i, t := range input.Done {
			commit := ""
			if t.Commit != "" {
				commit = " (commit " + jsstr.Slice(t.Commit, 0, 8) + ")"
			}
			lines[i] = "- " + t.ID + ": " + t.Title + commit
		}
		done = strings.Join(lines, "\n")
	}
	settled := "(none)"
	if len(input.Settled) > 0 {
		settled = strings.Join(input.Settled, ", ")
	}
	nonGoals := ""
	if input.NonGoals != "" {
		nonGoals = "\n## Non-goals from the specification\nThese still hold. Do not get round a blocked task by widening its scope.\n\n" + input.NonGoals + "\n"
	}
	// Only said when there is something to say, so a one-at-a-time run's
	// prompt is exactly what it always was.
	runningBlock := ""
	if len(input.Running) > 0 {
		runningBlock = "\n## Running now, in parallel — immutable\n" + strings.Join(input.Running, ", ") + "\n" +
			"These are being built at this moment and may still land. You cannot change\n" +
			"or re-declare them. A remaining task MAY depend on them.\n"
	}
	repairBlock := ""
	if repair != "" {
		repairBlock = "\n## Your previous revision was rejected\n```\n" + repair + "\n```\nFix exactly these problems.\n"
	}
	detail := ""
	if input.Detail != "" {
		// TODO(port): ADR 0206. slice(0, 6000) counts UTF-16 units and can
		// split a surrogate pair; jsstr.Slice writes the half as U+FFFD, as
		// Node does.
		detail = "\nWhat the last attempt hit:\n```\n" + jsstr.Slice(input.Detail, 0, 6000) + "\n```\n"
	}
	used := strings.Join(input.UsedIDs, ", ")
	if used == "" {
		used = "(none)"
	}
	id := input.Trigger.ID

	return `You are revising a plan that Kalfa, an unattended build runner, is part-way
through executing. No human is present. Each task is built by a coding agent
that cannot ask questions, then gated (typecheck, tests) and reviewed.

A task has just BLOCKED: it used all its attempts and its work was stashed.
Without your revision, every task that declared a dependency on it is skipped.

## The goal
` + input.Plan.Goal + `
` + nonGoals + `
## Done — immutable
These are committed. You cannot change them, re-declare them or remove them.
` + done + `
` + runningBlock + `
## Already ran in this run and did not finish — immutable
` + settled + `
Nothing may depend on these.

## The task that blocked
` + "```" + `json
` + jsonText(input.Trigger, "  ") + `
` + "```" + `
Reason: ` + input.Reason + `
` + detail + `
## The remaining tasks, not yet run
` + "```" + `json
` + jsonText(remaining, "  ") + `
` + "```" + `
` + repairBlock + `
## Your job
Inspect the repository if it helps — you can read it, you cannot change it.
Work out WHY the task blocked: was it impossible as written, too big, or
blocked by an acceptance criterion the code cannot meet? Then revise the
remaining part of the plan so the run can continue.

You may:
- **rewrite** the blocked task. It MUST get a new id (e.g. ` + bt + id + `b` + bt + `): the old
  id names the attempt that failed, and history has to stay honest.
- **split** the blocked task into several new tasks, each with a new id.
- **drop** the blocked task, or a remaining one, when it should not be done.
- **edit** a remaining task's title, details, files, acceptance or deps.
- **remove_dep**: delete a dependency edge that was never real. Planners
  invent dependencies; a remaining task that does not actually need the
  blocked task's code should simply stop depending on it.
- **add** a new task, when the revision genuinely needs one.

You may NOT:
- change, re-declare or depend differently on a done task;
- depend on the blocked task, on a dropped task, or on a task listed as
  already ran;
- reuse an id this run has already used: ` + used + `;
- change any task's ` + bt + `gates` + bt + ` or ` + bt + `review` + bt + ` fields. A revision changes the work,
  not the checks on it.

Every change needs a one-line ` + bt + `why` + bt + `. Kalfa diffs your revision against the
current plan and rejects any change you did not declare.

Reply with ONLY this JSON, no prose, no code fence. ` + bt + `tasks` + bt + ` is the complete
revised list of REMAINING tasks (not the done ones) — what is not in it is
dropped:
{"summary":"one sentence on what you decided","tasks":[{"id":"` + id + `b","title":"...","details":"...","deps":[],"files":[],"acceptance":["..."]}],"changes":[{"kind":"rewrite","task":"` + id + `","into":["` + id + `b"],"why":"..."},{"kind":"remove_dep","task":"T6","dep":"` + id + `","why":"..."}]}`
}

// sameWork compares the fields that make up a task's work (workOf), for spotting an
// undeclared edit: JSON.stringify([title, details, files, acceptance,
// [...deps].sort()]) compared as text, which is the same as comparing the
// fields. Kind and output are compared as written, because sameProduct lets
// their spelling change; it refuses any change to the other product fields.
func sameWork(a, b plan.Task) bool {
	return a.Title == b.Title && a.Details == b.Details &&
		slices.Equal(a.Files, b.Files) && slices.Equal(a.Acceptance, b.Acceptance) &&
		slices.Equal(sortedCopy(a.Deps), sortedCopy(b.Deps)) &&
		a.Kind == b.Kind && a.Output == b.Output
}

func sortedCopy(s []string) []string {
	out := append([]string{}, s...)
	slices.Sort(out)
	return out
}

// sameChecks is same(a.gates, b.gates) && same(a.review, b.review), where
// same compares JSON.stringify text: absent differs from [] and from false.
func sameChecks(a, b plan.Task) bool {
	if (a.Gates == nil) != (b.Gates == nil) || !slices.Equal(a.Gates, b.Gates) {
		return false
	}
	if (a.Review == nil) != (b.Review == nil) {
		return false
	}
	return a.Review == nil || *a.Review == *b.Review
}

// checksText is JSON.stringify({ gates: task.gates, review: task.review }),
// absent keys left out.
func checksText(task plan.Task) string {
	o := jsstr.NewObject()
	if task.Gates != nil {
		gates := make([]any, len(task.Gates))
		for i, g := range task.Gates {
			gates[i] = g
		}
		o.Set("gates", gates)
	}
	if task.Review != nil {
		o.Set("review", *task.Review)
	}
	return jsstr.Encode(o)
}

// sameProduct is whether a revised task still makes what original did, in the
// same place, judged by the same criteria (ADR 0339). A task under a new id
// may keep having no output: its default path follows its id. Under the same
// id the path itself must hold, since a new title would move the default.
func sameProduct(task, original plan.Task) bool {
	sameOutput := task.ProductPath() == original.ProductPath() ||
		task.ID != original.ID && task.Output == "" && original.Output == ""
	return sameOutput && task.KindOrBuild() == original.KindOrBuild() &&
		slices.Equal(task.Criteria, original.Criteria) &&
		task.Size == original.Size && slices.Equal(task.Headings, original.Headings)
}

// productText is the JSON of the fields sameProduct holds revised to, for the
// planner: the original's, with its default output spelled out when revised
// has the same id, so an edit that moved it can pin it.
func productText(revised, original plan.Task) string {
	o := jsstr.NewObject()
	o.Set("kind", original.KindOrBuild())
	if original.Output != "" {
		o.Set("output", original.Output)
	} else if p := original.ProductPath(); p != "" && revised.ID == original.ID {
		o.Set("output", p)
	}
	set := func(key string, values []string) {
		if values == nil {
			return
		}
		list := make([]any, len(values))
		for i, v := range values {
			list[i] = v
		}
		o.Set(key, list)
	}
	set("criteria", original.Criteria)
	if original.Size != "" {
		o.Set("size", original.Size)
	}
	set("headings", original.Headings)
	return jsstr.Encode(o)
}

func setOf(ids []string) map[string]bool {
	m := make(map[string]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m
}

// ValidateRevision is validateRevision: it checks a planner's revision
// against everything it was not allowed to do, and assembles the full plan
// from it. ok false returns the errors, one per line.
//
// Pure. Errors are phrased for the planner, because they go back to it
// verbatim on the next try.
func ValidateRevision(input ReplanInput, raw any) (revision Revision, errs string, ok bool) {
	payload, issues := ParseRevisionPayload(raw)
	if len(issues) > 0 {
		return Revision{}, validation.FormatValidationErrors(issues), false
	}

	var problems []string
	trigger := input.Trigger
	doneIDs := map[string]bool{}
	for _, t := range input.Done {
		doneIDs[t.ID] = true
	}
	settled := setOf(input.Settled)
	running := setOf(input.Running)
	remaining := RemainingTasks(input)
	// new Map(remaining.map(...)): the last task wins on a repeated id.
	before := map[string]plan.Task{}
	for _, t := range remaining {
		before[t.ID] = t
	}
	out := payload.Tasks
	outIDs := map[string]bool{}
	for _, t := range out {
		outIDs[t.ID] = true
	}
	used := setOf(input.UsedIDs)

	for _, task := range out {
		_, wasRemaining := before[task.ID]
		if task.ID == trigger.ID {
			problems = append(problems,
				`tasks: "`+trigger.ID+`" is the task that blocked. A rewrite of it needs a new id (e.g. "`+trigger.ID+`b") so the history stays honest.`,
			)
		} else if doneIDs[task.ID] {
			problems = append(problems, `tasks: "`+task.ID+`" is done and cannot be changed or re-declared. Leave done tasks out — Kalfa carries them over.`)
		} else if settled[task.ID] {
			problems = append(problems, `tasks: "`+task.ID+`" already ran in this run and cannot be changed.`)
		} else if running[task.ID] {
			problems = append(problems,
				`tasks: "`+task.ID+`" is being built right now and cannot be changed or re-declared. Leave it out — Kalfa carries it over.`,
			)
		} else if !wasRemaining && used[task.ID] {
			problems = append(problems, `tasks: id "`+task.ID+`" was already used in this run. Pick an id that has not been used.`)
		}

		// The checks on the work are not the planner's to change. A task that
		// was not in the remaining plan (a new one) is held to the trigger's.
		var original *plan.Task
		if t, ok := before[task.ID]; ok {
			original = &t
		} else if task.ID != trigger.ID {
			original = &trigger
		}
		if original != nil && !sameChecks(task, *original) {
			problems = append(problems,
				`tasks: "`+task.ID+"\" changes `gates` or `review` (from "+checksText(*original)+"). "+
					"A revision may change the work, not the checks on it — leave both as they were.",
			)
		}
		if original != nil && !sameProduct(task, *original) {
			problems = append(problems,
				`tasks: "`+task.ID+"\" changes `kind`, `output`, `criteria`, `size` or `headings`. "+
					"A revision may not change what a task makes, where it goes or what it is judged by — use "+
					productText(task, *original)+".",
			)
		}

		for _, dep := range task.Deps {
			if dep == trigger.ID {
				problems = append(problems, `tasks: "`+task.ID+`" depends on "`+dep+`", which blocked. It can never be satisfied — drop the dependency or depend on its replacement.`)
			} else if settled[dep] {
				problems = append(problems, `tasks: "`+task.ID+`" depends on "`+dep+`", which already ran in this run and did not finish.`)
			} else if !doneIDs[dep] && !outIDs[dep] && !running[dep] {
				problems = append(problems, `tasks: "`+task.ID+`" depends on "`+dep+`", which is neither done nor in your revised tasks.`)
			}
		}
	}

	for _, change := range payload.Changes {
		if doneIDs[change.Task] {
			problems = append(problems, `changes: "`+change.Task+`" is done and cannot be changed.`)
		} else if running[change.Task] {
			problems = append(problems, `changes: "`+change.Task+`" is being built right now and cannot be changed.`)
		}
	}

	// Kalfa's own diff, held against the changes the planner declared.
	mentioned := map[string]bool{}
	for _, c := range payload.Changes {
		mentioned[c.Task] = true
		for _, id := range c.Into {
			mentioned[id] = true
		}
	}
	var removed []plan.Task
	for _, t := range append([]plan.Task{trigger}, remaining...) {
		if !outIDs[t.ID] {
			removed = append(removed, t)
		}
	}
	var added, modified []plan.Task
	for _, t := range out {
		b, wasRemaining := before[t.ID]
		if !wasRemaining && t.ID != trigger.ID {
			added = append(added, t)
		}
		if wasRemaining && !sameWork(t, b) {
			modified = append(modified, t)
		}
	}

	for _, task := range removed {
		if !mentioned[task.ID] {
			problems = append(problems, `changes: "`+task.ID+`" is no longer in the plan but no change says why. Add a rewrite, split or drop entry for it.`)
		}
	}
	for _, task := range added {
		if !mentioned[task.ID] {
			problems = append(problems, `changes: "`+task.ID+"\" is new but no change says why. Name it in the `into` of a rewrite/split, or add an \"add\" entry.")
		}
	}
	for _, task := range modified {
		if !mentioned[task.ID] {
			problems = append(problems, `changes: "`+task.ID+`" was changed but no change says why. Add an "edit" entry for it.`)
		}
		for _, dep := range before[task.ID].Deps {
			if slices.Contains(task.Deps, dep) {
				continue
			}
			declared := false
			for _, c := range payload.Changes {
				if c.Kind == "remove_dep" && c.Task == task.ID && c.Dep != nil && *c.Dep == dep {
					declared = true
					break
				}
			}
			if !declared {
				problems = append(problems, `changes: "`+task.ID+`" no longer depends on "`+dep+`". Declare it: {"kind":"remove_dep","task":"`+task.ID+`","dep":"`+dep+`","why":"..."}.`)
			}
		}
	}

	// Done and settled tasks are carried over verbatim, in their original
	// order.
	tasks := []plan.Task{}
	for _, t := range input.Plan.Tasks {
		if doneIDs[t.ID] || settled[t.ID] || running[t.ID] {
			tasks = append(tasks, t)
		}
	}
	tasks = append(tasks, out...)
	assembled := map[string]any{"version": 1, "goal": input.Plan.Goal, "tasks": tasks}
	// A revised follow-up plan is still a follow-up of the same run.
	if input.Plan.ParentRunID != "" {
		assembled["parentRunId"] = input.Plan.ParentRunID
	}
	var rawPlan any
	if err := json.Unmarshal([]byte(jsonText(assembled, "")), &rawPlan); err != nil {
		panic("planning: cannot decode the assembled plan: " + err.Error())
	}
	revised, planIssues := plan.ParsePlan(rawPlan)
	if len(planIssues) > 0 {
		problems = append(problems, validation.FormatValidationErrors(planIssues))
	}

	if len(problems) > 0 {
		return Revision{}, strings.Join(uniqueStrings(problems), "\n"), false
	}

	changes := make([]ReplanChange, len(payload.Changes))
	for i, c := range payload.Changes {
		changes[i] = ReplanChange{Kind: c.Kind, Task: c.Task, Into: c.Into, Why: c.Why}
		if c.Dep != nil && *c.Dep != "" {
			dep := *c.Dep
			changes[i].Dep = &dep
		}
	}
	retired := make([]RetiredTask, len(removed))
	for i, t := range removed {
		retired[i] = RetiredTask{ID: t.ID, Title: t.Title}
	}
	warnings := []string{}
	for _, l := range plan.FormatDepWarnings(revised, "") {
		if l = jsstr.Trim(l); l != "" {
			warnings = append(warnings, l)
		}
	}
	return Revision{
		Plan:     revised,
		Summary:  oneLine(payload.Summary),
		Changes:  changes,
		Retired:  retired,
		Warnings: warnings,
	}, "", true
}

// RationaleInput is renderRationale's options.
type RationaleInput struct {
	Revision int
	Trigger  plan.Task
	Reason   string
	Result   Revision
	At       string
}

// RenderRationale is renderRationale: the human-readable account of a
// revision, kept beside the plan it produced.
func RenderRationale(opts RationaleInput) string {
	result := opts.Result
	lines := []string{
		"# Plan revision " + strconv.Itoa(opts.Revision) + " — after " + opts.Trigger.ID + " blocked",
		"",
		"- **When:** " + opts.At,
		"- **Blocked:** " + opts.Trigger.ID + ": " + opts.Trigger.Title,
		"- **Reason:** " + opts.Reason,
	}
	if result.Summary != "" {
		lines = append(lines, "- **Planner's summary:** "+result.Summary)
	}
	lines = append(lines, "", "## Changes", "")
	for _, c := range result.Changes {
		lines = append(lines, "- "+DescribeChange(c))
	}
	lines = append(lines, "")
	if len(result.Retired) > 0 {
		lines = append(lines, "## Taken out of the plan", "")
		for _, t := range result.Retired {
			lines = append(lines, "- "+t.ID+": "+t.Title)
		}
		lines = append(lines, "")
	}
	if len(result.Warnings) > 0 {
		lines = append(lines, "## Dependency shape of the revised plan", "", "```")
		lines = append(lines, result.Warnings...)
		lines = append(lines, "```", "")
	}
	lines = append(lines, "## Execution order now", "")
	for i, t := range plan.TopoOrder(result.Plan) {
		deps := ""
		if len(t.Deps) > 0 {
			deps = "  <- " + strings.Join(t.Deps, ", ")
		}
		lines = append(lines, strconv.Itoa(i+1)+". "+t.ID+": "+t.Title+deps)
	}
	lines = append(lines, "")
	return strings.Join(lines, "\n")
}

// DescribeChange is describeChange: one change, one line, as in
// `rewrite T4 -> T4b: why`.
func DescribeChange(change ReplanChange) string {
	var target string
	switch {
	case change.Kind == "remove_dep" && change.Dep != nil && *change.Dep != "":
		target = change.Task + " no longer depends on " + *change.Dep
	case len(change.Into) > 0:
		target = change.Task + " -> " + strings.Join(change.Into, ", ")
	default:
		target = change.Task
	}
	return "**" + change.Kind + "** " + target + " — " + change.Why
}

// RevisionFiles is where a revision lives.
type RevisionFiles struct {
	Plan      string
	Rationale string
}

// RevisionPaths is revisionPaths: where a revision lives in the run's state
// directory.
func RevisionPaths(runDirAbs string, revision int) RevisionFiles {
	n := strconv.Itoa(revision)
	return RevisionFiles{
		Plan:      filepath.Join(runDirAbs, "plan.rev-"+n+".json"),
		Rationale: filepath.Join(runDirAbs, "plan.rev-"+n+".md"),
	}
}

// WriteRevision is writeRevision: it persists a revision — the plan and its
// rationale under the run's state directory, and the original as
// plan.rev-0.json the first time, so every revision can be diffed against
// what the run started with. It returns the first write error, where the
// TypeScript throws.
func WriteRevision(runDirAbs string, revision int, revised plan.Plan, rationale string, original plan.Plan) (RevisionFiles, error) {
	paths := RevisionPaths(runDirAbs, revision)
	zero := RevisionPaths(runDirAbs, 0).Plan
	if _, err := os.Stat(zero); err != nil {
		if err := os.WriteFile(zero, []byte(jsonText(original, "  ")+"\n"), 0o666); err != nil {
			return RevisionFiles{}, err
		}
	}
	if err := os.WriteFile(paths.Plan, []byte(jsonText(revised, "  ")+"\n"), 0o666); err != nil {
		return RevisionFiles{}, err
	}
	if err := os.WriteFile(paths.Rationale, []byte(rationale), 0o666); err != nil {
		return RevisionFiles{}, err
	}
	return paths, nil
}

// resolvePath is path.resolve(cwd, p).
func resolvePath(cwd, p string) string {
	if !filepath.IsAbs(p) {
		p = filepath.Join(cwd, p)
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return filepath.Clean(p)
}

// LoadRevision is loadRevision: it loads the revision a resumed run must
// follow.
//
// It fails rather than falling back to the original plan: the original still
// names the task the revision retired, and silently running it again is the
// expensive failure this exists to prevent. The text after "is not valid
// JSON: " is Go's, not JSON.parse's (ADR 0158).
func LoadRevision(cwd, path string) (plan.Plan, error) {
	abs := resolvePath(cwd, path)
	if _, err := os.Stat(abs); err != nil {
		return plan.Plan{}, errors.New(
			"this run was replanned, and its active plan " + path + " is missing. " +
				"Kalfa will not fall back to the original plan, which still contains the task the replan retired.",
		)
	}
	var raw any
	text, err := os.ReadFile(abs)
	if err == nil {
		err = json.Unmarshal(text, &raw)
	}
	if err != nil {
		return plan.Plan{}, errors.New("the run's active plan " + path + " is not valid JSON: " + err.Error())
	}
	parsed, issues := plan.ParsePlan(raw)
	if len(issues) > 0 {
		return plan.Plan{}, errors.New("the run's active plan " + path + " is not a valid plan:\n" + validation.FormatValidationErrors(issues))
	}
	return parsed, nil
}

// ReplanCounter is the part of the run's state store replanSkipReason reads.
// *state.StateStore implements it.
type ReplanCounter interface {
	TotalCostUsd() float64
	ReplanCount() int
}

var _ ReplanCounter = (*state.StateStore)(nil)

// ReplanSkipReason is replanSkipReason: why this block should not be
// replanned, or "" when it should. ctx is the run's abort signal (ADR 0170);
// nil is no signal. reason is the block's reason.
//
// Ordered so nothing is spent on a plan the run will not use.
func ReplanSkipReason(ctx context.Context, cfg config.Config, store ReplanCounter, reason string) string {
	policy := cfg.Policy
	if !policy.Replan {
		return "policy.replan is off"
	}
	if ctx != nil && ctx.Err() != nil {
		return "aborted by user"
	}
	// A reviewer that cannot run is an environment problem, not a plan
	// problem. A revised plan would meet the same broken reviewer.
	if strings.HasPrefix(reason, "reviewer could not run") {
		return "the reviewer could not run — a revised plan would not fix that"
	}
	if ceiling := policy.MaxRunCostUsd; ceiling != nil && store.TotalCostUsd() >= *ceiling {
		return "run cost ceiling $" + jsstr.ToFixed(*ceiling, 2) + " reached — a replan costs money too"
	}
	if store.ReplanCount() >= policy.MaxReplans {
		return "max_replans (" + strconv.Itoa(policy.MaxReplans) + ") already used in this run"
	}
	return ""
}
