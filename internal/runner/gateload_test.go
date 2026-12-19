package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/state"
)

// journalEvents reads every event of the run's journal whose type starts
// with prefix.
func journalEvents(t *testing.T, repo, prefix string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(readText(t, filepath.Join(repo, ".kalfa", "journal.jsonl"))), "\n") {
		var ev map[string]any
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatal(err)
		}
		if typ, _ := ev["type"].(string); strings.HasPrefix(typ, prefix) {
			out = append(out, ev)
		}
	}
	return out
}

// ADR 0333 through a whole run at parallel 1: with free memory below the
// floor, the heavy gate waits, journalled as a gate's load wait, and starts
// once memory recovers; it did not start under load.
func TestRunAtParallelOneHeavyGateWaitsForMemory(t *testing.T) {
	t.Parallel()
	repo := newRunnerRepo(t)
	h := harness(t, repo, map[string]any{"policy": policy(), "gates": []any{gate("suite", "echo ok")}},
		[]any{task("T1", "one")}, newStub(writes(t, repo, "one.txt", "one")))
	probe := &fakeProbe{load: lowMemory}
	r := withProbe(t, h, probe, nil)

	path := filepath.Join(repo, ".kalfa", "journal.jsonl")
	freed := make(chan struct{})
	go func() {
		defer close(freed)
		for end := time.Now().Add(60 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if waits, _ := journal.LoadWaits(path, "testrun"); len(waits) == 1 {
				// Still held while memory stays low.
				time.Sleep(50 * time.Millisecond)
				if data, _ := os.ReadFile(path); strings.Contains(string(data), `"command_started"`) &&
					strings.Contains(string(data), `"phase":"gate"`) && strings.Contains(string(data), `"name":"suite"`) {
					t.Error("the gate started on low memory")
				}
				probe.set(roomy)
				return
			}
		}
	}()
	if _, err := r.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	<-freed

	if rec := h.store.Task("T1"); rec == nil || rec.Status != state.TaskDone {
		t.Fatalf("T1 = %+v", rec)
	}
	events := journalEvents(t, repo, "load_")
	if len(events) != 2 || events[0]["type"] != "load_wait" || events[1]["type"] != "load_admitted" {
		t.Fatalf("load events = %v", events)
	}
	wait, admitted := events[0], events[1]
	if wait["kind"] != "gate" || wait["name"] != "suite" || wait["taskId"] != "T1" ||
		wait["reason"] != "free memory 900 MB is below 4000 MB" {
		t.Fatalf("load_wait = %v", wait)
	}
	if admitted["admitted"] != true || admitted["underLoad"] != nil {
		t.Fatalf("load_admitted = %v", admitted)
	}
	if waits, err := journal.LoadWaits(path, "testrun"); err != nil || len(waits) != 0 {
		t.Fatalf("open waits = %v, %v", waits, err)
	}
	if line, ok := journal.Describe(wait); !ok || !strings.Contains(line, "suite") {
		t.Fatalf("described as %q", line)
	}
}

// ADR 0333: on a machine whose memory never recovers, the heavy gate starts
// after policy.gate_load_wait_max_ms, and the journal, the attempt's gate
// record and the gate's artifacts say it started under load.
func TestRunAtParallelOneHeavyGateStartsUnderLoadAfterTheBound(t *testing.T) {
	t.Parallel()
	repo := newRunnerRepo(t)
	h := harness(t, repo, map[string]any{"policy": policy("gate_load_wait_max_ms", 150), "gates": []any{gate("suite", "echo ok")}},
		[]any{task("T1", "one")}, newStub(writes(t, repo, "one.txt", "one")))
	artifacts, err := state.NewArtifactStore(repo, "testrun", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	r := withProbe(t, h, &fakeProbe{load: lowMemory}, artifacts)
	started := time.Now()
	if _, err := r.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if time.Since(started) < 150*time.Millisecond {
		t.Fatal("the gate did not wait for the bound")
	}
	rec := h.store.Task("T1")
	if rec == nil || rec.Status != state.TaskDone || len(rec.Attempts) != 1 || len(rec.Attempts[0].Gates) != 1 {
		t.Fatalf("T1 = %+v", rec)
	}
	const reason = "free memory 900 MB is below 4000 MB"
	if g := rec.Attempts[0].Gates[0]; g.StartedUnderLoad == nil || *g.StartedUnderLoad != reason {
		t.Fatalf("gate record = %+v", g)
	}

	events := journalEvents(t, repo, "load_")
	if len(events) != 2 || events[1]["type"] != "load_admitted" {
		t.Fatalf("load events = %v", events)
	}
	admitted := events[1]
	if admitted["admitted"] != true || admitted["underLoad"] != true || admitted["reason"] != reason {
		t.Fatalf("load_admitted = %v", admitted)
	}
	if line, ok := journal.Describe(admitted); !ok || !strings.Contains(line, "under load") {
		t.Fatalf("described as %q", line)
	}
	var end map[string]any
	for _, ev := range journalEvents(t, repo, "command_finished") {
		if ev["name"] == "suite" {
			end = ev
		}
	}
	if end == nil || end["startedUnderLoad"] != reason {
		t.Fatalf("command_finished = %v", end)
	}
	note, err := artifacts.Path("T1", 1, "gates", "suite.load.txt")
	if err != nil {
		t.Fatal(err)
	}
	if text := readText(t, note); !strings.Contains(text, "started under load") || !strings.Contains(text, reason) {
		t.Fatalf("load artifact = %q", text)
	}
}

// ADR 0333: a light gate (heavy: false) never waits on the machine, and a
// run inside another Kalfa gate does not either.
func TestRunAtParallelOneGatesThatNeverWait(t *testing.T) {
	t.Parallel()
	light := gate("lint", "echo ok")
	light["heavy"] = false
	for _, tc := range []struct {
		name   string
		gate   map[string]any
		inside bool
	}{
		{"light gate", light, false},
		{"inside a gate", gate("suite", "echo ok"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := newRunnerRepo(t)
			// A bound long enough that a wait would time the test out.
			h := harness(t, repo, map[string]any{"policy": policy("gate_load_wait_max_ms", 3_600_000), "gates": []any{tc.gate}},
				[]any{task("T1", "one")}, newStub(writes(t, repo, "one.txt", "one")))
			opts := withProbe(t, h, &fakeProbe{load: lowMemory}, nil).opts
			opts.InsideGate = tc.inside
			if _, err := New(opts).Run(context.Background()); err != nil {
				t.Fatal(err)
			}
			if rec := h.store.Task("T1"); rec == nil || rec.Status != state.TaskDone {
				t.Fatalf("T1 = %+v", rec)
			}
			if events := journalEvents(t, repo, "load_"); len(events) != 0 {
				t.Fatalf("load events = %v", events)
			}
		})
	}
}
