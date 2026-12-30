package gates

import (
	"context"
	"time"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/process"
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
	// Env is extra environment, as NAME=value. It is appended after the lane's
	// and the slot's own, so it wins over them.
	Env []string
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
	// (policy.min_free_memory_mb, policy.max_cpu_busy; ADRs 0314, 0333), at
	// any Parallel. It is called before any slot is taken, so a lane held on
	// load holds no slot that other lanes need. ok false means ctx ended the
	// wait; underLoad, when not "", is why the machine still read too high
	// when the gate was let start anyway because its wait ran out.
	Admit func(ctx context.Context, gate config.Gate) (ok bool, underLoad string)
	// Machine is the machine-wide pool every Kalfa process of the user
	// shares (policy.machine_gate_slots, ADR 0331). Nil takes none. A heavy
	// gate takes one at any Parallel, after the run's own slot.
	Machine *process.MachineGateSlots
	// Holder is the holder record written while a machine slot is held;
	// acquire fills in Gate and StartedAt.
	Holder process.GateSlotHolder
	// OnMachineWait is called when a heavy gate has to wait for a machine
	// slot, with the records of who holds them; not when one is free.
	OnMachineWait func(gate config.Gate, holders []process.GateSlotHolder, size int)
	// OnMachineAcquired ends a wait OnMachineWait announced, with how long it
	// took and whether a slot was taken. The wait is not part of the gate's
	// timeout or duration.
	OnMachineAcquired func(gate config.Gate, waited time.Duration, acquired bool)
}

// acquire admits gate on the machine's load, takes a slot of the run's pool
// and then a machine-wide slot for it, when the lane needs them: admission
// at any parallel (ADRs 0314, 0333), the run's slot only at parallel > 1
// (ADR 0312), the machine slot at any parallel (ADR 0331). release is never
// nil and gives back what was taken, last taken first; env is what the
// gate's environment gains for the machine slot; underLoad is why the gate
// starts on a loaded machine after its bounded wait ran out, or "".
// aborted is what held the gate when ctx ended the wait ("" when it may
// start), and then nothing is held.
func (l Lane) acquire(ctx context.Context, gate config.Gate) (release func(), env []string, underLoad, aborted string) {
	noop := func() {}
	if !gate.IsHeavy() {
		return noop, nil, "", ""
	}
	if l.Admit != nil {
		ok, under := l.Admit(ctx, gate)
		if !ok {
			return noop, nil, "", "the machine's load to drop"
		}
		underLoad = under
	}
	runRelease := noop
	if l.Parallel > 1 && l.Slots != nil {
		if l.Slots.TryAcquire() {
			runRelease = l.Slots.Release
		} else {
			if l.OnSlotWait != nil {
				l.OnSlotWait(gate, l.Slots.InUse(), l.Slots.Size())
			}
			started := time.Now()
			err := l.Slots.Acquire(ctx)
			if l.OnSlotAcquired != nil {
				l.OnSlotAcquired(gate, time.Since(started), err == nil)
			}
			if err != nil {
				return noop, nil, "", "a gate slot"
			}
			runRelease = l.Slots.Release
		}
	}
	if l.Machine == nil || l.Machine.Size() <= 0 {
		return runRelease, nil, underLoad, ""
	}
	holder := l.Holder
	holder.Gate = gate.Name
	holder.StartedAt = time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	started := time.Now()
	slot, waited, _ := l.Machine.Acquire(ctx, holder, func(holders []process.GateSlotHolder) {
		if l.OnMachineWait != nil {
			l.OnMachineWait(gate, holders, l.Machine.Size())
		}
	})
	if waited && l.OnMachineAcquired != nil {
		l.OnMachineAcquired(gate, time.Since(started), slot != nil)
	}
	if slot == nil {
		if ctx.Err() != nil {
			runRelease()
			return noop, nil, "", "a machine-wide gate slot"
		}
		// The slot directory is broken (the error is not about a holder):
		// run the gate without a machine slot rather than hold the run on it.
		return runRelease, nil, underLoad, ""
	}
	return func() {
		slot.Release()
		runRelease()
	}, []string{process.InGateSlotEnv + "=" + slot.Path()}, underLoad, ""
}
