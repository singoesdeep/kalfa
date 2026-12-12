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
}

// acquire takes a slot for gate when the lane needs one. release is never
// nil; ok is false when ctx ended the wait, and nothing is held.
func (l Lane) acquire(ctx context.Context, gate config.Gate) (release func(), ok bool) {
	noop := func() {}
	if l.Parallel <= 1 || l.Slots == nil || !gate.IsHeavy() {
		return noop, true
	}
	if l.Slots.TryAcquire() {
		return l.Slots.Release, true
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
		return noop, false
	}
	return l.Slots.Release, true
}
