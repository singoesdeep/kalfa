package followup

import (
	"slices"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/plan"
)

func TestWithRetries(t *testing.T) {
	t.Parallel()
	retry := []RetryTask{
		{Task: plan.Task{ID: "T3", Title: "Build T3", Details: "Do it.", Deps: []string{"T1", "T2"}, Acceptance: []string{"works"}},
			Reason: "gate test exited 1", Parked: "kalfa/blocked/T3"},
		{Task: plan.Task{ID: "T4", Title: "Build T4", Deps: []string{"T3"}}, Skipped: true, Reason: "dependency T3 is blocked"},
	}

	t.Run("retries alone make a plan, keeping only deps on retried tasks", func(t *testing.T) {
		t.Parallel()
		p, ok, err := WithRetries("run-1", 1, plan.Plan{}, false, retry)
		if err != nil || !ok {
			t.Fatalf("ok = %v, err = %v", ok, err)
		}
		if p.ParentRunID != "run-1" || len(p.Tasks) != 2 {
			t.Fatalf("plan = %+v", p)
		}
		if len(p.Tasks[0].Deps) != 0 || !slices.Equal(p.Tasks[1].Deps, []string{"T3"}) {
			t.Fatalf("deps = %v, %v", p.Tasks[0].Deps, p.Tasks[1].Deps)
		}
		for _, want := range []string{"Do it.", "Block reason:", "gate test exited 1", "kalfa/blocked/T3"} {
			if !strings.Contains(p.Tasks[0].Details, want) {
				t.Fatalf("T3 details %q lack %q", p.Tasks[0].Details, want)
			}
		}
		if !strings.Contains(p.Tasks[1].Details, "skipped this task") || !strings.Contains(p.Tasks[1].Details, "dependency T3 is blocked") {
			t.Fatalf("T4 details = %q", p.Tasks[1].Details)
		}
	})

	t.Run("retries go ahead of the findings tasks", func(t *testing.T) {
		t.Parallel()
		findings := plan.Plan{Version: 1, Goal: "Follow up the 1 open review finding(s) of run run-1 (round 1).", ParentRunID: "run-1",
			Tasks: []plan.Task{{ID: "F1.1", Title: "Review findings in src", Deps: []string{}, Files: []string{}, Acceptance: []string{}}}}
		p, ok, err := WithRetries("run-1", 1, findings, true, retry)
		if err != nil || !ok {
			t.Fatalf("ok = %v, err = %v", ok, err)
		}
		ids := []string{}
		for _, task := range p.Tasks {
			ids = append(ids, task.ID)
		}
		if !slices.Equal(ids, []string{"T3", "T4", "F1.1"}) || !strings.Contains(p.Goal, "retry the 2 task(s)") {
			t.Fatalf("plan = %+v", p)
		}
	})

	t.Run("nothing to retry leaves the findings plan as it is", func(t *testing.T) {
		t.Parallel()
		if _, ok, err := WithRetries("run-1", 1, plan.Plan{}, false, nil); ok || err != nil {
			t.Fatalf("ok = %v, err = %v", ok, err)
		}
	})
}

func TestWithRetriesKeepsProductFields(t *testing.T) {
	t.Parallel()
	asset := plan.Task{ID: "T1", Title: "Icon", Kind: plan.KindAsset, Output: "img/icon.png",
		Criteria: []string{"reads as a hammer"}, Size: "32x64"}
	document := plan.Task{ID: "T2", Title: "Handbook", Deps: []string{"T1"}, Kind: plan.KindDocument, Output: "docs/ops.md",
		Criteria: []string{"names every key", "is short"}, Headings: []string{"Keys", "Rollback"}}
	p, ok, err := WithRetries("run-1", 1, plan.Plan{}, false, []RetryTask{{Task: asset}, {Task: document, Skipped: true}})
	if err != nil || !ok {
		t.Fatalf("ok = %v, err = %v", ok, err)
	}
	for i, want := range []plan.Task{asset, document} {
		got := p.Tasks[i]
		if got.Kind != want.Kind || got.Output != want.Output || got.Size != want.Size ||
			!slices.Equal(got.Criteria, want.Criteria) || !slices.Equal(got.Headings, want.Headings) {
			t.Errorf("retried task = %+v, want the product fields of %+v", got, want)
		}
	}
}
