package followup

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
)

// The cases of tests/followup.test.ts that call followup(). The cases of the
// same describe blocks that do not are in collect_test.go, ledger_test.go and
// plan_test.go.

type runOpt func(*FollowupOptions)

var noForce runOpt = func(o *FollowupOptions) { o.Force = false }

func withRunID(id string) runOpt { return func(o *FollowupOptions) { o.RunID = id } }

func withMaxRounds(n int) runOpt { return func(o *FollowupOptions) { o.MaxFollowupRounds = n } }

func withMaxPerTask(n int) runOpt { return func(o *FollowupOptions) { o.MaxFindingsPerTask = n } }

// run is the TypeScript run(): followup with --force unless told otherwise,
// since the fixture has a plan file in place.
func (f *fixture) run(opts ...runOpt) (int, string) {
	f.t.Helper()
	var out strings.Builder
	o := FollowupOptions{Cwd: f.dir, Force: true, Write: func(text string) { out.WriteString(text) }}
	for _, opt := range opts {
		opt(&o)
	}
	code, err := Followup(o)
	if err != nil {
		f.t.Fatalf("Followup: %v", err)
	}
	return code, out.String()
}

func (f *fixture) exists(rel string) bool {
	_, err := os.Stat(filepath.Join(f.dir, filepath.FromSlash(rel)))
	return err == nil
}

func (f *fixture) remove(rel string) {
	f.t.Helper()
	if err := os.RemoveAll(filepath.Join(f.dir, filepath.FromSlash(rel))); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) ledger() plan.Ledger {
	f.t.Helper()
	l, err := plan.ReadLedger(f.dir)
	if err != nil {
		f.t.Fatal(err)
	}
	return l
}

func (f *fixture) writeLedger(entries ...plan.LedgerEntry) {
	f.t.Helper()
	f.write(plan.LedgerFile, plan.RenderLedger(plan.Ledger{Version: 1, Findings: entries}))
}

// loadPlan is loadPlan(dir, 'kalfa.plan.json').plan.
func (f *fixture) loadPlan() plan.Plan {
	f.t.Helper()
	p, _, err := config.LoadPlan(f.dir, PlanFile)
	if err != nil {
		f.t.Fatal(err)
	}
	return p
}

// parsePlan is PlanSchema.parse(JSON.parse(read('kalfa.plan.json'))).
func (f *fixture) parsePlan() plan.Plan {
	f.t.Helper()
	raw, err := parseJSON([]byte(f.read(PlanFile)))
	if err != nil {
		f.t.Fatal(err)
	}
	p, issues := plan.ParsePlan(raw)
	if len(issues) > 0 {
		f.t.Fatal(issues)
	}
	return p
}

func (f *fixture) readAll(files []string) []string {
	f.t.Helper()
	out := make([]string, len(files))
	for i, rel := range files {
		out[i] = f.read(rel)
	}
	return out
}

// outputs are the three files followup writes.
func outputs() []string {
	return []string{plan.LedgerFile, "docs/review/findings-" + RUN + ".md", PlanFile}
}

func ids(entries []plan.LedgerEntry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.ID
	}
	return out
}

func entryByID(entries []plan.LedgerEntry, id string) (plan.LedgerEntry, bool) {
	for _, e := range entries {
		if e.ID == id {
			return e, true
		}
	}
	return plan.LedgerEntry{}, false
}

// idStatus is [f.id, f.<field>, f.status] for each entry, field being
// message or file.
func idFieldStatus(entries []plan.LedgerEntry, field func(plan.LedgerEntry) string) [][3]string {
	out := make([][3]string, len(entries))
	for i, e := range entries {
		out[i] = [3]string{e.ID, field(e), string(e.Status)}
	}
	return out
}

func message(e plan.LedgerEntry) string { return e.Message }

func file(e plan.LedgerEntry) string { return optText(e.File) }

var bracketed = regexp.MustCompile(`\[[^\]]+\]`)

// bracketsIn is plan.tasks.flatMap((t) => t.details.match(/\[[^\]]+\]/g) ?? []).
func bracketsIn(p plan.Plan) []string {
	out := []string{}
	for _, task := range p.Tasks {
		out = append(out, bracketed.FindAllString(task.Details, -1)...)
	}
	return out
}

var listedID = regexp.MustCompile(`(?m)^- \[([^\]]+)\]`)

// listedIDs is [...details.matchAll(/^- \[([^\]]+)\]/gm)].map((m) => m[1]).
func listedIDs(details string) []string {
	out := []string{}
	for _, m := range listedID.FindAllStringSubmatch(details, -1) {
		out = append(out, m[1])
	}
	return out
}

func titles(p plan.Plan) []string {
	out := make([]string, len(p.Tasks))
	for i, task := range p.Tasks {
		out[i] = task.Title
	}
	return out
}

func idTitles(p plan.Plan) [][2]string {
	out := make([][2]string, len(p.Tasks))
	for i, task := range p.Tasks {
		out[i] = [2]string{task.ID, task.Title}
	}
	return out
}

// without is a state object with key left out, as JSON.stringify drops a key
// set to undefined.
func without(o obj, key string) obj {
	out := obj{}
	for _, p := range o {
		if p.k != key {
			out = append(out, p)
		}
	}
	return out
}

// doneTask is a done task record, with extra keys after the defaults.
func doneTask(id string, extra ...kv) obj {
	return append(obj{{"id", id}, {"status", "done"}, {"attempts", []any{}}, {"costUsd", 0}, {"durationMs", 0}}, extra...)
}

// landedOverReview is a task record's landedOverReview after attempts.
func landedOverReview(attempts int) kv {
	return kv{"landedOverReview", obj{
		{"attempts", attempts}, {"blockingSeverity", "blocker"}, {"findings", []any{}},
		{"evidenceDir", ".kalfa/runs/" + RUN + "/artifacts/T1"},
	}}
}

// planWithParent is { ...RUN_PLAN, parentRunId: parent }.
func planWithParent(parent string) obj {
	return append(append(obj{}, runPlan...), kv{"parentRunId", parent})
}

func journalLines(t *testing.T, events ...obj) string {
	t.Helper()
	lines := make([]string, len(events))
	for i, e := range events {
		raw, err := marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		lines[i] = string(raw)
	}
	return strings.Join(lines, "\n") + "\n"
}

func wantCode(t *testing.T, got, want int, out string) {
	t.Helper()
	if got != want {
		t.Fatalf("exit code %d, want %d; output:\n%s", got, want, out)
	}
}

func wantContains(t *testing.T, text, sub string) {
	t.Helper()
	if !strings.Contains(text, sub) {
		t.Errorf("%q not in:\n%s", sub, text)
	}
}

func wantNotContains(t *testing.T, text, sub string) {
	t.Helper()
	if strings.Contains(text, sub) {
		t.Errorf("%q unexpectedly in:\n%s", sub, text)
	}
}

func wantEqual(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %#v, want %#v", what, got, want)
	}
}

// describe('kalfa followup: the ledger')
func TestKalfaFollowupTheLedger(t *testing.T) {
	t.Run("records the last reviewed attempt of each task, with stable ids and renumbered ADR references", func(t *testing.T) {
		f := newFixture(t)
		code, out := f.run()
		wantCode(t, code, 0, out)

		ledger := f.ledger()
		wantEqual(t, "version", ledger.Version, 1)
		wantEqual(t, "ids", ids(ledger.Findings), []string{
			RUN + ":T1:1",
			// T1:2 was refuted by git and is not carried forward; ids do not shift.
			RUN + ":T1:3",
			RUN + ":T2:1",
			RUN + ":T3:1",
		})

		lanes, runner, cli, docs := ledger.Findings[0], ledger.Findings[1], ledger.Findings[2], ledger.Findings[3]
		wantEqual(t, "lanes", lanes, plan.LedgerEntry{
			ID:         RUN + ":T1:1",
			RunID:      RUN,
			Task:       "T1",
			Attempt:    ptr(2),
			Severity:   "major",
			File:       ptr("src/runner/lanes.ts"),
			Line:       ptr(42),
			Message:    "Lane landing contradicts ADR 0009 (see docs/adr/0009-cache.md)",
			Suggestion: ptr("Follow ADR-0009"),
			Status:     plan.FindingOpen,
			Round:      1,
		})
		wantEqual(t, "runner file", optText(runner.File), "src/runner/runner.ts")
		wantContains(t, cli.Message, "status reads the lock wrong")
		wantNotContains(t, cli.Message, "old")
		if docs.File != nil || docs.Line != nil {
			t.Errorf("docs file %v line %v, want both absent", docs.File, docs.Line)
		}
		text := f.read(plan.LedgerFile)
		wantNotContains(t, text, "stale finding from attempt 1")
		wantNotContains(t, text, "0042")
	})

	t.Run("is idempotent: a second run writes byte-identical files", func(t *testing.T) {
		f := newFixture(t)
		code, out := f.run()
		wantCode(t, code, 0, out)
		first := f.readAll(outputs())
		code, out = f.run()
		wantCode(t, code, 0, out)
		wantContains(t, out, "0 new")
		wantEqual(t, "files", f.readAll(outputs()), first)
	})

	t.Run("keeps what a builder recorded in the ledger, and drops handled findings from the list and plan", func(t *testing.T) {
		f := newFixture(t)
		f.run()
		ledger := f.ledger()
		ledger.Findings[0].Status = plan.FindingFixed
		ledger.Findings[0].Test = ptr("tests/lanes.test.ts > lands in order")
		extra := jsstr.NewObject()
		extra.Set("note", "added by hand")
		ledger.Findings[0].Extra = extra
		f.write(plan.LedgerFile, plan.RenderLedger(ledger))

		code, out := f.run()
		wantCode(t, code, 0, out)
		after := f.ledger()
		if len(after.Findings) != 4 {
			t.Fatalf("%d findings, want 4", len(after.Findings))
		}
		first := after.Findings[0]
		wantEqual(t, "status", first.Status, plan.FindingFixed)
		wantEqual(t, "test", optText(first.Test), "tests/lanes.test.ts > lands in order")
		var note any
		if first.Extra != nil {
			note, _ = first.Extra.Get("note")
		}
		wantEqual(t, "note", note, any("added by hand"))
		wantNotContains(t, f.read("docs/review/findings-"+RUN+".md"), RUN+":T1:1")
		wantNotContains(t, f.read(PlanFile), RUN+":T1:1")
	})

	t.Run("refuses to start when the ledger is malformed, and writes nothing", func(t *testing.T) {
		f := newFixture(t)
		f.write(plan.LedgerFile, "{ nope")
		before := f.read(PlanFile)
		code, out := f.run()
		wantCode(t, code, 1, out)
		wantContains(t, out, "kalfa.findings.json is not valid JSON")
		wantEqual(t, "plan", f.read(PlanFile), before)
		if f.exists("docs/review") {
			t.Error("docs/review was created")
		}
	})
}

// describe('kalfa followup: an unreadable latest review'), the cases that
// call followup().
func TestKalfaFollowupAnUnreadableLatestReviewFollowup(t *testing.T) {
	t1 := ".kalfa/runs/" + RUN + "/artifacts/T1/2/review.findings.json"
	expectNothingWritten := func(t *testing.T, f *fixture, planBefore string) {
		t.Helper()
		if f.exists(plan.LedgerFile) {
			t.Error("kalfa.findings.json was written")
		}
		if f.exists("docs/review") {
			t.Error("docs/review was created")
		}
		wantEqual(t, "plan", f.read(PlanFile), planBefore)
	}

	t.Run("fails on a truncated review artifact, naming it, and writes nothing", func(t *testing.T) {
		f := newFixture(t)
		f.write(attempt("T1", 2)+"/review.findings.json", `{ "findings": [ { "severity": "major", "summ`)
		before := f.read(PlanFile)
		code, out := f.run()
		wantCode(t, code, 1, out)
		wantContains(t, out, t1+" is not valid JSON")
		expectNothingWritten(t, f, before)
	})

	t.Run("fails on a review artifact with no findings list, and writes nothing", func(t *testing.T) {
		f := newFixture(t)
		f.write(attempt("T1", 2)+"/review.findings.json", obj{{"discarded", []any{}}})
		before := f.read(PlanFile)
		code, out := f.run()
		wantCode(t, code, 1, out)
		wantContains(t, out, t1+` has no "findings" list`)
		expectNothingWritten(t, f, before)
	})
}

// describe('kalfa followup: the findings document')
func TestKalfaFollowupTheFindingsDocument(t *testing.T) {
	t.Run("lists the open findings of the run, by task", func(t *testing.T) {
		f := newFixture(t)
		_, out := f.run()
		doc := f.read("docs/review/findings-" + RUN + ".md")
		wantContains(t, doc, "# Open review findings: run "+RUN)
		wantContains(t, doc, "4 open finding(s): 0 blocker, 2 major, 2 minor.")
		wantContains(t, doc, "## T1")
		wantContains(t, doc, "## T3")
		wantContains(t, doc, "- **major** `src/runner/lanes.ts:42`: Lane landing contradicts ADR 0009")
		wantContains(t, doc, "(`"+RUN+":T3:1`)")
		wantContains(t, out, "wrote docs/review/findings-"+RUN+".md")
	})
}

// describe('kalfa followup: the plan'), the cases that call followup().
func TestKalfaFollowupThePlanFollowup(t *testing.T) {
	t.Run("writes a valid plan with parentRunId, one task per source area, chained on shared files", func(t *testing.T) {
		f := newFixture(t)
		_, out := f.run()
		p := f.loadPlan()
		wantEqual(t, "parentRunId", p.ParentRunID, RUN)

		wantEqual(t, "tasks", idTitles(p), [][2]string{
			{"F1.1", "Review findings in src/cli (1)"},
			{"F1.2", "Review findings in src/runner (2)"},
			{"F1.3", "Review findings in findings without a file (1)"},
		})
		cli, runner, nofile := p.Tasks[0], p.Tasks[1], p.Tasks[2]
		// The src/cli finding names src/runner/lanes.ts, which the src/runner task owns.
		wantEqual(t, "cli files", cli.Files, []string{"src/cli/main.ts", "src/runner/lanes.ts"})
		// The cited decision record is not a file the fix edits.
		wantEqual(t, "runner files", runner.Files, []string{"src/runner/lanes.ts", "src/runner/runner.ts"})
		wantEqual(t, "cli deps", cli.Deps, []string{})
		wantEqual(t, "runner deps", runner.Deps, []string{"F1.1"})
		wantEqual(t, "nofile deps", nofile.Deps, []string{})
		wantEqual(t, "nofile files", nofile.Files, []string{})

		for _, sub := range []string{
			"[" + RUN + ":T1:1] major src/runner/lanes.ts:42: Lane landing contradicts ADR 0009",
			"Verify the claim",
			"regression test on the real code path",
			"reject it with an ADR",
			"Never weaken or delete an existing assertion",
			`"fixed" and its "test"`,
			`"rejected" and its "adr"`,
		} {
			wantContains(t, runner.Details, sub)
		}

		wantContains(t, out, "0 blocker, 2 major, 2 minor")
		wantContains(t, out, "F1.2: Review findings in src/runner (2) (after F1.1)")
		wantContains(t, out, "kalfa validate")
		wantContains(t, out, "git commit")
		wantContains(t, out, "kalfa run")
	})

	t.Run("tells the operator to start a new run when the followed-up run never finished", func(t *testing.T) {
		f := newFixture(t)
		f.write(".kalfa/state.json", without(runState(RUN), "finishedAt"))
		_, out := f.run()
		wantContains(t, out, "kalfa run --new")
		f.write(".kalfa/state.json", runState(RUN))
		_, out = f.run()
		wantNotContains(t, out, "--new")
	})

	t.Run("refuses an existing plan without --force, and writes nothing at all", func(t *testing.T) {
		f := newFixture(t)
		before := f.read(PlanFile)
		code, out := f.run(noForce)
		wantCode(t, code, 1, out)
		wantContains(t, out, "kalfa.plan.json already exists")
		wantContains(t, out, "--force")
		wantEqual(t, "plan", f.read(PlanFile), before)
		if f.exists(plan.LedgerFile) {
			t.Error("kalfa.findings.json was written")
		}
		if f.exists("docs/review") {
			t.Error("docs/review was created")
		}
	})

	t.Run("leaves an existing ledger and findings list untouched when it refuses", func(t *testing.T) {
		f := newFixture(t)
		code, out := f.run()
		wantCode(t, code, 0, out)
		// A later review attempt adds a finding the ledger does not have yet.
		f.write(attempt("T3", 2)+"/review.findings.json", obj{
			{"findings", []any{obj{{"severity", "major"}, {"summary", "new one"}, {"file", "docs/x/y.md"}}}},
		})
		before := f.readAll(outputs())

		code, out = f.run(noForce)
		wantCode(t, code, 1, out)
		wantEqual(t, "files", f.readAll(outputs()), before)
	})

	t.Run("has no other test: it refuses its own earlier output for the same run, and a plan that does not parse", func(t *testing.T) {
		f := newFixture(t)
		code, out := f.run()
		wantCode(t, code, 0, out)
		wantEqual(t, "parentRunId", f.loadPlan().ParentRunID, RUN)
		code, out = f.run(noForce)
		wantCode(t, code, 1, out)

		f.write(PlanFile, "not json")
		code, out = f.run(noForce)
		wantCode(t, code, 1, out)
		wantEqual(t, "plan", f.read(PlanFile), "not json")
	})

	t.Run("overwrites an existing plan with --force", func(t *testing.T) {
		f := newFixture(t)
		f.write(PlanFile, obj{{"version", 1}, {"goal", "something else"}, {"tasks", []any{obj{{"id", "X1"}, {"title", "other work"}}}}})
		code, out := f.run()
		wantCode(t, code, 0, out)
		wantEqual(t, "parentRunId", f.loadPlan().ParentRunID, RUN)
		if !f.exists(plan.LedgerFile) {
			t.Error("no kalfa.findings.json")
		}
		if !f.exists("docs/review/findings-" + RUN + ".md") {
			t.Error("no findings doc")
		}
	})

	t.Run("writes when there is no plan file, without --force", func(t *testing.T) {
		f := newFixture(t)
		f.remove(PlanFile)
		code, out := f.run(noForce)
		wantCode(t, code, 0, out)
		wantEqual(t, "parentRunId", f.loadPlan().ParentRunID, RUN)
	})

	t.Run("leaves the plan alone when nothing is open", func(t *testing.T) {
		f := newFixture(t)
		f.run()
		ledger := f.ledger()
		for i := range ledger.Findings {
			ledger.Findings[i].Status = plan.FindingRejected
			ledger.Findings[i].Adr = ptr("0009")
		}
		f.write(plan.LedgerFile, plan.RenderLedger(ledger))
		before := f.read(PlanFile)

		code, out := f.run()
		wantCode(t, code, 0, out)
		wantContains(t, out, "no open findings")
		wantEqual(t, "plan", f.read(PlanFile), before)
		wantContains(t, f.read("docs/review/findings-"+RUN+".md"), "No open findings.")
	})
}

// describe('kalfa followup: choosing the run')
func TestKalfaFollowupChoosingTheRun(t *testing.T) {
	t.Run("follows up a named run that is not the one in state.json", func(t *testing.T) {
		f := newFixture(t)
		f.write(".kalfa/state.json", runState("20261202-090000"))
		if err := os.MkdirAll(filepath.Join(f.dir, ".kalfa", "runs", "20261202-090000"), 0o755); err != nil {
			t.Fatal(err)
		}
		code, out := f.run(withRunID(RUN))
		wantCode(t, code, 0, out)
		for _, e := range f.ledger().Findings {
			if e.RunID != RUN {
				t.Errorf("entry %s of run %s", e.ID, e.RunID)
			}
		}
	})

	t.Run("defaults to the newest run directory when there is no state", func(t *testing.T) {
		f := newFixture(t)
		f.remove(".kalfa/state.json")
		if err := os.MkdirAll(filepath.Join(f.dir, ".kalfa", "runs", "20261101-000000"), 0o755); err != nil {
			t.Fatal(err)
		}
		code, out := f.run()
		wantCode(t, code, 0, out)
		wantEqual(t, "runId", f.ledger().Findings[0].RunID, RUN)
	})

	t.Run("fails on a run that does not exist, without creating it", func(t *testing.T) {
		f := newFixture(t)
		code, out := f.run(withRunID("nope"))
		wantCode(t, code, 1, out)
		wantContains(t, out, "no run nope")
		if f.exists(".kalfa/runs/nope") {
			t.Error(".kalfa/runs/nope was created")
		}
		if f.exists(plan.LedgerFile) {
			t.Error("kalfa.findings.json was written")
		}
	})

	t.Run("fails when nothing has run", func(t *testing.T) {
		f := newFixture(t)
		f.remove(".kalfa")
		code, out := f.run()
		wantCode(t, code, 1, out)
		wantContains(t, out, "no run to follow up")
	})
}

// describe('rounds'), the case that calls followup().
func TestRoundsFollowup(t *testing.T) {
	t.Run("is one past the parent named by the run plan", func(t *testing.T) {
		f := newFixture(t)
		parent := plan.LedgerEntry{
			ID: "parent:T1:1", Round: 2, RunID: "parent", Task: "T1", Severity: "major", Message: "m", Status: plan.FindingFixed,
		}
		f.writeLedger(parent)
		// The run executed a follow-up plan of `parent`, so that is what it saved.
		f.write(PlanFile, planWithParent("parent"))
		code, out := f.run()
		wantCode(t, code, 0, out)
		ledger := f.ledger()
		wantEqual(t, "parent entry", ledger.Findings[0], parent)
		for _, e := range ledger.Findings[1:] {
			if e.Round != 3 {
				t.Errorf("entry %s in round %d, want 3", e.ID, e.Round)
			}
		}
		wantEqual(t, "first task", f.loadPlan().Tasks[0].ID, "F3.1")
	})
}

// describe('plan schema: parentRunId'): both cases are in plan_test.go,
// TestPlanSchemaParentRunId.

// describe('W5: the round cap')
func TestW5TheRoundCap(t *testing.T) {
	parentEntry := func(round int) plan.LedgerEntry {
		return plan.LedgerEntry{
			ID: "parent:T9:1", Round: round, RunID: "parent", Task: "T9", Severity: "major",
			File: ptr("src/plan/deps.ts"), Line: ptr(3), Message: "parent finding still open", Status: plan.FindingOpen,
		}
	}
	// This run executed a follow-up plan of `parent`, which is in the ledger at `round`.
	followingParentAt := func(f *fixture, round int) {
		f.writeLedger(parentEntry(round))
		f.write(PlanFile, planWithParent("parent"))
	}

	// 'defaults policy.max_followup_rounds to 3' calls only PolicySchema: it
	// is internal/config's TestFollowupPolicy.

	t.Run("plans round 3 under the default cap", func(t *testing.T) {
		f := newFixture(t)
		followingParentAt(f, 2)
		code, out := f.run()
		wantCode(t, code, 0, out)
		wantContains(t, out, "round 3")
		wantEqual(t, "first task", f.loadPlan().Tasks[0].ID, "F3.1")
	})

	t.Run("refuses round 4 under the default cap, even with --force, and writes nothing", func(t *testing.T) {
		f := newFixture(t)
		followingParentAt(f, 3)
		ledgerBefore, planBefore := f.read(plan.LedgerFile), f.read(PlanFile)
		code, out := f.run(func(o *FollowupOptions) { o.Force = true })
		wantCode(t, code, 1, out)
		wantContains(t, out, "round 4, past policy.max_followup_rounds (3)")
		wantEqual(t, "ledger", f.read(plan.LedgerFile), ledgerBefore)
		wantEqual(t, "plan", f.read(PlanFile), planBefore)
		if f.exists("docs/review") {
			t.Error("docs/review was created")
		}
	})

	t.Run("prints the open findings as residual risk, this run's included, and not handled ones", func(t *testing.T) {
		f := newFixture(t)
		handled := parentEntry(3)
		handled.ID, handled.Message, handled.Status, handled.Test = "parent:T9:2", "handled long ago", plan.FindingFixed, ptr("t")
		f.writeLedger(parentEntry(3), handled)
		f.write(PlanFile, planWithParent("parent"))
		code, out := f.run(noForce)
		wantCode(t, code, 1, out)
		// Refused for the cap, not for the plan file that is in place.
		wantNotContains(t, out, "already exists")
		wantContains(t, out, "residual risk: 5 open finding(s) (0 blocker, 3 major, 2 minor)")
		wantContains(t, out, "[parent:T9:1] major src/plan/deps.ts:3: parent finding still open")
		wantContains(t, out, "["+RUN+":T1:1] major src/runner/lanes.ts:42")
		wantContains(t, out, "["+RUN+":T3:1] minor: README never mentions followup")
		wantNotContains(t, out, "handled long ago")
	})

	t.Run("takes the cap from the option", func(t *testing.T) {
		f := newFixture(t)
		followingParentAt(f, 3)
		code, out := f.run(withMaxRounds(4))
		wantCode(t, code, 0, out)
		wantEqual(t, "first task", f.loadPlan().Tasks[0].ID, "F4.1")

		followingParentAt(f, 1)
		code, out = f.run(withMaxRounds(1))
		wantCode(t, code, 1, out)
		wantContains(t, out, "round 2, past policy.max_followup_rounds (1)")
	})
}

// describe('W5: reopened findings'), the cases that call followup().
func TestW5ReopenedFindingsFollowup(t *testing.T) {
	// A rejected finding from an earlier round, in the file the fixture's
	// T1:1 names (line 42, cites ADR 0009).
	rejected := func(edit func(e *plan.LedgerEntry)) plan.LedgerEntry {
		e := plan.LedgerEntry{
			ID: "old:T1:1", Round: 1, RunID: "old", Task: "T1", Severity: "major", File: ptr("src/runner/lanes.ts"),
			Line: ptr(400), Message: "lanes land out of order", Status: plan.FindingRejected, Adr: ptr("0004"),
		}
		if edit != nil {
			edit(&e)
		}
		return e
	}
	atLine := func(line int) func(e *plan.LedgerEntry) { return func(e *plan.LedgerEntry) { e.Line = ptr(line) } }
	reopensOf := func(f *fixture, id string) string {
		e, _ := entryByID(f.ledger().Findings, id)
		return optText(e.Reopens)
	}

	t.Run("tags a finding within 15 lines of a rejected one in the same file", func(t *testing.T) {
		f := newFixture(t)
		f.writeLedger(rejected(atLine(57)))
		code, out := f.run()
		wantCode(t, code, 0, out)
		wantEqual(t, "T1:1 reopens", reopensOf(f, RUN+":T1:1"), "old:T1:1")
		// The other finding in the same file is 50 lines away.
		wantEqual(t, "T1:3 reopens", reopensOf(f, RUN+":T1:3"), "")
	})

	t.Run("does not tag one 16 lines away", func(t *testing.T) {
		f := newFixture(t)
		f.writeLedger(rejected(atLine(58)))
		code, out := f.run()
		wantCode(t, code, 0, out)
		wantEqual(t, "T1:1 reopens", reopensOf(f, RUN+":T1:1"), "")
	})

	t.Run("tags a finding in the same file that cites the rejected entry's ADR, at any distance", func(t *testing.T) {
		f := newFixture(t)
		f.writeLedger(rejected(func(e *plan.LedgerEntry) { e.Adr = ptr("0009") }))
		code, out := f.run()
		wantCode(t, code, 0, out)
		wantEqual(t, "T1:1 reopens", reopensOf(f, RUN+":T1:1"), "old:T1:1")
	})

	t.Run("does not tag on an ADR cited from a different file, or on an entry that is not rejected", func(t *testing.T) {
		f := newFixture(t)
		f.writeLedger(
			rejected(func(e *plan.LedgerEntry) { e.ID, e.File, e.Adr = "old:T1:1", ptr("src/runner/other.ts"), ptr("0009") }),
			rejected(func(e *plan.LedgerEntry) {
				e.ID, e.Line, e.Status, e.Adr, e.Test = "old:T1:2", ptr(42), plan.FindingFixed, nil, ptr("t")
			}),
			rejected(func(e *plan.LedgerEntry) { e.ID, e.Line, e.Status, e.Adr = "old:T1:3", ptr(42), plan.FindingOpen, nil }),
		)
		code, out := f.run()
		wantCode(t, code, 0, out)
		wantEqual(t, "T1:1 reopens", reopensOf(f, RUN+":T1:1"), "")
	})

	t.Run("never retags an entry already in the ledger", func(t *testing.T) {
		f := newFixture(t)
		code, out := f.run()
		wantCode(t, code, 0, out)
		ledger := f.ledger()
		ledger.Findings = append(ledger.Findings, rejected(atLine(40)))
		f.write(plan.LedgerFile, plan.RenderLedger(ledger))
		code, out = f.run()
		wantCode(t, code, 0, out)
		wantEqual(t, "T1:1 reopens", reopensOf(f, RUN+":T1:1"), "")
	})

	t.Run(`puts reopened findings in a final "Challenges to earlier decisions" task, and in no other`, func(t *testing.T) {
		f := newFixture(t)
		f.writeLedger(rejected(func(e *plan.LedgerEntry) { e.Adr = ptr("0009") }))
		_, out := f.run()
		p := f.loadPlan()
		wantEqual(t, "tasks", idTitles(p), [][2]string{
			{"F1.1", "Review findings in src/cli (1)"},
			{"F1.2", "Review findings in src/runner (1)"},
			{"F1.3", "Review findings in findings without a file (1)"},
			{"F1.4", ChallengesTitle},
		})
		challenges := p.Tasks[len(p.Tasks)-1]
		for _, task := range p.Tasks[:len(p.Tasks)-1] {
			wantNotContains(t, task.Details, "["+RUN+":T1:1]")
		}
		wantContains(t, challenges.Details, "["+RUN+":T1:1] major src/runner/lanes.ts:42")
		wantContains(t, challenges.Details, "reopens: old:T1:1, rejected with ADR 0009")
		wantContains(t, challenges.Details, "names the record it supersedes")
		wantContains(t, challenges.Details, "To keep the decision")
		wantNotContains(t, challenges.Details, "["+RUN+":T1:3]")
		// Chained like any other task on the files it shares.
		wantEqual(t, "challenges files", challenges.Files, []string{"src/runner/lanes.ts"})
		// src/cli's finding names src/runner/lanes.ts; the src/runner task no longer lists it.
		wantEqual(t, "challenges deps", challenges.Deps, []string{"F1.1"})
		wantContains(t, out, "F1.4: "+ChallengesTitle+" (after F1.1)")
	})

	t.Run("is idempotent with reopened findings", func(t *testing.T) {
		f := newFixture(t)
		f.writeLedger(rejected(atLine(50)))
		code, out := f.run()
		wantCode(t, code, 0, out)
		first := f.readAll(outputs())
		code, out = f.run()
		wantCode(t, code, 0, out)
		wantEqual(t, "files", f.readAll(outputs()), first)
	})
}

// describe('W5: the trend line')
func TestW5TheTrendLine(t *testing.T) {
	entry := func(id string, round int, runID string, status plan.FindingStatus) plan.LedgerEntry {
		e := plan.LedgerEntry{ID: id, Round: round, RunID: runID, Task: "T1", Severity: "minor", Message: id, Status: status}
		switch status {
		case plan.FindingFixed:
			e.Test = ptr("t")
		case plan.FindingRejected:
			e.Adr = ptr("0001")
		}
		return e
	}

	t.Run("prints findings and cost per round, earlier rounds counted whatever their status now", func(t *testing.T) {
		f := newFixture(t)
		f.writeLedger(
			entry("p:T1:1", 1, "p", plan.FindingFixed),
			entry("p:T1:2", 1, "p", plan.FindingRejected),
			entry("p:T1:3", 1, "p", plan.FindingOpen),
		)
		f.write(PlanFile, planWithParent("p"))
		// The parent was resumed once: its last run_end carries the cumulative total.
		journal := f.read(".kalfa/journal.jsonl")
		f.write(".kalfa/journal.jsonl", journal+journalLines(t,
			obj{{"at", "x"}, {"runId", "p"}, {"type", "run_end"}, {"costUsd", 20}},
			obj{{"at", "x"}, {"runId", "p"}, {"type", "run_end"}, {"costUsd", 51}},
			obj{{"at", "x"}, {"runId", RUN}, {"type", "run_end"}, {"costUsd", 99}},
		))
		// The current run's cost comes from state.json, its tasks and replans.
		withCost := func(id string, cost float64) obj {
			task := doneTask(id)
			task[3].v = cost
			return task
		}
		f.write(".kalfa/state.json", runState(RUN,
			kv{"tasks", obj{{"T1", withCost("T1", 10)}, {"T2", withCost("T2", 2.25)}, {"T3", doneTask("T3")}}},
			kv{"replans", []any{obj{
				{"revision", 1}, {"at", "x"}, {"trigger", obj{{"id", "T3"}, {"title", "docs"}}},
				{"outcome", "revised"}, {"costUsd", 0.25},
			}}},
		))

		code, out := f.run()
		wantCode(t, code, 0, out)
		wantContains(t, out, "trend: round 1: 3 findings $51.00 · round 2: 4 findings $12.50")
	})

	t.Run("prints $? for a round whose cost nothing records, and counts a run with no findings", func(t *testing.T) {
		f := newFixture(t)
		for _, task := range []string{"T1", "T2", "T3"} {
			f.remove(".kalfa/runs/" + RUN + "/artifacts/" + task)
		}
		f.writeLedger(entry("gone:T1:1", 1, "gone", plan.FindingFixed))
		f.write(PlanFile, planWithParent("gone"))
		code, out := f.run()
		wantCode(t, code, 0, out)
		wantContains(t, out, "trend: round 1: 1 findings $? · round 2: 0 findings $0.00")
	})

	t.Run("is printed when the cap refuses too", func(t *testing.T) {
		f := newFixture(t)
		f.writeLedger(entry("p:T1:1", 3, "p", plan.FindingOpen))
		f.write(PlanFile, planWithParent("p"))
		code, out := f.run()
		wantCode(t, code, 1, out)
		wantContains(t, out, "trend: round 3: 1 findings $? · round 4: 4 findings $0.00")
	})
}

// describe('W5: the cap from kalfa.yaml'), the case that calls followup().
func TestW5TheCapFromKalfaYamlFollowup(t *testing.T) {
	t.Run("makes followup refuse a round past the configured cap", func(t *testing.T) {
		f := newFixture(t)
		f.writeLedger(plan.LedgerEntry{ID: "p:T1:1", Round: 1, RunID: "p", Task: "T1", Severity: "minor", Message: "m", Status: plan.FindingOpen})
		f.write(PlanFile, planWithParent("p"))
		f.write("kalfa.yaml", "agents:\n  builder:\n    provider: claude\npolicy:\n  review: false\n  max_followup_rounds: 1\n")
		rounds, err := MaxFollowupRoundsFor(f.dir, "")
		if err != nil {
			t.Fatal(err)
		}
		code, out := f.run(withMaxRounds(rounds))
		wantCode(t, code, 1, out)
		wantContains(t, out, "round 2, past policy.max_followup_rounds (1)")
	})
}

// describe('A1: follow-up task sizes'), the cases that call followup().
func TestA1FollowupTaskSizesFollowup(t *testing.T) {
	config := func(f *fixture, policy string) {
		f.write("kalfa.yaml", "agents:\n  builder:\n    provider: claude\npolicy:\n  review: false\n"+policy)
	}

	t.Run("packs 30 findings across nine files in path order and keeps an oversized file together", func(t *testing.T) {
		f := newFixture(t)
		var files []string
		for _, name := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i"} {
			files = append(files, "src/panel/"+name+".ts")
		}
		counts := []int{2, 4, 3, 8, 2, 3, 1, 4, 3}
		var findings []any
		for index, file := range files {
			for finding := range counts[index] {
				summary := "Finding " + itoa(finding)
				// A text reference to b.ts creates a dependency between the first two parts.
				if index == 2 {
					summary = "Finding " + itoa(finding) + ", also touches " + files[1]
				}
				findings = append(findings, obj{{"severity", "major"}, {"file", file}, {"summary", summary}})
			}
		}
		slices.Reverse(findings)
		f.write(attempt("T1", 2)+"/review.findings.json", obj{{"findings", findings}})

		code, out := f.run()
		wantCode(t, code, 0, out)
		p := f.loadPlan()
		var parts []plan.Task
		for _, task := range p.Tasks {
			if strings.HasPrefix(task.Title, "Review findings in src/panel") {
				parts = append(parts, task)
			}
		}
		type row struct {
			ID, Title   string
			Files, Deps []string
		}
		var got []row
		for _, task := range parts {
			got = append(got, row{task.ID, task.Title, task.Files, task.Deps})
		}
		wantEqual(t, "parts", got, []row{
			{"F1.2", "Review findings in src/panel (part 1 of 6, 6)", files[0:2], []string{}},
			{"F1.3", "Review findings in src/panel (part 2 of 6, 3)", files[1:3], []string{"F1.2"}},
			{"F1.4", "Review findings in src/panel (part 3 of 6, 8)", files[3:4], []string{}},
			{"F1.5", "Review findings in src/panel (part 4 of 6, 6)", files[4:7], []string{}},
			{"F1.6", "Review findings in src/panel (part 5 of 6, 4)", files[7:8], []string{}},
			{"F1.7", "Review findings in src/panel (part 6 of 6, 3)", files[8:], []string{}},
		})

		idsByPart := make([][]string, len(parts))
		var lengths []int
		var all []string
		for i, task := range parts {
			idsByPart[i] = listedIDs(task.Details)
			lengths = append(lengths, len(idsByPart[i]))
			all = append(all, idsByPart[i]...)
		}
		wantEqual(t, "part sizes", lengths, []int{6, 3, 8, 6, 4, 3})
		var ledger []plan.LedgerEntry
		for _, e := range f.ledger().Findings {
			if e.Task == "T1" {
				ledger = append(ledger, e)
			}
		}
		ledgerIDs := ids(ledger)
		jsSort(all)
		jsSort(ledgerIDs)
		wantEqual(t, "planned ids", all, ledgerIDs)
		for _, file := range files {
			var fileIDs []string
			for _, e := range ledger {
				if optText(e.File) == file {
					fileIDs = append(fileIDs, e.ID)
				}
			}
			holding := 0
			for _, part := range idsByPart {
				if slices.ContainsFunc(fileIDs, func(id string) bool { return slices.Contains(part, id) }) {
					holding++
				}
			}
			if holding != 1 {
				t.Errorf("%s is in %d parts, want 1", file, holding)
			}
		}
	})

	t.Run("plans every finding when a source directory is named (no file)", func(t *testing.T) {
		f := newFixture(t)
		f.write(attempt("T1", 2)+"/review.findings.json", obj{{"findings", []any{
			obj{{"severity", "major"}, {"summary", "Finding in a directory"}, {"file", "(no file)/a.ts"}},
			obj{{"severity", "major"}, {"summary", "Finding without a file"}},
		}}})

		code, out := f.run(withMaxPerTask(1))
		wantCode(t, code, 0, out)
		p := f.loadPlan()
		var idsByTask [][]string
		for _, task := range p.Tasks {
			idsByTask = append(idsByTask, listedIDs(task.Details))
		}
		wantEqual(t, "ids by task", idsByTask, [][]string{{RUN + ":T1:1"}, {RUN + ":T2:1"}, {RUN + ":T1:2"}, {RUN + ":T3:1"}})
		wantEqual(t, "first files", p.Tasks[0].Files, []string{"(no file)/a.ts"})
		wantEqual(t, "third files", p.Tasks[2].Files, []string{})
	})

	t.Run("keeps alternate spellings of a file in one oversized task and chains mentions", func(t *testing.T) {
		f := newFixture(t)
		f.write(attempt("T1", 2)+"/review.findings.json", obj{{"findings", []any{
			obj{{"severity", "major"}, {"summary", "First panel finding"}, {"file", "src/panel/a.ts"}},
			obj{{"severity", "major"}, {"summary", "Second panel finding"}, {"file", "src/panel/./a.ts"}},
		}}})
		f.write(attempt("T2", 10)+"/review.findings.json", obj{{"findings", []any{
			obj{{"severity", "major"}, {"summary", "Also touches src/panel/./a.ts"}, {"file", "src/cli/main.ts"}},
		}}})

		code, out := f.run(withMaxPerTask(1))
		wantCode(t, code, 0, out)
		p := f.loadPlan()
		if len(p.Tasks) != 3 {
			t.Fatalf("%d tasks, want 3: %v", len(p.Tasks), titles(p))
		}
		mention, panel := p.Tasks[0], p.Tasks[1]
		wantEqual(t, "mention files", mention.Files, []string{"src/cli/main.ts", "src/panel/a.ts"})
		wantEqual(t, "panel title", panel.Title, "Review findings in src/panel (2)")
		wantContains(t, panel.Details, "["+RUN+":T1:1]")
		wantContains(t, panel.Details, "["+RUN+":T1:2]")
		wantEqual(t, "panel files", panel.Files, []string{"src/panel/a.ts"})
		wantEqual(t, "panel deps", panel.Deps, []string{mention.ID})
	})

	// Calls only loadConfig, so it is internal/config's TestLoadConfigFromTests:
	// 'defaults an existing config to 6 and rejects values below one or fractional values'

	// The non-CLI half of the case below: the limit read from kalfa.yaml and
	// passed to followup gives the plan and the task line the TypeScript
	// asserts. That buildProgram reads it, prints to stdout and sets the
	// exit code is not ported here. The CLI half is G5.
	t.Run("uses the configured limit when invoked through the followup command", func(t *testing.T) {
		f := newFixture(t)
		config(f, "  followup_max_findings_per_task: 1\n")
		policy, err := PolicyFor(f.dir, "")
		if err != nil {
			t.Fatal(err)
		}
		code, out := f.run(withMaxRounds(policy.MaxFollowupRounds), withMaxPerTask(policy.MaxFindingsPerTask))
		wantCode(t, code, 0, out)
		wantEqual(t, "titles", titles(f.loadPlan()), []string{
			"Review findings in src/cli (1)",
			"Review findings in src/runner (part 1 of 2, 1)",
			"Review findings in src/runner (part 2 of 2, 1)",
			"Review findings in findings without a file (1)",
		})
		wantContains(t, out, "  F1.2: Review findings in src/runner (part 1 of 2, 1) (after F1.1)")
	})
}

func itoa(n int) string { return strconv.Itoa(n) }

// describe('C2.3: ids across a run that was followed up before it finished')
func TestC23IdsAcrossARunFollowedUpBeforeItFinished(t *testing.T) {
	t.Run("keeps the final attempt's first finding when an earlier follow-up recorded attempt 1 under the same position", func(t *testing.T) {
		f := newFixture(t)
		// Follow-up after attempt 1 of T1, while the run is unfinished.
		f.remove(".kalfa/runs/" + RUN + "/artifacts")
		f.write(".kalfa/state.json", without(runState(RUN, kv{"tasks", obj{
			{"T1", obj{{"id", "T1"}, {"status", "running"}, {"attempts", []any{}}, {"costUsd", 0}, {"durationMs", 0}}},
			{"T2", doneTask("T2")},
			{"T3", doneTask("T3")},
		}}), "finishedAt"))
		f.write(attempt("T1", 1)+"/review.findings.json", obj{{"findings", []any{
			obj{{"severity", "blocker"}, {"summary", "attempt 1 blocker"}, {"file", "src/runner/a.ts"}, {"line", 1}},
		}}})
		code, out := f.run()
		wantCode(t, code, 0, out)
		first := f.ledger()
		wantEqual(t, "first ids", ids(first.Findings), []string{RUN + ":T1:1"})
		// A builder handles it.
		first.Findings[0].Status = plan.FindingFixed
		first.Findings[0].Test = ptr("tests/a.test.ts > a")
		f.write(plan.LedgerFile, plan.RenderLedger(first))

		// T1 lands over review on attempt 3.
		f.write(attempt("T1", 2)+"/review.findings.json", obj{{"findings", []any{}}})
		f.write(attempt("T1", 3)+"/review.findings.json", obj{{"findings", []any{
			obj{{"severity", "blocker"}, {"summary", "attempt 3 blocker"}, {"file", "src/runner/c.ts"}, {"line", 3}},
		}}})
		f.write(".kalfa/state.json", runState(RUN, kv{"tasks", obj{{"T1", doneTask("T1", landedOverReview(3))}}}))
		code, out = f.run()
		wantCode(t, code, 0, out)

		ledger := f.ledger().Findings
		wantEqual(t, "ledger", idFieldStatus(ledger, message), [][3]string{
			{RUN + ":T1:1", "attempt 1 blocker", "fixed"},
			{RUN + ":T1:a3:1", "attempt 3 blocker", "open"},
		})
		wantEqual(t, "test", optText(ledger[0].Test), "tests/a.test.ts > a")
		wantEqual(t, "planned", bracketsIn(f.parsePlan()), []string{"[" + RUN + ":T1:a3:1]"})

		before := f.readAll(outputs())
		code, out = f.run()
		wantCode(t, code, 0, out)
		wantEqual(t, "files", f.readAll(outputs()), before)
	})
}

// describe('C2.3: ids of a task whose id looks like an attempt segment')
func TestC23IdsOfATaskWhoseIdLooksLikeAnAttemptSegment(t *testing.T) {
	t.Run("does not duplicate a legacy entry without an attempt when the task id is a2", func(t *testing.T) {
		f := newFixture(t)
		const task = "a2"
		f.remove(".kalfa/runs/" + RUN + "/artifacts")
		f.write(".kalfa/state.json", runState(RUN, kv{"tasks", obj{{task, doneTask(task)}}}))
		f.write(".kalfa/runs/"+RUN+"/artifacts/"+task+"/1/review.findings.json", obj{{"findings", []any{
			obj{{"severity", "major"}, {"summary", "only finding"}, {"file", "src/a.ts"}, {"line", 1}},
		}}})
		// Written before entries recorded their attempt.
		f.writeLedger(plan.LedgerEntry{
			ID: RUN + ":" + task + ":1", Round: 1, RunID: RUN, Task: task, Severity: "major",
			File: ptr("src/a.ts"), Line: ptr(1), Message: "only finding", Status: plan.FindingFixed, Test: ptr("tests/a.test.ts > a"),
		})
		code, out := f.run()
		wantCode(t, code, 0, out)
		wantEqual(t, "ids", ids(f.ledger().Findings), []string{RUN + ":" + task + ":1"})
	})
}

// describe('C2.3: an archived run with an unreadable current state')
func TestC23AnArchivedRunWithAnUnreadableCurrentState(t *testing.T) {
	archived := func(f *fixture) {
		f.write(".kalfa/runs/"+RUN+"/state.json", runState(RUN, kv{"tasks", obj{{"T1", doneTask("T1", landedOverReview(2))}}}))
	}
	startsWithKalfa := regexp.MustCompile(`(?m)^kalfa: `)
	followsUpFromArchive := func(t *testing.T, current any) {
		t.Helper()
		f := newFixture(t)
		archived(f)
		f.write(".kalfa/state.json", current)
		code, out := f.run(withRunID(RUN))
		if startsWithKalfa.MatchString(out) {
			t.Errorf("output has a kalfa: line:\n%s", out)
		}
		wantCode(t, code, 0, out)
		// The attempt-1 blocker is carried only because the archive says T1 landed over review.
		if got := ids(f.ledger().Findings); !slices.Contains(got, RUN+":T1:a1:1") {
			t.Errorf("ids %v, want %s among them", got, RUN+":T1:a1:1")
		}
	}

	t.Run("follows up the named run from its archive when state.json is malformed", func(t *testing.T) {
		followsUpFromArchive(t, "{ not json")
	})

	t.Run("follows up the named run from its archive when state.json is from an unsupported version", func(t *testing.T) {
		followsUpFromArchive(t, runState("20261202-090000", kv{"schemaVersion", 99}))
	})

	t.Run("still fails when state.json is unreadable and the run has no archive", func(t *testing.T) {
		f := newFixture(t)
		f.write(".kalfa/state.json", "{ not json")
		code, out := f.run(withRunID(RUN))
		wantCode(t, code, 1, out)
		if f.exists(plan.LedgerFile) {
			t.Error("kalfa.findings.json was written")
		}
	})
}

// describe('C2.3: a legacy ledger entry without an attempt, from a follow-up before the run finished')
func TestC23ALegacyLedgerEntryWithoutAnAttempt(t *testing.T) {
	t.Run("keeps the final attempt's blocker when the attempt-1 entry was recorded without its attempt", func(t *testing.T) {
		f := newFixture(t)
		// A follow-up after attempt 1 of T1, written by a version that did not record attempts.
		f.remove(".kalfa/runs/" + RUN + "/artifacts")
		f.write(attempt("T1", 1)+"/review.findings.json", obj{{"findings", []any{
			obj{{"severity", "blocker"}, {"summary", "attempt 1 blocker (ADR 0007)"}, {"file", "src/runner/a.ts"}, {"line", 1}},
		}}})
		f.write(attempt("T1", 2)+"/review.findings.json", obj{{"findings", []any{}}})
		f.write(attempt("T1", 3)+"/review.findings.json", obj{{"findings", []any{
			obj{{"severity", "blocker"}, {"summary", "attempt 3 blocker"}, {"file", "src/runner/c.ts"}, {"line", 3}},
		}}})
		// Landing renumbered the record attempt 1 cited, so its text now reads differently.
		f.write(".kalfa/journal.jsonl", journalLines(t, obj{
			{"at", "x"}, {"runId", RUN}, {"type", "adrs_renumbered"}, {"taskId", "T1"}, {"attempt", 3},
			{"renumbered", []any{obj{{"from", "0007-cache.md"}, {"to", "0009-cache.md"}}}},
		}))
		f.writeLedger(plan.LedgerEntry{
			ID: RUN + ":T1:1", Round: 1, RunID: RUN, Task: "T1", Severity: "blocker", File: ptr("src/runner/a.ts"), Line: ptr(1),
			Message: "attempt 1 blocker (ADR 0007)", Status: plan.FindingFixed, Test: ptr("tests/a.test.ts > a"),
		})
		// T1 lands over review on attempt 3.
		f.write(".kalfa/state.json", runState(RUN, kv{"tasks", obj{{"T1", doneTask("T1", landedOverReview(3))}}}))
		code, out := f.run()
		wantCode(t, code, 0, out)

		ledger := f.ledger().Findings
		wantEqual(t, "ledger", idFieldStatus(ledger, message), [][3]string{
			{RUN + ":T1:1", "attempt 1 blocker (ADR 0007)", "fixed"},
			{RUN + ":T1:a3:1", "attempt 3 blocker", "open"},
		})
		wantEqual(t, "test", optText(ledger[0].Test), "tests/a.test.ts > a")
		if ledger[0].Attempt != nil {
			t.Errorf("attempt = %d, want absent", *ledger[0].Attempt)
		}
		wantEqual(t, "planned", bracketsIn(f.parsePlan()), []string{"[" + RUN + ":T1:a3:1]"})

		before := f.readAll(outputs())
		code, out = f.run()
		wantCode(t, code, 0, out)
		wantEqual(t, "files", f.readAll(outputs()), before)
	})

	t.Run("keeps both findings when a legacy entry matches no reviewed attempt at its position", func(t *testing.T) {
		f := newFixture(t)
		f.remove(".kalfa/runs/" + RUN + "/artifacts")
		f.write(".kalfa/state.json", runState(RUN, kv{"tasks", obj{{"T1", doneTask("T1")}}}))
		f.write(attempt("T1", 2)+"/review.findings.json", obj{{"findings", []any{
			obj{{"severity", "major"}, {"summary", "attempt 2 finding"}, {"file", "src/runner/b.ts"}, {"line", 2}},
		}}})
		f.writeLedger(plan.LedgerEntry{
			ID: RUN + ":T1:1", Round: 1, RunID: RUN, Task: "T1", Severity: "blocker", File: ptr("src/runner/a.ts"), Line: ptr(1),
			Message: "attempt 1 blocker", Status: plan.FindingRejected, Adr: ptr("0001"),
		})
		code, out := f.run()
		wantCode(t, code, 0, out)
		wantEqual(t, "ledger", idFieldStatus(f.ledger().Findings, message), [][3]string{
			{RUN + ":T1:1", "attempt 1 blocker", "rejected"},
			{RUN + ":T1:a2:1", "attempt 2 finding", "open"},
		})
	})
}

// describe('C2.3: a legacy ledger entry whose file has leading dot segments')
func TestC23ALegacyLedgerEntryWhoseFileHasLeadingDotSegments(t *testing.T) {
	t.Run("does not add the finding again when the entry recorded ././/src/x.ts as .//src/x.ts", func(t *testing.T) {
		f := newFixture(t)
		f.remove(".kalfa/runs/" + RUN + "/artifacts")
		f.write(".kalfa/state.json", runState(RUN, kv{"tasks", obj{{"T1", doneTask("T1")}}}))
		f.write(attempt("T1", 2)+"/review.findings.json", obj{{"findings", []any{
			obj{{"severity", "major"}, {"summary", "dotted finding"}, {"file", "././/src/x.ts"}, {"line", 4}},
		}}})
		f.writeLedger(plan.LedgerEntry{
			ID: RUN + ":T1:1", Round: 1, RunID: RUN, Task: "T1", Severity: "major", File: ptr(".//src/x.ts"), Line: ptr(4),
			Message: "dotted finding", Status: plan.FindingFixed, Test: ptr("tests/x.test.ts > x"),
		})
		code, out := f.run()
		wantCode(t, code, 0, out)
		wantEqual(t, "ids", ids(f.ledger().Findings), []string{RUN + ":T1:1"})
	})
}

// describe('C2.3: a resumed run whose archive predates its landing over review')
func TestC23AResumedRunWhoseArchivePredatesItsLandingOverReview(t *testing.T) {
	staleArchive := func(t *testing.T, f *fixture) {
		// Archived while T1 was still unfinished; autopilot later restored the run and T1 landed over review.
		f.write(".kalfa/runs/"+RUN+"/state.json", runState(RUN, kv{"tasks", obj{
			{"T1", obj{{"id", "T1"}, {"status", "running"}, {"attempts", []any{}}, {"costUsd", 0}, {"durationMs", 0}}},
			{"T2", doneTask("T2")},
			{"T3", doneTask("T3")},
		}}))
		f.write(".kalfa/journal.jsonl", journalLines(t,
			obj{{"at", "x"}, {"runId", RUN}, {"type", "task_landed_over_review"}, {"taskId", "T1"}, {"attempts", 2}, {"findings", []any{}}},
			obj{{"at", "x"}, {"runId", RUN}, {"type", "task_done"}, {"taskId", "T1"}, {"attempt", 2}, {"artifactsDir", ".kalfa/runs/" + RUN + "/artifacts/T1/2"}},
		))
	}

	t.Run("refuses the stale archive when state.json is malformed", func(t *testing.T) {
		f := newFixture(t)
		staleArchive(t, f)
		f.write(".kalfa/state.json", "{ not json")
		code, out := f.run(withRunID(RUN))
		wantCode(t, code, 1, out)
		if !regexp.MustCompile(`runs/20261201-120000/state\.json.*T1`).MatchString(out) {
			t.Errorf("output does not name the archive and T1:\n%s", out)
		}
		if f.exists(plan.LedgerFile) {
			t.Error("kalfa.findings.json was written")
		}
	})

	t.Run("refuses the stale archive when state.json is missing", func(t *testing.T) {
		f := newFixture(t)
		staleArchive(t, f)
		f.remove(".kalfa/state.json")
		code, out := f.run(withRunID(RUN))
		wantCode(t, code, 1, out)
		if f.exists(plan.LedgerFile) {
			t.Error("kalfa.findings.json was written")
		}
	})

	t.Run("accepts an archive that records the landing the journal shows", func(t *testing.T) {
		f := newFixture(t)
		staleArchive(t, f)
		f.write(".kalfa/runs/"+RUN+"/state.json", runState(RUN, kv{"tasks", obj{{"T1", doneTask("T1", landedOverReview(2))}}}))
		f.write(".kalfa/state.json", "{ not json")
		code, out := f.run(withRunID(RUN))
		wantCode(t, code, 0, out)
		if got := ids(f.ledger().Findings); !slices.Contains(got, RUN+":T1:a1:1") {
			t.Errorf("ids %v, want %s among them", got, RUN+":T1:a1:1")
		}
	})
}

// twoPanelFindings is attempt 1 of T1 reporting src/panel/a.ts at line 1 and
// the same file spelled second at line 50.
func twoPanelFindings(f *fixture, second string) {
	f.write(attempt("T1", 1)+"/review.findings.json", obj{{"findings", []any{
		obj{{"severity", "major"}, {"summary", "first"}, {"file", "src/panel/a.ts"}, {"line", 1}},
		obj{{"severity", "major"}, {"summary", "second"}, {"file", second}, {"line", 50}},
	}}})
}

// onePanelTask checks the plan is one task listing both findings and the
// file once.
func onePanelTask(t *testing.T, p plan.Plan) {
	t.Helper()
	if len(p.Tasks) != 1 {
		t.Fatalf("%d tasks, want 1: %v", len(p.Tasks), titles(p))
	}
	wantContains(t, p.Tasks[0].Details, "["+RUN+":T1:1]")
	wantContains(t, p.Tasks[0].Details, "["+RUN+":T1:2]")
	wantEqual(t, "files", p.Tasks[0].Files, []string{"src/panel/a.ts"})
}

// describe('E1.3: a finding path with repeated leading dot segments')
func TestE13AFindingPathWithRepeatedLeadingDotSegments(t *testing.T) {
	t.Run("plans ././/src/panel/a.ts and src/panel/a.ts as one file", func(t *testing.T) {
		f := newFixture(t)
		f.remove(".kalfa/runs/" + RUN + "/artifacts")
		twoPanelFindings(f, "././/src/panel/a.ts")
		code, out := f.run(withMaxPerTask(1))
		wantCode(t, code, 0, out)
		onePanelTask(t, f.parsePlan())
	})
}

// describe('F2.5: a legacy ledger entry that differs from the final blocker only by a port number')
func TestF25ALegacyLedgerEntryThatDiffersOnlyByAPortNumber(t *testing.T) {
	t.Run("adds the final attempt's Port 9090 blocker as its own open entry next to the fixed Port 8080 entry", func(t *testing.T) {
		f := newFixture(t)
		f.remove(".kalfa/runs/" + RUN + "/artifacts")
		f.write(attempt("T1", 1)+"/review.findings.json", obj{{"findings", []any{
			obj{{"severity", "blocker"}, {"summary", "Port 8080 bypasses validation"}, {"file", "src/net/a.ts"}, {"line", 7}},
		}}})
		f.write(attempt("T1", 2)+"/review.findings.json", obj{{"findings", []any{
			obj{{"severity", "blocker"}, {"summary", "Port 9090 bypasses validation"}, {"file", "src/net/a.ts"}, {"line", 7}},
		}}})
		// A follow-up after attempt 1, written by a version that did not record attempts.
		f.writeLedger(plan.LedgerEntry{
			ID: RUN + ":T1:1", Round: 1, RunID: RUN, Task: "T1", Severity: "blocker", File: ptr("src/net/a.ts"), Line: ptr(7),
			Message: "Port 8080 bypasses validation", Status: plan.FindingFixed, Test: ptr("tests/a.test.ts > a"),
		})
		f.write(".kalfa/state.json", runState(RUN, kv{"tasks", obj{{"T1", doneTask("T1", landedOverReview(2))}}}))
		code, out := f.run()
		wantCode(t, code, 0, out)

		ledger := f.ledger().Findings
		wantEqual(t, "ledger", idFieldStatus(ledger, message), [][3]string{
			{RUN + ":T1:1", "Port 8080 bypasses validation", "fixed"},
			{RUN + ":T1:a2:1", "Port 9090 bypasses validation", "open"},
		})
		wantEqual(t, "test", optText(ledger[0].Test), "tests/a.test.ts > a")
		wantEqual(t, "planned", bracketsIn(f.parsePlan()), []string{"[" + RUN + ":T1:a2:1]"})
	})
}

// describe('F2.5: a finding path that starts with ./ followed by another slash')
func TestF25AFindingPathThatStartsWithDotSlashSlash(t *testing.T) {
	t.Run("plans .//src/panel/a.ts and src/panel/a.ts as one file and never records it as absolute", func(t *testing.T) {
		f := newFixture(t)
		f.remove(".kalfa/runs/" + RUN + "/artifacts")
		twoPanelFindings(f, ".//src/panel/a.ts")
		code, out := f.run(withMaxPerTask(1))
		wantCode(t, code, 0, out)
		onePanelTask(t, f.parsePlan())
		var recorded []string
		for _, e := range f.ledger().Findings {
			recorded = append(recorded, file(e))
		}
		wantEqual(t, "recorded files", recorded, []string{"src/panel/a.ts", "src/panel/a.ts"})
	})
}

// describe('F3.3: a rerun over a ledger entry the earlier collector recorded as /src/panel/a.ts')
func TestF33ARerunOverALedgerEntryRecordedAsAbsolute(t *testing.T) {
	t.Run("plans the entry under src/panel/a.ts with its sibling and keeps its id, status and recorded path", func(t *testing.T) {
		f := newFixture(t)
		f.remove(".kalfa/runs/" + RUN + "/artifacts")
		twoPanelFindings(f, ".//src/panel/a.ts")
		// What the collector before the F2.5 fix wrote for this run.
		f.writeLedger(
			plan.LedgerEntry{ID: RUN + ":T1:1", Round: 1, RunID: RUN, Task: "T1", Attempt: ptr(1), Severity: "major", File: ptr("src/panel/a.ts"), Line: ptr(1), Message: "first", Status: plan.FindingOpen},
			plan.LedgerEntry{ID: RUN + ":T1:2", Round: 1, RunID: RUN, Task: "T1", Attempt: ptr(1), Severity: "major", File: ptr("/src/panel/a.ts"), Line: ptr(50), Message: "second", Status: plan.FindingOpen},
		)

		code, out := f.run(withMaxPerTask(1))
		wantCode(t, code, 0, out)
		onePanelTask(t, f.parsePlan())
		wantEqual(t, "ledger", idFieldStatus(f.ledger().Findings, file), [][3]string{
			{RUN + ":T1:1", "src/panel/a.ts", "open"},
			{RUN + ":T1:2", "/src/panel/a.ts", "open"},
		})
	})
}

// describe('F3.3: a rerun over a ledger entry without an attempt that records /src/panel/a.ts')
func TestF33ARerunOverALedgerEntryWithoutAnAttemptRecordedAsAbsolute(t *testing.T) {
	t.Run("keeps the entry as the finding instead of adding a qualified duplicate, and plans both findings in one task", func(t *testing.T) {
		f := newFixture(t)
		f.remove(".kalfa/runs/" + RUN + "/artifacts")
		twoPanelFindings(f, ".//src/panel/a.ts")
		// Written by a version that neither recorded attempts nor read .// correctly.
		f.writeLedger(
			plan.LedgerEntry{ID: RUN + ":T1:1", Round: 1, RunID: RUN, Task: "T1", Severity: "major", File: ptr("src/panel/a.ts"), Line: ptr(1), Message: "first", Status: plan.FindingOpen},
			plan.LedgerEntry{ID: RUN + ":T1:2", Round: 1, RunID: RUN, Task: "T1", Severity: "major", File: ptr("/src/panel/a.ts"), Line: ptr(50), Message: "second", Status: plan.FindingOpen},
		)

		code, out := f.run(withMaxPerTask(1))
		wantCode(t, code, 0, out)
		wantEqual(t, "ledger", idFieldStatus(f.ledger().Findings, file), [][3]string{
			{RUN + ":T1:1", "src/panel/a.ts", "open"},
			{RUN + ":T1:2", "/src/panel/a.ts", "open"},
		})
		p := f.parsePlan()
		if len(p.Tasks) != 1 {
			t.Fatalf("%d tasks, want 1: %v", len(p.Tasks), titles(p))
		}
		wantEqual(t, "files", p.Tasks[0].Files, []string{"src/panel/a.ts"})
	})
}

// samePanelBlocker writes attempts 1 and 2 of T1, each reporting the same
// blocker under the given file spelling, a fixed legacy entry recording it
// as /src/panel/a.ts, and a state where T1 landed over review after 2.
func samePanelBlocker(f *fixture, first, second string) {
	f.remove(".kalfa/runs/" + RUN + "/artifacts")
	for n, spelling := range []string{first, second} {
		f.write(attempt("T1", n+1)+"/review.findings.json", obj{{"findings", []any{
			obj{{"severity", "blocker"}, {"summary", "Panel leaks state"}, {"file", spelling}, {"line", 7}},
		}}})
	}
	f.writeLedger(plan.LedgerEntry{
		ID: RUN + ":T1:1", Round: 1, RunID: RUN, Task: "T1", Severity: "blocker", File: ptr("/src/panel/a.ts"), Line: ptr(7),
		Message: "Panel leaks state", Status: plan.FindingFixed, Test: ptr("tests/a.test.ts > a"),
	})
	f.write(".kalfa/state.json", runState(RUN, kv{"tasks", obj{{"T1", doneTask("T1", landedOverReview(2))}}}))
}

// describe('F4.2: a legacy /src/panel/a.ts entry when an earlier attempt reported that absolute path')
func TestF42ALegacyAbsoluteEntryWhenAnEarlierAttemptReportedIt(t *testing.T) {
	t.Run("keeps the earlier absolute-path finding fixed and gives the final .//src/panel/a.ts finding its own open id", func(t *testing.T) {
		f := newFixture(t)
		// A follow-up after attempt 1, written by a version that did not record attempts.
		samePanelBlocker(f, "/src/panel/a.ts", ".//src/panel/a.ts")
		code, out := f.run()
		wantCode(t, code, 0, out)

		ledger := f.ledger().Findings
		wantEqual(t, "ledger", idFieldStatus(ledger, file), [][3]string{
			{RUN + ":T1:1", "/src/panel/a.ts", "fixed"},
			{RUN + ":T1:a2:1", "src/panel/a.ts", "open"},
		})
		wantEqual(t, "test", optText(ledger[0].Test), "tests/a.test.ts > a")
		wantEqual(t, "planned", bracketsIn(f.parsePlan()), []string{"[" + RUN + ":T1:a2:1]"})
	})
}

// describe('F5.2: a legacy /src/panel/a.ts entry that two attempts match only through the legacy reading')
func TestF52ALegacyAbsoluteEntryTwoAttemptsMatchThroughTheLegacyReading(t *testing.T) {
	t.Run("gives the final .//src/panel/a.ts finding its own open id instead of the fixed entry id", func(t *testing.T) {
		f := newFixture(t)
		// Written by a version that neither recorded attempts nor read .// correctly.
		samePanelBlocker(f, ".//src/panel/a.ts", ".//src/panel/a.ts")
		code, out := f.run()
		wantCode(t, code, 0, out)

		ledger := f.ledger().Findings
		wantEqual(t, "first id", ledger[0].ID, RUN+":T1:1")
		wantEqual(t, "first status", ledger[0].Status, plan.FindingFixed)
		wantEqual(t, "first test", optText(ledger[0].Test), "tests/a.test.ts > a")
		final, ok := entryByID(ledger, RUN+":T1:a2:1")
		if !ok {
			t.Fatalf("no %s in %v", RUN+":T1:a2:1", ids(ledger))
		}
		wantEqual(t, "final file", optText(final.File), "src/panel/a.ts")
		wantEqual(t, "final status", final.Status, plan.FindingOpen)
		if got := bracketsIn(f.parsePlan()); !slices.Contains(got, "["+RUN+":T1:a2:1]") {
			t.Errorf("planned %v, want [%s:T1:a2:1] among them", got, RUN)
		}
	})
}

// describe('F3.3: a task whose id is __proto__')
func TestF33ATaskWhoseIdIsProto(t *testing.T) {
	t.Run("compares its legacy entry through the task's ADR renumber map instead of re-adding it as open", func(t *testing.T) {
		f := newFixture(t)
		f.remove(".kalfa/runs/" + RUN + "/artifacts")
		f.write(attempt("__proto__", 1)+"/review.findings.json", obj{{"findings", []any{
			obj{{"severity", "major"}, {"summary", "Lane landing contradicts ADR 0007 (see docs/adr/0007-cache.md)"}, {"file", "src/runner/lanes.ts"}, {"line", 42}},
		}}})
		f.write(".kalfa/journal.jsonl", journalLines(t, obj{
			{"at", "x"}, {"runId", RUN}, {"type", "adrs_renumbered"}, {"taskId", "__proto__"}, {"attempt", 1},
			{"renumbered", []any{obj{{"from", "0007-cache.md"}, {"to", "0009-cache.md"}}}},
		}))
		// Recorded before landing renumbered the record, by a version that did not record attempts.
		f.writeLedger(plan.LedgerEntry{
			ID: RUN + ":__proto__:1", Round: 1, RunID: RUN, Task: "__proto__", Severity: "major", File: ptr("src/runner/lanes.ts"), Line: ptr(42),
			Message: "Lane landing contradicts ADR 0007 (see docs/adr/0007-cache.md)", Status: plan.FindingFixed, Adr: ptr("0007"),
		})

		collected := readRun(t, f)
		var tasks []string
		for task := range collected.Renumbered {
			tasks = append(tasks, task)
		}
		wantEqual(t, "renumbered tasks", tasks, []string{"__proto__"})
		// expect(Object.prototype).not.toHaveProperty('1') has no Go
		// counterpart: a Go map has no prototype to pollute.

		code, out := f.run()
		wantCode(t, code, 0, out)
		var got [][2]string
		for _, e := range f.ledger().Findings {
			got = append(got, [2]string{e.ID, string(e.Status)})
		}
		wantEqual(t, "ledger", got, [][2]string{{RUN + ":__proto__:1", "fixed"}})
	})
}
