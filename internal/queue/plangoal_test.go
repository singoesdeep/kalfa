package queue

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/types"
)

// Ported from tests/queue-plan-goal.test.ts. cwd is t.TempDir, the test
// file's mkdtempSync in beforeEach.

func planGoalT(t *testing.T, opts PlanGoalOptions) GoalPlanOutcome {
	t.Helper()
	outcome, err := PlanGoal(context.Background(), opts)
	if err != nil {
		t.Fatalf("PlanGoal: %v", err)
	}
	return outcome
}

func wantOutcome(t *testing.T, got, want GoalPlanOutcome) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("outcome = %+v, want %+v", got, want)
	}
}

func wantPrompts(t *testing.T, s *stub, n int) {
	t.Helper()
	if len(s.prompts) != n {
		t.Fatalf("planner invoked %d times, want %d", len(s.prompts), n)
	}
}

func TestPlanGoal(t *testing.T) {
	config := testConfig(t)

	t.Run("plans a goal from a valid reply, with the configured planner and no interview", func(t *testing.T) {
		cwd := t.TempDir()
		s := stubPlanner([]string{validPlan}, nil)
		outcome := planGoalT(t, PlanGoalOptions{Goal: goal(nil), Cwd: cwd, Config: config, MakePlanner: s.make})

		closeTo(t, outcome.CostUsd, 0.05)
		outcome.CostUsd = 0.05
		p := parsedValidPlan(t)
		wantOutcome(t, outcome, GoalPlanOutcome{Kind: "planned", Plan: &p, CostUsd: 0.05, Attempts: 1})
		if len(s.agents) != 1 {
			t.Fatalf("agents = %d, want 1", len(s.agents))
		}
		if s.agents[0].Provider != "codex" {
			t.Fatalf("provider = %q", s.agents[0].Provider)
		}
		if s.agents[0].Model == nil || *s.agents[0].Model != "p-model" {
			t.Fatalf("model = %v", s.agents[0].Model)
		}
		if s.agents[0].Sandbox != "read-only" {
			t.Fatalf("sandbox = %q", s.agents[0].Sandbox)
		}
		wantPrompts(t, s, 1)
		if !strings.Contains(s.prompts[0], "Add kalfa gc") {
			t.Fatalf("prompt lacks the goal:\n%s", s.prompts[0])
		}
		if strings.Contains(s.prompts[0], "Ask only about things that") {
			t.Fatalf("prompt has the interview:\n%s", s.prompts[0])
		}
		if strings.Contains(s.prompts[0], "Answers you were given") {
			t.Fatalf("prompt has answers:\n%s", s.prompts[0])
		}
	})

	t.Run("is invalid after three replies that never validate", func(t *testing.T) {
		cwd := t.TempDir()
		s := stubPlanner([]string{"not json", `{"version":1}`, "still nothing"}, nil)
		outcome := planGoalT(t, PlanGoalOptions{Goal: goal(nil), Cwd: cwd, Config: config, MakePlanner: s.make})

		if outcome.Kind != "invalid" {
			t.Fatalf("kind = %q, want invalid", outcome.Kind)
		}
		if !strings.Contains(outcome.Reason, "did not produce a valid plan") {
			t.Fatalf("reason = %q", outcome.Reason)
		}
		closeTo(t, outcome.CostUsd, 0.15)
		wantPrompts(t, s, 3)
		for _, prompt := range s.prompts {
			if strings.Contains(prompt, "Ask only about things that") {
				t.Fatalf("prompt has the interview:\n%s", prompt)
			}
		}
	})

	t.Run("is unavailable and fatal on a fatal provider failure, after one invoke", func(t *testing.T) {
		cwd := t.TempDir()
		s := stubPlanner([]string{""}, &types.ProviderFailure{Kind: "fatal", Message: "Not logged in"})
		outcome := planGoalT(t, PlanGoalOptions{Goal: goal(nil), Cwd: cwd, Config: config, MakePlanner: s.make})

		closeTo(t, outcome.CostUsd, 0.05)
		outcome.CostUsd = 0.05
		wantOutcome(t, outcome, GoalPlanOutcome{
			Kind:    "unavailable",
			Fatal:   true,
			Reason:  "planner unavailable: claude: Not logged in",
			CostUsd: 0.05,
		})
		wantPrompts(t, s, 1)
	})

	t.Run("is unavailable and not fatal on a transient provider failure", func(t *testing.T) {
		cwd := t.TempDir()
		s := stubPlanner([]string{""}, &types.ProviderFailure{Kind: "transient", Message: "rate limit"})
		outcome := planGoalT(t, PlanGoalOptions{Goal: goal(nil), Cwd: cwd, Config: config, MakePlanner: s.make})

		if outcome.Kind != "unavailable" {
			t.Fatalf("kind = %q, want unavailable", outcome.Kind)
		}
		if outcome.Fatal {
			t.Fatal("fatal = true, want false")
		}
		if outcome.Reason != "planner unavailable: claude: rate limit" {
			t.Fatalf("reason = %q", outcome.Reason)
		}
		wantPrompts(t, s, 1)
	})

	t.Run("names the goal's spec in the prompt and includes its text", func(t *testing.T) {
		cwd := t.TempDir()
		if err := os.Mkdir(filepath.Join(cwd, "docs"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cwd, "docs", "G.md"), []byte("# GC\n\nNon-goal: no remote cleanup.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		s := stubPlanner([]string{validPlan}, nil)
		outcome := planGoalT(t, PlanGoalOptions{Goal: goal(ref("docs/G.md")), Cwd: cwd, Config: config, MakePlanner: s.make})

		if outcome.Kind != "planned" {
			t.Fatalf("kind = %q (%s), want planned", outcome.Kind, outcome.Reason)
		}
		want := "The document is docs/G.md in this repository; read it there as well.\n\n# GC\n\nNon-goal: no remote cleanup."
		if !strings.Contains(s.prompts[0], want) {
			t.Fatalf("prompt lacks the spec:\n%s", s.prompts[0])
		}
		if strings.Contains(s.prompts[0], "Ask only about things that") {
			t.Fatalf("prompt has the interview:\n%s", s.prompts[0])
		}
	})

	t.Run("fails a goal whose spec is missing without invoking the planner", func(t *testing.T) {
		cwd := t.TempDir()
		s := stubPlanner([]string{validPlan}, nil)
		outcome := planGoalT(t, PlanGoalOptions{Goal: goal(ref("docs/missing.md")), Cwd: cwd, Config: config, MakePlanner: s.make})

		wantOutcome(t, outcome, GoalPlanOutcome{
			Kind:    "invalid",
			Reason:  "spec docs/missing.md does not exist on the branch this goal builds on",
			CostUsd: 0,
		})
		wantPrompts(t, s, 0)
	})

	// it.each(['../outside.md', 'docs/../../outside.md']), its %s filled in.
	for _, spec := range []string{"../outside.md", "docs/../../outside.md"} {
		t.Run("fails a goal whose spec "+spec+" escapes the repository without invoking the planner", func(t *testing.T) {
			cwd := t.TempDir()
			s := stubPlanner([]string{validPlan}, nil)
			outcome := planGoalT(t, PlanGoalOptions{Goal: goal(ref(spec)), Cwd: cwd, Config: config, MakePlanner: s.make})

			wantOutcome(t, outcome, GoalPlanOutcome{Kind: "invalid", Reason: "spec " + spec + " is outside the repository", CostUsd: 0})
			wantPrompts(t, s, 0)
		})
	}

	t.Run("fails a goal whose spec is an absolute path outside the worktree", func(t *testing.T) {
		cwd := t.TempDir()
		elsewhere := t.TempDir()
		spec := filepath.Join(elsewhere, "abs.md")
		if err := os.WriteFile(spec, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		s := stubPlanner([]string{validPlan}, nil)
		outcome := planGoalT(t, PlanGoalOptions{Goal: goal(ref(spec)), Cwd: cwd, Config: config, MakePlanner: s.make})

		wantOutcome(t, outcome, GoalPlanOutcome{Kind: "invalid", Reason: "spec " + spec + " is outside the repository", CostUsd: 0})
		wantPrompts(t, s, 0)
	})

	t.Run("fails a goal whose spec is a directory link leading outside the worktree as outside, without invoking the planner", func(t *testing.T) {
		cwd := t.TempDir()
		elsewhere := t.TempDir()
		dirLink(t, elsewhere, filepath.Join(cwd, "docs"))
		s := stubPlanner([]string{validPlan}, nil)
		outcome := planGoalT(t, PlanGoalOptions{Goal: goal(ref("docs")), Cwd: cwd, Config: config, MakePlanner: s.make})

		wantOutcome(t, outcome, GoalPlanOutcome{Kind: "invalid", Reason: "spec docs is outside the repository", CostUsd: 0})
		wantPrompts(t, s, 0)
	})

	// Windows resolves the `..` in the link target lexically (the read, and realpathSync.native, both land
	// on the decoy inside the worktree), so the escape below exists only where the kernel follows links first.
	t.Run("fails a goal whose spec link climbs out through another link with .., and never reads the outside file", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("it.skipIf(process.platform === 'win32'): Windows resolves the link target's .. lexically")
		}
		cwd := t.TempDir()
		elsewhere := t.TempDir()
		if err := os.Mkdir(filepath.Join(elsewhere, "a"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(elsewhere, "secret.md"), []byte("OUTSIDE SECRET"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(cwd, "docs"), 0o755); err != nil {
			t.Fatal(err)
		}
		// docs/x leads to <elsewhere>/a, so the kernel reads docs/x/../secret.md as <elsewhere>/secret.md,
		// while a lexical resolve of the link target lands on the decoy docs/secret.md.
		if err := os.Symlink(filepath.Join(elsewhere, "a"), filepath.Join(cwd, "docs", "x")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cwd, "docs", "secret.md"), []byte("decoy"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("x/../secret.md", filepath.Join(cwd, "docs", "spec.md")); err != nil {
			t.Fatal(err)
		}
		s := stubPlanner([]string{validPlan}, nil)
		outcome := planGoalT(t, PlanGoalOptions{Goal: goal(ref("docs/spec.md")), Cwd: cwd, Config: config, MakePlanner: s.make})

		wantOutcome(t, outcome, GoalPlanOutcome{Kind: "invalid", Reason: "spec docs/spec.md is outside the repository", CostUsd: 0})
		wantPrompts(t, s, 0)
	})

	t.Run("accepts a root file whose name merely starts with two dots", func(t *testing.T) {
		cwd := t.TempDir()
		if err := os.WriteFile(filepath.Join(cwd, "..notes.md"), []byte("dotted"), 0o644); err != nil {
			t.Fatal(err)
		}
		s := stubPlanner([]string{validPlan}, nil)
		outcome := planGoalT(t, PlanGoalOptions{Goal: goal(ref("..notes.md")), Cwd: cwd, Config: config, MakePlanner: s.make})

		if outcome.Kind != "planned" {
			t.Fatalf("kind = %q (%s), want planned", outcome.Kind, outcome.Reason)
		}
		if !strings.Contains(s.prompts[0], "The document is ..notes.md in this repository") {
			t.Fatalf("prompt lacks the spec:\n%s", s.prompts[0])
		}
	})

	t.Run("writes no files into the planning worktree", func(t *testing.T) {
		cwd := t.TempDir()
		if err := os.Mkdir(filepath.Join(cwd, "docs"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cwd, "docs", "G.md"), []byte("spec"), 0o644); err != nil {
			t.Fatal(err)
		}
		s := stubPlanner([]string{"bad", "bad", "bad"}, nil)
		planGoalT(t, PlanGoalOptions{Goal: goal(ref("docs/G.md")), Cwd: cwd, Config: config, MakePlanner: s.make})
		planGoalT(t, PlanGoalOptions{Goal: goal(nil), Cwd: cwd, Config: config, MakePlanner: stubPlanner([]string{validPlan}, nil).make})

		got := listTree(t, cwd)
		want := []string{"docs", filepath.Join("docs", "G.md")}
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("tree = %q, want %q", got, want)
		}
	})
}

func TestPlanGoalTellsThePlannerAboutScreenshotGates(t *testing.T) {
	for _, tc := range []struct {
		name, output string
		want         bool
	}{
		{"a gate that declares images", ".shots/*.png", true},
		{"a gate that declares something else", "cover/*.html", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, issues := config.Parse(map[string]any{
				"agents": map[string]any{
					"builder":  map[string]any{"provider": "claude"},
					"reviewer": map[string]any{"provider": "claude", "model": "opus"},
				},
				"gates": []any{map[string]any{"name": "screens", "run": "snap", "outputs": []any{tc.output}}},
			})
			if len(issues) > 0 {
				t.Fatal(issues)
			}
			probes := 0
			s := stubPlanner([]string{validPlan}, nil)
			planGoalT(t, PlanGoalOptions{Goal: goal(nil), Cwd: t.TempDir(), Config: &cfg, MakePlanner: s.make,
				CapabilityProbe: func(ctx context.Context, binary string, args ...string) (string, error) {
					probes++
					return noImages(ctx, binary, args...)
				}})
			wantPrompts(t, s, 1)
			for _, text := range []string{"take screenshots after a task: `screens`", "should be `kind: design`"} {
				if strings.Contains(s.prompts[0], text) != tc.want {
					t.Errorf("%q in the prompt: want %v:\n%s", text, tc.want, s.prompts[0])
				}
			}
			if (probes > 0) != tc.want {
				t.Errorf("%d probes", probes)
			}
		})
	}
}
