package cli

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

// recoveredEvent is the one auto_recovered event journaled under id.
func recoveredEvent(t *testing.T, cwd, id string) map[string]any {
	t.Helper()
	var found map[string]any
	for _, event := range chainEvents(t, cwd, id) {
		if event["type"] == "auto_recovered" {
			if found != nil {
				t.Fatal("more than one auto_recovered")
			}
			found = event
		}
	}
	if found == nil {
		t.Fatalf("no auto_recovered under %s", id)
	}
	return found
}

// interruptedChain runs `kalfa auto` until an agent starts, stops it with
// `kalfa stop`, and returns the chain it left: lastStop interrupted, its
// round's run unfinished.
func interruptedChain(t *testing.T, f *autoFixture) state.ChainState {
	t.Helper()
	started := f.blockingAgents()
	running := f.background("auto", "--max-rounds", "0")
	waitStarted(t, started, running)
	if code := f.cli("stop"); code != 0 {
		t.Fatalf("stop exit %d", code)
	}
	if code := waitCode(t, running); code != 130 {
		t.Fatalf("auto exit %d", code)
	}
	return f.chain()
}

// crash rewrites an interrupted chain as a process that died mid-round
// leaves it: the round running, no lastStop, and the lock a dead pid's or
// none.
func crash(t *testing.T, f *autoFixture, chain state.ChainState, deadPid int) {
	t.Helper()
	chain.LastStop = nil
	chain.Runs[len(chain.Runs)-1].Status = "running"
	if err := state.SaveChain(f.cwd, chain); err != nil {
		t.Fatal(err)
	}
	// The round's run record never got its stop either.
	round := chain.Runs[len(chain.Runs)-1].RunID
	if record, err := state.ReadRunRecord(f.cwd, ""); err != nil || record == nil || record.RunID != round {
		t.Fatalf("state.json %+v, %v, want the round %s", record, err, round)
	}
	store, err := state.NewStateStore(f.cwd, round, "", "", state.StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Reopen(); err != nil {
		t.Fatal(err)
	}
	if deadPid > 0 {
		writeFile(t, filepath.Join(f.cwd, ".kalfa", "run.lock"),
			`{"pid":`+strconv.Itoa(deadPid)+`,"runId":"`+chain.Runs[0].RunID+`","startedAt":"x","command":"kalfa auto"}`)
	}
}

// TestAutoResumeIfNeeded is docs/HANDOFF.md H3's `kalfa auto --resume
// --if-needed` (ADR 0319). Sequential itself, as TestAutoCLI: it routes the
// package's run invokers.
func TestAutoResumeIfNeeded(t *testing.T) {
	routeRunInvokers(t)

	for _, tc := range []struct {
		name    string
		deadPid bool
		noLock  bool
	}{
		{name: "resumes a crashed chain whose lock names a dead pid", deadPid: true},
		{name: "resumes a crashed chain that left no lock", noLock: true},
		{name: "resumes an interrupted chain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newAutoFixture(t)
			chain := interruptedChain(t, f)
			want := "interrupted"
			if tc.deadPid || tc.noLock {
				pid := 0
				if tc.deadPid {
					pid = exitedPid(t)
				}
				crash(t, f, chain, pid)
				want = "crashed"
				status := ""
				if _, err := showStatus(statusOptions{Cwd: f.cwd, PlanPath: "kalfa.plan.json", Write: func(s string) { status += s }}); err != nil {
					t.Fatal(err)
				}
				mustContain(t, status, "chain "+chain.ChainID+" stopped without ending (process gone); resume with kalfa auto --resume")
			}
			f.fakeAgents(nil)
			if code := f.cli("auto", "--resume", "--if-needed"); code != 0 {
				t.Fatalf("exit %d\n%s%s", code, f.stdout.String(), f.stderr.String())
			}
			chains := f.chains()
			if len(chains) != 1 || chains[0].ChainID != chain.ChainID || !chains[0].Ended() {
				t.Fatalf("chains %+v", chains)
			}
			event := recoveredEvent(t, f.cwd, chain.ChainID)
			if event["kind"] != "chain" || event["chainId"] != chain.ChainID || event["found"] != want || event["resumed"] != true {
				t.Errorf("auto_recovered = %v", event)
			}
		})
	}

	t.Run("resumes a provider_unavailable chain", func(t *testing.T) {
		t.Parallel()
		f := newAutoFixture(t)
		f.stubAgents(func(_ context.Context, role string, _ agents.InvokeOptions) types.AgentRun {
			if role == "reviewer" {
				return reviewRun(t, nil)
			}
			return providerFailure()
		})
		if code := f.cli("auto", "--max-rounds", "0"); code != 1 {
			t.Fatalf("exit %d", code)
		}
		chain := f.chain()
		if chain.LastStop == nil || *chain.LastStop != "provider_unavailable" {
			t.Fatalf("lastStop %v", chain.LastStop)
		}
		f.fakeAgents(nil)
		if code := f.cli("auto", "--resume", "--if-needed"); code != 0 {
			t.Fatalf("exit %d\n%s", code, f.stderr.String())
		}
		if resumed := f.chain(); resumed.ChainID != chain.ChainID || !resumed.Ended() {
			t.Fatalf("chain %+v", resumed)
		}
		if event := recoveredEvent(t, f.cwd, chain.ChainID); event["found"] != "provider_unavailable" || event["resumed"] != true {
			t.Errorf("auto_recovered = %v", event)
		}
	})

	t.Run("exits 0 with a reason for an ended chain and resumes nothing", func(t *testing.T) {
		t.Parallel()
		f := newAutoFixture(t)
		f.fakeAgents(nil)
		if code := f.cli("auto", "--max-rounds", "0"); code != 0 {
			t.Fatalf("exit %d", code)
		}
		chain := f.chain()
		f.stubAgents(func(context.Context, string, agents.InvokeOptions) types.AgentRun {
			t.Error("an agent ran")
			return success()
		})
		if code := f.cli("auto", "--resume", "--if-needed"); code != 0 {
			t.Fatalf("exit %d\n%s", code, f.stderr.String())
		}
		mustContain(t, f.stdout.String(), "nothing to resume: chain "+chain.ChainID+" ended ("+endReason(chain)+")")
		if len(f.chains()) != 1 {
			t.Error("a chain was started")
		}
		if event := recoveredEvent(t, f.cwd, chain.ChainID); event["found"] != "ended" || event["resumed"] != false {
			t.Errorf("auto_recovered = %v", event)
		}
	})

	t.Run("exits 0 with a reason when there is no chain", func(t *testing.T) {
		t.Parallel()
		f := newAutoFixture(t)
		if code := f.cli("auto", "--resume", "--if-needed"); code != 0 {
			t.Fatalf("exit %d\n%s", code, f.stderr.String())
		}
		mustContain(t, f.stdout.String(), "nothing to resume: no autopilot chain or queue in this repository")
		if len(f.chains()) != 0 {
			t.Error("a chain was started")
		}
		if event := recoveredEvent(t, f.cwd, ""); event["found"] != "none" || event["resumed"] != false || event["kind"] != nil {
			t.Errorf("auto_recovered = %v", event)
		}
	})

	t.Run("refuses --if-needed without --resume", func(t *testing.T) {
		t.Parallel()
		f := newAutoFixture(t)
		if code := f.cli("auto", "--if-needed"); code != 1 {
			t.Errorf("exit %d", code)
		}
		mustContain(t, f.stderr.String(), "--if-needed needs --resume")
	})
}

// TestAutoNew is docs/HANDOFF.md H3b: `kalfa auto --new` starts a chain over
// an unfinished run and marks that run abandoned (ADR 0320).
func TestAutoNew(t *testing.T) {
	routeRunInvokers(t)

	t.Run("starts a chain despite an unfinished run and marks that run abandoned", func(t *testing.T) {
		t.Parallel()
		f := newAutoFixture(t)
		// A `kalfa run` a reboot killed: its record has no finishedAt.
		left := "20261201-000000"
		store, err := state.NewStateStore(f.cwd, left, "kalfa.plan.json", "", state.StoreOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SetRunMeta(state.RunMeta{}); err != nil {
			t.Fatal(err)
		}
		f.fakeAgents(nil)
		if code := f.cli("auto", "--max-rounds", "0"); code != 1 {
			t.Fatalf("plain auto exit %d", code)
		}
		mustContain(t, f.stderr.String(), "run "+left+" is unfinished")
		mustContain(t, f.stderr.String(), "kalfa auto --new")

		if code := f.cli("auto", "--new", "--max-rounds", "0"); code != 0 {
			t.Fatalf("auto --new exit %d\n%s", code, f.stderr.String())
		}
		chains := f.chains()
		if len(chains) != 1 || !chains[0].Ended() {
			t.Fatalf("chains %+v", chains)
		}
		record := state.ReadAncestorState(f.cwd, left, "")
		if record == nil || record.AbandonedAt == nil || *record.AbandonedAt == "" || record.FinishedAt != nil {
			t.Fatalf("left-behind run record %+v", record)
		}
		if _, err := os.Stat(filepath.Join(f.cwd, ".kalfa", "runs", left, "state.json")); err != nil {
			t.Errorf("the abandoned record was not archived: %v", err)
		}
	})

	t.Run("refuses --new with --resume", func(t *testing.T) {
		t.Parallel()
		f := newAutoFixture(t)
		if code := f.cli("auto", "--new", "--resume"); code == 0 {
			t.Fatal("exit 0")
		}
		mustContain(t, f.stderr.String(), "cannot be used with")
	})
}
