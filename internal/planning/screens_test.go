package planning

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/plan"
)

func TestPlanPromptWithScreens(t *testing.T) {
	const reply = "Reply with ONLY the JSON plan"
	answers := []Answer{{Question: "q", Answer: "a"}}
	plain := PlanPrompt("g", answers, "broken", "the spec")

	t.Run("is PlanPrompt without gates", func(t *testing.T) {
		for _, screens := range []Screens{{}, {Design: true}} {
			if got := PlanPromptWithScreens("g", answers, "broken", "the spec", screens); got != plain {
				t.Errorf("%+v changes the prompt:\n%s", screens, got)
			}
		}
	})

	for _, tc := range []struct {
		name         string
		design       bool
		want, forbid []string
	}{
		{"with a design reviewer", true,
			[]string{"should be `kind: design`", "ending in `/`", "tests and lockfiles", "At least one criterion", "`review: false` is not allowed",
				"other directories stays an ordinary task", designExample},
			[]string{"no configured agent can review"}},
		{"without one", false,
			[]string{"All UI work is ordinary tasks, with the statements in `acceptance`", "Do not use\n  `kind: design`: no configured agent can review"},
			[]string{designExample, "should be `kind: design`"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := PlanPromptWithScreens("g", answers, "broken", "the spec", Screens{Gates: []string{"screens", "e2e"}, Design: tc.design})
			before, format, _ := strings.Cut(plain, reply)
			section, ok := strings.CutPrefix(got, before)
			if !ok {
				t.Fatalf("what comes before the section changed:\n%s", got)
			}
			section, ok = strings.CutSuffix(section, reply+format)
			if !ok {
				t.Fatalf("the reply format is not last:\n%s", got)
			}
			for _, want := range append(tc.want, "`screens`, `e2e`", "leaves a page that renders", "`gates` field",
				"changes what a user sees", screenStatement) {
				if !strings.Contains(section, want) {
					t.Errorf("no %q in:\n%s", want, section)
				}
			}
			for _, forbid := range tc.forbid {
				if strings.Contains(section, forbid) {
					t.Errorf("%q in:\n%s", forbid, section)
				}
			}
		})
	}
}

func TestDesignExampleIsAValidTask(t *testing.T) {
	var raw any
	if err := json.Unmarshal([]byte(`{"version":1,"goal":"g","tasks":[`+designExample+`]}`), &raw); err != nil {
		t.Fatal(err)
	}
	p, issues := plan.ParsePlan(raw)
	if len(issues) > 0 {
		t.Fatalf("issues: %v", issues)
	}
	if task := p.Tasks[0]; task.Kind != plan.KindDesign || !strings.HasSuffix(task.Output, "/") || len(task.Criteria) == 0 {
		t.Errorf("task = %+v", task)
	}
}

func TestGeneratePlanKeepsTheScreensInARepairRound(t *testing.T) {
	planner := stubPlanner([]string{"not json", validPlan}, true)
	screens := Screens{Gates: []string{"screens"}, Design: true}
	if _, err := GeneratePlan(context.Background(), planner, GenerateOptions{Goal: "g", Cwd: t.TempDir(), Screens: screens}); err != nil {
		t.Fatal(err)
	}
	if len(planner.prompts) != 2 || !strings.Contains(planner.prompts[1], "previous attempt was rejected") {
		t.Fatalf("no repair round: %q", planner.prompts)
	}
	for i, prompt := range planner.prompts {
		if !strings.Contains(prompt, screens.section()) {
			t.Errorf("prompt %d has no section:\n%s", i+1, prompt)
		}
	}
}

func TestDetectScreens(t *testing.T) {
	parse := func(reviewer obj, outputs ...any) *config.Config {
		agents := obj{"builder": obj{"provider": "claude"}}
		if reviewer != nil {
			agents["reviewer"] = reviewer
		}
		gate := obj{"name": "screens", "run": "snap"}
		if len(outputs) > 0 {
			gate["outputs"] = outputs
		}
		cfg := mustConfig(t, obj{"agents": agents, "policy": obj{"review": reviewer != nil},
			"gates": arr(obj{"name": "unit", "run": "test"}, gate)})
		return &cfg
	}
	claude := obj{"provider": "claude", "model": "opus"}

	for _, tc := range []struct {
		name   string
		cfg    *config.Config
		broken bool
		cancel bool
		want   Screens
		probed bool
	}{
		{name: "no config"},
		{name: "no outputs", cfg: parse(claude)},
		{name: "outputs that are no images", cfg: parse(claude, "cover/*.html")},
		{name: "a reviewer that sees", cfg: parse(claude, ".shots/*.png"), want: Screens{Gates: []string{"screens"}, Design: true}, probed: true},
		{name: "no reviewer", cfg: parse(nil, ".shots/*.png"), want: Screens{Gates: []string{"screens"}}, probed: true},
		{name: "a CLI that does not work", cfg: parse(claude, ".shots/*.png"), broken: true, want: Screens{Gates: []string{"screens"}}, probed: true},
		{name: "stopped during the detection", cfg: parse(claude, ".shots/*.png"), cancel: true, want: Screens{Gates: []string{"screens"}}, probed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			calls := 0
			got := DetectScreens(ctx, tc.cfg, func(context.Context, string, ...string) (string, error) {
				calls++
				if tc.cancel {
					cancel()
				}
				if tc.broken {
					return "", errors.New("not found")
				}
				return "2.1.354\n", nil
			})
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("screens = %+v, want %+v", got, tc.want)
			}
			if (calls > 0) != tc.probed {
				t.Errorf("%d probes", calls)
			}
		})
	}
}
