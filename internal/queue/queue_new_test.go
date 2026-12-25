package queue

import (
	"context"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/state"
)

// ADR 0334: an unfinished queue blocks a new one, and says how to start one
// anyway; `--queue --new` ends it abandoned, leaves its goals as they are,
// and runs a new queue from kalfa.queue.json.
func TestQueueNewAbandonsTheUnfinishedQueue(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	stopped, err := f.queue(context.Background(), func(o *QueueOptions) {
		o.PlanGoal = f.planner(map[string]func(PlanGoalOptions) GoalPlanOutcome{
			"G1": func(PlanGoalOptions) GoalPlanOutcome {
				return GoalPlanOutcome{Kind: OutcomeUnavailable, Fatal: true, Reason: "planner unavailable: claude: logged out"}
			},
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if !stopped.Resumable {
		t.Fatalf("stopped = %+v", stopped)
	}
	first := f.state()

	_, err = f.queue(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "kalfa auto --queue --new") {
		t.Fatalf("err = %v, want it to name --new", err)
	}

	fresh, err := f.queue(context.Background(), func(o *QueueOptions) { o.New = true })
	if err != nil {
		t.Fatal(err)
	}
	if fresh.QueueID == first.QueueID || fresh.Reason != "no_pending" {
		t.Fatalf("fresh = %+v, first %s", fresh, first.QueueID)
	}
	queues, err := state.ReadQueues(f.cwd)
	if err != nil {
		t.Fatal(err)
	}
	var old *state.QueueState
	for i := range queues {
		if queues[i].QueueID == first.QueueID {
			old = &queues[i]
		}
	}
	if old == nil || old.EndReason == nil || *old.EndReason != state.QueueEndAbandoned || old.LastStop != nil {
		t.Fatalf("old queue = %+v", old)
	}
	for _, g := range old.Goals {
		if g.Status != "pending" {
			t.Errorf("old goal %s = %s, want it left pending", g.ID, g.Status)
		}
	}
	if !strings.Contains(f.output.String(), "queue "+first.QueueID+" abandoned") {
		t.Errorf("output does not announce the abandon:\n%s", f.output.String())
	}

	// Nothing is unfinished now, so a plain --queue is not refused for it.
	if _, err := f.queue(context.Background(), nil); err != nil && strings.Contains(err.Error(), "is unfinished") {
		t.Fatalf("err = %v", err)
	}
}
