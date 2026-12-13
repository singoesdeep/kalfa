package queue

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/state"
)

// docs/HANDOFF.md H3 (ADR 0318): a running queue holds its owner file the
// whole time, planning included, so it never reads as crashed; the file is
// gone once the queue returns. A queue a live process holds is not resumed
// under it.
func TestQueueHoldsItsOwnerFile(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	conditions := []state.Condition{}
	plan := f.planner(nil)
	result, err := f.queue(context.Background(), func(o *QueueOptions) {
		o.PlanGoal = func(ctx context.Context, opts PlanGoalOptions) (GoalPlanOutcome, error) {
			queues, err := state.ReadQueues(f.cwd)
			if err != nil || len(queues) == 0 {
				t.Errorf("queues %v, %v", queues, err)
			} else {
				conditions = append(conditions, state.QueueCondition(f.cwd, queues[0], state.HolderOptions{}))
			}
			return plan(ctx, opts)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(conditions) == 0 {
		t.Fatal("no goal was planned")
	}
	for _, c := range conditions {
		if c != state.ConditionRunning {
			t.Errorf("while planning the queue was %s, want running", c)
		}
	}
	if _, err := os.Stat(state.QueueOwnerPath(f.cwd, result.QueueID)); !os.IsNotExist(err) {
		t.Errorf("the owner file is still there: %v", err)
	}
}

func TestQueueResumeRefusesALiveOwner(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	queueID := ""
	_, err := f.queue(context.Background(), func(o *QueueOptions) {
		o.PlanGoal = func(context.Context, PlanGoalOptions) (GoalPlanOutcome, error) {
			queues, _ := state.ReadQueues(f.cwd)
			queueID = queues[0].QueueID
			// A second process resuming the queue while this one plans.
			_, resumeErr := f.queue(context.Background(), func(o *QueueOptions) { o.Resume = true })
			if resumeErr == nil || !strings.Contains(resumeErr.Error(), "is already running") {
				t.Errorf("resume under a live owner = %v", resumeErr)
			}
			return GoalPlanOutcome{}, context.Canceled
		}
	})
	if err == nil || queueID == "" {
		t.Fatalf("queue err = %v, id %q", err, queueID)
	}
}
