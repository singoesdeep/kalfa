package followup

import (
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/planning"
)

// From tests/followup.test.ts, the cases whose bodies call only
// buildFollowupPlan, sourceArea, PlanSchema and validateRevision. The rest
// of their describe blocks call followup() and are ported with it.

func mustBuild(t *testing.T, runID string, round int, open, ledger []plan.LedgerEntry, limit int) plan.Plan {
	t.Helper()
	p, ok, err := BuildFollowupPlan(runID, round, open, ledger, limit)
	if err != nil || !ok {
		t.Fatalf("BuildFollowupPlan: ok %v, err %v", ok, err)
	}
	return p
}

func openEntry(id, file, message string) plan.LedgerEntry {
	return plan.LedgerEntry{ID: id, Round: 1, RunID: "r", Task: "T", Severity: "major", File: ptr(file), Message: message, Status: plan.FindingOpen}
}

// describe('kalfa followup: the plan')
func TestKalfaFollowupThePlan(t *testing.T) {
	t.Run("groups by the first two directory segments", func(t *testing.T) {
		for in, want := range map[string]string{
			"crates/tohum-proto/src/frame.rs": "crates/tohum-proto",
			"src/runner/lanes.ts":             "src/runner",
			"src/main.ts":                     "src",
			"README.md":                       ".",
			"":                                "(no file)",
		} {
			if got := SourceArea(in); got != want {
				t.Errorf("SourceArea(%q) = %q, want %q", in, got, want)
			}
		}
	})

	t.Run("chains every later task that lists a file onto the last earlier one that did", func(t *testing.T) {
		p := mustBuild(t, "r", 1, []plan.LedgerEntry{
			openEntry("a", "a/x/1.ts", "also touches shared/lib/util.ts"),
			openEntry("b", "b/y/2.ts", "and shared/lib/util.ts"),
			openEntry("c", "shared/lib/util.ts", "x"),
		}, nil, 0)
		var got [][]any
		for _, task := range p.Tasks {
			got = append(got, []any{task.ID, task.Deps})
		}
		want := [][]any{{"F1.1", []string{}}, {"F1.2", []string{"F1.1"}}, {"F1.3", []string{"F1.2"}}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("ids and deps = %v, want %v", got, want)
		}
		if _, ok, err := BuildFollowupPlan("r", 1, nil, nil, 0); ok || err != nil {
			t.Fatalf("BuildFollowupPlan(r, 1, []) = ok %v, err %v; want undefined", ok, err)
		}
	})

	t.Run("does not chain areas that merely cite the same decision record", func(t *testing.T) {
		p := mustBuild(t, "r", 1, []plan.LedgerEntry{
			openEntry("a", "a/x/1.ts", "contradicts docs/adr/0007-cache.md"),
			openEntry("b", "b/y/2.ts", "also see docs/adr/0007-cache.md"),
		}, nil, 0)
		var deps [][]string
		var files []string
		for _, task := range p.Tasks {
			deps = append(deps, task.Deps)
			files = append(files, task.Files...)
		}
		if !reflect.DeepEqual(deps, [][]string{{}, {}}) {
			t.Fatalf("deps = %v", deps)
		}
		if !reflect.DeepEqual(files, []string{"a/x/1.ts", "b/y/2.ts"}) {
			t.Fatalf("files = %v", files)
		}
	})
}

// runPlanWith is RUN_PLAN as a plain value, with extra keys.
func runPlanWith(extra map[string]any) map[string]any {
	out := map[string]any{
		"version": 1,
		"goal":    "Build the thing",
		"tasks": []any{
			map[string]any{"id": "T1", "title": "runner"},
			map[string]any{"id": "T2", "title": "cli"},
			map[string]any{"id": "T3", "title": "docs"},
		},
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

// describe('plan schema: parentRunId')
func TestPlanSchemaParentRunId(t *testing.T) {
	t.Run("accepts an optional parentRunId, and old plans still load", func(t *testing.T) {
		p, issues := plan.ParsePlan(runPlanWith(map[string]any{"parentRunId": RUN}))
		if len(issues) > 0 || p.ParentRunID != RUN {
			t.Fatalf("parentRunId = %q, issues %v", p.ParentRunID, issues)
		}
		old, issues := plan.ParsePlan(runPlanWith(nil))
		if len(issues) > 0 || old.ParentRunID != "" {
			t.Fatalf("old plan: parentRunId %q, issues %v", old.ParentRunID, issues)
		}
		if _, issues := plan.ParsePlan(runPlanWith(map[string]any{"parentRunId": ""})); len(issues) == 0 {
			t.Fatal("an empty parentRunId parsed")
		}
	})

	t.Run("survives a mid-run revision of a follow-up plan", func(t *testing.T) {
		p, issues := plan.ParsePlan(map[string]any{
			"version":     1,
			"goal":        "g",
			"parentRunId": RUN,
			"tasks": []any{
				map[string]any{"id": "T1", "title": "one"},
				map[string]any{"id": "T2", "title": "two", "deps": []any{"T1"}},
			},
		})
		if len(issues) > 0 {
			t.Fatal(issues)
		}
		input := planning.ReplanInput{
			Plan:    p,
			Trigger: p.Tasks[1],
			Reason:  "no attempt passed",
			Done:    []planning.DoneTask{{ID: "T1", Title: "one", Commit: "abc12345"}},
			Settled: []string{},
			UsedIDs: []string{"T1", "T2"},
		}
		rev, errs, ok := planning.ValidateRevision(input, map[string]any{
			"tasks":   []any{map[string]any{"id": "T2b", "title": "two, smaller", "deps": []any{"T1"}}},
			"changes": []any{map[string]any{"kind": "rewrite", "task": "T2", "into": []any{"T2b"}, "why": "too big"}},
		})
		if !ok {
			t.Fatalf("ok = false: %s", errs)
		}
		if rev.Plan.ParentRunID != RUN {
			t.Fatalf("parentRunId = %q", rev.Plan.ParentRunID)
		}
	})
}

// describe('W5: reopened findings'), its one case that calls only
// buildFollowupPlan.
func TestW5ReopenedFindingsInThePlan(t *testing.T) {
	t.Run("adds no challenges task when nothing reopens", func(t *testing.T) {
		rejected := plan.LedgerEntry{
			ID: "old:T1:1", Round: 1, RunID: "old", Task: "T1", Severity: "major", File: ptr("src/runner/lanes.ts"),
			Line: ptr(400), Message: "lanes land out of order", Status: plan.FindingOpen, Adr: ptr("0004"),
		}
		p := mustBuild(t, RUN, 1, []plan.LedgerEntry{rejected}, nil, 0)
		for _, task := range p.Tasks {
			if task.Title == ChallengesTitle {
				t.Fatalf("plan has a %q task", ChallengesTitle)
			}
		}
	})
}

// describe('A1: follow-up task sizes'), its one case that calls only
// buildFollowupPlan.
func TestA1FollowupTaskSizes(t *testing.T) {
	t.Run("keeps the existing title at the limit and chunks fileless findings before Challenges", func(t *testing.T) {
		entry := func(id, file string) plan.LedgerEntry {
			e := plan.LedgerEntry{ID: id, Round: 1, RunID: RUN, Task: "T1", Severity: "major", Message: "x", Status: plan.FindingOpen}
			if file != "" {
				e.File = ptr(file)
			}
			return e
		}
		challenge := func(id, reopens string) plan.LedgerEntry {
			e := entry(id, "src/panel/a.ts")
			e.Reopens = ptr(reopens)
			return e
		}
		p := mustBuild(t, RUN, 1, []plan.LedgerEntry{
			entry("a", "src/panel/a.ts"),
			entry("b", "src/panel/b.ts"),
			entry("without-file-1", ""),
			entry("without-file-2", ""),
			entry("without-file-3", ""),
			challenge("challenge-1", "old-1"),
			challenge("challenge-2", "old-2"),
			challenge("challenge-3", "old-3"),
		}, nil, 2)
		var titles []string
		for _, task := range p.Tasks {
			titles = append(titles, task.Title)
		}
		want := []string{
			"Review findings in src/panel (2)",
			"Review findings in findings without a file (part 1 of 2, 2)",
			"Review findings in findings without a file (part 2 of 2, 1)",
			ChallengesTitle,
		}
		if !reflect.DeepEqual(titles, want) {
			t.Fatalf("titles = %q, want %q", titles, want)
		}
		for _, c := range []struct {
			task int
			text string
		}{{1, "[without-file-1]"}, {1, "[without-file-2]"}, {2, "[without-file-3]"}, {3, "[challenge-3]"}} {
			if !strings.Contains(p.Tasks[c.task].Details, c.text) {
				t.Errorf("task %d details lack %q", c.task, c.text)
			}
		}
		if !reflect.DeepEqual(p.Tasks[3].Deps, []string{"F1.1"}) {
			t.Fatalf("challenges deps = %v", p.Tasks[3].Deps)
		}
	})
}

// Go port: the acceptance lines of the task that ported plan.go, and the
// cost and trend half, which the TypeScript tests reach only through
// followup().
func TestGoPortPlanning(t *testing.T) {
	t.Run("SourceArea of no file, a root file and a deep file", func(t *testing.T) {
		for in, want := range map[string]string{"": "(no file)", "a.ts": ".", "src/panel/x/a.ts": "src/panel"} {
			if got := SourceArea(in); got != want {
				t.Errorf("SourceArea(%q) = %q, want %q", in, got, want)
			}
		}
	})

	t.Run("RenderTrend prints $? for an unknown cost and two decimals otherwise", func(t *testing.T) {
		got := RenderTrend([]RoundTrend{{Round: 1, Findings: 3}, {Round: 2, Findings: 0, CostUsd: ptr(1.5)}})
		if want := "round 1: 3 findings $? · round 2: 0 findings $1.50"; got != want {
			t.Fatalf("RenderTrend = %q, want %q", got, want)
		}
		if got := RenderTrend(nil); got != "" {
			t.Fatalf("RenderTrend(nil) = %q", got)
		}
	})

	t.Run("RenderFindingsDoc counts severities and lists by task", func(t *testing.T) {
		doc := RenderFindingsDoc("r", 2, []plan.LedgerEntry{
			{ID: "r:T2:1", Task: "T2", Severity: "major", File: ptr("src/a.ts"), Line: ptr(4), Message: "m1", Suggestion: ptr("s")},
			{ID: "r:T1:1", Task: "T1", Severity: "minor", Message: "m2"},
			{ID: "r:T2:2", Task: "T2", Severity: "blocker", File: ptr(""), Message: "m3"},
		})
		want := strings.Join([]string{
			"# Open review findings: run r",
			"",
			"Round 2. Written by `kalfa followup` from `kalfa.findings.json`; the ledger is the record, this list is regenerated from it.",
			"",
			"3 open finding(s): 1 blocker, 1 major, 1 minor.",
			"",
			"## T2",
			"",
			"- **major** `src/a.ts:4`: m1 (`r:T2:1`)",
			"  - suggestion: s",
			"- **blocker**: m3 (`r:T2:2`)",
			"",
			"## T1",
			"",
			"- **minor**: m2 (`r:T1:1`)",
			"",
		}, "\n")
		if doc != want {
			t.Fatalf("doc:\n%s\nwant:\n%s", doc, want)
		}
		if got := RenderFindingsDoc("r", 1, nil); !strings.HasSuffix(got, "No open findings.\n") {
			t.Fatalf("empty doc = %q", got)
		}
	})

	t.Run("PATH_IN_TEXT backtracks into a shorter match where the lookahead fails", func(t *testing.T) {
		for text, want := range map[string][]string{
			"see src/a.b.c/ and src/x.ts.":       {"src/a.b", "src/x.ts"},
			"x:src/a.ts @src/b.ts -src/c.ts":     {"-src/c.ts"},
			"https://example.com/a/b.html":       nil,
			"(src/a.ts) and docs/adr/0007-x.md":  {"src/a.ts", "docs/adr/0007-x.md"},
			"src/a.ts/ not a file, a/b/c.d-e.ts": {"a/b/c.d-e.ts"},
			"src//a.ts and ./src/b.ts":           {"./src/b.ts"},
		} {
			if got := pathsInText(text); !slices.Equal(got, want) {
				t.Errorf("pathsInText(%q) = %q, want %q", text, got, want)
			}
		}
	})

	t.Run("RunCostUsd and RoundTrends read state.json for the current run and the last run_end for others", func(t *testing.T) {
		f := newFixture(t)
		task := func(id string, cost float64) obj {
			return obj{{"id", id}, {"status", "done"}, {"attempts", []any{}}, {"costUsd", cost}, {"durationMs", 0}}
		}
		f.write(".kalfa/state.json", runState(RUN,
			kv{"tasks", obj{{"T1", task("T1", 10)}, {"T2", task("T2", 2.25)}, {"T3", task("T3", 0)}}},
			kv{"replans", []any{obj{
				{"revision", 1}, {"at", "x"}, {"trigger", obj{{"id", "T3"}, {"title", "docs"}}}, {"outcome", "revised"}, {"costUsd", 0.25},
			}}},
		))
		f.write(".kalfa/journal.jsonl", f.read(".kalfa/journal.jsonl")+
			`{"at":"x","runId":"p","type":"run_end","costUsd":20}`+"\n"+
			`{"at":"x","runId":"p","type":"run_end","costUsd":51}`+"\n"+
			`{"at":"x","runId":"`+RUN+`","type":"run_end","costUsd":99}`+"\n")

		if cost, ok, err := RunCostUsd(f.dir, RUN, ""); err != nil || !ok || cost != 12.5 {
			t.Fatalf("RunCostUsd(RUN) = %v, %v, %v", cost, ok, err)
		}
		if cost, ok, err := RunCostUsd(f.dir, "p", ".kalfa"); err != nil || !ok || cost != 51 {
			t.Fatalf("RunCostUsd(p) = %v, %v, %v", cost, ok, err)
		}
		if _, ok, err := RunCostUsd(f.dir, "gone", ""); err != nil || ok {
			t.Fatalf("RunCostUsd(gone) = %v, %v", ok, err)
		}

		entry := func(id string, round int, runID string) plan.LedgerEntry {
			return plan.LedgerEntry{ID: id, Round: round, RunID: runID, Task: "T1", Severity: "minor", Message: id, Status: plan.FindingOpen}
		}
		ledger := []plan.LedgerEntry{entry("p:T1:1", 1, "p"), entry("p:T1:2", 1, "p"), entry("gone:T1:1", 3, "gone"), entry("p:T1:3", 1, "p")}
		trend, err := RoundTrends(f.dir, "", ledger, &TrendRun{RunID: RUN, Round: 2})
		if err != nil {
			t.Fatal(err)
		}
		if got, want := RenderTrend(trend), "round 1: 3 findings $51.00 · round 2: 0 findings $12.50 · round 3: 1 findings $?"; got != want {
			t.Fatalf("trend = %q, want %q", got, want)
		}
		// A round with a known and an unknown run is unknown.
		trend, err = RoundTrends(f.dir, "", append(ledger, entry("gone:T1:2", 1, "gone")), nil)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := RenderTrend(trend), "round 1: 4 findings $? · round 3: 1 findings $?"; got != want {
			t.Fatalf("trend = %q, want %q", got, want)
		}
	})

	t.Run("RunCostUsd fails on a JSON null journal line, as the TypeScript throws", func(t *testing.T) {
		f := newFixture(t)
		f.write(".kalfa/journal.jsonl", "null\n")
		if _, _, err := RunCostUsd(f.dir, "p", ""); err == nil || err.Error() != "Cannot read properties of null (reading 'type')" {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("BuildFollowupPlan refuses an empty run id, as PlanSchema.parse throws", func(t *testing.T) {
		_, _, err := BuildFollowupPlan("", 1, []plan.LedgerEntry{openEntry("a", "a.ts", "m")}, nil, 0)
		if err == nil || !regexp.MustCompile(`parentRunId`).MatchString(err.Error()) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("the plan marshals to JSON.stringify's key order with empty arrays", func(t *testing.T) {
		p := mustBuild(t, "r", 1, []plan.LedgerEntry{openEntry("a", "a.ts", "m")}, nil, 0)
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(raw), `{"version":1,"goal":`) || !strings.Contains(string(raw), `"parentRunId":"r","tasks":[{"id":"F1.1"`) ||
			!strings.Contains(string(raw), `"deps":[],"files":["a.ts"],"acceptance":[`) {
			t.Fatalf("plan JSON = %s", raw)
		}
	})
}
