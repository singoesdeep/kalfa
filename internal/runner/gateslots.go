package runner

import (
	"context"
	"os"
	"time"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/gates"
	"github.com/singoesdeep/kalfa/internal/process"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

// gateLane is the lane the gates of one attempt run in: the run's parallel
// and its shared gate slots. A wait for a slot is journalled as
// gate_slot_wait when it starts and gate_slot_acquired when it ends, so
// `kalfa status` can show a lane that is waiting rather than working (ADR
// 0312). A journal error is kept in *errp, like the gate observer's.
func (r *Runner) gateLane(taskID string, attempt int, errp *error) gates.Lane {
	keep := func(err error) {
		if err != nil && *errp == nil {
			*errp = err
		}
	}
	return gates.Lane{
		Parallel: r.parallel,
		Slots:    r.gateSlots,
		Admit:    r.gateAdmit(taskID, attempt, errp),
		OnSlotWait: func(gate config.Gate, inUse, size int) {
			fs := fields{}.add("taskId", taskID).add("attempt", attempt).add("phase", string(state.PhaseGate)).
				add("name", gate.Name).add("inUse", inUse).add("slots", size)
			r.emit(Event{Type: "gate_slot_wait", Fields: fs})
			keep(r.event("gate_slot_wait", fs...))
		},
		OnSlotAcquired: func(gate config.Gate, waited time.Duration, acquired bool) {
			fs := fields{}.add("taskId", taskID).add("attempt", attempt).add("phase", string(state.PhaseGate)).
				add("name", gate.Name).add("waitedMs", waited.Milliseconds()).add("acquired", acquired)
			r.emit(Event{Type: "gate_slot_acquired", Fields: fs})
			keep(r.event("gate_slot_acquired", fs...))
		},
		// The machine-wide slot every Kalfa process of the user shares
		// (ADR 0331): taken at any parallel, after the run's own slot. The
		// wait names who holds it, from the holder records.
		Machine: r.opts.MachineGateSlots,
		Holder: process.GateSlotHolder{
			PID: os.Getpid(), Repo: r.opts.Cwd, RunID: r.opts.RunID, TaskID: taskID,
		},
		OnMachineWait: func(gate config.Gate, holders []process.GateSlotHolder, size int) {
			fs := fields{}.add("taskId", taskID).add("attempt", attempt).add("phase", string(state.PhaseGate)).
				add("name", gate.Name).add("slots", size).
				add("heldBy", process.DescribeGateSlotHolders(holders)).add("holders", holders)
			r.emit(Event{Type: "machine_slot_wait", Fields: fs})
			keep(r.event("machine_slot_wait", fs...))
		},
		OnMachineAcquired: func(gate config.Gate, waited time.Duration, acquired bool) {
			fs := fields{}.add("taskId", taskID).add("attempt", attempt).add("phase", string(state.PhaseGate)).
				add("name", gate.Name).add("waitedMs", waited.Milliseconds()).add("acquired", acquired)
			r.emit(Event{Type: "machine_slot_acquired", Fields: fs})
			keep(r.event("machine_slot_acquired", fs...))
		},
	}
}

// laneEnvInvoker adds a lane's environment (process.LaneEnv) to every
// invocation of the agent it wraps.
type laneEnvInvoker struct {
	agents.Invoker
	env []string
}

func (l laneEnvInvoker) Invoke(ctx context.Context, prompt string, opts agents.InvokeOptions) (types.AgentRun, error) {
	opts.Env = append(append([]string{}, opts.Env...), l.env...)
	return l.Invoker.Invoke(ctx, prompt, opts)
}
