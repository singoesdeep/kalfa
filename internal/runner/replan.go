package runner

import (
	"slices"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/planning"
)

// handledSet is the TypeScript's `Set<string>` of handled task ids: a
// membership test, and the ids in insertion order, which the planner is
// told.
type handledSet struct {
	has   map[string]bool
	order []string
}

func newHandledSet() *handledSet { return &handledSet{has: map[string]bool{}} }

func (h *handledSet) add(id string) {
	if !h.has[id] {
		h.has[id] = true
		h.order = append(h.order, id)
	}
}

// replan is Runner.replan: after a block, it asks the planner to revise
// what has not run yet. It reports true when the plan changed and the loop
// must recompute its order.
//
// Everything about it — guards, prompt, validation, the files and commit it
// leaves — lives in internal/planning. This only lends it the run. running
// is the tasks still in flight in other lanes: immutable, but may be
// depended on.
func (r *Runner) replan(task plan.Task, handled *handledSet, blockDetail string, running []string) (bool, error) {
	opts := r.opts
	store := opts.Store

	reason := "blocked"
	if rec := store.Task(task.ID); rec.Reason != nil {
		reason = *rec.Reason
	}
	settled := []string{}
	for _, id := range handled.order {
		if !store.IsDone(id) && !slices.Contains(running, id) {
			settled = append(settled, id)
		}
	}

	// The host's callbacks cannot fail; the first error either of them
	// meets is kept, nothing is committed after it, and it is returned once
	// the replan is over. See ADR 0213.
	var hostErr error
	keep := func(err error) {
		if err != nil && hostErr == nil {
			hostErr = err
		}
	}

	host := planning.ReplanHost{
		Cwd:      r.workDir,
		StateDir: opts.Cwd,
		RunID:    opts.RunID,
		Config:   opts.Config,
		PlanPath: opts.PlanPath,
		Plan:     r.currentPlan(),
		Store:    store,
		Journal:  opts.Journal,
		Planner: func() agents.Invoker {
			var planner agents.Invoker
			if opts.MakePlanner != nil {
				planner = opts.MakePlanner()
			}
			// A stubbed run never falls through to a real CLI.
			if planner == nil && opts.MakeInvoker == nil {
				planner = agents.NewAgentInvoker(planning.ReplanAgent(opts.Config), opts.Config.Pricing)
			}
			if planner == nil {
				return nil
			}
			return r.providerInvoker(planner, task.ID)
		},
		Trigger: task,
		Reason:  reason,
		Detail:  blockDetail,
		Settled: settled,
		Running: running,
		Adopt: func(p plan.Plan) {
			r.setPlan(p)
			keep(r.refreshBoard(true))
		},
		CommitBookkeeping: func(message string) {
			// A failed Adopt is the TypeScript throw that never reaches the
			// commit.
			if hostErr != nil {
				return
			}
			keep(r.commitBookkeeping(message))
		},
	}
	outcome, err := planning.ReplanAfterBlock(r.ctx, host)
	if err != nil {
		return false, err
	}
	if hostErr != nil {
		return false, hostErr
	}

	switch outcome.Kind {
	case planning.ReplanFailed:
		if err := r.refreshBoard(true); err != nil {
			return false, err
		}
		if err := r.commitBookkeeping("kalfa: replan after " + task.ID + " failed"); err != nil {
			return false, err
		}
		message := "unknown"
		if outcome.Record.Error != nil {
			message = *outcome.Record.Error
		}
		r.emit(Event{Type: "replan_failed", Fields: fields{}.add("after", task.ID).add("error", message)})
		return false, nil
	case planning.ReplanRevised:
		warnings := outcome.Record.Warnings
		if warnings == nil {
			warnings = []string{}
		}
		r.emit(Event{Type: "plan_revised", Fields: fields{}.
			add("after", task.ID).
			add("revision", outcome.Record.Revision).
			add("total", len(outcome.Plan.Tasks)).
			ptr("summary", outcome.Record.Summary).
			add("changes", outcome.Record.Changes).
			add("warnings", warnings)})
		return true, nil
	}
	return false, nil
}
