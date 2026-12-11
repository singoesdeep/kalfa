package queue

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/journal"
)

// tests/queue-report.test.ts (docs/QUEUE.md Q2, "Report and status"): a
// queue's REPORT.md, its journal events and its one `queue_end`
// notification, from a real queue run with stubbed agents against a real git
// repository. The hook is this test binary (TestMain, notifyInboxEnv) where
// the TypeScript writes a Node script.

type reportFixture struct {
	*queueFixture
	inbox string
}

func newReportFixture(t *testing.T) *reportFixture {
	t.Helper()
	cfg := engineConfig(t, map[string]any{"command": `"` + testBinary + `"`, "timeout_ms": 20_000})
	f := newQueueFixture(t, cfg, "Add the first feature", "Add the second feature", "Add the third feature")
	inbox := filepath.Join(f.root, "inbox.jsonl")
	t.Setenv(notifyInboxEnv, inbox)
	return &reportFixture{queueFixture: f, inbox: inbox}
}

// deliveries is every delivery the notify hook received: its payload plus
// the KALFA_EVENT it saw.
func (f *reportFixture) deliveries() []map[string]any {
	f.t.Helper()
	data, err := os.ReadFile(f.inbox)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		f.t.Fatal(err)
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var delivery map[string]any
		if err := json.Unmarshal([]byte(line), &delivery); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, delivery)
	}
	return out
}

func (f *reportFixture) queueEnds(key string) []map[string]any {
	var out []map[string]any
	for _, delivery := range f.deliveries() {
		if delivery[key] == "queue_end" {
			out = append(out, delivery)
		}
	}
	return out
}

func (f *reportFixture) queueEvents(queueID string) []map[string]any {
	f.t.Helper()
	j, err := journal.New(f.cwd, queueID, "", nil, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	var out []map[string]any
	for _, event := range j.Read() {
		if typ, _ := event["type"].(string); strings.HasPrefix(typ, "queue_") {
			out = append(out, event)
		}
	}
	return out
}

// matches is toMatchObject over decoded JSON: every key of want is in got
// with an equal value. Numbers in want are compared as float64.
func matches(got map[string]any, want map[string]any) bool {
	for k, v := range want {
		switch n := v.(type) {
		case int:
			v = float64(n)
		}
		if !reflect.DeepEqual(got[k], v) {
			return false
		}
	}
	return true
}

func goalLines(report string) []string {
	pattern := regexp.MustCompile(`^\| G\d `)
	var out []string
	for _, line := range strings.Split(report, "\n") {
		if pattern.MatchString(line) {
			out = append(out, line)
		}
	}
	return out
}

func readText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestQueueReportJournalAndNotify and its subtests stay sequential:
// newReportFixture points the notify hook at its inbox with t.Setenv, which
// changes the environment of the whole process (and panics in a parallel
// test).
func TestQueueReportJournalAndNotify(t *testing.T) {
	t.Run("writes REPORT.md, journals every goal phase and one queue_end, and notifies once", func(t *testing.T) {
		f := newReportFixture(t)
		result, err := f.queue(context.Background(), func(o *QueueOptions) {
			o.PlanGoal = f.planner(map[string]func(PlanGoalOptions) GoalPlanOutcome{
				"G2": func(PlanGoalOptions) GoalPlanOutcome {
					return GoalPlanOutcome{Kind: OutcomeInvalid, Reason: "the plan did not validate", CostUsd: 0.25}
				},
			})
		})
		if err != nil {
			t.Fatal(err)
		}
		if result.Reason != "no_pending" || result.Resumable {
			t.Fatalf("result = %+v", result)
		}
		st := f.state()
		g1, g2, g3 := st.Goals[0], st.Goals[1], st.Goals[2]
		if got := []string{string(g1.Status), string(g2.Status), string(g3.Status)}; !reflect.DeepEqual(got, []string{"done", "failed", "done"}) {
			t.Fatalf("statuses = %v", got)
		}
		if deref(st.FinalBranch) != deref(g3.FinalBranch) || st.FinalBranch == nil {
			t.Fatalf("final branch = %v, want %v", st.FinalBranch, g3.FinalBranch)
		}

		// REPORT.md
		reportPath := filepath.Join(f.cwd, ".kalfa", "queue", st.QueueID, "REPORT.md")
		if !strings.Contains(f.output.String(), "Queue report: "+reportPath+"\n") {
			t.Errorf("output lacks the report path:\n%s", f.output.String())
		}
		report := readText(t, reportPath)
		first := strings.Split(report, "\n")[0]
		if !strings.Contains(first, "# Queue "+st.QueueID) || !strings.Contains(first, "no_pending") {
			t.Errorf("first line = %q", first)
		}
		lines := goalLines(report)
		if len(lines) != 3 {
			t.Fatalf("goal lines = %q", lines)
		}
		if !regexp.MustCompile(`^\| G1 \| done \| 0 \| \$0\.\d{4} \| converged \| Add the first feature \|$`).MatchString(lines[0]) {
			t.Errorf("G1 line = %q", lines[0])
		}
		if want := "| G2 | failed | - | $0.2500 | failed: the plan did not validate | Add the second feature |"; lines[1] != want {
			t.Errorf("G2 line = %q, want %q", lines[1], want)
		}
		if !regexp.MustCompile(`^\| G3 \| done \| 0 \| \$0\.\d{4} \| converged \| Add the third feature \|$`).MatchString(lines[2]) {
			t.Errorf("G3 line = %q", lines[2])
		}
		final := *g3.FinalBranch
		for _, want := range []string{"Final branch: " + final, "git switch " + final, "git merge " + final, "holds every done goal's work"} {
			if !strings.Contains(report, want) {
				t.Errorf("report lacks %q:\n%s", want, report)
			}
		}
		for _, g := range []struct{ id, chainID string }{{g1.ID, deref(g1.ChainID)}, {g3.ID, deref(g3.ChainID)}} {
			link := "../../auto/" + g.chainID + "/REPORT.md"
			if !strings.Contains(report, "- "+g.id+" · chain "+g.chainID+": [REPORT.md]("+link+")") {
				t.Errorf("report lacks the chain report line of %s:\n%s", g.id, report)
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(reportPath), filepath.FromSlash(link))); err != nil {
				t.Errorf("the chain report of %s: %v", g.id, err)
			}
		}
		if strings.Contains(report, "- G2 · chain") {
			t.Errorf("report links a chain for G2:\n%s", report)
		}

		// Journal
		events := f.queueEvents(st.QueueID)
		var phases []string
		for _, event := range events {
			if event["type"] == "queue_goal" {
				phases = append(phases, event["goalId"].(string)+":"+event["phase"].(string))
			} else {
				phases = append(phases, event["type"].(string))
			}
		}
		wantPhases := []string{
			"queue_start",
			"G1:planning", "G1:running", "G1:done",
			"G2:planning", "G2:failed",
			"G3:planning", "G3:running", "G3:done",
			"queue_end",
		}
		if !reflect.DeepEqual(phases, wantPhases) {
			t.Fatalf("events = %q, want %q", phases, wantPhases)
		}
		if !matches(events[0], map[string]any{"queueId": st.QueueID, "goals": 3}) {
			t.Errorf("queue_start = %v", events[0])
		}
		ends := 0
		for _, event := range events {
			if event["type"] == "queue_end" {
				ends++
			}
		}
		if ends != 1 {
			t.Errorf("%d queue_end events, want 1", ends)
		}
		if last := events[len(events)-1]; !matches(last, map[string]any{
			"queueId": st.QueueID, "reason": "no_pending", "done": 2, "failed": 1, "costUsd": st.CostUsd, "finalBranch": final,
		}) {
			t.Errorf("queue_end = %v", last)
		}

		// Notify: once for the queue, whatever the chains fired for themselves.
		delivered := f.queueEnds("event")
		if len(delivered) != 1 {
			t.Fatalf("queue_end deliveries = %v", delivered)
		}
		if !matches(delivered[0], map[string]any{
			"env": "queue_end", "queueId": st.QueueID, "reason": "no_pending", "done": 2, "failed": 1,
			"costUsd": st.CostUsd, "finalBranch": final, "reportPath": reportPath,
		}) {
			t.Errorf("delivery = %v", delivered[0])
		}
		if n := len(f.queueEnds("env")); n != 1 {
			t.Errorf("%d deliveries saw KALFA_EVENT=queue_end, want 1", n)
		}
	})

	t.Run("reports a resumable stop once with its reason, and the resumed queue reports its own end", func(t *testing.T) {
		f := newReportFixture(t)
		stopped, err := f.queue(context.Background(), func(o *QueueOptions) {
			o.PlanGoal = f.planner(map[string]func(PlanGoalOptions) GoalPlanOutcome{
				"G1": func(PlanGoalOptions) GoalPlanOutcome {
					return GoalPlanOutcome{Kind: OutcomeUnavailable, Fatal: true, Reason: "planner unavailable: claude: logged out"}
				},
			})
		})
		if err != nil {
			t.Fatal(err)
		}
		if stopped.Reason != "provider_unavailable" || !stopped.Resumable {
			t.Fatalf("stopped = %+v", stopped)
		}
		queueID := f.state().QueueID
		reportPath := filepath.Join(f.cwd, ".kalfa", "queue", queueID, "REPORT.md")
		report := readText(t, reportPath)
		if first := strings.Split(report, "\n")[0]; !strings.Contains(first, "provider_unavailable") {
			t.Errorf("first line = %q", first)
		}
		for _, want := range []string{"planner unavailable: claude: logged out", "kalfa auto --queue --resume"} {
			if !strings.Contains(report, want) {
				t.Errorf("report lacks %q:\n%s", want, report)
			}
		}
		if n := len(goalLines(report)); n != 3 {
			t.Errorf("%d goal lines, want 3", n)
		}

		events := f.queueEvents(queueID)
		var types []string
		for _, event := range events {
			types = append(types, event["type"].(string))
		}
		if !reflect.DeepEqual(types, []string{"queue_start", "queue_goal", "queue_end"}) {
			t.Fatalf("events = %q", types)
		}
		if !matches(events[1], map[string]any{"goalId": "G1", "phase": "planning"}) {
			t.Errorf("queue_goal = %v", events[1])
		}
		if !matches(events[2], map[string]any{"reason": "provider_unavailable", "done": 0, "failed": 0}) {
			t.Errorf("queue_end = %v", events[2])
		}
		delivered := f.queueEnds("event")
		if len(delivered) != 1 || !matches(delivered[0], map[string]any{"env": "queue_end", "reason": "provider_unavailable", "queueId": queueID}) {
			t.Errorf("queue_end deliveries = %v", delivered)
		}

		resumed, err := f.queue(context.Background(), func(o *QueueOptions) { o.Resume = true })
		if err != nil {
			t.Fatal(err)
		}
		if resumed.Reason != "no_pending" || resumed.Resumable {
			t.Fatalf("resumed = %+v", resumed)
		}
		var later []map[string]any
		for _, event := range f.queueEvents(queueID)[3:] {
			if event["type"] == "queue_end" {
				later = append(later, event)
			}
		}
		if len(later) != 1 || !matches(later[0], map[string]any{"reason": "no_pending", "done": 3, "failed": 0}) {
			t.Errorf("resumed queue_end events = %v", later)
		}
		var reasons []any
		for _, delivery := range f.queueEnds("event") {
			reasons = append(reasons, delivery["reason"])
		}
		if !reflect.DeepEqual(reasons, []any{"provider_unavailable", "no_pending"}) {
			t.Errorf("queue_end reasons = %v", reasons)
		}
		if first := strings.Split(readText(t, reportPath), "\n")[0]; !strings.Contains(first, "no_pending") {
			t.Errorf("first line = %q", first)
		}
	})
}
