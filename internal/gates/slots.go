package gates

import (
	"context"
	"time"

	"github.com/singoesdeep/kalfa/internal/config"
)

// Slots is the repository-wide pool of gate slots, policy.gate_slots of
// them (HANDOFF H3c, ADR 0312). In a run with parallel lanes a lane runs a
// heavy gate only while it holds a slot, so at most that many full test
// suites run at once however many lanes there are. Every lane of a run must
// be handed the same *Slots.
type Slots struct {
	ch chan struct{}
}

// NewSlots is a pool of n slots; n below 1 is 1.
func NewSlots(n int) *Slots {
	if n < 1 {
		n = 1
	}
	return &Slots{ch: make(chan struct{}, n)}
}

// Size is how many slots the pool has.
func (s *Slots) Size() int { return cap(s.ch) }

// InUse is how many slots are held right now.
func (s *Slots) InUse() int { return len(s.ch) }

// TryAcquire takes a slot when one is free, without waiting.
func (s *Slots) TryAcquire() bool {
	select {
	case s.ch <- struct{}{}:
		return true
	default:
		return false
	}
}

// Acquire waits for a slot. It returns ctx's error, holding nothing, when
// ctx is done first.
func (s *Slots) Acquire(ctx context.Context) error {
	if s.TryAcquire() {
		return nil
	}
	select {
	case s.ch <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Release gives back a slot taken with Acquire or TryAcquire.
func (s *Slots) Release() { <-s.ch }

// Lane is what a gate needs to know about the lane running it. The zero
// value is a run one task at a time: no slot, no added environment.
type Lane struct {
	// Parallel is policy.parallel as the run uses it. Above 1 the gate's
	// environment gets KALFA_LANES and a CPU share (process.LaneEnv), and a
	// heavy gate waits for a slot.
	Parallel int
	// Slots is the run's pool, shared by every lane. Nil takes no slot.
	Slots *Slots
	// OnSlotWait is called when a heavy gate has to wait for a slot, before
	// it waits; it is not called when a slot is free at once.
	OnSlotWait func(gate config.Gate, inUse, size int)
	// OnSlotAcquired is called after a wait OnSlotWait announced, with how
	// long it took, or when the wait ended because ctx was done (acquired
	// false). The wait is not part of the gate's timeout or duration.
	OnSlotAcquired func(gate config.Gate, waited time.Duration, acquired bool)
	// Admit, when set, holds a heavy gate until the machine has room for it
	// (policy.min_free_memory_mb, policy.max_cpu_busy; ADR 0314). It is
	// called before the slot is taken, so a lane held on load holds no slot
	// that other lanes need. False means ctx ended the wait.
	Admit func(ctx context.Context, gate config.Gate) bool
}

// acquire admits gate on the machine's load and takes a slot for it, when
// the lane needs either. release is never nil; aborted is what held the gate
// when ctx ended the wait ("" when it may start), and then nothing is held.
func (l Lane) acquire(ctx context.Context, gate config.Gate) (release func(), aborted string) {
	noop := func() {}
	if l.Parallel <= 1 || !gate.IsHeavy() {
		return noop, ""
	}
	if l.Admit != nil && !l.Admit(ctx, gate) {
		return noop, "the machine's load to drop"
	}
	if l.Slots == nil {
		return noop, ""
	}
	if l.Slots.TryAcquire() {
		return l.Slots.Release, ""
	}
	if l.OnSlotWait != nil {
		l.OnSlotWait(gate, l.Slots.InUse(), l.Slots.Size())
	}
	started := time.Now()
	err := l.Slots.Acquire(ctx)
	if l.OnSlotAcquired != nil {
		l.OnSlotAcquired(gate, time.Since(started), err == nil)
	}
	if err != nil {
		return noop, "a gate slot"
	}
	return l.Slots.Release, ""
}
