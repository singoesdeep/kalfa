package runner

import (
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

// noteCostIncomplete records once that the run total is a floor, not a bill.
func (r *Runner) noteCostIncomplete() error {
	if v := r.opts.Store.Run().CostIncomplete; v != nil && *v {
		return nil
	}
	yes := true
	return r.opts.Store.SetRunMeta(state.RunMeta{CostIncomplete: &yes})
}

// noteCost records how far a cost can be trusted: an unknown makes the
// total a floor, an estimate makes it approximate.
func (r *Runner) noteCost(quality state.CostQuality) error {
	switch quality {
	case types.CostUnknown:
		return r.noteCostIncomplete()
	case types.CostEstimated:
		if v := r.opts.Store.Run().CostEstimated; v != nil && *v {
			return nil
		}
		yes := true
		return r.opts.Store.SetRunMeta(state.RunMeta{CostEstimated: &yes})
	}
	return nil
}

// allowance is what budget returns: what the next invocation may spend
// (nil for no ceiling), which limit set it, or the ceiling already hit.
type allowance struct {
	remaining *float64
	binding   string
	hit       *costStop
}

// budget is what the next invocation may spend, or which ceiling has
// already been hit.
func (r *Runner) budget(taskID string, pendingUsd float64) allowance {
	// G3:budget
	// max_run_cost_usd, max_chain_cost_usd and max_task_cost_usd are enforced
	// here. Until then there is no limit and no ceiling is hit.
	_, _ = taskID, pendingUsd
	return allowance{}
}

// exhausted is the ceiling an invocation that stopped at its budget ran
// into.
func (r *Runner) exhausted(taskID string, pendingUsd float64, binding string) *costStop {
	// G3:budget
	// Returns the ceiling that set the invocation's limit. Until budgets are
	// ported no invocation is given one, so there is nothing to report.
	_, _, _ = taskID, pendingUsd, binding
	return nil
}

// runCeilingHit is, between tasks, the run or chain ceiling reached as a
// stoppedEarly reason, or "".
func (r *Runner) runCeilingHit() string {
	// G3:budget
	// The run ceiling, then the chain ceiling, are checked here.
	return ""
}
