package queue

import (
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
)

func TestQueueReportCountsWhatWasOnlyReviewed(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	first, second := "20261226-120000", "20261226-130000"
	save := func(id string, reviewed ...state.RoundReviewed) {
		t.Helper()
		if err := state.SaveChain(cwd, state.ChainState{ChainID: id, StartedAt: "s", Phase: "ended",
			Runs: []state.AutoRound{{RunID: id, Reviewed: reviewed}}}); err != nil {
			t.Fatal(err)
		}
	}
	report := func() string {
		t.Helper()
		path, err := WriteQueueReport(cwd, state.QueueState{Version: 1, QueueID: "20261226-110000", Goals: []plan.Goal{
			{ID: "G1", Goal: "a", Status: plan.GoalDone, ChainID: &first},
			{ID: "G2", Goal: "b", Status: plan.GoalDone, ChainID: &second},
			{ID: "G3", Goal: "c", Status: plan.GoalPending},
		}})
		if err != nil {
			t.Fatal(err)
		}
		return readText(t, path)
	}
	save(first)
	save(second)
	if text := report(); strings.Contains(text, "reviewed") {
		t.Errorf("a queue of build tasks:\n%s", text)
	}
	save(first, state.RoundReviewed{TaskID: "T1", Kind: "document"}, state.RoundReviewed{TaskID: "T2", Kind: "asset"})
	save(second, state.RoundReviewed{TaskID: "T1", Kind: "research"})
	want := "\n\n3 tasks reviewed against criteria; taste and truth beyond the criteria are not verified.\n\n## Goals\n"
	if text := report(); !strings.Contains(text, want) {
		t.Errorf("lacks %q:\n%s", want, text)
	}
}
