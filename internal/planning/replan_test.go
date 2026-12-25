package planning

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/plan"
)

// Ported from tests/replan.test.ts (describe('validating a revision'),
// describe('the replanner agent')) and the validateRevision case of
// tests/parallel.test.ts. The other describes of replan.test.ts drive the
// runner and are ported with it.

func mustPlan(t *testing.T, raw map[string]any) plan.Plan {
	t.Helper()
	p, issues := plan.ParsePlan(raw)
	if len(issues) > 0 {
		t.Fatalf("PlanSchema.parse: %v", issues)
	}
	return p
}

func mustConfig(t *testing.T, raw map[string]any) config.Config {
	t.Helper()
	c, issues := config.Parse(raw)
	if len(issues) > 0 {
		t.Fatalf("ConfigSchema.parse: %v", issues)
	}
	return c
}

// obj and arr keep the fixtures close to the TypeScript object literals.
type obj = map[string]any

func arr(v ...any) []any { return v }

func ids(tasks []plan.Task) []string {
	out := make([]string, len(tasks))
	for i, t := range tasks {
		out[i] = t.ID
	}
	return out
}

func TestValidatingARevision(t *testing.T) {
	p := mustPlan(t, obj{
		"version": 1,
		"goal":    "g",
		"tasks": arr(
			obj{"id": "T1", "title": "one"},
			obj{"id": "T2", "title": "two", "deps": arr("T1"), "gates": arr("typecheck")},
			obj{"id": "T3", "title": "three", "deps": arr("T2")},
			obj{"id": "T4", "title": "four", "deps": arr("T1")},
		),
	})
	input := ReplanInput{
		Plan:    p,
		Trigger: p.Tasks[1],
		Reason:  "no attempt passed",
		Done:    []DoneTask{{ID: "T1", Title: "one", Commit: "abc12345"}},
		Settled: []string{},
		UsedIDs: []string{"T1", "T2", "OLD"},
	}
	keepRest := func() []any {
		return arr(
			obj{"id": "T3", "title": "three", "deps": arr()},
			obj{"id": "T4", "title": "four", "deps": arr("T1")},
		)
	}
	errorsOf := func(raw any) string {
		_, errs, ok := ValidateRevision(input, raw)
		if ok {
			return ""
		}
		return errs
	}
	contains := func(t *testing.T, errs, want string) {
		t.Helper()
		if !strings.Contains(errs, want) {
			t.Fatalf("errors do not contain %q:\n%s", want, errs)
		}
	}

	t.Run("accepts a drop with its reason and returns the assembled plan", func(t *testing.T) {
		rev, errs, ok := ValidateRevision(input, obj{
			"tasks": keepRest(),
			"changes": arr(
				obj{"kind": "drop", "task": "T2", "why": "not needed"},
				obj{"kind": "remove_dep", "task": "T3", "dep": "T2", "why": "never real"},
			),
		})
		if !ok {
			t.Fatalf("ok = false: %s", errs)
		}
		if got := ids(rev.Plan.Tasks); !slices.Equal(got, []string{"T1", "T3", "T4"}) {
			t.Fatalf("plan tasks = %v", got)
		}
		if len(rev.Retired) != 1 || rev.Retired[0].ID != "T2" || rev.Retired[0].Title != "two" || rev.Retired[0].Extra.Len() != 0 {
			t.Fatalf("retired = %+v", rev.Retired)
		}
	})

	t.Run("rejects a change the planner did not declare", func(t *testing.T) {
		errs := errorsOf(obj{
			"tasks": arr(obj{"id": "T3", "title": "three", "deps": arr()}, obj{"id": "T4", "title": "four, renamed", "deps": arr("T1")}),
			"changes": arr(
				obj{"kind": "drop", "task": "T2", "why": "x"},
				obj{"kind": "remove_dep", "task": "T3", "dep": "T2", "why": "x"},
			),
		})
		contains(t, errs, `"T4" was changed but no change says why`)
	})

	t.Run("rejects a removed dependency that is not declared as remove_dep", func(t *testing.T) {
		errs := errorsOf(obj{
			"tasks": keepRest(),
			"changes": arr(
				obj{"kind": "drop", "task": "T2", "why": "x"},
				obj{"kind": "edit", "task": "T3", "why": "x"},
			),
		})
		contains(t, errs, `"T3" no longer depends on "T2"`)
	})

	t.Run("rejects depending on the blocked task", func(t *testing.T) {
		errs := errorsOf(obj{
			"tasks":   arr(obj{"id": "T2b", "title": "two again", "deps": arr("T1"), "gates": arr("typecheck")}, obj{"id": "T3", "title": "three", "deps": arr("T2")}, keepRest()[1]),
			"changes": arr(obj{"kind": "rewrite", "task": "T2", "into": arr("T2b"), "why": "x"}),
		})
		contains(t, errs, `depends on "T2", which blocked`)
	})

	t.Run("rejects a change without a why", func(t *testing.T) {
		contains(t, errorsOf(obj{"tasks": keepRest(), "changes": arr(obj{"kind": "drop", "task": "T2", "why": "   "})}), "one-line `why`")
	})

	t.Run("rejects changing the checks on the work", func(t *testing.T) {
		errs := errorsOf(obj{
			"tasks": append(arr(obj{"id": "T2b", "title": "two, ungated", "deps": arr("T1"), "gates": arr()}), keepRest()...),
			"changes": arr(
				obj{"kind": "rewrite", "task": "T2", "into": arr("T2b"), "why": "x"},
				obj{"kind": "remove_dep", "task": "T3", "dep": "T2", "why": "x"},
			),
		})
		contains(t, errs, "changes `gates` or `review`")
	})

	t.Run("rejects reusing an id the run already used", func(t *testing.T) {
		errs := errorsOf(obj{
			"tasks": append(arr(obj{"id": "OLD", "title": "two again", "deps": arr("T1"), "gates": arr("typecheck")}), keepRest()...),
			"changes": arr(
				obj{"kind": "rewrite", "task": "T2", "into": arr("OLD"), "why": "x"},
				obj{"kind": "remove_dep", "task": "T3", "dep": "T2", "why": "x"},
			),
		})
		contains(t, errs, `"OLD" was already used`)
	})

	t.Run("rejects a change aimed at a done task", func(t *testing.T) {
		errs := errorsOf(obj{
			"tasks": keepRest(),
			"changes": arr(
				obj{"kind": "drop", "task": "T2", "why": "x"},
				obj{"kind": "remove_dep", "task": "T3", "dep": "T2", "why": "x"},
				obj{"kind": "edit", "task": "T1", "why": "x"},
			),
		})
		contains(t, errs, `changes: "T1" is done`)
	})
}

func TestTheReplannerAgent(t *testing.T) {
	t.Run("is read-only whatever the override says", func(t *testing.T) {
		cfg := mustConfig(t, obj{
			"agents": obj{
				"builder": obj{"provider": "codex", "model": "gpt-x"},
				"planner": obj{"provider": "claude", "disallowed_tools": arr("Bash")},
			},
			"policy": obj{"review": false},
		})
		agent := ReplanAgent(cfg)
		for _, tool := range []string{"Bash", "Edit", "Write"} {
			if !slices.Contains(agent.DisallowedTools, tool) {
				t.Fatalf("disallowed_tools = %v, missing %s", agent.DisallowedTools, tool)
			}
		}

		codex := ReplanAgent(mustConfig(t, obj{
			"agents": obj{"builder": obj{"provider": "claude"}, "planner": obj{"provider": "codex", "sandbox": "workspace-write"}},
			"policy": obj{"review": false},
		}))
		if codex.Sandbox != "read-only" {
			t.Fatalf("sandbox = %q", codex.Sandbox)
		}
	})

	t.Run("does not hand a codex model id to the claude planner", func(t *testing.T) {
		cfg := mustConfig(t, obj{
			"agents": obj{"builder": obj{"provider": "codex", "model": "gpt-x"}},
			"policy": obj{"review": false},
		})
		if m := ReplanAgent(cfg).Model; m != nil {
			t.Fatalf("model = %q, want undefined", *m)
		}
		if p := ReplanAgent(cfg).Provider; p != "claude" {
			t.Fatalf("provider = %q", p)
		}
	})

	t.Run("extracts only the non-goals section of a spec", func(t *testing.T) {
		spec := "# S\n\n## Non-goals\n\n- a\n\n### sub\n\n- b\n\n## Next\n\nc"
		got, ok := ExtractNonGoals(spec)
		if !ok || got != "## Non-goals\n\n- a\n\n### sub\n\n- b" {
			t.Fatalf("ExtractNonGoals = %q, %v", got, ok)
		}
		if got, ok := ExtractNonGoals("# S\n\nnothing"); ok {
			t.Fatalf("ExtractNonGoals = %q, want undefined", got)
		}
	})
}

// From tests/parallel.test.ts.
func TestParallelValidateRevision(t *testing.T) {
	t.Run("validateRevision: a running task may be depended on but not changed", func(t *testing.T) {
		p := mustPlan(t, obj{
			"version": 1,
			"goal":    "g",
			"tasks": arr(
				obj{"id": "T1", "title": "blocked"},
				obj{"id": "T2", "title": "running"},
				obj{"id": "T3", "title": "later", "deps": arr("T1")},
			),
		})
		input := ReplanInput{
			Plan:    p,
			Trigger: p.Tasks[0],
			Reason:  "blocked",
			Done:    []DoneTask{},
			Settled: []string{},
			Running: []string{"T2"},
			UsedIDs: []string{"T1", "T2"},
		}
		fine, errs, ok := ValidateRevision(input, obj{
			"summary": "s",
			"tasks":   arr(obj{"id": "T3", "title": "later", "deps": arr("T2")}),
			"changes": arr(
				obj{"kind": "drop", "task": "T1", "why": "x"},
				obj{"kind": "edit", "task": "T3", "why": "y"},
				obj{"kind": "remove_dep", "task": "T3", "dep": "T1", "why": "z"},
			),
		})
		if !ok {
			t.Fatalf("ok = false: %s", errs)
		}
		got := ids(fine.Plan.Tasks)
		slices.Sort(got)
		if !slices.Equal(got, []string{"T2", "T3"}) {
			t.Fatalf("plan tasks = %v", got)
		}

		_, errs, ok = ValidateRevision(input, obj{
			"summary": "s",
			"tasks": arr(
				obj{"id": "T2", "title": "changed"},
				obj{"id": "T3", "title": "later", "deps": arr("T2")},
			),
			"changes": arr(obj{"kind": "drop", "task": "T1", "why": "x"}),
		})
		if ok {
			t.Fatal("ok = true, want false")
		}
		if !strings.Contains(errs, `"T2" is being built right now`) {
			t.Fatalf("errors = %s", errs)
		}

		// Without lanes, the prompt is exactly as it was.
		noLanes := input
		noLanes.Running = []string{}
		if strings.Contains(ReplanPrompt(noLanes, ""), "Running now") {
			t.Fatal("prompt mentions running lanes without any")
		}
	})
}

func TestExtractJSON(t *testing.T) {
	t.Run("bare JSON", func(t *testing.T) {
		v, ok := ExtractJSON(`  {"a":1}  `)
		if m, isMap := v.(map[string]any); !ok || !isMap || m["a"] != float64(1) {
			t.Fatalf("ExtractJSON = %#v, %v", v, ok)
		}
	})
	t.Run("fenced JSON", func(t *testing.T) {
		v, ok := ExtractJSON("Here it is:\n```json\n{\"a\": [1, 2]}\n```\nand some } prose {")
		m, isMap := v.(map[string]any)
		if !ok || !isMap || len(m["a"].([]any)) != 2 {
			t.Fatalf("ExtractJSON = %#v, %v", v, ok)
		}
	})
	t.Run("JSON in prose, between the outermost braces", func(t *testing.T) {
		v, ok := ExtractJSON(`Sure. {"tasks": {"x": "y"}} Hope that helps.`)
		m, isMap := v.(map[string]any)
		if !ok || !isMap || m["tasks"].(map[string]any)["x"] != "y" {
			t.Fatalf("ExtractJSON = %#v, %v", v, ok)
		}
	})
	t.Run("null is a value", func(t *testing.T) {
		if v, ok := ExtractJSON("null"); !ok || v != nil {
			t.Fatalf("ExtractJSON = %#v, %v", v, ok)
		}
	})
	t.Run("no JSON", func(t *testing.T) {
		if v, ok := ExtractJSON("I could not do it { sorry"); ok {
			t.Fatalf("ExtractJSON = %#v, want none", v)
		}
	})
}

func TestPayloadIssues(t *testing.T) {
	_, errs, ok := ValidateRevision(ReplanInput{}, obj{
		"tasks":   arr(obj{"id": "", "title": "t", "extra": true}),
		"changes": arr(obj{"kind": "nope", "task": "T1", "dep": 3}, "x"),
		"other":   1,
	})
	if ok {
		t.Fatal("ok = true")
	}
	want := strings.Join([]string{
		"tasks.0.id: String must contain at least 1 character(s)",
		"tasks.0.id: task id must be filename-safe (A-Z a-z 0-9 . _ -)",
		"tasks.0: Unrecognized key(s) in object: 'extra'",
		"changes.0.kind: Invalid enum value. Expected 'rewrite' | 'split' | 'drop' | 'edit' | 'remove_dep' | 'add', received 'nope'",
		"changes.0.dep: Expected string, received number",
		"changes.0.why: Required",
		"changes.1: Expected object, received string",
		"(root): Unrecognized key(s) in object: 'other'",
	}, "\n")
	if errs != want {
		t.Fatalf("errors =\n%s\nwant\n%s", errs, want)
	}
}

func TestReplanSkipReason(t *testing.T) {
	cfg := mustConfig(t, obj{
		"agents": obj{"builder": obj{"provider": "claude"}},
		"policy": obj{"review": false, "max_run_cost_usd": 2.5, "max_replans": 1},
	})
	store := &fakeStore{}
	if got := ReplanSkipReason(nil, cfg, store, "no attempt passed"); got != "" {
		t.Fatalf("reason = %q", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := ReplanSkipReason(ctx, cfg, store, "x"); got != "aborted by user" {
		t.Fatalf("reason = %q", got)
	}
	if got := ReplanSkipReason(nil, cfg, store, "reviewer could not run: x"); got != "the reviewer could not run — a revised plan would not fix that" {
		t.Fatalf("reason = %q", got)
	}
	store.cost = 2.5
	if got := ReplanSkipReason(nil, cfg, store, "x"); got != "run cost ceiling $2.50 reached — a replan costs money too" {
		t.Fatalf("reason = %q", got)
	}
	store.cost, store.replans = 0, 1
	if got := ReplanSkipReason(nil, cfg, store, "x"); got != "max_replans (1) already used in this run" {
		t.Fatalf("reason = %q", got)
	}
	cfg.Policy.Replan = false
	if got := ReplanSkipReason(nil, cfg, store, "x"); got != "policy.replan is off" {
		t.Fatalf("reason = %q", got)
	}
}

type fakeStore struct {
	cost    float64
	replans int
}

func (s *fakeStore) TotalCostUsd() float64 { return s.cost }
func (s *fakeStore) ReplanCount() int      { return s.replans }

func TestWriteAndLoadRevision(t *testing.T) {
	dir := t.TempDir()
	original := mustPlan(t, obj{"version": 1, "goal": "g <&>", "tasks": arr(obj{"id": "T1", "title": "one"})})
	revised := mustPlan(t, obj{"version": 1, "goal": "g <&>", "tasks": arr(obj{"id": "T1b", "title": "one, again", "gates": arr()})})
	paths, err := WriteRevision(dir, 1, revised, "# r\n", original)
	if err != nil {
		t.Fatal(err)
	}
	zero, err := os.ReadFile(filepath.Join(dir, "plan.rev-0.json"))
	if err != nil {
		t.Fatal(err)
	}
	wantZero := "{\n  \"version\": 1,\n  \"goal\": \"g <&>\",\n  \"tasks\": [\n    {\n      \"id\": \"T1\",\n      \"title\": \"one\",\n      \"details\": \"\",\n      \"deps\": [],\n      \"files\": [],\n      \"acceptance\": []\n    }\n  ]\n}\n"
	if string(zero) != wantZero {
		t.Fatalf("plan.rev-0.json =\n%s", zero)
	}
	loaded, err := LoadRevision(dir, paths.Plan)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Tasks[0].ID != "T1b" || loaded.Tasks[0].Gates == nil {
		t.Fatalf("loaded = %+v", loaded)
	}

	_, err = LoadRevision(dir, "missing.json")
	if err == nil || err.Error() != "this run was replanned, and its active plan missing.json is missing. Kalfa will not fall back to the original plan, which still contains the task the replan retired." {
		t.Fatalf("err = %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.json"), []byte(`{"version":2}`), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = LoadRevision(dir, "bad.json")
	if err == nil || !strings.HasPrefix(err.Error(), "the run's active plan bad.json is not a valid plan:\nversion: Invalid literal value, expected 1") {
		t.Fatalf("err = %v", err)
	}
}

func TestReplanPromptWritesJSONAsJavaScriptDoes(t *testing.T) {
	review := false
	p := mustPlan(t, obj{"version": 1, "goal": "g", "tasks": arr(
		obj{"id": "T1", "title": "one", "details": "a <b> & c", "gates": arr("x"), "review": review},
	)})
	got := ReplanPrompt(ReplanInput{
		Plan:    p,
		Trigger: p.Tasks[0],
		Reason:  "r",
		Done:    []DoneTask{},
		UsedIDs: []string{},
	}, "")
	fence := "```"
	want := "## The task that blocked\n" + fence + "json\n{\n" +
		"  \"id\": \"T1\",\n  \"title\": \"one\",\n  \"details\": \"a <b> & c\",\n" +
		"  \"deps\": [],\n  \"files\": [],\n  \"acceptance\": [],\n" +
		"  \"gates\": [\n    \"x\"\n  ],\n  \"review\": false\n}\n" + fence + "\nReason: r\n\n" +
		"## The remaining tasks, not yet run\n" + fence + "json\n[]\n" + fence + "\n"
	if !strings.Contains(got, want) {
		t.Fatalf("prompt does not contain %q:\n%s", want, got)
	}
	if !strings.Contains(got, "- reuse an id this run has already used: (none);") {
		t.Fatal("empty usedIds is not written as (none)")
	}
}

func TestReplanPromptCutsDetailAtUTF16Units(t *testing.T) {
	p := mustPlan(t, obj{"version": 1, "goal": "g", "tasks": arr(obj{"id": "T1", "title": "one"})})
	// Unit 6000 falls inside the last emoji's surrogate pair (ADR 0206).
	detail := "a" + strings.Repeat("\U0001F600", 3000)
	got := ReplanPrompt(ReplanInput{Plan: p, Trigger: p.Tasks[0], Reason: "r", Detail: detail}, "")
	want := "\nWhat the last attempt hit:\n```\na" + strings.Repeat("\U0001F600", 2999) + "�\n```\n"
	if !strings.Contains(got, want) {
		t.Fatal("detail is not cut at 6000 UTF-16 units with the split half written as U+FFFD")
	}
}

func TestExtractNonGoalsKeepsALoneTrailingCarriageReturn(t *testing.T) {
	// split(/\r?\n/) leaves "##\r" as the last line, and \r is \s, so it
	// ends the section.
	got, ok := ExtractNonGoals("## Non-goals\r\n- a\n##\r")
	if !ok || got != "## Non-goals\n- a" {
		t.Fatalf("ExtractNonGoals = %q, %v", got, ok)
	}
}

func TestDescribeChange(t *testing.T) {
	dep := "T2"
	cases := []struct {
		change ReplanChange
		want   string
	}{
		{ReplanChange{Kind: "rewrite", Task: "T4", Into: []string{"T4b", "T4c"}, Why: "w"}, "**rewrite** T4 -> T4b, T4c — w"},
		{ReplanChange{Kind: "remove_dep", Task: "T3", Dep: &dep, Why: "w"}, "**remove_dep** T3 no longer depends on T2 — w"},
		{ReplanChange{Kind: "drop", Task: "T2", Into: []string{}, Why: "w"}, "**drop** T2 — w"},
	}
	for _, c := range cases {
		if got := DescribeChange(c.change); got != c.want {
			t.Fatalf("DescribeChange = %q, want %q", got, c.want)
		}
	}
}

// with is a copy of a task fixture with some members replaced; a nil value
// removes the member.
func with(task, changes obj) obj {
	out := obj{}
	for k, v := range task {
		out[k] = v
	}
	for k, v := range changes {
		if v == nil {
			delete(out, k)
		} else {
			out[k] = v
		}
	}
	return out
}

func TestARevisionKeepsProductFields(t *testing.T) {
	build := obj{"id": "T1", "title": "blocked"}
	document := obj{"id": "T2", "title": "handbook", "kind": "document", "output": "docs/ops.md",
		"criteria": arr("names every key", "is short"), "headings": arr("Keys")}
	asset := obj{"id": "T3", "title": "icon", "kind": "asset", "criteria": arr("reads as a hammer"), "size": "32x32"}
	research := obj{"id": "T4", "title": "Which library", "kind": "research", "criteria": arr("names licences")}
	p := mustPlan(t, obj{"version": 1, "goal": "g", "tasks": arr(build, document, asset, research)})

	// Every change is declared, so only the hard rule can refuse one.
	declared := arr(
		obj{"kind": "drop", "task": "T1", "why": "x"},
		obj{"kind": "edit", "task": "T2", "why": "x"},
		obj{"kind": "edit", "task": "T3", "why": "x"},
		obj{"kind": "edit", "task": "T4", "why": "x"},
	)
	input := ReplanInput{Plan: p, Trigger: p.Tasks[0], Reason: "blocked", UsedIDs: []string{"T1"}}

	const refused = "changes `kind`, `output`, `criteria`, `size` or `headings`"
	for _, tc := range []struct {
		name  string
		tasks []any
		// "" means the revision is accepted.
		want string
	}{
		{"unchanged", arr(document, asset, research), ""},
		{"the work of a product task", arr(with(document, obj{"title": "book", "details": "more"}), asset, research), ""},
		{"the same output spelled another way", arr(with(document, obj{"output": "./docs/ops.md"}), asset, research), ""},
		{"a criterion dropped", arr(with(document, obj{"criteria": arr("is short")}), asset, research), `"T2" ` + refused},
		{"a criterion reworded", arr(with(document, obj{"criteria": arr("names some keys", "is short")}), asset, research), `"T2" ` + refused},
		{"all criteria dropped", arr(with(document, obj{"criteria": nil}), asset, research), "tasks.0.criteria"},
		{"the kind changed", arr(with(document, obj{"kind": "design", "headings": nil}), asset, research), `"T2" ` + refused},
		{"turned into a build task", arr(obj{"id": "T2", "title": "handbook"}, asset, research), `"T2" ` + refused},
		{"the output moved", arr(with(document, obj{"output": "docs/other.md"}), asset, research), `"T2" ` + refused},
		{"a default output moved", arr(document, with(asset, obj{"output": "img/"}), research), `"T3" ` + refused},
		{"the size changed", arr(document, with(asset, obj{"size": "64x64"}), research), `"T3" ` + refused},
		{"the size dropped", arr(document, with(asset, obj{"size": nil}), research), `"T3" ` + refused},
		{"a heading dropped", arr(with(document, obj{"headings": nil}), asset, research), `"T2" ` + refused},
		{"a title that moves the default output", arr(document, asset, with(research, obj{"title": "Other"})), `"output":"docs/research/T4-which-library.md"`},
		{"a new title with the output pinned",
			arr(document, asset, with(research, obj{"title": "Other", "output": "docs/research/T4-which-library.md"})), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rev, errs, ok := ValidateRevision(input, obj{"tasks": tc.tasks, "changes": declared})
			if ok != (tc.want == "") || !strings.Contains(errs, tc.want) {
				t.Fatalf("ok = %v, want error %q, got:\n%s", ok, tc.want, errs)
			}
			if ok {
				doc := rev.Plan.Tasks[0]
				if doc.Kind != "document" || doc.ProductPath() != "docs/ops.md" || len(doc.Criteria) != 2 || len(doc.Headings) != 1 ||
					rev.Plan.Tasks[1].Size != "32x32" {
					t.Fatalf("revised plan lost product fields: %+v", rev.Plan.Tasks)
				}
			}
		})
	}

	t.Run("a respelled output must be declared", func(t *testing.T) {
		_, errs, _ := ValidateRevision(input, obj{
			"tasks":   arr(with(document, obj{"output": "./docs/ops.md"}), asset, research),
			"changes": arr(obj{"kind": "drop", "task": "T1", "why": "x"}),
		})
		if !strings.Contains(errs, `"T2" was changed but no change says why`) {
			t.Fatalf("errors = %s", errs)
		}
	})

	t.Run("a rewrite of a blocked product task keeps them", func(t *testing.T) {
		blocked := input
		blocked.Trigger = p.Tasks[2]
		blocked.Done = []DoneTask{{ID: "T1", Title: "blocked"}}
		rewrite := func(task obj) (string, bool) {
			_, errs, ok := ValidateRevision(blocked, obj{
				"tasks":   arr(document, research, task),
				"changes": arr(obj{"kind": "rewrite", "task": "T3", "into": arr("T3b"), "why": "x"}),
			})
			return errs, ok
		}
		if errs, ok := rewrite(with(asset, obj{"id": "T3b", "details": "smaller"})); !ok {
			t.Fatalf("refused: %s", errs)
		}
		for _, task := range []obj{
			{"id": "T3b", "title": "icon"},
			with(asset, obj{"id": "T3b", "criteria": arr("is an image")}),
			with(asset, obj{"id": "T3b", "output": "elsewhere/"}),
		} {
			if errs, ok := rewrite(task); ok || !strings.Contains(errs, `"T3b" `+refused) {
				t.Errorf("%v: ok = %v, errors = %s", task, ok, errs)
			}
		}
	})
}
