package runner

import (
	"github.com/singoesdeep/kalfa/internal/jsstr"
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

// costEpsilon is a cent's hundredth of slack: claude stops itself at the
// budget it is given, and float arithmetic must not read "at" as "just
// under". The TypeScript's EPSILON in budget().
const costEpsilon = 0.0001

// Which limit set an invocation's budget: the TypeScript's Binding. "share"
// is a parallel lane's slice of the run's.
const (
	bindingRun   = "run"
	bindingChain = "chain"
	bindingTask  = "task"
	bindingShare = "share"
)

// allowance is what budget returns: what the next invocation may spend
// (nil for no ceiling), which limit set it ("" for none), or the ceiling
// already hit.
type allowance struct {
	remaining *float64
	binding   string
	hit       *costStop
}

// usd is `$${cap.toFixed(2)}`.
func usd(amount float64) string {
	return "$" + jsstr.ToFixed(amount, 2)
}

// budget is what the next invocation may spend, or which ceiling has
// already been hit.
//
// pendingUsd is spend from the current attempt that is not in the store yet
// — the builder's cost, when asking on behalf of the reviewer. The remainder
// is the smaller of what is left of the run (or chain) and of the task, and
// it becomes the invocation's own hard limit.
func (r *Runner) budget(taskID string, pendingUsd float64) allowance {
	return r.budgetAtLeast(taskID, pendingUsd, 0)
}

// budgetAtLeast is budget with what is left of the task ceiling raised to
// at least taskFloor: a review gets at least its reserve even when the
// builder overshot into it (ADR 0323). The run and chain ceilings are not
// raised.
func (r *Runner) budgetAtLeast(taskID string, pendingUsd, taskFloor float64) allowance {
	pol := r.opts.Config.Policy
	runCap, chainCap, taskCap := pol.MaxRunCostUsd, pol.MaxChainCostUsd, pol.MaxTaskCostUsd
	var remaining *float64
	binding := ""

	// The run cap and the chain cap both stop the run; whichever leaves less
	// sets the run-level remainder. The run cap is checked first, so where
	// both are hit it is the one named.
	type level struct {
		left    float64
		binding string
		cap     float64
	}
	var runLevel *level
	if runCap != nil {
		left := *runCap - r.opts.Store.TotalCostUsd() - pendingUsd
		if left <= costEpsilon {
			return allowance{hit: &costStop{scope: "run", reason: "run cost ceiling " + usd(*runCap) + " reached"}}
		}
		runLevel = &level{left: left, binding: bindingRun, cap: *runCap}
	}
	if chainCap != nil {
		left := *chainCap - r.ancestorsUsd - r.opts.Store.TotalCostUsd() - pendingUsd
		if left <= costEpsilon {
			return allowance{hit: &costStop{scope: "run", reason: "chain cost ceiling " + usd(*chainCap) + " reached"}}
		}
		if runLevel == nil || left < runLevel.left {
			runLevel = &level{left: left, binding: bindingChain, cap: *chainCap}
		}
	}
	if runLevel != nil {
		left := runLevel.left
		remaining = &left
		binding = runLevel.binding
		// Parallel lanes share what is left. See lanes.go runShare: grants
		// other lanes hold are not theirs to spend twice, and what is not
		// granted is split between this task and the lanes still to ask.
		if r.lanes != nil {
			share := r.lanes.runShare(taskID, left)
			// Everything left is promised to invocations in other lanes.
			// Starting an agent with a budget of nothing would only stop it
			// at once.
			if share <= costEpsilon {
				which := ""
				if runLevel.binding == bindingChain {
					which = "chain "
				}
				return allowance{hit: &costStop{scope: "task", reason: "no share of the run budget left — what remains under the " +
					usd(runLevel.cap) + " " + which + "ceiling is held by tasks running in parallel"}}
			}
			if share < left {
				remaining = &share
				binding = bindingShare
			}
		}
	}
	if taskCap != nil {
		left := max(*taskCap-r.opts.Store.Task(taskID).CostUsd-pendingUsd, taskFloor)
		if left <= costEpsilon {
			return allowance{hit: &costStop{scope: "task", reason: "task cost ceiling " + usd(*taskCap) + " reached"}}
		}
		if remaining == nil || left < *remaining {
			remaining = &left
			binding = bindingTask
		}
	}
	if remaining == nil {
		return allowance{}
	}
	return allowance{remaining: remaining, binding: binding}
}

// reviewReserve is what a task keeps of policy.max_task_cost_usd for its
// review, policy.review_budget_share of that ceiling (ADR 0323): 0 for a
// task that is not reviewed or when there is no task ceiling.
func (r *Runner) reviewReserve(reviewed bool) float64 {
	pol := r.opts.Config.Policy
	if !reviewed || pol.MaxTaskCostUsd == nil {
		return 0
	}
	return *pol.MaxTaskCostUsd * pol.ReviewReserveShare()
}

// builderBudget is allow, what the next attempt may spend, with the review
// reserve taken out of what is left of the task ceiling: the builder's
// --max-budget-usd (and codex's estimated-cost kill) leaves the reserve for
// the review. When nothing but the reserve is left, the task ceiling is hit
// for the builder.
func (r *Runner) builderBudget(taskID string, allow allowance, reserve float64) allowance {
	taskCap := r.opts.Config.Policy.MaxTaskCostUsd
	if allow.hit != nil || reserve <= 0 || taskCap == nil {
		return allow
	}
	left := *taskCap - r.opts.Store.Task(taskID).CostUsd - reserve
	if left <= costEpsilon {
		return allowance{hit: &costStop{scope: "task", reason: "task cost ceiling " + usd(*taskCap) +
			" reached: what is left is the review reserve of " + usd(reserve)}}
	}
	if allow.remaining == nil || left < *allow.remaining {
		allow.remaining = &left
		allow.binding = bindingTask
	}
	return allow
}

// grant records, for parallel lanes, what an invocation may spend on top of
// what this attempt has already spent but not yet recorded, so other lanes
// asking in the meantime see it as taken. Cleared when the next attempt
// starts, by which time the spend is in the store. Without lanes, or with
// neither a run nor a chain cap, it does nothing.
func (r *Runner) grant(taskID string, pendingUsd float64, remaining *float64) {
	pol := r.opts.Config.Policy
	if r.lanes == nil || (pol.MaxRunCostUsd == nil && pol.MaxChainCostUsd == nil) {
		return
	}
	left := 0.0
	if remaining != nil {
		left = *remaining
	}
	r.lanes.setGrant(taskID, pendingUsd+left)
}

// exhausted is the ceiling an invocation that stopped at its budget ran
// into.
//
// Normally the arithmetic says so outright. When it does not — the agent
// stopped a hair under its limit — the ceiling that set the limit is the one
// that was reached.
func (r *Runner) exhausted(taskID string, pendingUsd float64, binding string) *costStop {
	if hit := r.budget(taskID, pendingUsd).hit; hit != nil {
		return hit
	}
	pol := r.opts.Config.Policy
	// Stopped at its slice of a run budget other lanes are also drawing on:
	// this task is done for, the run is not — the rest is still there.
	if binding == bindingShare {
		reason := "its share of the run budget ran out"
		if pol.MaxRunCostUsd != nil {
			reason += " (" + usd(*pol.MaxRunCostUsd) + " ceiling, shared by parallel tasks)"
		}
		return &costStop{scope: "task", reason: reason}
	}
	which := binding
	if which == "" {
		which = bindingRun
	}
	limit := pol.MaxRunCostUsd
	switch which {
	case bindingChain:
		limit = pol.MaxChainCostUsd
	case bindingTask:
		limit = pol.MaxTaskCostUsd
	}
	reason := which + " cost ceiling"
	if limit != nil {
		reason += " " + usd(*limit)
	}
	// A chain ceiling stops the run, exactly as the run ceiling does.
	scope := "run"
	if which == bindingTask {
		scope = "task"
	}
	return &costStop{scope: scope, reason: reason + " reached"}
}

// runCeilingHit is, between tasks, the run ceiling, then the chain ceiling
// (this run's spend plus its ancestors'), as a stoppedEarly reason when
// either is reached, or "".
func (r *Runner) runCeilingHit() string {
	pol := r.opts.Config.Policy
	spent := r.opts.Store.TotalCostUsd()
	if pol.MaxRunCostUsd != nil && spent >= *pol.MaxRunCostUsd {
		return "run cost ceiling " + usd(*pol.MaxRunCostUsd) + " reached"
	}
	if pol.MaxChainCostUsd != nil && r.ancestorsUsd+spent >= *pol.MaxChainCostUsd {
		return "chain cost ceiling " + usd(*pol.MaxChainCostUsd) + " reached"
	}
	return ""
}
