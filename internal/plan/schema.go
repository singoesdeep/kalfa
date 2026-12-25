// Package plan ports src/plan: the plan schema, topological order and the
// dependency analysis.
//
// The plan is the contract between the one interactive session you sit
// through and every unattended run that follows. It is deliberately dumb:
// an ordered list of tasks with dependencies and machine-checkable
// acceptance criteria. No prose, no phases, no approval gates.
package plan

import (
	"regexp"
	"slices"
	"strings"

	"github.com/singoesdeep/kalfa/internal/validation"
)

// Task is one task of a plan. Its JSON keys are in TaskSchema's declaration
// order, which is the order JSON.stringify writes a parsed task in.
type Task struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Everything the worker needs. Assume it has never seen the plan.
	Details string `json:"details"`
	// Task ids that must be `done` before this one starts.
	Deps []string `json:"deps"`
	// Advisory: files the task is expected to touch. Not enforced.
	Files []string `json:"files"`
	// What "finished" means, in checkable terms. These go into the prompt
	// verbatim and into the reviewer's instructions.
	Acceptance []string `json:"acceptance"`
	// Gate names to run for this task. nil (absent) means "all configured
	// gates"; an empty, non-nil slice is kept and written as [].
	Gates []string `json:"gates,omitzero"`
	// Skip the reviewer for this task (e.g. pure config churn). nil when
	// absent.
	Review *bool `json:"review,omitempty"`
	// What the task makes, one of the Kind constants. Empty means absent,
	// which KindOrBuild reads as build. The fields below need another kind.
	Kind string `json:"kind,omitempty"`
	// The repository path the product goes to. ProductPath gives the default
	// when it is empty (absent).
	Output string `json:"output,omitempty"`
	// Checkable statements about the product, for its review. nil when absent.
	Criteria []string `json:"criteria,omitzero"`
	// WIDTHxHEIGHT of an asset. Empty means absent; Dimensions parses it.
	Size string `json:"size,omitempty"`
	// Headings a document must contain. nil when absent.
	Headings []string `json:"headings,omitzero"`
}

// Plan is a parsed plan. Its JSON keys are in PlanSchema's declaration order.
type Plan struct {
	Version int    `json:"version"`
	Goal    string `json:"goal"`
	// The run whose review findings this plan follows up, as written by
	// `kalfa followup`. Empty means absent: the schema rejects an empty
	// string, so a parsed plan never holds one.
	ParentRunID string `json:"parentRunId,omitempty"`
	Tasks       []Task `json:"tasks"`
}

var taskKeys = []string{"id", "title", "details", "deps", "files", "acceptance", "gates", "review",
	"kind", "output", "criteria", "size", "headings"}
var planKeys = []string{"version", "goal", "parentRunId", "tasks"}

var taskIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

const taskIDMessage = "task id must be filename-safe (A-Z a-z 0-9 . _ -)"

type parser struct {
	issues []validation.Issue
}

func (p *parser) add(issue validation.Issue) { p.issues = append(p.issues, issue) }

// str parses a string field. present is false when the key is absent
// (undefined in zod's terms). minLen 0 means no min check.
func (p *parser) str(v any, present bool, path []string, minLen int) (string, validation.Status) {
	if !present {
		p.add(validation.Required(path))
		return "", validation.Aborted
	}
	s, ok := v.(string)
	if !ok {
		p.add(validation.InvalidType(path, "string", validation.Kind(v)))
		return "", validation.Aborted
	}
	if minLen > 0 && validation.StringLength(s) < minLen {
		p.add(validation.StringTooShort(path, minLen))
		return s, validation.Dirty
	}
	return s, validation.Valid
}

// strArray parses z.array(z.string()), reporting every bad element.
func (p *parser) strArray(v any, path []string) ([]string, validation.Status) {
	arr, ok := v.([]any)
	if !ok {
		p.add(validation.InvalidType(path, "array", validation.Kind(v)))
		return nil, validation.Aborted
	}
	out := make([]string, 0, len(arr))
	status := validation.Valid
	for i, el := range arr {
		s, st := p.str(el, true, validation.Join(path, validation.Index(i)), 0)
		status = status.Merge(st)
		out = append(out, s)
	}
	return out, status
}

// defaultedStrings is z.array(z.string()).default([]).
func (p *parser) defaultedStrings(obj map[string]any, key string, path []string) ([]string, validation.Status) {
	v, present := obj[key]
	if !present {
		return []string{}, validation.Valid
	}
	return p.strArray(v, validation.Join(path, key))
}

func (p *parser) unknownKeys(v any, known []string, path []string) validation.Status {
	extra := validation.UnknownKeys(v, known)
	if len(extra) == 0 {
		return validation.Valid
	}
	p.add(validation.UnrecognizedKeys(path, extra))
	return validation.Dirty
}

func (p *parser) task(v any, path []string) (Task, validation.Status) {
	obj, ok := validation.AsObject(v)
	if !ok {
		p.add(validation.InvalidType(path, "object", validation.Kind(v)))
		return Task{}, validation.Aborted
	}
	var t Task
	status := validation.Valid
	var st validation.Status

	idPath := validation.Join(path, "id")
	idValue, present := obj["id"]
	t.ID, st = p.str(idValue, present, idPath, 1)
	status = status.Merge(st)
	if st != validation.Aborted && !taskIDPattern.MatchString(t.ID) {
		p.add(validation.Custom(idPath, taskIDMessage))
		status = status.Merge(validation.Dirty)
	}

	titleValue, present := obj["title"]
	t.Title, st = p.str(titleValue, present, validation.Join(path, "title"), 1)
	status = status.Merge(st)

	if details, present := obj["details"]; present {
		t.Details, st = p.str(details, true, validation.Join(path, "details"), 0)
		status = status.Merge(st)
	}

	t.Deps, st = p.defaultedStrings(obj, "deps", path)
	status = status.Merge(st)
	t.Files, st = p.defaultedStrings(obj, "files", path)
	status = status.Merge(st)
	t.Acceptance, st = p.defaultedStrings(obj, "acceptance", path)
	status = status.Merge(st)

	if gates, present := obj["gates"]; present {
		t.Gates, st = p.strArray(gates, validation.Join(path, "gates"))
		status = status.Merge(st)
	}

	if review, present := obj["review"]; present {
		b, ok := review.(bool)
		if ok {
			t.Review = &b
		} else {
			p.add(validation.InvalidType(validation.Join(path, "review"), "boolean", validation.Kind(review)))
			status = status.Merge(validation.Aborted)
		}
	}

	status = status.Merge(p.productFields(&t, obj, path))
	if status != validation.Aborted {
		status = status.Merge(p.productRules(t, obj, path))
	}

	status = status.Merge(p.unknownKeys(v, taskKeys, path))
	return t, status
}

func (p *parser) plan(v any) (Plan, validation.Status) {
	var path []string
	obj, ok := validation.AsObject(v)
	if !ok {
		p.add(validation.InvalidType(path, "object", validation.Kind(v)))
		return Plan{}, validation.Aborted
	}
	var plan Plan
	status := validation.Valid
	var st validation.Status

	// z.literal(1): anything but the number 1, absent included, is
	// invalid_literal.
	if n, ok := validation.Number(obj["version"]); ok && n == 1 {
		plan.Version = 1
	} else {
		p.add(validation.InvalidLiteral([]string{"version"}, 1))
		status = validation.Aborted
	}

	goal, present := obj["goal"]
	plan.Goal, st = p.str(goal, present, []string{"goal"}, 1)
	status = status.Merge(st)

	if parent, present := obj["parentRunId"]; present {
		plan.ParentRunID, st = p.str(parent, true, []string{"parentRunId"}, 1)
		status = status.Merge(st)
	}

	tasksValue, present := obj["tasks"]
	tasksPath := []string{"tasks"}
	if !present {
		p.add(validation.Required(tasksPath))
		status = validation.Aborted
	} else if arr, ok := tasksValue.([]any); !ok {
		p.add(validation.InvalidType(tasksPath, "array", validation.Kind(tasksValue)))
		status = validation.Aborted
	} else {
		if len(arr) < 1 {
			p.add(validation.ArrayTooShort(tasksPath, 1))
			status = status.Merge(validation.Dirty)
		}
		plan.Tasks = make([]Task, 0, len(arr))
		for i, el := range arr {
			t, st := p.task(el, validation.Join(tasksPath, validation.Index(i)))
			status = status.Merge(st)
			plan.Tasks = append(plan.Tasks, t)
		}
	}

	status = status.Merge(p.unknownKeys(v, planKeys, path))
	return plan, status
}

// refine is PlanSchema's superRefine. zod runs it whenever the object was
// not aborted, so it also sees dirty plans (duplicate ids included).
func (p *parser) refine(plan Plan) {
	ids := map[string]bool{}
	for _, task := range plan.Tasks {
		if ids[task.ID] {
			p.add(validation.Custom(nil, `duplicate task id "`+task.ID+`"`))
		}
		ids[task.ID] = true
	}
	for _, task := range plan.Tasks {
		for _, dep := range task.Deps {
			if !ids[dep] {
				p.add(validation.Custom(nil, `task "`+task.ID+`" depends on unknown task "`+dep+`"`))
			}
			if dep == task.ID {
				p.add(validation.Custom(nil, `task "`+task.ID+`" depends on itself`))
			}
		}
	}
	if cycle := findCycle(plan.Tasks); cycle != nil {
		p.add(validation.Custom(nil, "dependency cycle: "+strings.Join(cycle, " -> ")))
	}
}

// ParsePlan validates a decoded JSON or YAML value as PlanSchema does,
// applying every default and refinement. It returns every issue zod would
// report, in zod's order; the plan is only meaningful when there are none.
func ParsePlan(raw any) (Plan, []validation.Issue) {
	p := &parser{}
	plan, status := p.plan(raw)
	if status != validation.Aborted {
		p.refine(plan)
	}
	if len(p.issues) > 0 {
		return Plan{}, p.issues
	}
	return plan, nil
}

// byID maps ids to tasks with the last task winning, as new Map(entries)
// does when ids repeat.
func byID(tasks []Task) map[string]*Task {
	m := make(map[string]*Task, len(tasks))
	for i := range tasks {
		m[tasks[i].ID] = &tasks[i]
	}
	return m
}

// findCycle is depth-first cycle detection; it returns the offending path
// for the error, or nil.
func findCycle(tasks []Task) []string {
	ids := byID(tasks)
	const visiting, done = 1, 2
	state := map[string]int{}
	var path []string

	var visit func(id string) []string
	visit = func(id string) []string {
		switch state[id] {
		case done:
			return nil
		case visiting:
			at := slices.Index(path, id)
			return append(slices.Clone(path[at:]), id)
		}
		state[id] = visiting
		path = append(path, id)
		if task, ok := ids[id]; ok {
			for _, dep := range task.Deps {
				if _, ok := ids[dep]; !ok {
					continue
				}
				if found := visit(dep); found != nil {
					return found
				}
			}
		}
		path = path[:len(path)-1]
		state[id] = done
		return nil
	}

	for _, task := range tasks {
		if found := visit(task.ID); found != nil {
			return found
		}
	}
	return nil
}

// TopoOrder is the topological order, ties broken by the order the author
// wrote them. Runs are sequential by design: task N+1 usually reads the code
// task N wrote.
func TopoOrder(plan Plan) []Task {
	ids := byID(plan.Tasks)
	// Mark on entry, push on exit, so a task never precedes its dependency.
	ordered := make([]Task, 0, len(plan.Tasks))
	seen := map[string]bool{}
	var visit func(task Task)
	visit = func(task Task) {
		if seen[task.ID] {
			return
		}
		seen[task.ID] = true
		for _, dep := range task.Deps {
			if depTask, ok := ids[dep]; ok {
				visit(*depTask)
			}
		}
		ordered = append(ordered, task)
	}
	for _, task := range plan.Tasks {
		visit(task)
	}
	return ordered
}

// ParseTask validates one decoded task as TaskSchema does, reporting issues
// under path. It is the task validation PlanSchema runs on each element,
// without PlanSchema's superRefine (duplicate ids, unknown deps, cycles), for
// schemas that hold tasks outside a plan, such as a replan's revision
// payload. The task is only meaningful when there are no issues.
func ParseTask(v any, path []string) (Task, []validation.Issue) {
	p := &parser{}
	t, _ := p.task(plainValue(v), path)
	return t, p.issues
}
