package queue

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/auto"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
)

// The cases of tests/queue-engine.test.ts from line 129 to line 304. The
// cases from line 305 on are in engine_more_test.go.

func newEngineFixture(t *testing.T) *queueFixture {
	return newQueueFixture(t, engineConfig(t, nil), "Add the first feature", "Add the second feature")
}

// The subtests run in parallel: each has its own repository, copied from a
// template (newQueueFixture), its own stubs and its own output, and none
// writes the environment, the working directory or a package variable.
func TestKalfaAutoQueue(t *testing.T) {
	t.Run("runs two goals in order, stacked, and leaves the checkout untouched", func(t *testing.T) {
		t.Parallel()
		f := newEngineFixture(t)
		result, err := f.queue(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}

		if result.Reason != "no_pending" || result.Resumable {
			t.Fatalf("result = %+v", result)
		}
		output := f.output.String()
		if !strings.Contains(output, "queue: no pending goals") {
			t.Errorf("output lacks the end line:\n%s", output)
		}
		// There is no kalfa.yaml in the checkout, so the per-goal reload keeps
		// the configuration it started with.
		if !strings.Contains(output, "kalfa.yaml no longer loads: ") ||
			!strings.Contains(output, "; keeping the configuration the chain started with") {
			t.Errorf("output lacks the reload warning:\n%s", output)
		}
		saved := f.state()
		if saved.EndReason == nil || *saved.EndReason != state.QueueEndNoPending || saved.BaseSha != f.head || saved.BaseBranch != f.branch {
			t.Fatalf("saved = %+v", saved)
		}
		if saved.Current != nil {
			t.Errorf("current = %+v, want none", saved.Current)
		}
		var rows [][3]string
		for _, g := range saved.Goals {
			rows = append(rows, [3]string{g.ID, string(g.Status), deref(g.EndReason)})
		}
		if want := [][3]string{{"G1", "done", "converged"}, {"G2", "done", "converged"}}; !reflect.DeepEqual(rows, want) {
			t.Fatalf("goals = %v, want %v", rows, want)
		}
		g1, g2 := f.goal("G1"), f.goal("G2")
		if deref(g1.FinalBranch) == "" || deref(g2.FinalBranch) == "" {
			t.Fatalf("final branches: %v %v", g1.FinalBranch, g2.FinalBranch)
		}
		if deref(saved.FinalBranch) != *g2.FinalBranch {
			t.Errorf("queue final branch = %v, want %s", saved.FinalBranch, *g2.FinalBranch)
		}

		// The first goal builds on HEAD; the second is planned on, and its plan
		// commit descends from, the first goal's final branch.
		if f.plannedOn["G1"] != f.head {
			t.Errorf("G1 planned on %s, want %s", f.plannedOn["G1"], f.head)
		}
		g1Plan := f.chainOf("G1").BaseCommit
		g2Plan := f.chainOf("G2").BaseCommit
		if got := f.git("rev-parse", g1Plan+"^"); got != f.head {
			t.Errorf("%s^ = %s, want %s", g1Plan, got, f.head)
		}
		if got := f.git("rev-parse", *g1.FinalBranch); f.plannedOn["G2"] != got {
			t.Errorf("G2 planned on %s, want %s", f.plannedOn["G2"], got)
		}
		if !f.isAncestor(*g1.FinalBranch, g2Plan) {
			t.Error("G1's final branch is not an ancestor of G2's plan commit")
		}
		if !f.isAncestor(g2Plan, *g2.FinalBranch) {
			t.Error("G2's plan commit is not an ancestor of G2's final branch")
		}
		var points []auto.StartPoint
		for _, chain := range f.chains {
			if chain.StartPoint == nil {
				t.Fatal("a chain has no start point")
			}
			points = append(points, *chain.StartPoint)
		}
		want := []auto.StartPoint{{Sha: g1Plan, BaseBranch: f.branch}, {Sha: g2Plan, BaseBranch: *g1.FinalBranch}}
		if !reflect.DeepEqual(points, want) {
			t.Errorf("start points = %+v, want %+v", points, want)
		}

		// Costs: planning (0.5 each) plus each chain's own.
		closeTo(t, *g1.CostUSD, 0.5+f.chainOf("G1").Runs[0].CostUsd)
		closeTo(t, saved.CostUsd, *g1.CostUSD+*g2.CostUSD)

		// The planning worktrees are gone, and the user's checkout never moved.
		for _, id := range []string{"G1", "G2"} {
			if f.planWorktreeExists(saved.QueueID, id) {
				t.Errorf("the planning worktree of %s is still there", id)
			}
		}
		f.expectCheckoutUntouched()
	})

	t.Run(`commits exactly the plan and the queue copy as "kalfa: plan goal <id>"`, func(t *testing.T) {
		t.Parallel()
		f := newEngineFixture(t)
		if _, err := f.queue(context.Background(), func(o *QueueOptions) { o.MaxGoals = ref(1) }); err != nil {
			t.Fatal(err)
		}
		commit := f.chainOf("G1").BaseCommit
		if got := f.git("show", "-s", "--format=%s", commit); got != "kalfa: plan goal G1" {
			t.Errorf("subject = %q", got)
		}
		files := strings.Split(f.git("show", "--name-only", "--format=", commit), "\n")
		slices.Sort(files)
		if want := []string{"kalfa.plan.json", "kalfa.queue.json"}; !reflect.DeepEqual(files, want) {
			t.Errorf("files = %q, want %q", files, want)
		}
		var committed struct {
			Goals []struct {
				ID     string `json:"id"`
				Status string `json:"status"`
			} `json:"goals"`
		}
		if err := json.Unmarshal([]byte(f.git("show", commit+":kalfa.queue.json")), &committed); err != nil {
			t.Fatal(err)
		}
		var rows [][2]string
		for _, g := range committed.Goals {
			rows = append(rows, [2]string{g.ID, g.Status})
		}
		if want := [][2]string{{"G1", "running"}, {"G2", "pending"}}; !reflect.DeepEqual(rows, want) {
			t.Errorf("committed goals = %v, want %v", rows, want)
		}
		var committedPlan map[string]any
		if err := json.Unmarshal([]byte(f.git("show", commit+":kalfa.plan.json")), &committedPlan); err != nil {
			t.Fatal(err)
		}
		if committedPlan["goal"] != "Add the first feature" {
			t.Errorf("plan goal = %v", committedPlan["goal"])
		}
	})

	t.Run("fails a goal whose plan is invalid and runs the next one", func(t *testing.T) {
		t.Parallel()
		f := newEngineFixture(t)
		result, err := f.queue(context.Background(), func(o *QueueOptions) {
			o.PlanGoal = f.planner(map[string]func(PlanGoalOptions) GoalPlanOutcome{
				"G1": func(PlanGoalOptions) GoalPlanOutcome {
					return GoalPlanOutcome{Kind: OutcomeInvalid, Reason: "the plan did not validate", CostUsd: 0.25}
				},
			})
		})
		if err != nil {
			t.Fatal(err)
		}

		if result.Reason != "no_pending" {
			t.Fatalf("reason = %s", result.Reason)
		}
		g1 := f.goal("G1")
		if g1.Status != "failed" || deref(g1.Reason) != "the plan did not validate" || g1.CostUSD == nil || *g1.CostUSD != 0.25 {
			t.Errorf("G1 = %+v", g1)
		}
		if deref(g1.FinishedAt) == "" {
			t.Error("G1 has no finishedAt")
		}
		if g1.ChainID != nil {
			t.Errorf("G1 chainId = %s, want none", *g1.ChainID)
		}
		if g2 := f.goal("G2"); g2.Status != "done" || deref(g2.EndReason) != "converged" {
			t.Errorf("G2 = %+v", g2)
		}
		// With nothing to stack on, the second goal builds on HEAD.
		if f.plannedOn["G2"] != f.head {
			t.Errorf("G2 planned on %s, want %s", f.plannedOn["G2"], f.head)
		}
		if len(f.chains) != 1 {
			t.Errorf("%d chains, want 1", len(f.chains))
		}
		if f.planWorktreeExists(f.state().QueueID, "G1") {
			t.Error("the planning worktree of G1 is still there")
		}
		f.expectCheckoutUntouched()
	})

	t.Run("fails a goal whose planner committed in the planning worktree, and runs the next one", func(t *testing.T) {
		t.Parallel()
		f := newEngineFixture(t)
		result, err := f.queue(context.Background(), func(o *QueueOptions) {
			o.PlanGoal = f.planner(map[string]func(PlanGoalOptions) GoalPlanOutcome{
				"G1": func(opts PlanGoalOptions) GoalPlanOutcome {
					inTree := func(args ...string) {
						if out, err := gitIn(opts.Cwd, args...); err != nil {
							t.Errorf("git %v: %v %s", args, err, out)
						}
					}
					f.writeFile(filepath.Join(opts.Cwd, "stray.txt"), "not part of any plan\n")
					inTree("add", "stray.txt")
					inTree("-c", "user.email=test@example.com", "-c", "user.name=Test", "-c", "commit.gpgsign=false",
						"commit", "-qm", "planner commit")
					return planned(t, opts)
				},
			})
		})
		if err != nil {
			t.Fatal(err)
		}

		if result.Reason != "no_pending" {
			t.Fatalf("reason = %s", result.Reason)
		}
		g1 := f.goal("G1")
		if g1.Status != "failed" {
			t.Errorf("G1 = %+v", g1)
		}
		if !regexp.MustCompile(`^the planner moved HEAD of the planning worktree from `).MatchString(deref(g1.Reason)) {
			t.Errorf("G1 reason = %q", deref(g1.Reason))
		}
		if g1.ChainID != nil {
			t.Errorf("G1 chainId = %s, want none", *g1.ChainID)
		}
		// No chain ran for G1, and G2 stacks on HEAD without the planner's commit.
		if len(f.chains) != 1 {
			t.Errorf("%d chains, want 1", len(f.chains))
		}
		if g2 := f.goal("G2"); g2.Status != "done" || deref(g2.EndReason) != "converged" {
			t.Errorf("G2 = %+v", g2)
		}
		if f.plannedOn["G2"] != f.head {
			t.Errorf("G2 planned on %s, want %s", f.plannedOn["G2"], f.head)
		}
		if got := f.git("rev-parse", f.chainOf("G2").BaseCommit+"^"); got != f.head {
			t.Errorf("G2's plan commit sits on %s, want %s", got, f.head)
		}
		if f.planWorktreeExists(f.state().QueueID, "G1") {
			t.Error("the planning worktree of G1 is still there")
		}
		f.expectCheckoutUntouched()
	})

	t.Run("fails a goal whose planner switched the planning worktree to a branch at the base commit, leaving the branch alone", func(t *testing.T) {
		t.Parallel()
		f := newEngineFixture(t)
		f.git("branch", "user-work", f.head)
		result, err := f.queue(context.Background(), func(o *QueueOptions) {
			o.PlanGoal = f.planner(map[string]func(PlanGoalOptions) GoalPlanOutcome{
				"G1": func(opts PlanGoalOptions) GoalPlanOutcome {
					if out, err := gitIn(opts.Cwd, "switch", "-q", "user-work"); err != nil {
						t.Errorf("git switch: %v %s", err, out)
					}
					return planned(t, opts)
				},
			})
		})
		if err != nil {
			t.Fatal(err)
		}

		if got := f.git("rev-parse", "user-work"); got != f.head {
			t.Errorf("user-work = %s, want %s", got, f.head)
		}
		if result.Reason != "no_pending" {
			t.Fatalf("reason = %s", result.Reason)
		}
		g1 := f.goal("G1")
		if g1.Status != "failed" {
			t.Errorf("G1 = %+v", g1)
		}
		if !regexp.MustCompile(`^the planner checked out user-work in the planning worktree`).MatchString(deref(g1.Reason)) {
			t.Errorf("G1 reason = %q", deref(g1.Reason))
		}
		if g1.ChainID != nil {
			t.Errorf("G1 chainId = %s, want none", *g1.ChainID)
		}
		if len(f.chains) != 1 {
			t.Errorf("%d chains, want 1", len(f.chains))
		}
		if g2 := f.goal("G2"); g2.Status != "done" || deref(g2.EndReason) != "converged" {
			t.Errorf("G2 = %+v", g2)
		}
		if f.plannedOn["G2"] != f.head {
			t.Errorf("G2 planned on %s, want %s", f.plannedOn["G2"], f.head)
		}
		if f.planWorktreeExists(f.state().QueueID, "G1") {
			t.Error("the planning worktree of G1 is still there")
		}
		f.expectCheckoutUntouched()
	})

	t.Run("saves the chain id it finds by plan commit before resuming that chain", func(t *testing.T) {
		t.Parallel()
		f := newEngineFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		f.beforeBuild = cancel
		if _, err := f.queue(ctx, nil); err != nil {
			t.Fatal(err)
		}
		// A crash between the chain's creation and the save of its auto_start
		// left no chain id behind.
		crashed := f.state()
		if crashed.Current == nil || crashed.Current.ChainID == nil {
			t.Fatalf("current = %+v", crashed.Current)
		}
		chainID := *crashed.Current.ChainID
		chains, err := state.ReadChains(f.cwd, state.StateDir)
		if err != nil {
			t.Fatal(err)
		}
		found := ""
		for _, chain := range chains {
			if chain.ChainID == chainID {
				found = chain.BaseCommit
			}
		}
		if found != deref(crashed.Current.PlanCommit) {
			t.Fatalf("chain %s base commit = %q, want %q", chainID, found, deref(crashed.Current.PlanCommit))
		}
		crashed.Current.ChainID = nil
		for i := range crashed.Goals {
			if crashed.Goals[i].ID == "G1" {
				crashed.Goals[i].ChainID = nil
			}
		}
		if err := state.SaveQueueState(f.cwd, crashed); err != nil {
			t.Fatal(err)
		}

		f.beforeBuild = nil
		type disk struct{ current, goal *string }
		var onDisk []disk
		resumed, err := f.queue(context.Background(), func(o *QueueOptions) {
			o.Resume = true
			o.RunChain = func(ctx context.Context, opts auto.Options) (auto.AutoSummary, error) {
				// What chain-end gc would read from disk while this chain runs.
				if opts.Resume {
					var current *string
					if c := f.state().Current; c != nil {
						current = c.ChainID
					}
					onDisk = append(onDisk, disk{current: current, goal: f.goal("G1").ChainID})
				}
				return f.runChain(ctx, opts)
			}
		})
		if err != nil {
			t.Fatal(err)
		}

		if resumed.Reason != "no_pending" {
			t.Fatalf("reason = %s", resumed.Reason)
		}
		// The resumed chain emits no auto_start; the id must already be on disk
		// when it starts.
		if len(onDisk) != 1 || deref(onDisk[0].current) != chainID || deref(onDisk[0].goal) != chainID ||
			onDisk[0].current == nil || onDisk[0].goal == nil {
			t.Errorf("on disk = %+v, want [{%s %s}]", onDisk, chainID, chainID)
		}
		if g1 := f.goal("G1"); g1.Status != "done" || deref(g1.ChainID) != chainID {
			t.Errorf("G1 = %+v", g1)
		}
	})

	t.Run("stops resumably on a fatal planner failure, and --resume finishes the queue", func(t *testing.T) {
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

		if stopped.Reason != "provider_unavailable" || !stopped.Resumable {
			t.Fatalf("stopped = %+v", stopped)
		}
		first := f.state()
		if first.EndReason != nil {
			t.Errorf("endReason = %s, want none", *first.EndReason)
		}
		want := &state.QueueLastStop{Reason: state.QueueStopProviderUnavailable, Detail: "planner unavailable: claude: logged out"}
		if !reflect.DeepEqual(first.LastStop, want) {
			t.Errorf("lastStop = %+v, want %+v", first.LastStop, want)
		}
		if first.Current != nil {
			t.Errorf("current = %+v, want none", first.Current)
		}
		if g1 := f.goal("G1"); g1.Status != "pending" || g1.StartedAt != nil {
			t.Errorf("G1 = %+v", g1)
		}
		if g2 := f.goal("G2"); g2.Status != "pending" {
			t.Errorf("G2 = %+v", g2)
		}
		if len(f.chains) != 0 {
			t.Errorf("%d chains, want 0", len(f.chains))
		}
		if _, err := f.queue(context.Background(), nil); err == nil ||
			!strings.Contains(err.Error(), "queue "+first.QueueID+" is unfinished") {
			t.Errorf("err = %v, want it to say the queue is unfinished", err)
		}

		resumed, err := f.queue(context.Background(), func(o *QueueOptions) { o.Resume = true })
		if err != nil {
			t.Fatal(err)
		}

		if resumed.QueueID != first.QueueID || resumed.Reason != "no_pending" {
			t.Fatalf("resumed = %+v", resumed)
		}
		queues, err := state.ReadQueues(f.cwd)
		if err != nil {
			t.Fatal(err)
		}
		if len(queues) != 1 {
			t.Errorf("%d queues, want 1", len(queues))
		}
		if f.state().LastStop != nil {
			t.Errorf("lastStop = %+v, want none", f.state().LastStop)
		}
		var statuses []plan.GoalStatus
		for _, g := range f.state().Goals {
			statuses = append(statuses, g.Status)
		}
		if !reflect.DeepEqual(statuses, []plan.GoalStatus{"done", "done"}) {
			t.Errorf("statuses = %v", statuses)
		}
		if !f.isAncestor(deref(f.goal("G1").FinalBranch), f.chainOf("G2").BaseCommit) {
			t.Error("G1's final branch is not an ancestor of G2's plan commit")
		}
		f.expectCheckoutUntouched()
	})
}
