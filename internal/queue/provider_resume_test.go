package queue

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
)

// A goal whose chain a provider outage stopped stays running, and
// `kalfa auto --queue --resume` continues its chain (ADR 0316).
func TestQueueResumesAProviderStoppedGoal(t *testing.T) {
	t.Parallel()

	// stopG1 runs the queue with G1's first build a fatal provider failure.
	stopG1 := func(t *testing.T) (*queueFixture, state.QueueState) {
		f := newEngineFixture(t)
		f.failNextBuild = true
		stopped, err := f.queue(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if stopped.Reason != "provider_unavailable" || !stopped.Resumable {
			t.Fatalf("stopped = %+v", stopped)
		}
		first := f.state()
		if first.EndReason != nil || first.LastStop == nil || first.LastStop.Reason != state.QueueStopProviderUnavailable {
			t.Fatalf("endReason = %v, lastStop = %+v", first.EndReason, first.LastStop)
		}
		if first.Current == nil || first.Current.GoalID != "G1" || first.Current.Phase != "running" || first.Current.ChainID == nil {
			t.Fatalf("current = %+v", first.Current)
		}
		g1 := f.goal("G1")
		if g1.Status != "running" || g1.FinishedAt != nil || deref(g1.ChainID) != *first.Current.ChainID {
			t.Fatalf("G1 = %+v", g1)
		}
		if chain := f.chainOf("G1"); chain.Ended() || deref(chain.LastStop) != "provider_unavailable" {
			t.Fatalf("chain endReason = %v, lastStop = %v", chain.EndReason, chain.LastStop)
		}
		if g2 := f.goal("G2"); g2.Status != "pending" {
			t.Fatalf("G2 = %+v", g2)
		}
		return f, first
	}

	// resumeAll resumes the queue and checks that G1's chain is the one
	// resumed and that both goals end done.
	resumeAll := func(t *testing.T, f *queueFixture, first state.QueueState) {
		f.mu.Lock()
		f.chains = nil
		f.mu.Unlock()
		resumed, err := f.queue(context.Background(), resume)
		if err != nil {
			t.Fatal(err)
		}
		if resumed.Reason != "no_pending" {
			t.Fatalf("reason = %s", resumed.Reason)
		}
		if len(f.chains) == 0 || !f.chains[0].Resume {
			t.Fatalf("the first chain does not resume: %+v", f.chains)
		}
		g1 := f.goal("G1")
		if g1.Status != "done" || deref(g1.ChainID) != *first.Current.ChainID || deref(g1.EndReason) != "converged" || g1.Reason != nil {
			t.Errorf("G1 = %+v", g1)
		}
		if g2 := f.goal("G2"); g2.Status != "done" {
			t.Errorf("G2 = %+v", g2)
		}
		final := f.state()
		if counts := GoalCounts(&final); counts.Done != 2 || counts.Failed != 0 {
			t.Errorf("counts = %+v", counts)
		}
	}

	t.Run("keeps the goal running and resumes its chain", func(t *testing.T) {
		t.Parallel()
		f, first := stopG1(t)
		// The planning worktree stays while its chain can still resume.
		if !exists(f.planPath(first.QueueID, "G1")) {
			t.Error("the planning worktree of G1 is gone")
		}
		resumeAll(t, f, first)
	})

	t.Run("resumes a goal an older version failed for a provider_unavailable chain", func(t *testing.T) {
		t.Parallel()
		f, first := stopG1(t)
		// What an older version saved: the goal failed, the chain ended, the
		// planning worktree removed, current and lastStop kept.
		legacy := f.state()
		for i := range legacy.Goals {
			if legacy.Goals[i].ID == "G1" {
				legacy.Goals[i].Status = plan.GoalStatus("failed")
				legacy.Goals[i].Reason = strPtr("chain ended provider_unavailable")
				legacy.Goals[i].FinishedAt = strPtr("2026-12-10T12:00:00.000Z")
			}
		}
		if err := state.SaveQueueState(f.cwd, legacy); err != nil {
			t.Fatal(err)
		}
		chainFile := filepath.Join(state.AutoDir(f.cwd), *first.Current.ChainID+".json")
		data, err := os.ReadFile(chainFile)
		if err != nil {
			t.Fatal(err)
		}
		var saved map[string]any
		if err := json.Unmarshal(data, &saved); err != nil {
			t.Fatal(err)
		}
		delete(saved, "lastStop")
		saved["endReason"] = "provider_unavailable"
		saved["phase"] = "ended"
		saved["runs"].([]any)[0].(map[string]any)["status"] = "stopped"
		if data, err = json.Marshal(saved); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(chainFile, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := gitIn(f.cwd, "worktree", "remove", "--force", f.planPath(first.QueueID, "G1")); err != nil {
			t.Fatal(err)
		}
		resumeAll(t, f, first)
	})

	// The hand-made plan's chain stops provider_unavailable; --resume
	// resumes that chain before any goal, also from an older version's
	// shape of the stop.
	for _, legacyShape := range []bool{false, true} {
		name := "resumes a provider-stopped hand-made plan before the goals"
		if legacyShape {
			name += ", from an older version's state"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newEngineFixture(t)
			f.writeFile(filepath.Join(f.cwd, "kalfa.plan.json"), `{"version":1,"goal":"Hand-made","tasks":[{"id":"T1","title":"Seed"}]}`)
			f.git("add", "kalfa.plan.json")
			f.git("commit", "-qm", "hand-made plan")
			f.head = f.git("rev-parse", "HEAD")
			f.failNextBuild = true
			stopped, err := f.queue(context.Background(), nil)
			if err != nil {
				t.Fatal(err)
			}
			if stopped.Reason != "provider_unavailable" || !stopped.Resumable {
				t.Fatalf("stopped = %+v", stopped)
			}
			initial := f.state().InitialPlan
			if initial == nil || initial.EndReason != "provider_unavailable" {
				t.Fatalf("initialPlan = %+v", initial)
			}
			if legacyShape {
				chainFile := filepath.Join(state.AutoDir(f.cwd), initial.ChainID+".json")
				data, err := os.ReadFile(chainFile)
				if err != nil {
					t.Fatal(err)
				}
				var saved map[string]any
				if err := json.Unmarshal(data, &saved); err != nil {
					t.Fatal(err)
				}
				delete(saved, "lastStop")
				saved["endReason"] = "provider_unavailable"
				saved["phase"] = "ended"
				saved["runs"].([]any)[0].(map[string]any)["status"] = "stopped"
				if data, err = json.Marshal(saved); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(chainFile, data, 0o644); err != nil {
					t.Fatal(err)
				}
			}

			f.mu.Lock()
			f.chains = nil
			f.mu.Unlock()
			resumed, err := f.queue(context.Background(), resume)
			if err != nil {
				t.Fatal(err)
			}
			if resumed.Reason != "no_pending" {
				t.Fatalf("reason = %s", resumed.Reason)
			}
			if len(f.chains) == 0 || !f.chains[0].Resume {
				t.Fatalf("the hand-made plan's chain does not resume: %+v", f.chains)
			}
			final := f.state().InitialPlan
			if final == nil || final.ChainID != initial.ChainID || final.EndReason != "converged" {
				t.Fatalf("initialPlan = %+v", final)
			}
			if !f.isAncestor(deref(final.FinalBranch), f.chainOf("G1").BaseCommit) {
				t.Error("the hand-made plan's final branch is not an ancestor of G1's plan commit")
			}
		})
	}
}
