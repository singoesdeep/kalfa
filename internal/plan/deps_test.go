package plan

import (
	"reflect"
	"strings"
	"testing"
)

type spec struct {
	id    string
	deps  []string
	files []string
}

// depPlan builds a plan from the parts that matter here, validated like a real
// one.
func depPlan(t *testing.T, specs []spec) Plan {
	t.Helper()
	tasks := make([]any, len(specs))
	for i, s := range specs {
		deps := []any{}
		for _, d := range s.deps {
			deps = append(deps, d)
		}
		files := []any{}
		for _, f := range s.files {
			files = append(files, f)
		}
		tasks[i] = map[string]any{"id": s.id, "title": s.id, "deps": deps, "files": files}
	}
	plan, issues := ParsePlan(map[string]any{"version": float64(1), "goal": "test", "tasks": tasks})
	if issues != nil {
		t.Fatalf("plan did not parse: %v", issues)
	}
	return plan
}

func deps(ids ...string) []string { return ids }
func files(fs ...string) []string { return fs }

// Ported from tests/deps.test.ts.
func TestAnalyseDepsWhatAFailureWouldCost(t *testing.T) {
	t.Run("counts the tasks a block would take down, transitively", func(t *testing.T) {
		a := AnalyseDeps(depPlan(t, []spec{{id: "T1"}, {id: "T2", deps: deps("T1")}, {id: "T3", deps: deps("T2")}}))
		if a.Cascade["T1"] != 2 || a.Cascade["T2"] != 1 || a.Cascade["T3"] != 0 {
			t.Fatalf("got %v", a.Cascade)
		}
		if _, ok := a.Cascade["T3"]; !ok {
			t.Fatal("T3 missing from cascade")
		}
	})

	t.Run("counts a task reachable by two paths once", func(t *testing.T) {
		a := AnalyseDeps(depPlan(t, []spec{
			{id: "T1"},
			{id: "T2", deps: deps("T1")},
			{id: "T3", deps: deps("T1")},
			{id: "T4", deps: deps("T2", "T3")},
		}))
		if a.Cascade["T1"] != 3 {
			t.Fatalf("got %v", a.Cascade)
		}
	})

	t.Run("names the task carrying the most, so the reader knows where to look", func(t *testing.T) {
		a := AnalyseDeps(depPlan(t, []spec{{id: "T1"}, {id: "T2", deps: deps("T1")}, {id: "T3", deps: deps("T1")}}))
		if a.Worst == nil || *a.Worst != (WorstCase{TaskID: "T1", Count: 2}) {
			t.Fatalf("got %+v", a.Worst)
		}
	})

	t.Run("has no worst case when nothing depends on anything", func(t *testing.T) {
		if w := AnalyseDeps(depPlan(t, []spec{{id: "T1"}, {id: "T2"}})).Worst; w != nil {
			t.Fatalf("got %+v", w)
		}
	})
}

func TestAnalyseDepsTheChainThePlannerProducesByDefault(t *testing.T) {
	// The observed failure: six tasks, each depending on exactly its
	// predecessor, including a documentation task that depended on a CLI
	// task. Task 4 failed and tasks 5 and 6 were skipped for a dependency
	// neither had.
	t.Run("recognises a strict linear chain", func(t *testing.T) {
		chained := depPlan(t, []spec{
			{id: "T1"},
			{id: "T2", deps: deps("T1")},
			{id: "T3", deps: deps("T2")},
			{id: "T4", deps: deps("T3")},
		})
		if !AnalyseDeps(chained).IsChain {
			t.Fatal("expected a chain")
		}
		if !strings.Contains(strings.Join(FormatDepWarnings(chained, "  "), "\n"), "strict linear chain") {
			t.Fatal("missing chain warning")
		}
	})

	t.Run("does not call a graph with any slack a chain", func(t *testing.T) {
		forked := depPlan(t, []spec{{id: "T1"}, {id: "T2", deps: deps("T1")}, {id: "T3", deps: deps("T1")}})
		if AnalyseDeps(forked).IsChain {
			t.Fatal("expected no chain")
		}
	})

	// With two tasks "the second needs the first" is ordinary, not a shape
	// worth reporting.
	t.Run("says nothing about a two-task plan", func(t *testing.T) {
		if AnalyseDeps(depPlan(t, []spec{{id: "T1"}, {id: "T2", deps: deps("T1")}})).IsChain {
			t.Fatal("expected no chain")
		}
	})

	t.Run("does not call a plan of independent tasks a chain", func(t *testing.T) {
		if AnalyseDeps(depPlan(t, []spec{{id: "T1"}, {id: "T2"}, {id: "T3"}})).IsChain {
			t.Fatal("expected no chain")
		}
	})
}

func TestAnalyseDepsDependenciesWithNothingInCommon(t *testing.T) {
	t.Run("reports a dependency between tasks that share no declared file", func(t *testing.T) {
		u := AnalyseDeps(depPlan(t, []spec{
			{id: "T1", files: files("src/cli.ts")},
			{id: "T2", deps: deps("T1"), files: files("docs/README.md")},
		})).Unshared
		if len(u) != 1 {
			t.Fatalf("got %+v", u)
		}
		if u[0].TaskID != "T2" || u[0].Dep != "T1" {
			t.Fatalf("got %+v", u[0])
		}
	})

	t.Run("says nothing when the files overlap", func(t *testing.T) {
		u := AnalyseDeps(depPlan(t, []spec{
			{id: "T1", files: files("src/cli.ts")},
			{id: "T2", deps: deps("T1"), files: files("./SRC/cli.ts", "src/x.ts")},
		})).Unshared
		if len(u) != 0 {
			t.Fatalf("got %+v", u)
		}
	})

	// normalizeFile is path.trim()...toLowerCase(): trim keeps U+0085, and
	// toLowerCase maps U+0130 to "i" and U+0307 and a word-final sigma to
	// U+03C2, so these pairs compare as they do in the TypeScript.
	t.Run("compares file names with JavaScript's trim and toLowerCase", func(t *testing.T) {
		cases := []struct {
			name, theirs, ours string
			unshared           bool
		}{
			{"U+0085 is not trimmed", "a.txt\u0085", "a.txt", true},
			{"the BOM and a space are trimmed", "\ufeffa.txt ", "a.txt", false},
			{"U+0130 lowers to two characters", "\u0130.txt", "i.txt", true},
			{"a word-final sigma lowers to the final form", "\u0391\u03a3 x.md", "\u03b1\u03c2 x.md", false},
			{"a word-final sigma is not the medial form", "\u0391\u03a3 x.md", "\u03b1\u03c3 x.md", true},
		}
		for _, c := range cases {
			u := AnalyseDeps(depPlan(t, []spec{
				{id: "T1", files: files(c.theirs)},
				{id: "T2", deps: deps("T1"), files: files(c.ours)},
			})).Unshared
			if got := len(u) == 1; got != c.unshared {
				t.Errorf("%s: unshared = %+v", c.name, u)
			}
		}
	})

	// `files` is advisory and plenty of good plans leave it empty. An absent
	// declaration is no evidence, not evidence of absence.
	t.Run("says nothing when either side declared no files", func(t *testing.T) {
		u := AnalyseDeps(depPlan(t, []spec{{id: "T1", files: files("src/cli.ts")}, {id: "T2", deps: deps("T1")}})).Unshared
		if len(u) != 0 {
			t.Fatalf("got %+v", u)
		}
	})
}

func TestFormatDepWarnings(t *testing.T) {
	t.Run("is silent about a graph with nothing to answer for", func(t *testing.T) {
		if got := FormatDepWarnings(depPlan(t, []spec{{id: "T1"}, {id: "T2"}}), "  "); len(got) != 0 {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("shows both sides of an unshared dependency, so it can be judged", func(t *testing.T) {
		text := strings.Join(FormatDepWarnings(depPlan(t, []spec{
			{id: "T1", files: files("src/cli.ts")},
			{id: "T2", deps: deps("T1"), files: files("docs/README.md")},
		}), "  "), "\n")
		for _, s := range []string{"T2 <- T1", "docs/README.md", "src/cli.ts"} {
			if !strings.Contains(text, s) {
				t.Fatalf("missing %q in:\n%s", s, text)
			}
		}
	})

	// A chain already says "every task depends on its predecessor". Adding
	// "T1 carries the most" underneath it is the same fact twice.
	t.Run("does not repeat the chain warning as a blast-radius note", func(t *testing.T) {
		text := strings.Join(FormatDepWarnings(depPlan(t, []spec{{id: "T1"}, {id: "T2", deps: deps("T1")}, {id: "T3", deps: deps("T2")}}), "  "), "\n")
		if !strings.Contains(text, "strict linear chain") {
			t.Fatalf("missing chain warning:\n%s", text)
		}
		if strings.Contains(text, "carries the most") {
			t.Fatalf("unexpected blast-radius note:\n%s", text)
		}
	})

	// Same reason: under a chain warning every dependency is already a
	// suspect, so listing each one is advice at twice the length.
	t.Run("does not list unshared dependencies under a chain warning", func(t *testing.T) {
		chained := depPlan(t, []spec{
			{id: "T1", files: files("src/a.ts")},
			{id: "T2", deps: deps("T1"), files: files("src/b.ts")},
			{id: "T3", deps: deps("T2"), files: files("docs/x.md")},
		})
		if n := len(AnalyseDeps(chained).Unshared); n != 2 {
			t.Fatalf("got %d unshared", n)
		}
		if strings.Contains(strings.Join(FormatDepWarnings(chained, "  "), "\n"), "share no declared files") {
			t.Fatal("unshared list shown under a chain warning")
		}
	})

	t.Run("bounds the unshared list rather than printing a page of it", func(t *testing.T) {
		text := strings.Join(FormatDepWarnings(widePlan(t), "  "), "\n")
		if !strings.Contains(text, "8 dependencies") || !strings.Contains(text, "... and 3 more") {
			t.Fatalf("got:\n%s", text)
		}
	})
}

func widePlan(t *testing.T) Plan {
	specs := []spec{{id: "H", files: files("src/hub.ts")}}
	for i := 0; i < 8; i++ {
		n := string(rune('0' + i))
		specs = append(specs, spec{id: "T" + n, deps: deps("H"), files: files("src/leaf" + n + ".ts")})
	}
	return depPlan(t, specs)
}

// Not in the TypeScript tests: the lines below were printed by
// formatDepWarnings for the same plans, and pin the text byte for byte.
func TestFormatDepWarningsMatchesTypeScript(t *testing.T) {
	t.Run("chain", func(t *testing.T) {
		got := FormatDepWarnings(depPlan(t, []spec{{id: "T1"}, {id: "T2", deps: deps("T1")}, {id: "T3", deps: deps("T2")}}), "  ")
		want := []string{
			"  warning:  this plan is a strict linear chain — every task depends on exactly",
			"            the one before it. Planners produce that shape by default and it is",
			"            rarely the real graph. It also has no slack: the first task to block",
			"            takes every task after it down with it, needed or not.",
			"            Read each `deps` and delete the ones that are not real.",
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("\n got: %q\nwant: %q", got, want)
		}
	})

	t.Run("worst case and bounded unshared list, empty indent", func(t *testing.T) {
		got := FormatDepWarnings(widePlan(t), "")
		want := []string{
			"note:     H carries the most — 8 tasks would be skipped",
			"          if it blocked. Worth being sure they all really need it.",
			"note:     8 dependencies connect tasks that share no declared files:",
			"            T0 <- H   (src/leaf0.ts vs src/hub.ts)",
			"            T1 <- H   (src/leaf1.ts vs src/hub.ts)",
			"            T2 <- H   (src/leaf2.ts vs src/hub.ts)",
			"            T3 <- H   (src/leaf3.ts vs src/hub.ts)",
			"            T4 <- H   (src/leaf4.ts vs src/hub.ts)",
			"            ... and 3 more",
			"          That can be legitimate — a task may import what an earlier one",
			"          wrote without touching its files — but it is where an invented",
			"          dependency shows up.",
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("\n got: %q\nwant: %q", got, want)
		}
	})

	t.Run("one unshared dependency", func(t *testing.T) {
		got := FormatDepWarnings(depPlan(t, []spec{{id: "T1", files: files("a", "b")}, {id: "T2", deps: deps("T1"), files: files("c")}}), "  ")
		want := []string{
			"  note:     1 dependency connects tasks that share no declared files:",
			"              T2 <- T1   (c vs a, b)",
			"            That can be legitimate — a task may import what an earlier one",
			"            wrote without touching its files — but it is where an invented",
			"            dependency shows up.",
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("\n got: %q\nwant: %q", got, want)
		}
	})
}
