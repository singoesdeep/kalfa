package process

import (
	"context"
	"strconv"
	"sync"
	"time"
)

// Limits are the machine-load thresholds of policy.min_free_memory_mb and
// policy.max_cpu_busy (ADR 0314).
type Limits struct {
	// MinFreeMB is the floor of free memory, in MB. Nil means 25% of the
	// machine's total, as the probe reports it.
	MinFreeMB *int
	// MaxCPUBusy is the busy fraction above which the CPU is saturated; 0 or
	// less never is.
	MaxCPUBusy float64
}

// FloorMB is the free-memory floor for a machine reading, and whether there
// is one: an unset floor needs the total to be known.
func (l Limits) FloorMB(load Load) (uint64, bool) {
	if l.MinFreeMB != nil {
		if *l.MinFreeMB < 0 {
			return 0, true
		}
		return uint64(*l.MinFreeMB), true
	}
	if !load.MemKnown {
		return 0, false
	}
	return load.TotalMB / 4, true
}

// Saturated is whether the CPU was busier than MaxCPUBusy. An unknown CPU
// is not.
func (l Limits) Saturated(load Load) bool {
	return l.MaxCPUBusy > 0 && load.CPUKnown && load.CPUBusy > l.MaxCPUBusy
}

// Check is what an admission decided from one reading.
type Check struct {
	Load Load
	// FloorMB is the free-memory floor applied; 0 with no known floor.
	FloorMB    uint64
	MaxCPUBusy float64
	// Reason says why the reading is too high, or is "" when it is not.
	Reason string
	// UnderLoad is set on the last reading of a gate wait that ended
	// because its bound ran out (ADR 0333): the gate was admitted although
	// the machine still read over a limit.
	UnderLoad bool
}

// Check reads load against the limits. Unknown figures hold nothing back.
func (l Limits) Check(load Load) Check {
	c := Check{Load: load, MaxCPUBusy: l.MaxCPUBusy}
	var reasons []string
	if floor, ok := l.FloorMB(load); ok {
		c.FloorMB = floor
		if load.MemKnown && load.FreeMB < floor {
			reasons = append(reasons, "free memory "+strconv.FormatUint(load.FreeMB, 10)+" MB is below "+
				strconv.FormatUint(floor, 10)+" MB")
		}
	}
	if l.Saturated(load) {
		reasons = append(reasons, "CPU "+Percent(load.CPUBusy)+" busy is above "+Percent(l.MaxCPUBusy))
	}
	for i, r := range reasons {
		if i > 0 {
			c.Reason += "; "
		}
		c.Reason += r
	}
	return c
}

// Percent is a 0-1 fraction as a whole percentage, "87%".
func Percent(f float64) string {
	return strconv.Itoa(int(f*100+0.5)) + "%"
}

// DefaultRecheck is how often a held lane or gate reads the machine again.
const DefaultRecheck = 5 * time.Second

// Admission decides when a new lane, or a heavy gate, may start in a run
// with parallel lanes: only while free memory stays above the floor and the
// CPU is not saturated (HANDOFF H3c, ADR 0314). Every lane of a run must be
// handed the same *Admission.
//
// It cannot deadlock a run. A lane is always admitted when no lane is
// running, and a gate is always admitted when every running lane is itself
// waiting for its gate to be admitted, so something is always working.
//
// A heavy gate with no lane running (a run one task at a time) waits on
// the machine too, but only for SoloGateWait (ADR 0333): one run cannot
// free the memory other programs use, so after that it starts anyway.
type Admission struct {
	probe   Probe
	limits  Limits
	recheck time.Duration
	// soloMax bounds a gate's wait with no lane running; 0 or less admits
	// such a gate at once without reading the machine.
	soloMax time.Duration
	// soloSpent is set once a solo gate's wait ran out with the machine
	// still over a limit: the load is the machine's baseline, not a burst,
	// so later solo gates start under load without waiting again, until a
	// reading under every limit clears it (ADR 0333).
	soloSpent bool

	mu sync.Mutex
	// lanes is how many lanes are admitted and not yet released.
	lanes int
	// active is how many of those are not waiting for a gate admission.
	active int
	// changed is closed, and replaced, whenever lanes or active changes, so
	// a waiter re-checks at once.
	changed chan struct{}
}

// NewAdmission is an admission reading probe against limits, re-checking a
// held start every recheck (DefaultRecheck when 0 or less).
func NewAdmission(probe Probe, limits Limits, recheck time.Duration) *Admission {
	if recheck <= 0 {
		recheck = DefaultRecheck
	}
	return &Admission{probe: probe, limits: limits, recheck: recheck, changed: make(chan struct{})}
}

// SetSoloGateWait sets how long a heavy gate waits on the machine when no
// lane is running (policy.gate_load_wait_max_ms, ADR 0333). 0 or less, the
// value of a new Admission, admits such a gate at once. Call it before the
// admission is used.
func (a *Admission) SetSoloGateWait(max time.Duration) { a.soloMax = max }

// Limits are the thresholds the admission applies.
func (a *Admission) Limits() Limits { return a.limits }

// Waiter observes one held start. OnWait is called once, when the start is
// first held, with the reading that held it. OnDone is called after a wait
// OnWait announced, with the last reading, how long it took, and whether
// the start was admitted (false: ctx ended the wait). Either may be nil.
type Waiter struct {
	OnWait func(Check)
	OnDone func(c Check, waited time.Duration, admitted bool)
}

// Lane waits until a new lane may start. The first lane, and any lane that
// starts when none is running, is admitted without reading the machine.
// release ends the lane and is safe to call more than once; ok is false
// when ctx ended the wait, and then release is a no-op.
func (a *Admission) Lane(ctx context.Context, w Waiter) (release func(), ok bool) {
	admit := func() { a.lanes++; a.active++; a.signal() }
	if !a.wait(ctx, w, func() bool { return a.lanes == 0 }, admit) {
		return func() {}, false
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			a.mu.Lock()
			a.lanes--
			a.active--
			a.signal()
			a.mu.Unlock()
		})
	}, true
}

// Gate waits until a heavy gate may start. ok is false when ctx ended the
// wait. underLoad is the reason the machine still read too high when the
// gate was admitted anyway because its wait ran out, or "".
//
// Called by a lane admitted by Lane, the lane counts as idle while it
// waits, and when every running lane is idle the gate is admitted whatever
// the machine reads (ADR 0314); that wait has no bound. Called with no lane
// running (no lane host, a run at parallel 1), it waits while the machine
// reads over a limit, for at most SoloGateWait, and then admits the gate
// under load (ADR 0333).
func (a *Admission) Gate(ctx context.Context, w Waiter) (ok bool, underLoad string) {
	a.mu.Lock()
	if a.lanes == 0 {
		a.mu.Unlock()
		return a.soloGate(ctx, w)
	}
	a.active--
	a.signal()
	a.mu.Unlock()
	// The lane is counted active again under the same lock that admitted
	// it, so two gates cannot both take the escape.
	if a.wait(ctx, w, func() bool { return a.active == 0 }, func() { a.active++ }) {
		return true, ""
	}
	a.mu.Lock()
	a.active++
	a.signal()
	a.mu.Unlock()
	return false, ""
}

// soloGate is Gate with no lane running: a wait on the machine alone,
// bounded by soloMax.
func (a *Admission) soloGate(ctx context.Context, w Waiter) (bool, string) {
	if a.soloMax <= 0 {
		return true, ""
	}
	deadline := time.Now().Add(a.soloMax)
	var (
		started time.Time
		waiting bool
		last    Check
	)
	done := func(admitted bool) {
		if waiting && w.OnDone != nil {
			w.OnDone(last, time.Since(started), admitted)
		}
	}
	for {
		if ctx.Err() != nil {
			done(false)
			return false, ""
		}
		last = a.limits.Check(a.probe.Sample(ctx))
		if last.Reason == "" {
			a.mu.Lock()
			a.soloSpent = false
			a.mu.Unlock()
			done(true)
			return true, ""
		}
		a.mu.Lock()
		spent := a.soloSpent
		a.mu.Unlock()
		if spent {
			// An earlier wait already ran out on this load: waiting
			// again would only stall every gate of the run by soloMax.
			// Announced as a wait of no length, so the journal still
			// says this gate started under load.
			if !waiting {
				waiting, started = true, time.Now()
				if w.OnWait != nil {
					w.OnWait(last)
				}
			}
			last.UnderLoad = true
			done(true)
			return true, last.Reason
		}
		if !waiting {
			waiting, started = true, time.Now()
			if w.OnWait != nil {
				w.OnWait(last)
			}
		}
		left := time.Until(deadline)
		if left <= 0 {
			a.mu.Lock()
			a.soloSpent = true
			a.mu.Unlock()
			last.UnderLoad = true
			done(true)
			return true, last.Reason
		}
		pause := a.recheck
		if left < pause {
			pause = left
		}
		timer := time.NewTimer(pause)
		select {
		case <-ctx.Done():
			timer.Stop()
			done(false)
			return false, ""
		case <-timer.C:
		}
	}
}

// signal wakes every waiter. Called with mu held.
func (a *Admission) signal() {
	close(a.changed)
	a.changed = make(chan struct{})
}

// wait admits when free() holds (under mu) or the machine reads below the
// limits, calling admit under mu either way; it re-checks every recheck and
// whenever the lanes change, until ctx is done.
func (a *Admission) wait(ctx context.Context, w Waiter, free func() bool, admit func()) bool {
	var (
		started time.Time
		waiting bool
		last    Check
	)
	done := func(admitted bool) bool {
		if waiting && w.OnDone != nil {
			w.OnDone(last, time.Since(started), admitted)
		}
		return admitted
	}
	for {
		a.mu.Lock()
		if free() {
			admit()
			a.mu.Unlock()
			return done(true)
		}
		changed := a.changed
		a.mu.Unlock()

		if ctx.Err() != nil {
			return done(false)
		}
		last = a.limits.Check(a.probe.Sample(ctx))
		if last.Reason == "" {
			a.mu.Lock()
			admit()
			a.mu.Unlock()
			return done(true)
		}
		if !waiting {
			waiting, started = true, time.Now()
			if w.OnWait != nil {
				w.OnWait(last)
			}
		}
		timer := time.NewTimer(a.recheck)
		select {
		case <-ctx.Done():
			timer.Stop()
			return done(false)
		case <-changed:
		case <-timer.C:
		}
		timer.Stop()
	}
}
