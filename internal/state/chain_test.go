package state

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// Ports describe('ancestor state') of tests/chain-cost.test.ts. The rest of
// that file — "parentRunId in run state", "the chain ceiling" and "kalfa
// status" — drives the Runner and `kalfa status`, and is ported in
// internal/runner/chaincost_test.go and internal/cli/status_test.go.

// ancestor writes an ancestor run's state where a chain walk looks for it.
func ancestor(t *testing.T, repo, runID string, costUsd float64, parentRunID string) {
	t.Helper()
	record := map[string]any{
		"schemaVersion": 2,
		"runId":         runID,
		"startedAt":     "2026-12-01T00:00:00.000Z",
		"finishedAt":    "2026-12-01T01:00:00.000Z",
		"planPath":      "kalfa.plan.json",
		"tasks": map[string]any{
			"A": map[string]any{"id": "A", "status": "done", "attempts": []any{}, "costUsd": costUsd, "durationMs": 0},
		},
		"replans": []any{},
	}
	if parentRunID != "" {
		record["parentRunId"] = parentRunID
	}
	dir := filepath.Join(repo, ".kalfa", "runs", runID)
	mkdirAll(t, dir)
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "state.json"), string(data))
}

func TestAncestorState(t *testing.T) {
	t.Run("is kept in the run directory when a new run replaces it", func(t *testing.T) {
		repo := t.TempDir()
		old, err := NewStateStore(repo, "old-run", "plan.json", "", StoreOptions{})
		must(t, err)
		must(t, old.SetRunMeta(RunMeta{ParentRunID: ptr("older")}))
		must(t, old.AddAttempt("T1", AttemptRecord{
			Attempt:      1,
			AgentCostUsd: 0.25,
			DurationMs:   1,
			Gates:        []GateRecord{},
			Outcome:      "passed",
		}))
		ancestor(t, repo, "older", 0.5, "")

		next, err := NewStateStore(repo, "new-run", "plan.json", "", StoreOptions{})
		must(t, err)
		must(t, next.SetRunMeta(RunMeta{ParentRunID: ptr("old-run")}))

		if _, err := os.Stat(filepath.Join(repo, ".kalfa", "runs", "old-run", "state.json")); err != nil {
			t.Errorf("old run's state not kept: %v", err)
		}
		record, err := ReadRunRecord(repo, "")
		must(t, err)
		if record == nil || record.RunID != "new-run" {
			t.Errorf("current run = %+v", record)
		}
		chain := AncestorCost(repo, "old-run", "")
		if math.Abs(chain.CostUsd-0.75) > 5e-11 {
			t.Errorf("CostUsd = %v, want about 0.75", chain.CostUsd)
		}
		if !reflect.DeepEqual(chain.Found, []string{"old-run", "older"}) {
			t.Errorf("Found = %q", chain.Found)
		}
		if !reflect.DeepEqual(chain.Missing, []string{}) {
			t.Errorf("Missing = %q", chain.Missing)
		}
	})

	t.Run("stops at a chain that loops back on itself", func(t *testing.T) {
		repo := t.TempDir()
		ancestor(t, repo, "a", 0.1, "b")
		ancestor(t, repo, "b", 0.2, "a")
		chain := AncestorCost(repo, "a", "")
		if !reflect.DeepEqual(chain.Found, []string{"a", "b"}) {
			t.Errorf("Found = %q", chain.Found)
		}
		if math.Abs(chain.CostUsd-0.3) > 5e-11 {
			t.Errorf("CostUsd = %v, want about 0.3", chain.CostUsd)
		}
	})
}

// Go-side cases of chain.ts that the TypeScript covers only through the runner.
func TestAncestorCostEdges(t *testing.T) {
	t.Run("a missing ancestor counts as $0 and ends the walk", func(t *testing.T) {
		repo := t.TempDir()
		ancestor(t, repo, "a", 0.1, "gone")
		chain := AncestorCost(repo, "a", "")
		if !reflect.DeepEqual(chain.Found, []string{"a"}) || !reflect.DeepEqual(chain.Missing, []string{"gone"}) || chain.CostUsd != 0.1 {
			t.Errorf("chain = %+v", chain)
		}
	})

	t.Run("no parent is an empty chain", func(t *testing.T) {
		chain := AncestorCost(t.TempDir(), "", "")
		if chain.CostUsd != 0 || len(chain.Found) != 0 || len(chain.Missing) != 0 {
			t.Errorf("chain = %+v", chain)
		}
	})

	t.Run("an unreadable or mismatched ancestor reads as nil", func(t *testing.T) {
		repo := t.TempDir()
		ancestor(t, repo, "x", 1, "")
		// A copy whose runId names another run is not that run's state.
		data := readFile(t, filepath.Join(repo, ".kalfa", "runs", "x", "state.json"))
		mkdirAll(t, filepath.Join(repo, ".kalfa", "runs", "y"))
		writeFile(t, filepath.Join(repo, ".kalfa", "runs", "y", "state.json"), data)
		mkdirAll(t, filepath.Join(repo, ".kalfa", "runs", "z"))
		writeFile(t, filepath.Join(repo, ".kalfa", "runs", "z", "state.json"), "{not json")
		if ReadAncestorState(repo, "x", "") == nil {
			t.Error("x not read")
		}
		for _, id := range []string{"y", "z", "absent"} {
			if r := ReadAncestorState(repo, id, ""); r != nil {
				t.Errorf("ReadAncestorState(%s) = %+v", id, r)
			}
		}
	})

	t.Run("RecordCostUsd adds the task sum and the replan sum as JavaScript does", func(t *testing.T) {
		var r RunRecord
		r.Tasks.Set("A", &TaskRecord{ID: "A", CostUsd: 1.1})
		r.Tasks.Set("B", &TaskRecord{ID: "B", CostUsd: 2.2})
		r.Replans = []ReplanRecord{{CostUsd: 0.1}}
		// node: [1.1, 2.2].reduce((s, c) => s + c, 0) + [0.1].reduce(..., 0)
		if got := RecordCostUsd(&r); got != 3.4000000000000004 {
			t.Errorf("RecordCostUsd = %v", got)
		}
	})
}
