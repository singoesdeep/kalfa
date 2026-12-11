package queue

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/singoesdeep/kalfa/internal/auto"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/gc"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
)

// The cases of tests/queue-engine.test.ts from line 305 to the end,
// including the 'with isolation.gc.auto' describe block.

// planPath is join(root, '.kalfa-worktrees', 'repo', `${queueId}-${goalId}-plan`).
func (f *queueFixture) planPath(queueID, goalID string) string {
	return filepath.Join(f.root, ".kalfa-worktrees", "repo", queueID+"-"+goalID+"-plan")
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (f *queueFixture) readFile(path string) string {
	f.t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(data)
}

func (f *queueFixture) statuses() []plan.GoalStatus {
	var out []plan.GoalStatus
	for _, g := range f.state().Goals {
		out = append(out, g.Status)
	}
	return out
}

func (f *queueFixture) chainCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.chains)
}

var bothDone = []plan.GoalStatus{"done", "done"}

// loggedOut is planner({ G1: () => ({ kind: 'unavailable', fatal: true, reason: 'logged out', costUsd: 0 }) }).
func (f *queueFixture) loggedOut(o *QueueOptions) {
	o.PlanGoal = f.planner(map[string]func(PlanGoalOptions) GoalPlanOutcome{
		"G1": func(PlanGoalOptions) GoalPlanOutcome {
			return GoalPlanOutcome{Kind: OutcomeUnavailable, Fatal: true, Reason: "logged out"}
		},
	})
}

// crashingPlanner is planner({ G1: () => { throw new Error('planner crashed'); } }).
func (f *queueFixture) crashingPlanner(o *QueueOptions) {
	inner := f.planner(nil)
	o.PlanGoal = func(ctx context.Context, opts PlanGoalOptions) (GoalPlanOutcome, error) {
		if opts.Goal.ID == "G1" {
			if _, err := inner(ctx, opts); err != nil {
				return GoalPlanOutcome{}, err
			}
			return GoalPlanOutcome{}, errors.New("planner crashed")
		}
		return inner(ctx, opts)
	}
}

func expectErrContains(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want it to contain %q", err, want)
	}
}

func resume(o *QueueOptions) { o.Resume = true }

// The subtests run in parallel, as TestKalfaAutoQueue's do.
func TestKalfaAutoQueuePlanningResumeBudgetsGc(t *testing.T) {
	t.Run("refuses a planning path it does not own and never deletes what is there", func(t *testing.T) {
		t.Parallel()
		f := newEngineFixture(t)
		if _, err := f.queue(context.Background(), f.loggedOut); err != nil {
			t.Fatal(err)
		}
		// Something that is not a worktree of this repo sits where G1 would be planned.
		occupied := f.planPath(f.state().QueueID, "G1")
		if err := os.MkdirAll(filepath.Join(occupied, "keep"), 0o755); err != nil {
			t.Fatal(err)
		}
		f.writeFile(filepath.Join(occupied, "keep", "notes.txt"), "mine\n")

		_, err := f.queue(context.Background(), resume)
		expectErrContains(t, err, "refusing to create the planning worktree")

		if got := f.readFile(filepath.Join(occupied, "keep", "notes.txt")); got != "mine\n" {
			t.Errorf("notes.txt = %q", got)
		}
		if n := f.chainCount(); n != 0 {
			t.Errorf("%d chains, want 0", n)
		}
		if e := f.state().EndReason; e != nil {
			t.Errorf("endReason = %s, want none", *e)
		}
		f.expectCheckoutUntouched()

		// Once the path is free, the queue resumes normally.
		if err := os.RemoveAll(occupied); err != nil {
			t.Fatal(err)
		}
		resumed, err := f.queue(context.Background(), resume)
		if err != nil {
			t.Fatal(err)
		}
		if resumed.Reason != "no_pending" {
			t.Errorf("reason = %s", resumed.Reason)
		}
		if got := f.statuses(); !reflect.DeepEqual(got, bothDone) {
			t.Errorf("statuses = %v", got)
		}
	})

	t.Run("never writes the plan through a link the planner left in the planning worktree", func(t *testing.T) {
		t.Parallel()
		f := newEngineFixture(t)
		target := filepath.Join(f.cwd, "seed.txt")
		result, err := f.queue(context.Background(), func(o *QueueOptions) {
			o.PlanGoal = f.planner(map[string]func(PlanGoalOptions) GoalPlanOutcome{
				"G1": func(opts PlanGoalOptions) GoalPlanOutcome {
					// A hard link needs no privilege on Windows; a write through it would land in the checkout.
					if err := os.Link(target, filepath.Join(opts.Cwd, "kalfa.plan.json")); err != nil {
						t.Error(err)
					}
					return planned(t, opts)
				},
			})
		})
		if err != nil {
			t.Fatal(err)
		}

		if got := f.readFile(target); got != "seed\n" {
			t.Errorf("seed.txt = %q", got)
		}
		g1 := f.goal("G1")
		if g1.Status != "failed" {
			t.Errorf("G1 = %+v", g1)
		}
		if !regexp.MustCompile(`could not write the plan`).MatchString(deref(g1.Reason)) {
			t.Errorf("G1 reason = %q", deref(g1.Reason))
		}
		if g2 := f.goal("G2"); g2.Status != "done" {
			t.Errorf("G2 = %+v", g2)
		}
		if result.Reason != "no_pending" {
			t.Errorf("reason = %s", result.Reason)
		}
		f.expectCheckoutUntouched()
	})

	t.Run("stops resumably when a chain is interrupted, and --resume continues that chain", func(t *testing.T) {
		t.Parallel()
		f := newEngineFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		f.beforeBuild = cancel
		stopped, err := f.queue(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}

		if stopped.Reason != "interrupted" || !stopped.Resumable {
			t.Fatalf("stopped = %+v", stopped)
		}
		first := f.state()
		if first.LastStop == nil || first.LastStop.Reason != "interrupted" {
			t.Errorf("lastStop = %+v", first.LastStop)
		}
		if first.Current == nil || first.Current.GoalID != "G1" || first.Current.Phase != "running" || first.Current.ChainID == nil {
			t.Fatalf("current = %+v", first.Current)
		}
		chainID := *first.Current.ChainID
		chains, err := state.ReadChains(f.cwd, state.StateDir)
		if err != nil {
			t.Fatal(err)
		}
		var found *state.ChainState
		for i := range chains {
			if chains[i].ChainID == chainID {
				found = &chains[i]
			}
		}
		if found == nil {
			t.Fatalf("no chain %s", chainID)
		}
		if found.EndReason != nil {
			t.Errorf("chain endReason = %v, want none", *found.EndReason)
		}
		if g1 := f.goal("G1"); g1.Status != "running" || deref(g1.ChainID) != chainID {
			t.Errorf("G1 = %+v", g1)
		}
		// The planning worktree stays while its chain can still resume.
		if !exists(f.planPath(first.QueueID, "G1")) {
			t.Error("the planning worktree of G1 is gone")
		}

		f.mu.Lock()
		f.beforeBuild = nil
		f.chains = nil
		f.mu.Unlock()
		resumed, err := f.queue(context.Background(), resume)
		if err != nil {
			t.Fatal(err)
		}

		if resumed.Reason != "no_pending" {
			t.Fatalf("reason = %s", resumed.Reason)
		}
		if len(f.chains) == 0 || !f.chains[0].Resume {
			t.Errorf("the first chain does not resume: %+v", f.chains)
		}
		if g1 := f.goal("G1"); g1.Status != "done" || deref(g1.ChainID) != chainID || deref(g1.EndReason) != "converged" {
			t.Errorf("G1 = %+v", g1)
		}
		if g2 := f.goal("G2"); g2.Status != "done" {
			t.Errorf("G2 = %+v", g2)
		}
		if !f.isAncestor(deref(f.goal("G1").FinalBranch), f.chainOf("G2").BaseCommit) {
			t.Error("G1's final branch is not an ancestor of G2's plan commit")
		}
		if exists(f.planPath(first.QueueID, "G1")) {
			t.Error("the planning worktree of G1 is still there")
		}
		f.expectCheckoutUntouched()
	})

	t.Run("replans a goal whose planning was interrupted when the queue resumes", func(t *testing.T) {
		t.Parallel()
		f := newEngineFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		stopped, err := f.queue(ctx, func(o *QueueOptions) {
			o.PlanGoal = f.planner(map[string]func(PlanGoalOptions) GoalPlanOutcome{
				"G1": func(opts PlanGoalOptions) GoalPlanOutcome { cancel(); return planned(t, opts) },
			})
		})
		if err != nil {
			t.Fatal(err)
		}

		if stopped.Reason != "interrupted" || !stopped.Resumable {
			t.Fatalf("stopped = %+v", stopped)
		}
		first := f.state()
		if want := (&state.QueueCurrent{GoalID: "G1", Phase: "planning", PlanCostUsd: ref(0.5)}); !reflect.DeepEqual(first.Current, want) {
			t.Errorf("current = %+v, want %+v", first.Current, want)
		}
		if g1 := f.goal("G1"); g1.Status != "running" {
			t.Errorf("G1 = %+v", g1)
		}
		if n := f.chainCount(); n != 0 {
			t.Errorf("%d chains, want 0", n)
		}
		worktree := f.planPath(first.QueueID, "G1")
		if exists(worktree) {
			t.Error("the planning worktree of G1 is still there")
		}

		resumed, err := f.queue(context.Background(), resume)
		if err != nil {
			t.Fatal(err)
		}

		if resumed.Reason != "no_pending" {
			t.Fatalf("reason = %s", resumed.Reason)
		}
		g1 := f.goal("G1")
		// expect.closeTo(1.01, 5): within 0.5e-5.
		if g1.Status != "done" || g1.CostUSD == nil || math.Abs(*g1.CostUSD-1.01) >= 0.5e-5 {
			t.Errorf("G1 = %+v (cost %v)", g1, g1.CostUSD)
		}
		g2 := f.goal("G2")
		if g2.Status != "done" {
			t.Errorf("G2 = %+v", g2)
		}
		closeTo(t, f.state().CostUsd, *g1.CostUSD+*g2.CostUSD)
		if exists(worktree) {
			t.Error("the planning worktree of G1 is still there")
		}
		f.expectCheckoutUntouched()
	})

	t.Run("removes its own leftover planning worktree after a crash and replans", func(t *testing.T) {
		t.Parallel()
		f := newEngineFixture(t)
		_, err := f.queue(context.Background(), f.crashingPlanner)
		expectErrContains(t, err, "planner crashed")

		first := f.state()
		if first.Current == nil || first.Current.GoalID != "G1" || first.Current.Phase != "planning" {
			t.Fatalf("current = %+v", first.Current)
		}
		worktree := f.planPath(first.QueueID, "G1")
		// The queue's own planning worktree is left behind, as a crash would leave it.
		if !exists(worktree) {
			t.Fatal("the planning worktree of G1 is gone")
		}

		resumed, err := f.queue(context.Background(), resume)
		if err != nil {
			t.Fatal(err)
		}

		if resumed.Reason != "no_pending" {
			t.Fatalf("reason = %s", resumed.Reason)
		}
		if got := f.statuses(); !reflect.DeepEqual(got, bothDone) {
			t.Errorf("statuses = %v", got)
		}
		if f.plannedOn["G1"] != f.head {
			t.Errorf("G1 planned on %s, want %s", f.plannedOn["G1"], f.head)
		}
		if exists(worktree) {
			t.Error("the planning worktree of G1 is still there")
		}
		f.expectCheckoutUntouched()
	})

	t.Run("never removes a dirty user worktree on a named branch at the planning path", func(t *testing.T) {
		t.Parallel()
		f := newEngineFixture(t)
		if _, err := f.queue(context.Background(), f.loggedOut); err != nil {
			t.Fatal(err)
		}
		worktree := f.planPath(f.state().QueueID, "G1")
		f.git("worktree", "add", "-b", "user-work", worktree, f.head)
		f.writeFile(filepath.Join(worktree, "wip.txt"), "uncommitted\n")

		_, err := f.queue(context.Background(), resume)
		expectErrContains(t, err, "refusing to create the planning worktree")

		if got := f.readFile(filepath.Join(worktree, "wip.txt")); got != "uncommitted\n" {
			t.Errorf("wip.txt = %q", got)
		}
		if got := f.git("-C", worktree, "branch", "--show-current"); got != "user-work" {
			t.Errorf("branch = %q", got)
		}
		if got := f.git("worktree", "list", "--porcelain"); !strings.Contains(got, "branch refs/heads/user-work") {
			t.Errorf("worktree list:\n%s", got)
		}
		if n := f.chainCount(); n != 0 {
			t.Errorf("%d chains, want 0", n)
		}
		if g1 := f.goal("G1"); g1.Status != "running" {
			t.Errorf("G1 = %+v", g1)
		}
		if e := f.state().EndReason; e != nil {
			t.Errorf("endReason = %s, want none", *e)
		}
		f.expectCheckoutUntouched()
	})

	t.Run("never removes a user worktree that replaced its own leftover at the planning path", func(t *testing.T) {
		t.Parallel()
		f := newEngineFixture(t)
		_, err := f.queue(context.Background(), f.crashingPlanner)
		expectErrContains(t, err, "planner crashed")
		worktree := f.planPath(f.state().QueueID, "G1")
		if !exists(worktree) {
			t.Fatal("the planning worktree of G1 is gone")
		}
		// The user clears the queue's leftover and puts a worktree of their own in its place.
		f.git("worktree", "remove", "--force", worktree)
		f.git("worktree", "add", "--detach", worktree, f.head)
		f.writeFile(filepath.Join(worktree, "wip.txt"), "uncommitted\n")

		_, err = f.queue(context.Background(), resume)
		expectErrContains(t, err, "refusing to create the planning worktree")

		if got := f.readFile(filepath.Join(worktree, "wip.txt")); got != "uncommitted\n" {
			t.Errorf("wip.txt = %q", got)
		}
		top := f.git("-C", worktree, "rev-parse", "--show-toplevel")
		if got := f.git("worktree", "list", "--porcelain"); !strings.Contains(got, "worktree "+top) {
			t.Errorf("worktree list lacks %s:\n%s", top, got)
		}
		if n := f.chainCount(); n != 0 {
			t.Errorf("%d chains, want 0", n)
		}
		f.expectCheckoutUntouched()
	})

	t.Run("stops after --max-goals 1", func(t *testing.T) {
		t.Parallel()
		f := newEngineFixture(t)
		result, err := f.queue(context.Background(), func(o *QueueOptions) { o.MaxGoals = ref(1) })
		if err != nil {
			t.Fatal(err)
		}

		if result.Reason != "max_goals" {
			t.Fatalf("reason = %s", result.Reason)
		}
		saved := f.state()
		if saved.EndReason == nil || *saved.EndReason != "max_goals" || saved.MaxGoals == nil || *saved.MaxGoals != 1 {
			t.Errorf("state = %+v", saved)
		}
		if g1 := f.goal("G1"); g1.Status != "done" {
			t.Errorf("G1 = %+v", g1)
		}
		if g2 := f.goal("G2"); g2.Status != "pending" {
			t.Errorf("G2 = %+v", g2)
		}
		if !reflect.DeepEqual(saved.FinalBranch, f.goal("G1").FinalBranch) {
			t.Errorf("finalBranch = %v, want %v", saved.FinalBranch, f.goal("G1").FinalBranch)
		}
		f.expectCheckoutUntouched()
	})

	t.Run("stops on --max-cost and gives each chain only what is left of the budget", func(t *testing.T) {
		t.Parallel()
		f := newEngineFixture(t)
		// Planning costs 0.5 and each chain's builder 0.01.
		result, err := f.queue(context.Background(), func(o *QueueOptions) { o.MaxCostUsd = ref(0.505) })
		if err != nil {
			t.Fatal(err)
		}

		if result.Reason != "cost" {
			t.Fatalf("reason = %s", result.Reason)
		}
		if g1 := f.goal("G1"); g1.Status != "done" {
			t.Errorf("G1 = %+v", g1)
		}
		if g2 := f.goal("G2"); g2.Status != "pending" {
			t.Errorf("G2 = %+v", g2)
		}
		// Planning G1 spent 0.5 of 0.505 before its chain started.
		if len(f.chains) == 0 || f.chains[0].Settings == nil || f.chains[0].Settings.MaxCostUsd == nil {
			t.Fatalf("the first chain has no max_cost_usd: %+v", f.chains)
		}
		closeTo(t, *f.chains[0].Settings.MaxCostUsd, 0.005)
		if got := f.state().CostUsd; got < 0.505 {
			t.Errorf("costUsd = %v, want at least 0.505", got)
		}
		if len(f.chains) != 1 {
			t.Errorf("%d chains, want 1", len(f.chains))
		}
	})

	t.Run("runs a hand-made plan that has not run first, and stacks the first goal on it", func(t *testing.T) {
		t.Parallel()
		f := newEngineFixture(t)
		f.writeFile(filepath.Join(f.cwd, "kalfa.plan.json"), `{"version":1,"goal":"Hand-made","tasks":[{"id":"T1","title":"Seed"}]}`)
		f.git("add", "kalfa.plan.json")
		f.git("commit", "-qm", "hand-made plan")
		f.head = f.git("rev-parse", "HEAD")

		if _, err := f.queue(context.Background(), func(o *QueueOptions) { o.MaxGoals = ref(1) }); err != nil {
			t.Fatal(err)
		}

		initial := f.state().InitialPlan
		if initial == nil || initial.EndReason != "converged" {
			t.Fatalf("initialPlan = %+v", initial)
		}
		if len(f.chains) == 0 || f.chains[0].StartPoint != nil {
			t.Errorf("the first chain has a start point: %+v", f.chains)
		}
		if got := f.git("rev-parse", deref(initial.FinalBranch)); f.plannedOn["G1"] != got {
			t.Errorf("G1 planned on %s, want %s", f.plannedOn["G1"], got)
		}
		if !f.isAncestor(deref(initial.FinalBranch), f.chainOf("G1").BaseCommit) {
			t.Error("the initial plan's final branch is not an ancestor of G1's plan commit")
		}

		// The plan has now run, so a second queue starts straight with the goals.
		f.chains = nil
		if _, err := f.queue(context.Background(), func(o *QueueOptions) { o.MaxGoals = ref(1) }); err != nil {
			t.Fatal(err)
		}
		if p := f.state().InitialPlan; p != nil {
			t.Errorf("initialPlan = %+v, want none", p)
		}
		if len(f.chains) == 0 || f.chains[0].StartPoint == nil {
			t.Errorf("the first chain has no start point: %+v", f.chains)
		}
	})

	t.Run("with isolation.gc.auto", func(t *testing.T) {
		t.Parallel()
		// Worktrees are kept at chain end (isolation.keep), so only gc can remove them.
		gcConfig := func(t *testing.T) config.Config {
			t.Helper()
			cfg, issues := config.Parse(map[string]any{
				"agents": map[string]any{
					"builder": map[string]any{"provider": "claude"}, "reviewer": map[string]any{"provider": "claude"},
				},
				"isolation": map[string]any{"mode": "worktree", "keep": true, "gc": map[string]any{"auto": true, "keep": 0}},
				"policy":    map[string]any{"review": true, "blocking_severity": "blocker"},
			})
			if len(issues) > 0 {
				t.Fatalf("config does not parse: %v", issues)
			}
			return cfg
		}
		worktreeOf := func(f *queueFixture, id string) string { return f.chainOf(id).Runs[0].Worktree }

		t.Run("removes the queue's worktrees only at queue end, after REPORT.md, and chain-end gc spares earlier goals", func(t *testing.T) {
			t.Parallel()
			f := newEngineFixture(t)
			// The gc seams only record: RunAutopilot and RunQueue turn anything a
			// collection returns as an error into a warning, so an assertion there
			// would vanish.
			var mu sync.Mutex
			var calls []string
			// At each chain-end gc, after it ran: does every goal that has a chain
			// still have its worktree?
			var sparedAtChainEnd []bool
			chainGc := func(cwd string, isolation config.Isolation, opts gc.Options) (gc.GcTotals, error) {
				totals, err := gc.CollectGarbage(cwd, isolation, opts)
				if err != nil {
					return totals, err
				}
				queueState := f.state()
				current := "undefined"
				if queueState.Current != nil {
					current = queueState.Current.GoalID
				}
				spared := true
				for _, candidate := range queueState.Goals {
					if candidate.ChainID != nil && !exists(worktreeOf(f, candidate.ID)) {
						spared = false
					}
				}
				mu.Lock()
				calls = append(calls, "chain "+current)
				sparedAtChainEnd = append(sparedAtChainEnd, spared)
				mu.Unlock()
				return totals, err
			}
			type atGc struct {
				endReason string
				report    bool
				g1        bool
			}
			var atQueueGc *atGc
			queueGc := func(cwd string, isolation config.Isolation, opts gc.Options) (gc.GcTotals, error) {
				mu.Lock()
				calls = append(calls, "queue")
				mu.Unlock()
				s := f.state()
				at := atGc{
					report: exists(filepath.Join(f.cwd, ".kalfa", "queue", s.QueueID, "REPORT.md")),
					g1:     exists(worktreeOf(f, "G1")),
				}
				if s.EndReason != nil {
					at.endReason = string(*s.EndReason)
				}
				atQueueGc = &at
				return gc.CollectGarbage(cwd, isolation, opts)
			}

			result, err := f.queue(context.Background(), func(o *QueueOptions) {
				o.Config = gcConfig(t)
				o.RunChain = func(ctx context.Context, opts auto.Options) (auto.AutoSummary, error) {
					opts.CollectGarbage = chainGc
					return f.runChain(ctx, opts)
				}
				o.CollectGarbage = queueGc
			})
			if err != nil {
				t.Fatal(err)
			}

			if result.Reason != "no_pending" || result.Resumable {
				t.Fatalf("result = %+v", result)
			}
			if want := []string{"chain G1", "chain G2", "queue"}; !reflect.DeepEqual(calls, want) {
				t.Errorf("calls = %q, want %q", calls, want)
			}
			if want := []bool{true, true}; !reflect.DeepEqual(sparedAtChainEnd, want) {
				t.Errorf("spared at chain end = %v, want %v", sparedAtChainEnd, want)
			}
			if want := (&atGc{endReason: "no_pending", report: true, g1: true}); !reflect.DeepEqual(atQueueGc, want) {
				t.Errorf("at queue gc = %+v, want %+v", atQueueGc, want)
			}
			// G1's run is now an ordinary finished run; G2's is the current run and stays.
			if exists(worktreeOf(f, "G1")) {
				t.Error("G1's worktree is still there")
			}
			if !exists(worktreeOf(f, "G2")) {
				t.Error("G2's worktree is gone")
			}
			if f.git("branch", "--list", deref(f.goal("G1").FinalBranch)) == "" {
				t.Error("G1's final branch is gone")
			}
			if output := f.output.String(); !regexp.MustCompile(`gc: removed 1 worktrees, freed .+\nQueue report: `).MatchString(output) {
				t.Errorf("output lacks the gc line before the report line:\n%s", output)
			}
		})

		t.Run("reports a failed queue-end gc as a warning and still ends the queue", func(t *testing.T) {
			t.Parallel()
			f := newEngineFixture(t)
			result, err := f.queue(context.Background(), func(o *QueueOptions) {
				o.Config = gcConfig(t)
				o.CollectGarbage = func(string, config.Isolation, gc.Options) (gc.GcTotals, error) {
					return gc.GcTotals{}, errors.New("disk on fire")
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			if result.Reason != "no_pending" || result.Resumable {
				t.Fatalf("result = %+v", result)
			}
			if e := f.state().EndReason; e == nil || *e != "no_pending" {
				t.Errorf("endReason = %v", e)
			}
			output := f.output.String()
			if !strings.Contains(output, "kalfa: warning: gc failed: disk on fire\n") {
				t.Errorf("output lacks the warning:\n%s", output)
			}
			if !strings.Contains(output, "Queue report: ") {
				t.Errorf("output lacks the report line:\n%s", output)
			}
		})

		t.Run("does not collect when the queue stops resumably", func(t *testing.T) {
			t.Parallel()
			f := newEngineFixture(t)
			collected := 0
			result, err := f.queue(context.Background(), func(o *QueueOptions) {
				o.Config = gcConfig(t)
				o.PlanGoal = f.planner(map[string]func(PlanGoalOptions) GoalPlanOutcome{
					"G1": func(PlanGoalOptions) GoalPlanOutcome {
						return GoalPlanOutcome{Kind: OutcomeUnavailable, Fatal: true, Reason: "planner unavailable: claude: down", Attempts: 1}
					},
				})
				o.CollectGarbage = func(cwd string, isolation config.Isolation, opts gc.Options) (gc.GcTotals, error) {
					collected++
					return gc.CollectGarbage(cwd, isolation, opts)
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			if !result.Resumable {
				t.Errorf("result = %+v, want resumable", result)
			}
			if collected != 0 {
				t.Errorf("collected %d times, want 0", collected)
			}
		})
	})
}
