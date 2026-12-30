package queue

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
)

// noImages is working CLIs without image generation.
func noImages(_ context.Context, _ string, args ...string) (string, error) {
	if len(args) == 1 && args[0] == "--version" {
		return "1.0.0\n", nil
	}
	return "", errors.New("no answer")
}

const iconPlan = `{"version":1,"goal":"an icon","tasks":[{"id":"T7","title":"icon","kind":"asset","criteria":["it reads as a hammer"]}]}`

func TestQueueRefusesAHandMadePlanNobodyCanCarryOut(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	// An unfinished queue, which --new must not end when it is refused.
	if _, err := f.queue(context.Background(), func(o *QueueOptions) {
		o.PlanGoal = f.planner(map[string]func(PlanGoalOptions) GoalPlanOutcome{
			"G1": func(PlanGoalOptions) GoalPlanOutcome {
				return GoalPlanOutcome{Kind: OutcomeUnavailable, Fatal: true, Reason: "logged out"}
			},
		})
	}); err != nil {
		t.Fatal(err)
	}
	f.writeFile(filepath.Join(f.cwd, "kalfa.plan.json"), iconPlan)
	_, err := f.queue(context.Background(), func(o *QueueOptions) {
		o.New = true
		o.CapabilityProbe = noImages
	})
	if err == nil || !strings.Contains(err.Error(), "T7 (asset) needs image_gen") {
		t.Fatalf("err = %v", err)
	}
	queues, err := state.ReadQueues(f.cwd)
	if err != nil || len(queues) != 1 || queues[0].EndReason != nil {
		t.Errorf("queues = %+v, %v; want the first one, still unfinished", queues, err)
	}
}

func TestAGoalWhosePlanNobodyCanCarryOutFailsAndTheNextRuns(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	result, err := f.queue(context.Background(), func(o *QueueOptions) {
		o.CapabilityProbe = noImages
		o.PlanGoal = f.planner(map[string]func(PlanGoalOptions) GoalPlanOutcome{
			"G1": func(opts PlanGoalOptions) GoalPlanOutcome {
				if opts.CapabilityProbe == nil {
					t.Error("the planner was not given the probe")
				}
				out := planned(t, opts)
				out.Plan.Tasks[0].Kind = plan.KindAsset
				out.Plan.Tasks[0].Criteria = []string{"it reads as a hammer"}
				return out
			},
		})
	})
	if err != nil || result.Reason != "no_pending" {
		t.Fatalf("result = %+v, %v", result, err)
	}
	if g := f.goal("G1"); g.Status != "failed" || !strings.Contains(deref(g.Reason), "T1 (asset) needs image_gen") || g.ChainID != nil {
		t.Errorf("G1 = %+v (%s)", g, deref(g.Reason))
	}
	if g := f.goal("G2"); g.Status != "done" {
		t.Errorf("G2 = %+v", g)
	}
	f.expectCheckoutUntouched()
}
