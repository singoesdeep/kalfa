package gates

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/types"
)

// intervalHelper is the "interval" helper: a stub gate that records when it
// started and ended, as <dir>/<label>.start and <dir>/<label>.end holding
// Unix nanoseconds. With a peer label it stays running until the peer has
// started too (at most ten seconds, then exits 3); without one ("-") it runs
// for 300ms.
func intervalHelper(args []string) int {
	if len(args) != 3 {
		return 2
	}
	dir, label, peer := args[0], args[1], args[2]
	stamp := func(suffix string) error {
		return os.WriteFile(filepath.Join(dir, label+suffix), []byte(strconv.FormatInt(time.Now().UnixNano(), 10)), 0o644)
	}
	if err := stamp(".start"); err != nil {
		return 2
	}
	code := 0
	if peer == "-" {
		time.Sleep(300 * time.Millisecond)
	} else {
		code = 3
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if _, err := os.Stat(filepath.Join(dir, peer+".start")); err == nil {
				code = 0
				break
			}
		}
		// Both running at once now: stay a little so the overlap is real.
		time.Sleep(100 * time.Millisecond)
	}
	if err := stamp(".end"); err != nil {
		return 2
	}
	return code
}

// intervalGate is a gate running the "interval" helper as label.
func intervalGate(dir, label, peer string, over func(g *config.Gate)) config.Gate {
	return gate(func(g *config.Gate) {
		g.Name = label
		g.Run = bin() + ` "` + dir + `" ` + label + " " + peer
		if over != nil {
			over(g)
		}
	})
}

// readStamp is a time the "interval" helper wrote.
func readStamp(t *testing.T, dir, name string) time.Time {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return time.Unix(0, n)
}

// slotWatch counts a lane's slot callbacks.
type slotWatch struct {
	waits    atomic.Int32
	acquired atomic.Int32
	mu       sync.Mutex
	waited   []time.Duration
}

func (w *slotWatch) lane(parallel int, slots *Slots) Lane {
	return Lane{
		Parallel:   parallel,
		Slots:      slots,
		OnSlotWait: func(config.Gate, int, int) { w.waits.Add(1) },
		OnSlotAcquired: func(_ config.Gate, waited time.Duration, ok bool) {
			if ok {
				w.acquired.Add(1)
			}
			w.mu.Lock()
			w.waited = append(w.waited, waited)
			w.mu.Unlock()
		},
	}
}

// runLanes runs one gate per lane, every lane at once, sharing slots.
func runLanes(t *testing.T, lane Lane, gates ...config.Gate) []types.GateResult {
	t.Helper()
	results := make([]types.GateResult, len(gates))
	var wg sync.WaitGroup
	for i, g := range gates {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = RunGatesIn(context.Background(), []config.Gate{g}, cwd(t), nil, lane)[0]
		}()
	}
	wg.Wait()
	return results
}

// HANDOFF H3c: with parallel lanes, heavy gates take one of
// policy.gate_slots, and the others wait (ADR 0312).
func TestGateSlots(t *testing.T) {
	t.Run("with one slot two lanes never overlap their heavy gates", func(t *testing.T) {
		t.Setenv(helperEnv, "interval")
		dir := tempDir(t, "kalfa-slots-")
		var watch slotWatch
		results := runLanes(t, watch.lane(2, NewSlots(1)), intervalGate(dir, "A", "-", nil), intervalGate(dir, "B", "-", nil))
		for _, r := range results {
			if !r.Ok {
				t.Fatalf("gate %s failed: %s", r.Name, r.Output)
			}
		}
		aStart, aEnd := readStamp(t, dir, "A.start"), readStamp(t, dir, "A.end")
		bStart, bEnd := readStamp(t, dir, "B.start"), readStamp(t, dir, "B.end")
		if aStart.Before(bEnd) && bStart.Before(aEnd) {
			t.Fatalf("heavy gates overlapped: A %v-%v, B %v-%v", aStart, aEnd, bStart, bEnd)
		}
		if watch.waits.Load() != 1 || watch.acquired.Load() != 1 {
			t.Fatalf("waits = %d, acquired = %d, want one lane to have waited", watch.waits.Load(), watch.acquired.Load())
		}
	})

	t.Run("with two slots they overlap", func(t *testing.T) {
		t.Setenv(helperEnv, "interval")
		dir := tempDir(t, "kalfa-slots-")
		var watch slotWatch
		// Each gate stays running until it sees the other start: with one
		// slot they would deadlock until the ten-second bound and fail.
		results := runLanes(t, watch.lane(2, NewSlots(2)), intervalGate(dir, "A", "B", nil), intervalGate(dir, "B", "A", nil))
		for _, r := range results {
			if !r.Ok {
				t.Fatalf("gate %s failed: %s", r.Name, r.Output)
			}
		}
		aStart, aEnd := readStamp(t, dir, "A.start"), readStamp(t, dir, "A.end")
		bStart, bEnd := readStamp(t, dir, "B.start"), readStamp(t, dir, "B.end")
		if !(aStart.Before(bEnd) && bStart.Before(aEnd)) {
			t.Fatalf("gates did not overlap: A %v-%v, B %v-%v", aStart, aEnd, bStart, bEnd)
		}
		if watch.waits.Load() != 0 {
			t.Fatalf("a lane waited with a slot free: %d", watch.waits.Load())
		}
	})

	t.Run("a gate marked heavy: false takes no slot", func(t *testing.T) {
		t.Setenv(helperEnv, "interval")
		dir := tempDir(t, "kalfa-slots-")
		slots := NewSlots(1)
		if !slots.TryAcquire() {
			t.Fatal("no free slot")
		}
		defer slots.Release()
		var watch slotWatch
		light := false
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		r := RunGateIn(ctx, intervalGate(dir, "L", "-", func(g *config.Gate) { g.Heavy = &light }), cwd(t), nil, watch.lane(2, slots))
		if !r.Ok || watch.waits.Load() != 0 {
			t.Fatalf("light gate: ok %v, waits %d, output %q", r.Ok, watch.waits.Load(), r.Output)
		}
		if slots.InUse() != 1 {
			t.Fatalf("slots in use = %d, want only the one held by the test", slots.InUse())
		}
	})

	t.Run("one lane takes no slot", func(t *testing.T) {
		t.Setenv(helperEnv, "interval")
		dir := tempDir(t, "kalfa-slots-")
		slots := NewSlots(1)
		if !slots.TryAcquire() {
			t.Fatal("no free slot")
		}
		defer slots.Release()
		var watch slotWatch
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		r := RunGateIn(ctx, intervalGate(dir, "S", "-", nil), cwd(t), nil, watch.lane(1, slots))
		if !r.Ok || watch.waits.Load() != 0 {
			t.Fatalf("parallel 1: ok %v, waits %d, output %q", r.Ok, watch.waits.Load(), r.Output)
		}
	})

	t.Run("the wait does not count against the gate's timeout", func(t *testing.T) {
		t.Setenv(helperEnv, "interval")
		dir := tempDir(t, "kalfa-slots-")
		slots := NewSlots(1)
		if !slots.TryAcquire() {
			t.Fatal("no free slot")
		}
		const hold = 4 * time.Second
		time.AfterFunc(hold, slots.Release)
		var watch slotWatch
		started := 0
		obs := &GateObserver{OnStart: func(config.Gate) { started++ }}
		// The helper runs 300ms; the timeout is half the wait.
		g := intervalGate(dir, "T", "-", func(g *config.Gate) { g.TimeoutMs = 2000 })
		r := RunGateIn(context.Background(), g, cwd(t), obs, watch.lane(2, slots))
		if !r.Ok {
			t.Fatalf("gate failed after waiting for its slot: %s", r.Output)
		}
		if strings.Contains(r.Output, "timed out") {
			t.Fatalf("the wait was counted: %q", r.Output)
		}
		if watch.waits.Load() != 1 || len(watch.waited) != 1 || watch.waited[0] <= 2000*time.Millisecond {
			t.Fatalf("waits = %d, waited = %v", watch.waits.Load(), watch.waited)
		}
		if r.DurationMs >= float64(hold.Milliseconds()) {
			t.Fatalf("duration %vms includes the wait", r.DurationMs)
		}
		if started != 1 || slots.InUse() != 0 {
			t.Fatalf("OnStart calls = %d, slots in use after = %d", started, slots.InUse())
		}
	})

	t.Run("an abort while waiting ends the gate unstarted", func(t *testing.T) {
		t.Setenv(helperEnv, "interval")
		dir := tempDir(t, "kalfa-slots-")
		slots := NewSlots(1)
		if !slots.TryAcquire() {
			t.Fatal("no free slot")
		}
		defer slots.Release()
		var watch slotWatch
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		started := 0
		obs := &GateObserver{OnStart: func(config.Gate) { started++ }}
		r := RunGateIn(ctx, intervalGate(dir, "X", "-", nil), cwd(t), obs, watch.lane(2, slots))
		if r.Ok || r.ExitCode != -1 || !strings.Contains(r.Output, "aborted while it waited for a gate slot") {
			t.Fatalf("result = %+v", r)
		}
		if started != 0 || watch.acquired.Load() != 0 || len(watch.waited) != 1 {
			t.Fatalf("started %d, acquired %d, waited %v", started, watch.acquired.Load(), watch.waited)
		}
		if _, err := os.Stat(filepath.Join(dir, "X.start")); err == nil {
			t.Fatal("the gate ran")
		}
	})
}

// HANDOFF H3c: gates in a run with parallel lanes get KALFA_LANES and a
// CPU share, and keep what Kalfa's own environment already sets.
func TestGateLaneEnvironment(t *testing.T) {
	t.Setenv(helperEnv, "laneenv")
	t.Setenv("GOMAXPROCS", "7")
	for _, name := range []string{"GOFLAGS", "VITEST_MAX_WORKERS", "KALFA_LANES"} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	share := runtime.NumCPU() / 2
	if share < 1 {
		share = 1
	}
	g := gate(func(g *config.Gate) { g.Run = bin() })

	r := RunGateIn(context.Background(), g, cwd(t), nil, Lane{Parallel: 2, Slots: NewSlots(1)})
	want := fmt.Sprintf("KALFA_LANES=2 GOMAXPROCS=7 GOFLAGS=-p=%d VITEST_MAX_WORKERS=%d", share, share)
	if r.Output != want {
		t.Errorf("parallel 2: output = %q, want %q", r.Output, want)
	}

	r = RunGateIn(context.Background(), g, cwd(t), nil, Lane{Parallel: 1, Slots: NewSlots(1)})
	if want := "KALFA_LANES= GOMAXPROCS=7 GOFLAGS= VITEST_MAX_WORKERS="; r.Output != want {
		t.Errorf("parallel 1: output = %q, want %q", r.Output, want)
	}
}

// ADRs 0314, 0333: a heavy gate asks Admit before it takes a slot, at
// parallel 1 too; a light gate never asks, and a refused admission ends the
// gate as aborted without starting it. A gate admitted under load says so
// in its result.
func TestGateLaneAdmit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var asked []string
	admit := true
	slots := NewSlots(1)
	under := ""
	lane := Lane{Parallel: 2, Slots: slots, Admit: func(_ context.Context, g config.Gate) (bool, string) {
		if slots.InUse() != 0 {
			t.Errorf("Admit was asked while holding a slot")
		}
		asked = append(asked, g.Name)
		return admit, under
	}}
	light := false
	heavy := config.Gate{Name: "heavy", Run: "echo hi", Required: true, TimeoutMs: 30_000, MaxOutputChars: 6000}
	lightGate := heavy
	lightGate.Name, lightGate.Heavy = "light", &light
	if r := RunGateIn(context.Background(), lightGate, dir, nil, lane); !r.Ok {
		t.Fatalf("light: %+v", r)
	}
	if r := RunGateIn(context.Background(), heavy, dir, nil, Lane{Parallel: 1, Admit: lane.Admit}); !r.Ok {
		t.Fatalf("parallel 1: %+v", r)
	}
	if r := RunGateIn(context.Background(), heavy, dir, nil, lane); !r.Ok || r.StartedUnderLoad != nil {
		t.Fatalf("heavy: %+v", r)
	}
	under = "free memory 900 MB is below 4000 MB"
	if r := RunGateIn(context.Background(), heavy, dir, nil, Lane{Parallel: 1, Admit: lane.Admit}); !r.Ok ||
		r.StartedUnderLoad == nil || *r.StartedUnderLoad != under {
		t.Fatalf("under load: %+v", r)
	}
	under = ""
	admit = false
	started := false
	r := RunGateIn(context.Background(), heavy, dir, &GateObserver{OnStart: func(config.Gate) { started = true }}, lane)
	if r.Ok || r.ExitCode != -1 || started || !strings.Contains(r.Output, "aborted while it waited for the machine's load to drop") {
		t.Fatalf("refused: %+v, started %v", r, started)
	}
	if strings.Join(asked, ",") != "heavy,heavy,heavy,heavy" || slots.InUse() != 0 {
		t.Fatalf("asked %v, slots in use %d", asked, slots.InUse())
	}
}

func TestLaneEnvIsAppendedLast(t *testing.T) {
	t.Setenv(helperEnv, "laneenv")
	t.Setenv("GOFLAGS", "")
	t.Setenv("VITEST_MAX_WORKERS", "from-outside")
	g := gate(func(g *config.Gate) { g.Run = bin() })
	lane := Lane{Parallel: 2, Env: []string{"KALFA_LANES=9", "VITEST_MAX_WORKERS=3"}}
	r := RunGateIn(context.Background(), g, cwd(t), nil, lane)
	if !strings.Contains(r.Output, "KALFA_LANES=9 ") || !strings.HasSuffix(r.Output, "VITEST_MAX_WORKERS=3") {
		t.Fatalf("output = %q", r.Output)
	}
}

func TestOnExit(t *testing.T) {
	run := func(mode string, timeoutMs int) (events []string, exit GateExit) {
		t.Setenv(helperEnv, mode)
		g := gate(func(g *config.Gate) { g.Run, g.TimeoutMs = bin(), timeoutMs })
		RunGate(context.Background(), g, tempDir(t, "kalfa-onexit-"), &GateObserver{
			OnExit: func(got config.Gate, e GateExit) {
				events = append(events, "exit "+got.Name)
				exit = e
			},
			OnFinish: func(types.GateResult) { events = append(events, "finish") },
		})
		return events, exit
	}
	want := "exit g,finish"
	measured := runtime.GOOS == "windows" || runtime.GOOS == "linux" || runtime.GOOS == "darwin"
	if events, exit := run("env", 60_000); strings.Join(events, ",") != want || exit.TimedOut || (exit.PeakMemoryBytes > 0) != measured {
		t.Errorf("finished: %v %+v", events, exit)
	}
	if events, exit := run("hang", 1_000); strings.Join(events, ",") != want || !exit.TimedOut {
		t.Errorf("timed out: %v %+v", events, exit)
	}
}
