package auto

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/runner"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

// A whole chain: the runner lands a document, the round records it, and the
// report says that no test stands behind it.
func TestReportNamesWhatWasOnlyReviewed(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.writeFile(filepath.Join(f.cwd, "kalfa.plan.json"), `{"version":1,"goal":"a handbook","tasks":[`+
		`{"id":"T1","title":"Write the\nhandbook","kind":"document","output":"ops.md","criteria":["a newcomer can follow it"]},`+
		`{"id":"T2","title":"Build T2","deps":["T1"]}]}`)
	opts := f.options(none, overrides{}, false, nil)
	opts.Run = func(ctx context.Context, o runner.Options) (runner.RunSummary, error) {
		files := []string{"ops.md", "code.txt"}
		o.MakeInvoker = func(role string) agents.Invoker {
			return stub(func(_ string, call agents.InvokeOptions) types.AgentRun {
				if role == "reviewer" {
					return agentResult(`{"criteria":[{"criterion":1,"verdict":"met","saw":"clear\nsteps","files":["ops.md"]}],"findings":[]}`, 0)
				}
				f.writeFile(filepath.Join(call.Cwd, files[0]), "text\n")
				files = files[1:]
				return agentResult("done", 0)
			})
		}
		return runner.New(o).Run(ctx)
	}
	opts.CapabilityProbe = func(context.Context, string, ...string) (string, error) { return "1.0.0\n", nil }
	result := run(t, opts)
	wantReason(t, result, state.EndConverged, 0)

	round := f.chain().Runs[0]
	if round.Done != 2 || len(round.Reviewed) != 1 {
		t.Fatalf("round = %+v", round)
	}
	want := "## Reviewed, not tested\n\n" +
		"### Round 0 / T1: Write the handbook\n\n" +
		"document · reviewed, not tested · on branch " + round.Branch + "\n\n" +
		"- **met**: a newcomer can follow it — clear steps\n" +
		"- Product: `ops.md`\n\n" +
		"1 task reviewed against criteria; taste and truth beyond the criteria are not verified.\n\n" +
		"## Blocked tasks\n"
	if report := f.report(result); !strings.Contains(report, want) {
		t.Errorf("the report lacks\n%s\nin\n%s", want, report)
	}
}

func TestReportOfABuildChainHasNoReviewedSection(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	result := run(t, f.options(none, overrides{}, false, nil))
	wantReason(t, result, state.EndConverged, 0)
	if report := f.report(result); strings.Contains(strings.ToLower(report), "reviewed") {
		t.Errorf("report:\n%s", report)
	}
	if round := f.chain().Runs[0]; round.Reviewed != nil {
		t.Errorf("round = %+v", round)
	}
}

// Capturing a resumed round again replaces the list, and a task that did not
// land is not on it.
func TestCaptureTasksReviewed(t *testing.T) {
	t.Parallel()
	record := &state.RunRecord{}
	kind, checked := "asset", state.CheckedByReview
	record.Tasks.Set("T1", &state.TaskRecord{ID: "T1", Status: state.TaskDone, Kind: &kind, Checked: &checked})
	record.Tasks.Set("T2", &state.TaskRecord{ID: "T2", Status: state.TaskBlocked, Kind: &kind,
		Criteria: []state.CriterionRecord{{}}})
	round := state.AutoRound{}
	for range 2 {
		captureTasks(&round, record, nil)
		if len(round.Reviewed) != 1 || round.Reviewed[0].TaskID != "T1" || round.Reviewed[0].Kind != "asset" {
			t.Fatalf("reviewed = %+v", round.Reviewed)
		}
	}
}
