package auto

import (
	"strings"
	"sync"
	"testing"

	"github.com/singoesdeep/kalfa/internal/runner"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

// A chain a provider outage stopped is resumable (ADR 0316): the builder
// fails fatally on T2 through the real runner, the chain records lastStop
// provider_unavailable, and `kalfa auto --resume` finishes the round's
// pending task and runs its follow-up.
func TestAutopilotResumesAProviderStop(t *testing.T) {
	t.Parallel()

	// stopOnT2 runs the chain with a builder whose first T2 invocation is a
	// fatal provider failure, and checks what it leaves behind.
	stopOnT2 := func(t *testing.T) (*fixture, Options, AutoSummary) {
		f := newFixture(t)
		f.writePlan("T1", "T2")
		var mu sync.Mutex
		failed := false
		f.buildFailure = func(prompt string) *types.AgentRun {
			mu.Lock()
			defer mu.Unlock()
			if failed || !strings.Contains(prompt, "Build T2") {
				return nil
			}
			failed = true
			return &types.AgentRun{
				Text: "Failed to authenticate: expired login", CostKnown: boolPtr(true), DurationMs: 1,
				ProviderFailure: &types.ProviderFailure{Kind: types.ProviderFatal, Message: "Failed to authenticate: expired login"},
			}
		}
		// The default reviewer raises a major finding in round zero, so the
		// chain has a follow-up round to run.
		opts := f.options(nil, overrides{}, true, nil)
		stopped := run(t, opts)
		if stopped.Reason != state.EndProviderUnavailable {
			t.Fatalf("reason = %s (detail %s)", stopped.Reason, optText(stopped.Detail))
		}
		// The report is as it was.
		if report := f.report(stopped); !strings.Contains(report, "expired login") {
			t.Fatalf("report = %q", report)
		}
		first := f.record()
		if taskStatus(first, "T1") != state.TaskDone || taskStatus(first, "T2") != state.TaskPending {
			t.Fatalf("T1 = %s, T2 = %s", taskStatus(first, "T1"), taskStatus(first, "T2"))
		}
		chain := f.chain()
		if chain.EndReason != nil || optText(chain.LastStop) != "provider_unavailable" || chain.Phase != "run" {
			t.Fatalf("chain endReason = %v, lastStop = %s, phase = %s", chain.EndReason, optText(chain.LastStop), chain.Phase)
		}
		if !exists(chain.Runs[0].Worktree) {
			t.Fatal("the round's worktree was removed")
		}
		return f, opts, stopped
	}

	// resumeAndFinish resumes the chain and checks that it finishes round
	// zero without rebuilding T1 and runs the follow-up round.
	resumeAndFinish := func(t *testing.T, f *fixture, opts Options, stopped AutoSummary) {
		first := f.record()
		var mu sync.Mutex
		current := ""
		builds := map[string]int{}
		f.onBuild = func() {
			mu.Lock()
			defer mu.Unlock()
			builds[current]++
		}
		resume := resuming(opts)
		var lines []string
		resume.Write = func(s string) {
			mu.Lock()
			defer mu.Unlock()
			lines = append(lines, s)
		}
		resume.OnEvent = func(event runner.Event) {
			if event.Type == "attempt_start" {
				id, _ := event.Get("taskId")
				mu.Lock()
				current, _ = id.(string)
				mu.Unlock()
			}
		}
		resumed := run(t, resume)
		wantChainResult(t, resumed, stopped.ChainID, state.EndConverged)
		if resumed.Rounds != 1 {
			t.Fatalf("rounds = %d", resumed.Rounds)
		}
		mu.Lock()
		defer mu.Unlock()
		if !strings.Contains(strings.Join(lines, ""), "last stopped: provider_unavailable") {
			t.Errorf("output = %q", strings.Join(lines, ""))
		}
		if builds["T1"] != 0 || builds["T2"] == 0 {
			t.Fatalf("builder invocations on resume = %v", builds)
		}
		chain := f.chainByID(stopped.ChainID)
		if len(chain.Runs) != 2 || chain.Runs[0].FollowupCommit == nil {
			t.Fatalf("runs = %+v", chain.Runs)
		}
		if chain.Runs[0].Status != "finished" || optText((*string)(chain.EndReason)) != "converged" || chain.LastStop != nil {
			t.Fatalf("round 0 = %s, endReason = %v, lastStop = %v", chain.Runs[0].Status, chain.EndReason, chain.LastStop)
		}
		round0 := state.ReadAncestorState(f.cwd, first.RunID, state.StateDir)
		if round0 == nil || taskStatus(round0, "T2") != state.TaskDone || round0.StoppedEarly != nil {
			t.Fatalf("round 0 record = %+v", round0)
		}
		if optText(task(round0, "T1").Commit) != optText(task(first, "T1").Commit) {
			t.Fatalf("T1 commit changed")
		}
	}

	t.Run("finishes the round and runs its follow-up", func(t *testing.T) {
		t.Parallel()
		f, opts, stopped := stopOnT2(t)
		resumeAndFinish(t, f, opts, stopped)
	})

	t.Run("resumes a chain an older version ended provider_unavailable", func(t *testing.T) {
		t.Parallel()
		f, opts, stopped := stopOnT2(t)
		// The shape an older version saved: the stop as the chain's end.
		f.editJSON(f.chainFile(stopped.ChainID), func(saved map[string]any) {
			delete(saved, "lastStop")
			saved["endReason"] = "provider_unavailable"
			saved["phase"] = "ended"
			runs := saved["runs"].([]any)
			runs[0].(map[string]any)["status"] = "stopped"
		})
		legacy := f.chainByID(stopped.ChainID)
		if legacy.Ended() || !legacy.LegacyProviderStop() {
			t.Fatalf("legacy chain: ended = %v", legacy.Ended())
		}
		// An older version also cleaned the final round's worktree up.
		f.git("worktree", "remove", "--force", legacy.Runs[0].Worktree)
		resumeAndFinish(t, f, opts, stopped)
	})
}
