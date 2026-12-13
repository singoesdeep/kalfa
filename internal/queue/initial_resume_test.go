package queue

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/singoesdeep/kalfa/internal/state"
)

// An older version that stopped on a provider-stopped hand-made plan moved
// on to the goals on its next resume and left the initial plan's endReason
// provider_unavailable behind. Resuming such a queue continues the current
// goal and leaves the initial plan settled (review finding on ADR 0316).
func TestQueueResumeLeavesAnInitialPlanTheGoalsMovedPast(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	f.writeFile(filepath.Join(f.cwd, "kalfa.plan.json"), `{"version":1,"goal":"Hand-made","tasks":[{"id":"T1","title":"Seed"}]}`)
	f.git("add", "kalfa.plan.json")
	f.git("commit", "-qm", "hand-made plan")
	f.head = f.git("rev-parse", "HEAD")
	// The hand-made plan builds; G1's first build then fails on the provider.
	f.beforeBuild = func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.built == 1 {
			f.failNextBuild = true
		}
	}
	stopped, err := f.queue(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if stopped.Reason != "provider_unavailable" || !stopped.Resumable {
		t.Fatalf("stopped = %+v", stopped)
	}
	first := f.state()
	if first.InitialPlan == nil || first.InitialPlan.EndReason != "converged" {
		t.Fatalf("initialPlan = %+v", first.InitialPlan)
	}
	if first.Current == nil || first.Current.GoalID != "G1" {
		t.Fatalf("current = %+v", first.Current)
	}

	// Rewrite it into the older version's leftover: the initial plan's
	// record and its chain both say provider_unavailable.
	legacy := first
	initial := *first.InitialPlan
	initial.EndReason = "provider_unavailable"
	legacy.InitialPlan = &initial
	if err := state.SaveQueueState(f.cwd, legacy); err != nil {
		t.Fatal(err)
	}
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
	if data, err = json.Marshal(saved); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(chainFile, data, 0o644); err != nil {
		t.Fatal(err)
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
	final := f.state()
	if final.InitialPlan == nil || final.InitialPlan.ChainID != initial.ChainID || final.InitialPlan.EndReason != "provider_unavailable" {
		t.Errorf("initialPlan = %+v, want it left as it was", final.InitialPlan)
	}
	if g1 := f.goal("G1"); g1.Status != "done" || deref(g1.ChainID) != *first.Current.ChainID {
		t.Errorf("G1 = %+v", g1)
	}
	if g2 := f.goal("G2"); g2.Status != "done" {
		t.Errorf("G2 = %+v", g2)
	}
}
