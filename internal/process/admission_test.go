package process

import (
	"context"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeProbe reports whatever load it is set to.
type fakeProbe struct {
	mu   sync.Mutex
	load Load
	n    atomic.Int64
}

func (f *fakeProbe) Sample(context.Context) Load {
	f.n.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.load
}

func (f *fakeProbe) set(l Load) {
	f.mu.Lock()
	f.load = l
	f.mu.Unlock()
}

var (
	plenty = Load{MemKnown: true, TotalMB: 16000, FreeMB: 12000, CPUKnown: true, CPUBusy: 0.2}
	low    = Load{MemKnown: true, TotalMB: 16000, FreeMB: 1000, CPUKnown: true, CPUBusy: 0.2}
	hot    = Load{MemKnown: true, TotalMB: 16000, FreeMB: 12000, CPUKnown: true, CPUBusy: 0.99}
)

func TestLimitsCheck(t *testing.T) {
	t.Parallel()
	floor := 2000
	cases := []struct {
		name   string
		limits Limits
		load   Load
		reason string
		floor  uint64
	}{
		{"default floor is a quarter of total", Limits{MaxCPUBusy: 0.9}, low, "free memory 1000 MB is below 4000 MB", 4000},
		{"plenty", Limits{MaxCPUBusy: 0.9}, plenty, "", 4000},
		{"explicit floor", Limits{MinFreeMB: &floor, MaxCPUBusy: 0.9}, low, "free memory 1000 MB is below 2000 MB", 2000},
		{"saturated", Limits{MaxCPUBusy: 0.9}, hot, "CPU 99% busy is above 90%", 4000},
		{"both", Limits{MaxCPUBusy: 0.9}, Load{MemKnown: true, TotalMB: 8000, FreeMB: 10, CPUKnown: true, CPUBusy: 1},
			"free memory 10 MB is below 2000 MB; CPU 100% busy is above 90%", 2000},
		{"unknown holds nothing back", Limits{MaxCPUBusy: 0.9}, Load{}, "", 0},
	}
	for _, tc := range cases {
		c := tc.limits.Check(tc.load)
		if c.Reason != tc.reason || c.FloorMB != tc.floor {
			t.Errorf("%s: reason %q floor %d; want %q %d", tc.name, c.Reason, c.FloorMB, tc.reason, tc.floor)
		}
	}
}

// eventually waits for cond without a fixed sleep.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		runtime.Gosched()
		time.Sleep(5 * time.Millisecond)
	}
}

// HANDOFF H3c: the first lane is never held; a second waits on low memory
// and is admitted when memory recovers.
func TestAdmissionLanes(t *testing.T) {
	t.Parallel()
	probe := &fakeProbe{load: low}
	a := NewAdmission(probe, Limits{MaxCPUBusy: 0.9}, 10*time.Millisecond)

	var waits []Check
	first, ok := a.Lane(context.Background(), Waiter{OnWait: func(c Check) { waits = append(waits, c) }})
	if !ok || len(waits) != 0 || probe.n.Load() != 0 {
		t.Fatalf("first lane: ok %v, waits %v, samples %d", ok, waits, probe.n.Load())
	}

	var (
		mu       sync.Mutex
		waited   []Check
		admitted atomic.Bool
		doneOK   atomic.Bool
	)
	go func() {
		release, ok := a.Lane(context.Background(), Waiter{
			OnWait: func(c Check) { mu.Lock(); waited = append(waited, c); mu.Unlock() },
			OnDone: func(_ Check, _ time.Duration, ok bool) { doneOK.Store(ok) },
		})
		admitted.Store(ok)
		defer release()
	}()
	eventually(t, "the second lane to wait", func() bool { mu.Lock(); defer mu.Unlock(); return len(waited) == 1 })
	// Several re-checks while memory stays low: still held, and announced once.
	n := probe.n.Load()
	eventually(t, "re-checks", func() bool { return probe.n.Load() > n+2 })
	if admitted.Load() {
		t.Fatal("the second lane started on low memory")
	}
	mu.Lock()
	if len(waited) != 1 || !strings.Contains(waited[0].Reason, "free memory 1000 MB") {
		t.Fatalf("waits = %+v", waited)
	}
	mu.Unlock()
	probe.set(plenty)
	eventually(t, "the second lane to be admitted", admitted.Load)
	if !doneOK.Load() {
		t.Fatal("OnDone did not report the admission")
	}
	first()
	first() // twice is harmless
}

// A lane that starts when every earlier lane has finished is a first lane
// again, so a run cannot hang on a machine that stays loaded.
func TestAdmissionLaneAfterAllReleased(t *testing.T) {
	t.Parallel()
	probe := &fakeProbe{load: low}
	a := NewAdmission(probe, Limits{MaxCPUBusy: 0.9}, time.Hour)
	first, _ := a.Lane(context.Background(), Waiter{})
	result := make(chan bool, 1)
	go func() {
		_, ok := a.Lane(context.Background(), Waiter{})
		result <- ok
	}()
	eventually(t, "the second lane to sample", func() bool { return probe.n.Load() > 0 })
	first()
	select {
	case ok := <-result:
		if !ok {
			t.Fatal("not admitted")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the lane was not admitted when the first one ended")
	}
}

func TestAdmissionCancelled(t *testing.T) {
	t.Parallel()
	a := NewAdmission(&fakeProbe{load: hot}, Limits{MaxCPUBusy: 0.9}, time.Hour)
	release, _ := a.Lane(context.Background(), Waiter{})
	defer release()
	ctx, cancel := context.WithCancel(context.Background())
	var got atomic.Int32
	result := make(chan bool, 1)
	go func() {
		_, ok := a.Lane(ctx, Waiter{OnWait: func(Check) { got.Add(1) }, OnDone: func(_ Check, _ time.Duration, ok bool) {
			if !ok {
				got.Add(10)
			}
		}})
		result <- ok
	}()
	eventually(t, "the wait", func() bool { return got.Load() == 1 })
	cancel()
	if <-result {
		t.Fatal("a cancelled wait was admitted")
	}
	if got.Load() != 11 {
		t.Fatalf("callbacks = %d", got.Load())
	}
}

// A heavy gate waits on a loaded machine while another lane is working, and
// goes ahead once every lane is waiting, so the gates cannot deadlock.
func TestAdmissionGates(t *testing.T) {
	t.Parallel()
	probe := &fakeProbe{load: hot}
	a := NewAdmission(probe, Limits{MaxCPUBusy: 0.9}, time.Hour)
	// With no solo wait set, a gate with no lane host is not held.
	if ok, under := a.Gate(context.Background(), Waiter{}); !ok || under != "" {
		t.Fatal("a gate with no lane host was held")
	}
	if probe.n.Load() != 0 {
		t.Fatal("a gate with no lane host read the machine")
	}
	releaseA, _ := a.Lane(context.Background(), Waiter{})
	// A second lane on a cool machine, which then heats up.
	probe.set(plenty)
	releaseB, ok := a.Lane(context.Background(), Waiter{})
	if !ok {
		t.Fatal("lane B")
	}
	probe.set(hot)

	gateA := make(chan bool, 1)
	var waitedA atomic.Bool
	go func() {
		ok, _ := a.Gate(context.Background(), Waiter{OnWait: func(Check) { waitedA.Store(true) }})
		gateA <- ok
	}()
	eventually(t, "lane A's gate to wait", waitedA.Load)
	select {
	case <-gateA:
		t.Fatal("lane A's gate started while lane B works on a saturated CPU")
	case <-time.After(50 * time.Millisecond):
	}
	// Lane B now waits for its own gate: nothing is working, so one goes.
	gateB := make(chan bool, 1)
	go func() { ok, _ := a.Gate(context.Background(), Waiter{}); gateB <- ok }()
	var other chan bool
	select {
	case ok := <-gateA:
		other = gateB
		if !ok {
			t.Fatal("gate A")
		}
	case ok := <-gateB:
		other = gateA
		if !ok {
			t.Fatal("gate B")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("deadlock: both lanes wait for a gate")
	}
	// Exactly one escapes: the admitted gate's lane works again, so the
	// other stays held on the saturated CPU.
	select {
	case <-other:
		t.Fatal("both gates started on a saturated CPU")
	case <-time.After(100 * time.Millisecond):
	}
	releaseA()
	releaseB()
}

// ADR 0333: with no lane running, a heavy gate waits while memory is low
// and starts when it recovers, announced once.
func TestAdmissionSoloGateWaitsForMemory(t *testing.T) {
	t.Parallel()
	probe := &fakeProbe{load: low}
	a := NewAdmission(probe, Limits{MaxCPUBusy: 0.9}, 10*time.Millisecond)
	a.SetSoloGateWait(time.Hour)
	var (
		waits  atomic.Int64
		doneOK atomic.Bool
		under  atomic.Bool
	)
	type result struct {
		ok    bool
		under string
	}
	got := make(chan result, 1)
	go func() {
		ok, u := a.Gate(context.Background(), Waiter{
			OnWait: func(Check) { waits.Add(1) },
			OnDone: func(c Check, _ time.Duration, ok bool) { doneOK.Store(ok); under.Store(c.UnderLoad) },
		})
		got <- result{ok, u}
	}()
	eventually(t, "the gate to wait", func() bool { return waits.Load() == 1 })
	n := probe.n.Load()
	eventually(t, "re-checks", func() bool { return probe.n.Load() > n+2 })
	select {
	case <-got:
		t.Fatal("the gate started on low memory")
	default:
	}
	probe.set(plenty)
	r := <-got
	if !r.ok || r.under != "" || !doneOK.Load() || under.Load() || waits.Load() != 1 {
		t.Fatalf("result %+v, done %v, under %v, waits %d", r, doneOK.Load(), under.Load(), waits.Load())
	}
}

// ADR 0333: a machine that never recovers holds a solo gate only for the
// bound; it then starts under load and says why.
func TestAdmissionSoloGateBounded(t *testing.T) {
	t.Parallel()
	probe := &fakeProbe{load: low}
	a := NewAdmission(probe, Limits{MaxCPUBusy: 0.9}, time.Hour)
	a.SetSoloGateWait(60 * time.Millisecond)
	var last Check
	started := time.Now()
	ok, under := a.Gate(context.Background(), Waiter{OnDone: func(c Check, _ time.Duration, _ bool) { last = c }})
	if !ok || under != "free memory 1000 MB is below 4000 MB" || !last.UnderLoad {
		t.Fatalf("ok %v, under %q, last %+v", ok, under, last)
	}
	if waited := time.Since(started); waited < 60*time.Millisecond || waited > 10*time.Second {
		t.Fatalf("waited %v", waited)
	}
}

// ADR 0333: once a solo wait ran out, the load is the machine's baseline:
// the next solo gate starts under load at once instead of waiting the bound
// again, and a reading under every limit ends that.
func TestAdmissionSoloGateSpentWaitIsNotRepeated(t *testing.T) {
	t.Parallel()
	probe := &fakeProbe{load: low}
	a := NewAdmission(probe, Limits{MaxCPUBusy: 0.9}, 5*time.Millisecond)
	a.SetSoloGateWait(80 * time.Millisecond)
	if ok, under := a.Gate(context.Background(), Waiter{}); !ok || under == "" {
		t.Fatalf("first gate: ok %v, under %q", ok, under)
	}
	started := time.Now()
	var last Check
	ok, under := a.Gate(context.Background(), Waiter{OnDone: func(c Check, _ time.Duration, _ bool) { last = c }})
	if !ok || under == "" || !last.UnderLoad {
		t.Fatalf("second gate: ok %v, under %q, last %+v", ok, under, last)
	}
	if waited := time.Since(started); waited >= 80*time.Millisecond {
		t.Fatalf("second gate waited %v, the whole bound again", waited)
	}
	probe.set(plenty)
	if ok, under := a.Gate(context.Background(), Waiter{}); !ok || under != "" {
		t.Fatalf("gate on a recovered machine: ok %v, under %q", ok, under)
	}
	probe.set(low)
	started = time.Now()
	if ok, under := a.Gate(context.Background(), Waiter{}); !ok || under == "" {
		t.Fatalf("gate after recovery: ok %v, under %q", ok, under)
	}
	if waited := time.Since(started); waited < 80*time.Millisecond {
		t.Fatalf("after a recovery the wait should apply again, waited %v", waited)
	}
}

// A cancelled solo wait admits nothing.
func TestAdmissionSoloGateCancelled(t *testing.T) {
	t.Parallel()
	a := NewAdmission(&fakeProbe{load: hot}, Limits{MaxCPUBusy: 0.9}, 10*time.Millisecond)
	a.SetSoloGateWait(time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	var admitted atomic.Bool
	admitted.Store(true)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ok, _ := a.Gate(ctx, Waiter{OnDone: func(_ Check, _ time.Duration, ok bool) { admitted.Store(ok) }})
		if ok {
			t.Error("admitted after cancel")
		}
	}()
	time.Sleep(30 * time.Millisecond)
	cancel()
	<-done
	if admitted.Load() {
		t.Fatal("OnDone reported an admission")
	}
}
