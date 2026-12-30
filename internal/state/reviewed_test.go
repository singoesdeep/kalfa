package state

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/types"
)

func reviewedTask(id string, status TaskStatus) *TaskRecord {
	return &TaskRecord{ID: id, Status: status, Kind: ptr("document"), Checked: ptr(CheckedByReview)}
}

func TestReviewedSummaryCountsDoneProductsOnly(t *testing.T) {
	t.Parallel()
	run := &RunRecord{}
	summary := func() string { return ReviewedSummary(run.ReviewedCount()) }
	run.Tasks.Set("B", &TaskRecord{ID: "B", Status: TaskDone})
	// Landed once and was reverted, so it still says how it was checked.
	run.Tasks.Set("T0", reviewedTask("T0", TaskBlocked))
	// Blocked as a product, then done as the build task it was rewritten to.
	run.Tasks.Set("R", &TaskRecord{ID: "R", Status: TaskDone, Kind: ptr("asset")})
	if got := summary(); got != "" {
		t.Errorf("no done product: %q", got)
	}
	run.Tasks.Set("T1", reviewedTask("T1", TaskDone))
	if got, want := summary(), "1 task reviewed against criteria; taste and truth beyond the criteria are not verified."; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	run.Tasks.Set("T2", reviewedTask("T2", TaskDone))
	run.Tasks.Set("T3", reviewedTask("T3", TaskDone))
	if got, want := summary(), "3 tasks reviewed against criteria; taste and truth beyond the criteria are not verified."; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRoundReviewedSurvivesTheChainFile(t *testing.T) {
	t.Parallel()
	cwd, id := t.TempDir(), "20261226-120000"
	want := []RoundReviewed{{
		TaskID: "T1", Title: "handbook", Kind: "document", Products: []string{"docs/ops.md"},
		Criteria: []CriterionRecord{{CriterionVerdict: types.CriterionVerdict{
			Criterion: "c", Verdict: types.VerdictMet, Saw: "s", Files: []string{"docs/ops.md"}}}},
	}}
	chain := ChainState{ChainID: id, StartedAt: "s", Phase: "run", Runs: []AutoRound{{RunID: id, Reviewed: want}, {RunID: "20261226-130000"}}}
	path := filepath.Join(AutoDir(cwd), id+".json")
	// Twice: what was read is written again.
	for range 2 {
		must(t, SaveChain(cwd, chain))
		read, err := ReadChainFile(path, id)
		must(t, err)
		if !reflect.DeepEqual(read.Runs[0].Reviewed, want) || read.ReviewedCount() != 1 {
			t.Fatalf("read back %+v", read.Runs[0])
		}
		chain = read
	}
	for _, empty := range [][]RoundReviewed{nil, {}} {
		text, err := json.Marshal(AutoRound{RunID: "r", Reviewed: empty})
		must(t, err)
		if strings.Contains(string(text), "reviewed") {
			t.Errorf("an empty list was written: %s", text)
		}
	}
}

func TestReviewedTextStaysInItsPlace(t *testing.T) {
	t.Parallel()
	got := CriterionLines([]CriterionRecord{{CriterionVerdict: types.CriterionVerdict{
		Criterion: "a\n## b", Verdict: "met", Saw: "\x1b[31mred\r\n\r\n- x "}}}, "**")
	if want := []string{"**met**: a ## b — [31mred - x"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	for in, want := range map[string]string{"a.md": "`a.md`", "a`b.md": "`` a`b.md ``", "a``b": "``` a``b ```"} {
		if got := CodeSpan(in); got != want {
			t.Errorf("CodeSpan(%q) = %q, want %q", in, got, want)
		}
	}
}
