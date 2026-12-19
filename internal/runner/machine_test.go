package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/process"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

// fakeProbe reports whatever load it is set to.
type fakeProbe struct {
	mu   sync.Mutex
	load process.Load
	n    atomic.Int64
}

func (f *fakeProbe) Sample(context.Context) process.Load {
	f.n.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.load
}

func (f *fakeProbe) set(l process.Load) {
	f.mu.Lock()
	f.load = l
	f.mu.Unlock()
}

var (
	roomy     = process.Load{MemKnown: true, TotalMB: 16000, FreeMB: 12000, CPUKnown: true, CPUBusy: 0.3}
	lowMemory = process.Load{MemKnown: true, TotalMB: 16000, FreeMB: 900, CPUKnown: true, CPUBusy: 0.3}
	saturated = process.Load{MemKnown: true, TotalMB: 16000, FreeMB: 12000, CPUKnown: true, CPUBusy: 0.97}
)

// promptRecorder is a builder that keeps every prompt it is given.
type promptRecorder struct {
	t       *testing.T
	repo    string
	mu      sync.Mutex
	prompts []string
}

func (p *promptRecorder) Provider() string { return "claude" }
func (p *promptRecorder) Label() string    { return "rec" }
func (p *promptRecorder) Invoke(_ context.Context, prompt string, _ agents.InvokeOptions) (types.AgentRun, error) {
	p.mu.Lock()
	p.prompts = append(p.prompts, prompt)
	n := len(p.prompts)
	p.mu.Unlock()
	// A worker that changes nothing fails before the gates run.
	writeFile(p.t, filepath.Join(p.repo, "work.txt"), strings.Repeat("x", n)+"\n")
	return okRun(), nil
}

// withProbe rebuilds h's runner with probe and the given artifacts.
func withProbe(t *testing.T, h harnessResult, probe process.Probe, artifacts *state.ArtifactStore) *Runner {
	t.Helper()
	opts := h.runner.opts
	opts.MachineProbe = probe
	opts.Artifacts = artifacts
	opts.MachineSampleInterval = 20 * time.Millisecond
	opts.LoadRecheckInterval = 10 * time.Millisecond
	opts.LoadWatchInterval = 10 * time.Millisecond
	return New(opts)
}

func eventuallyMachine(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// HANDOFF H3c (ADR 0314): with free memory below the floor, the first lane
// starts and the second waits, journalled with the numbers so `kalfa
// status` can show it, until memory recovers. The lanes are driven here as
// goroutines; TestParallelSecondLaneWaitsForMemory does it through Run.
func TestRunnerLaneAdmission(t *testing.T) {
	t.Parallel()
	repo := newRunnerRepo(t)
	h := harness(t, repo, map[string]any{"policy": policy("parallel", 2)}, []any{task("T1", "one"), task("T2", "two")}, newStub(ok))
	probe := &fakeProbe{load: lowMemory}
	r := withProbe(t, h, probe, nil)
	r.ctx = context.Background()
	r.parallel = 2

	releaseFirst, ok, err := r.admitLane("T1")
	if err != nil || !ok {
		t.Fatalf("first lane: %v, %v", ok, err)
	}
	defer releaseFirst()
	if probe.n.Load() != 0 {
		t.Fatal("the first lane read the machine: it must never be held")
	}

	type result struct {
		release func()
		ok      bool
		err     error
	}
	second := make(chan result, 1)
	go func() {
		release, ok, err := r.admitLane("T2")
		second <- result{release, ok, err}
	}()

	path := filepath.Join(repo, ".kalfa", "journal.jsonl")
	var waits []journal.LoadWait
	eventuallyMachine(t, "the second lane's wait in the journal", func() bool {
		waits, _ = journal.LoadWaits(path, "testrun")
		return len(waits) == 1
	})
	if w := waits[0]; w.TaskID != "T2" || w.Kind != "lane" || w.Reason != "free memory 900 MB is below 4000 MB" {
		t.Fatalf("wait = %+v", w)
	}
	select {
	case <-second:
		t.Fatal("the second lane started on low memory")
	case <-time.After(100 * time.Millisecond):
	}

	probe.set(roomy)
	var got result
	select {
	case got = <-second:
	case <-time.After(15 * time.Second):
		t.Fatal("the second lane was not admitted when memory recovered")
	}
	if !got.ok || got.err != nil {
		t.Fatalf("second lane: %v, %v", got.ok, got.err)
	}
	got.release()
	if waits, _ := journal.LoadWaits(path, "testrun"); len(waits) != 0 {
		t.Fatalf("open waits after admission: %+v", waits)
	}
	var wait map[string]any
	for _, line := range strings.Split(strings.TrimSpace(readText(t, path)), "\n") {
		var ev map[string]any
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatal(err)
		}
		if ev["type"] == "load_wait" {
			wait = ev
		}
	}
	if wait["freeMb"] != 900.0 || wait["totalMb"] != 16000.0 || wait["minFreeMb"] != 4000.0 || wait["maxCpuBusy"] != 0.9 {
		t.Fatalf("load_wait = %v", wait)
	}
}

// A heavy gate in a lane waits on a saturated CPU while another lane is
// working, through the gate lane the attempt uses.
func TestRunnerGateAdmission(t *testing.T) {
	t.Parallel()
	repo := newRunnerRepo(t)
	h := harness(t, repo, map[string]any{"policy": policy("parallel", 2)}, []any{task("T1", "one")}, newStub(ok))
	probe := &fakeProbe{load: roomy}
	r := withProbe(t, h, probe, nil)
	r.ctx = context.Background()
	r.parallel = 2
	releaseA, _, _ := r.admitLane("T1")
	releaseB, _, _ := r.admitLane("T2")
	defer releaseB()
	probe.set(saturated)

	var observerErr error
	lane := r.gateLane("T1", 1, &observerErr)
	done := make(chan types.GateResult, 1)
	go func() {
		done <- gatesRun(r, lane, config.Gate{Name: "test", Run: "echo hi", Required: true, TimeoutMs: 30_000, MaxOutputChars: 6000})
	}()
	path := filepath.Join(repo, ".kalfa", "journal.jsonl")
	eventuallyMachine(t, "the gate's wait", func() bool {
		waits, _ := journal.LoadWaits(path, "testrun")
		return len(waits) == 1 && waits[0].Kind == "gate" && waits[0].Gate == "test"
	})
	probe.set(roomy)
	res := <-done
	if !res.Ok || observerErr != nil {
		t.Fatalf("gate: %+v, %v", res, observerErr)
	}
	releaseA()
}

// machine.json, with a peak and the samples, is written for a run.
func TestRunnerWritesMachineJSON(t *testing.T) {
	t.Parallel()
	repo := newRunnerRepo(t)
	// The resume below reads low memory: its gate waits only briefly at
	// parallel 1 (ADR 0333).
	h := harness(t, repo, map[string]any{"policy": policy("gate_load_wait_max_ms", 50)}, []any{task("T1", "one")},
		newStub(writes(t, repo, "a.txt", "x\n")))
	artifacts, err := state.NewArtifactStore(repo, "testrun", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	probe := &fakeProbe{load: roomy}
	r := withProbe(t, h, probe, artifacts)
	if _, err := r.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(repo, ".kalfa", "runs", "testrun", "artifacts", "machine.json"))
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		RunID      string `json:"runId"`
		IntervalMs int    `json:"intervalMs"`
		Peak       *struct {
			UsedMb int    `json:"usedMb"`
			At     string `json:"at"`
		} `json:"peak"`
		Samples []struct {
			At      string   `json:"at"`
			UsedMb  int      `json:"usedMb"`
			FreeMb  int      `json:"freeMb"`
			TotalMb int      `json:"totalMb"`
			CPUBusy *float64 `json:"cpuBusy"`
		} `json:"samples"`
	}
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	if report.RunID != "testrun" || report.IntervalMs != 20 || len(report.Samples) < 2 {
		t.Fatalf("report = %s", data)
	}
	if report.Peak == nil || report.Peak.UsedMb != 4000 || report.Peak.At == "" {
		t.Fatalf("peak = %s", data)
	}
	s := report.Samples[0]
	if s.UsedMb != 4000 || s.FreeMb != 12000 || s.TotalMb != 16000 || s.CPUBusy == nil || *s.CPUBusy != 0.3 || s.At == "" {
		t.Fatalf("sample = %s", data)
	}
	if _, err := os.Stat(filepath.Join(repo, ".kalfa", "runs", "testrun", "artifacts", "machine.json.tmp")); !os.IsNotExist(err) {
		t.Fatalf("temporary file left behind: %v", err)
	}

	// A resume of the run keeps the samples from before, and its own peak
	// replaces the old one only when it is higher.
	before := len(report.Samples)
	probe.set(process.Load{MemKnown: true, TotalMB: 16000, FreeMB: 1000})
	if _, err := withProbe(t, h, probe, artifacts).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(filepath.Join(repo, ".kalfa", "runs", "testrun", "artifacts", "machine.json"))
	if err != nil {
		t.Fatal(err)
	}
	report.Samples, report.Peak = nil, nil
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Samples) < before+2 || report.Samples[0].UsedMb != 4000 || report.Peak.UsedMb != 15000 {
		t.Fatalf("after a resume: %s", data)
	}
	if last := report.Samples[len(report.Samples)-1]; last.CPUBusy != nil {
		t.Fatalf("an unknown CPU was written: %s", data)
	}
}

// A gate that fails while the CPU is saturated says so in the retry
// prompt; on a quiet machine the prompt has no such note.
func TestRunnerRetryPromptNotesLoad(t *testing.T) {
	t.Parallel()
	const note = "This gate failed while the machine was under load: the CPU was 97% busy while it ran, " +
		"above policy.max_cpu_busy (90%). The failure may be timing-related"
	for _, tc := range []struct {
		name string
		load process.Load
		want bool
	}{
		{"saturated", saturated, true},
		{"quiet", roomy, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := newRunnerRepo(t)
			rec := &promptRecorder{t: t, repo: repo}
			// A saturated machine holds the gate at parallel 1 only briefly
			// (ADR 0333); it then fails under load and gets the note.
			h := harness(t, repo, map[string]any{"gates": []any{gate("flaky", "exit 1")},
				"policy": policy("max_attempts", 2, "gate_load_wait_max_ms", 50)},
				[]any{task("T1", "one")}, rec)
			r := withProbe(t, h, &fakeProbe{load: tc.load}, nil)
			if _, err := r.Run(context.Background()); err != nil {
				t.Fatal(err)
			}
			if len(rec.prompts) != 2 {
				t.Fatalf("%d prompts", len(rec.prompts))
			}
			retry := rec.prompts[1]
			if !strings.Contains(retry, "### Failed gate: flaky") {
				t.Fatalf("retry prompt:\n%s", retry)
			}
			if got := strings.Contains(retry, note); got != tc.want {
				t.Fatalf("load note present = %v, want %v:\n%s", got, tc.want, retry)
			}
			if tc.want && !strings.Contains(retry, "```\n\n"+note) {
				t.Fatalf("the note is not after the gate's output:\n%s", retry)
			}
		})
	}
}
