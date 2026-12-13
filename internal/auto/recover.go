package auto

import (
	"strconv"

	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/state"
)

// `kalfa auto --resume --if-needed` (docs/HANDOFF.md H3, ADR 0319): judge
// the latest chain or queue and resume it only if it crashed or stopped
// resumably.

// Recovery is what --if-needed found.
type Recovery struct {
	// Kind is "chain", "queue", or "" when there is neither.
	Kind string
	// ID is the chain or queue id.
	ID string
	// Found is "crashed", the recorded stop ("interrupted",
	// "provider_unavailable"), "running", "ended", or "none".
	Found string
	// Resume is whether it should be resumed.
	Resume bool
	// Message is the line to print, without its newline.
	Message string
}

// JudgeRecovery finds the latest chain or queue and says whether
// --if-needed resumes it. The latest is the newer, by start time, of the
// newest queue and the newest chain that no queue ran; a queue's own chains
// are judged through their queue, which is what resumes them.
//
// queueOnly judges the latest queue alone: `--queue --resume --if-needed`.
func JudgeRecovery(cwd string, queueOnly bool, opts state.HolderOptions) (Recovery, error) {
	queues, err := state.ReadQueues(cwd)
	if err != nil {
		return Recovery{}, err
	}
	chains, err := state.ReadChains(cwd, opts.StateDir)
	if err != nil {
		return Recovery{}, err
	}
	queued := map[string]bool{}
	for _, queue := range queues {
		if queue.InitialPlan != nil && queue.InitialPlan.ChainID != "" {
			queued[queue.InitialPlan.ChainID] = true
		}
		if queue.Current != nil && queue.Current.ChainID != nil {
			queued[*queue.Current.ChainID] = true
		}
		for _, goal := range queue.Goals {
			if goal.ChainID != nil {
				queued[*goal.ChainID] = true
			}
		}
	}
	var chain *state.ChainState
	for i := range chains {
		if !queueOnly && !queued[chains[i].ChainID] {
			chain = &chains[i]
			break
		}
	}
	var queue *state.QueueState
	if len(queues) > 0 {
		queue = &queues[0]
	}
	switch {
	case queue != nil && (chain == nil || queue.StartedAt >= chain.StartedAt):
		return judgeQueue(cwd, *queue, opts), nil
	case chain != nil:
		return judgeChain(cwd, *chain, opts), nil
	}
	if queueOnly {
		return Recovery{Found: "none", Message: "nothing to resume: no queue in this repository"}, nil
	}
	return Recovery{Found: "none", Message: "nothing to resume: no autopilot chain or queue in this repository"}, nil
}

func judgeChain(cwd string, chain state.ChainState, opts state.HolderOptions) Recovery {
	r := Recovery{Kind: "chain", ID: chain.ChainID}
	switch state.ChainCondition(cwd, chain, opts) {
	case state.ConditionEnded:
		r.Found = "ended"
		r.Message = "nothing to resume: chain " + chain.ChainID + " ended (" + string(*chain.EndReason) + ")"
	case state.ConditionRunning:
		r.Found = "running"
		r.Message = "nothing to resume: chain " + chain.ChainID + " is running"
		if holder := state.ChainHolder(cwd, chain, opts); holder != nil {
			r.Message += " (pid " + strconv.Itoa(holder.Pid) + ")"
		}
	case state.ConditionStopped:
		r.Found = string(state.EndProviderUnavailable)
		if chain.LastStop != nil && *chain.LastStop != "" {
			r.Found = *chain.LastStop
		}
		r.Resume = true
		r.Message = "chain " + chain.ChainID + " stopped (" + r.Found + "); resuming it"
	default:
		r.Found = string(state.ConditionCrashed)
		r.Resume = true
		r.Message = "chain " + chain.ChainID + " stopped without ending (process gone); resuming it"
	}
	return r
}

func judgeQueue(cwd string, queue state.QueueState, opts state.HolderOptions) Recovery {
	r := Recovery{Kind: "queue", ID: queue.QueueID}
	switch state.QueueCondition(cwd, queue, opts) {
	case state.ConditionEnded:
		r.Found = "ended"
		r.Message = "nothing to resume: queue " + queue.QueueID + " ended (" + string(*queue.EndReason) + ")"
	case state.ConditionRunning:
		r.Found = "running"
		r.Message = "nothing to resume: queue " + queue.QueueID + " is running"
		if holder := state.QueueHolder(cwd, queue.QueueID, opts); holder != nil {
			r.Message += " (pid " + strconv.Itoa(holder.Pid) + ")"
		}
	case state.ConditionStopped:
		r.Found = string(queue.LastStop.Reason)
		r.Resume = true
		r.Message = "queue " + queue.QueueID + " stopped (" + r.Found + "); resuming it"
	default:
		r.Found = string(state.ConditionCrashed)
		r.Resume = true
		r.Message = "queue " + queue.QueueID + " stopped without ending (process gone); resuming it"
	}
	return r
}

// JournalRecovery appends auto_recovered with what --if-needed found, under
// the chain's or queue's id, or an empty run id when there is neither.
func JournalRecovery(cwd string, r Recovery, redactor *state.Redactor, onEvent func(map[string]any)) error {
	j, err := journal.New(cwd, r.ID, state.StateDir, redactor, onEvent)
	if err != nil {
		return err
	}
	fields := []journal.Field{}
	if r.Kind != "" {
		fields = append(fields, journal.Field{Key: "kind", Value: r.Kind}, journal.Field{Key: r.Kind + "Id", Value: r.ID})
	}
	fields = append(fields, journal.Field{Key: "found", Value: r.Found}, journal.Field{Key: "resumed", Value: r.Resume})
	return j.Event("auto_recovered", fields...)
}
