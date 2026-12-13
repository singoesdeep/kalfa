package auto

import (
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
)

func recoverQueue(t *testing.T, cwd, id, startedAt, chainID string, edit func(*state.QueueState)) {
	t.Helper()
	q := state.QueueState{
		Version: 1, QueueID: id, StartedAt: startedAt, BaseSha: strings.Repeat("a", 40), BaseBranch: "main",
		Goals:   []plan.Goal{{ID: "G1", Goal: "g", Status: plan.GoalRunning, ChainID: &chainID}},
		Current: &state.QueueCurrent{GoalID: "G1", Phase: "running", ChainID: &chainID},
	}
	if edit != nil {
		edit(&q)
	}
	if err := state.SaveQueueState(cwd, q); err != nil {
		t.Fatal(err)
	}
}

func recoverChain(t *testing.T, cwd, id, startedAt string) {
	t.Helper()
	chain := state.ChainState{
		ChainID: id, StartedAt: startedAt, BranchTemplate: "kalfa/{run_id}", BaseCommit: strings.Repeat("a", 40),
		PlanPath: "kalfa.plan.json", Phase: "run",
		Runs: []state.AutoRound{{RunID: id, Branch: "kalfa/" + id, StartPoint: strings.Repeat("a", 40), Worktree: "w", Status: "running"}},
	}
	if err := state.SaveChain(cwd, chain); err != nil {
		t.Fatal(err)
	}
}

func TestJudgeRecovery(t *testing.T) {
	dead := state.HolderOptions{IsAlive: func(int) bool { return false }}

	t.Run("a crashed queue is resumed through the queue, not its chain", func(t *testing.T) {
		cwd := t.TempDir()
		recoverChain(t, cwd, "20261202-000001", "2026-12-02T00:00:01.000Z")
		recoverQueue(t, cwd, "20261202-000000", "2026-12-02T00:00:00.000Z", "20261202-000001", nil)
		r, err := JudgeRecovery(cwd, false, dead)
		if err != nil {
			t.Fatal(err)
		}
		if r.Kind != "queue" || r.ID != "20261202-000000" || r.Found != "crashed" || !r.Resume {
			t.Fatalf("recovery %+v", r)
		}
	})

	t.Run("a queue held by a live owner is running and not resumed", func(t *testing.T) {
		cwd := t.TempDir()
		recoverQueue(t, cwd, "20261202-000000", "2026-12-02T00:00:00.000Z", "20261202-000001", nil)
		owner, err := state.ClaimQueue(cwd, "20261202-000000", state.HolderOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer owner.Release()
		r, err := JudgeRecovery(cwd, false, state.HolderOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if r.Found != "running" || r.Resume || !strings.Contains(r.Message, "is running (pid ") {
			t.Fatalf("recovery %+v", r)
		}
	})

	t.Run("a newer standalone chain is the latest; with --queue only the queue counts", func(t *testing.T) {
		cwd := t.TempDir()
		ended := state.QueueEndNoPending
		recoverQueue(t, cwd, "20261202-000000", "2026-12-02T00:00:00.000Z", "20261202-000001",
			func(q *state.QueueState) { q.EndReason = &ended; q.Current = nil })
		recoverChain(t, cwd, "20261203-000000", "2026-12-03T00:00:00.000Z")
		r, err := JudgeRecovery(cwd, false, dead)
		if err != nil {
			t.Fatal(err)
		}
		if r.Kind != "chain" || r.ID != "20261203-000000" || r.Found != "crashed" || !r.Resume {
			t.Fatalf("recovery %+v", r)
		}
		r, err = JudgeRecovery(cwd, true, dead)
		if err != nil {
			t.Fatal(err)
		}
		if r.Kind != "queue" || r.Found != "ended" || r.Resume || r.Message != "nothing to resume: queue 20261202-000000 ended (no_pending)" {
			t.Fatalf("recovery %+v", r)
		}
	})

	t.Run("a stopped queue resumes with its stop as what was found", func(t *testing.T) {
		cwd := t.TempDir()
		recoverQueue(t, cwd, "20261202-000000", "2026-12-02T00:00:00.000Z", "20261202-000001", func(q *state.QueueState) {
			q.LastStop = &state.QueueLastStop{Reason: state.QueueStopProviderUnavailable, Detail: "down"}
		})
		r, err := JudgeRecovery(cwd, false, dead)
		if err != nil {
			t.Fatal(err)
		}
		if r.Found != "provider_unavailable" || !r.Resume {
			t.Fatalf("recovery %+v", r)
		}
	})
}
