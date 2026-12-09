package planning

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/types"
)

// Ported from tests/generate.test.ts and the configuredPlannerAgent and
// replanAgent describes of tests/planner-config.test.ts. The planners are
// scriptedPlanner (request_test.go); len(prompts) is the invoke count.

// stubPlanner is stubPlanner of tests/generate.test.ts: it replies with
// replies in turn, repeating the last, each run costing 0.05.
func stubPlanner(replies []string, ok bool) *scriptedPlanner {
	script := make([]func() types.AgentRun, len(replies))
	for i, text := range replies {
		script[i] = func() types.AgentRun {
			return types.AgentRun{Text: text, Ok: ok, CostUsd: 0.05, CostKnown: boolRef(true), DurationMs: 10}
		}
	}
	return &scriptedPlanner{script: script}
}

func mustJSON(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(data)
}

var validPlan = mustJSON(obj{
	"version": 1,
	"goal":    "do the thing",
	"tasks":   arr(obj{"id": "T1", "title": "first", "details": "d", "deps": []any{}, "files": []any{}, "acceptance": arr("a")}),
})

// closeTo is toBeCloseTo with its default precision of 2 digits.
func closeTo(t *testing.T, got, want float64) {
	t.Helper()
	if math.Abs(got-want) >= 0.005 {
		t.Fatalf("got %v, want close to %v", got, want)
	}
}

func asGenerationError(t *testing.T, err error) *PlanGenerationError {
	t.Helper()
	var gen *PlanGenerationError
	if !errors.As(err, &gen) {
		t.Fatalf("error = %v (%T), want a PlanGenerationError", err, err)
	}
	return gen
}

func asUnavailable(t *testing.T, err error) *PlannerUnavailableError {
	t.Helper()
	var unavailable *PlannerUnavailableError
	if !errors.As(err, &unavailable) {
		t.Fatalf("error = %v (%T), want a PlannerUnavailableError", err, err)
	}
	return unavailable
}

func TestGeneratePlannerAgent(t *testing.T) {
	t.Run("cannot write, and that is enforced by the CLI rather than by instruction", func(t *testing.T) {
		agent := PlannerAgent("")
		if !slices.Contains(agent.DisallowedTools, "Edit") || !slices.Contains(agent.DisallowedTools, "Write") {
			t.Fatalf("disallowed_tools = %v", agent.DisallowedTools)
		}
	})
}

func TestGenerateExtractJSON(t *testing.T) {
	isA1 := func(v any, ok bool) bool {
		m, isMap := v.(map[string]any)
		return ok && isMap && len(m) == 1 && m["a"] == float64(1)
	}
	t.Run("parses bare JSON", func(t *testing.T) {
		if v, ok := ExtractJSON(`{"a":1}`); !isA1(v, ok) {
			t.Fatalf("ExtractJSON = %#v, %v", v, ok)
		}
	})
	t.Run("parses JSON inside a fence, which models emit despite being told not to", func(t *testing.T) {
		if v, ok := ExtractJSON("Here:\n```json\n{\"a\":1}\n```\n"); !isA1(v, ok) {
			t.Fatalf("ExtractJSON = %#v, %v", v, ok)
		}
	})
	t.Run("parses JSON surrounded by prose", func(t *testing.T) {
		if v, ok := ExtractJSON(`I looked around. {"a":1} Hope that helps.`); !isA1(v, ok) {
			t.Fatalf("ExtractJSON = %#v, %v", v, ok)
		}
	})
	t.Run("returns undefined when there is no JSON at all", func(t *testing.T) {
		if v, ok := ExtractJSON("no json here"); ok {
			t.Fatalf("ExtractJSON = %#v, want undefined", v)
		}
	})
}

func TestGeneratePlan(t *testing.T) {
	cwd := t.TempDir()
	ctx := context.Background()

	t.Run("returns a valid plan on the first attempt", func(t *testing.T) {
		result, err := GeneratePlan(ctx, stubPlanner([]string{validPlan}, true), GenerateOptions{Goal: "g", Cwd: cwd, Answers: []Answer{}})
		if err != nil {
			t.Fatal(err)
		}
		if result.Attempts != 1 {
			t.Fatalf("attempts = %d", result.Attempts)
		}
		if len(result.Plan.Tasks) != 1 {
			t.Fatalf("tasks = %d", len(result.Plan.Tasks))
		}
		closeTo(t, result.CostUsd, 0.05)
	})

	t.Run("feeds validation errors back and accepts the repaired plan", func(t *testing.T) {
		broken := mustJSON(obj{"version": 1, "goal": "g", "tasks": arr(obj{"id": "T1", "title": "a", "deps": arr("T99")})})
		var seen []string
		result, err := GeneratePlan(ctx, stubPlanner([]string{broken, validPlan}, true), GenerateOptions{
			Goal: "g", Cwd: cwd, Answers: []Answer{},
			OnAttempt: func(_ int, errs string) {
				if errs != "" {
					seen = append(seen, errs)
				}
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if result.Attempts != 2 {
			t.Fatalf("attempts = %d", result.Attempts)
		}
		if len(seen) == 0 || !strings.Contains(seen[0], "unknown task") {
			t.Fatalf("seen = %q", seen)
		}
		closeTo(t, result.CostUsd, 0.1) // both attempts are paid for
	})

	t.Run("refuses to return a plan that never validates, rather than a broken one", func(t *testing.T) {
		broken := mustJSON(obj{"version": 1, "goal": "g", "tasks": []any{}})
		_, err := GeneratePlan(ctx, stubPlanner([]string{broken}, true), GenerateOptions{Goal: "g", Cwd: cwd, Answers: []Answer{}})
		asGenerationError(t, err)
	})

	t.Run("keeps the last raw output on failure, so the work is not lost", func(t *testing.T) {
		_, err := GeneratePlan(ctx, stubPlanner([]string{"not json at all"}, true), GenerateOptions{Goal: "g", Cwd: cwd, Answers: []Answer{}, MaxAttempts: 1})
		if gen := asGenerationError(t, err); gen.LastOutput != "not json at all" {
			t.Fatalf("lastOutput = %q", gen.LastOutput)
		}
	})

	t.Run("stops after maxAttempts rather than looping", func(t *testing.T) {
		counting := &scriptedPlanner{script: []func() types.AgentRun{func() types.AgentRun {
			return types.AgentRun{Text: "nope", Ok: true, CostUsd: 0, CostKnown: boolRef(true), DurationMs: 1}
		}}}
		_, _ = GeneratePlan(ctx, counting, GenerateOptions{Goal: "g", Cwd: cwd, Answers: []Answer{}, MaxAttempts: 2})
		if len(counting.prompts) != 2 {
			t.Fatalf("calls = %d", len(counting.prompts))
		}
	})

	// Not in the TypeScript: the default of three attempts and the final
	// message, which the acceptance criteria name.
	t.Run("defaults to three attempts and says so in the final error", func(t *testing.T) {
		counting := stubPlanner([]string{"nope"}, true)
		_, err := GeneratePlan(ctx, counting, GenerateOptions{Goal: "g", Cwd: cwd, Answers: []Answer{}})
		gen := asGenerationError(t, err)
		want := "planner did not produce a valid plan in 3 attempts. Last problems:\nYour reply contained no parseable JSON object. Reply with JSON only."
		if gen.Message != want || err.Error() != want {
			t.Fatalf("message = %q", gen.Message)
		}
		if len(counting.prompts) != 3 {
			t.Fatalf("calls = %d", len(counting.prompts))
		}
		var unavailable *PlannerUnavailableError
		if errors.As(err, &unavailable) {
			t.Fatal("a validation failure matched PlannerUnavailableError")
		}
		if !strings.Contains(counting.prompts[1], "```\nYour reply contained no parseable JSON object. Reply with JSON only.\n```") {
			t.Fatalf("the repair did not reach the second prompt:\n%s", counting.prompts[1])
		}
	})

	// Not in the TypeScript: run.error ?? 'the planner process failed'.
	t.Run("uses the default repair for a failed run without an error", func(t *testing.T) {
		failing := &scriptedPlanner{script: []func() types.AgentRun{func() types.AgentRun {
			return types.AgentRun{Text: "", Ok: false, CostUsd: 0, CostKnown: boolRef(true), DurationMs: 1}
		}}}
		_, err := GeneratePlan(ctx, failing, GenerateOptions{Goal: "g", Cwd: cwd, Answers: []Answer{}, MaxAttempts: 1})
		if msg := asGenerationError(t, err).Message; msg != "planner did not produce a valid plan in 1 attempts. Last problems:\nthe planner process failed" {
			t.Fatalf("message = %q", msg)
		}
	})
}

func TestAskQuestions(t *testing.T) {
	cwd := t.TempDir()
	ctx := context.Background()

	t.Run("parses a question list and caps it at the requested maximum", func(t *testing.T) {
		payload := mustJSON(obj{"questions": arr(
			obj{"id": "q1", "question": "a?", "why": "w", "suggested": "s"},
			obj{"id": "q2", "question": "b?", "why": "w", "suggested": "s"},
			obj{"id": "q3", "question": "c?", "why": "w", "suggested": "s"},
		)})
		questions, _, err := AskQuestions(ctx, stubPlanner([]string{payload}, true), "g", cwd, 2)
		if err != nil {
			t.Fatal(err)
		}
		if len(questions) != 2 {
			t.Fatalf("questions = %+v", questions)
		}
	})

	t.Run("treats no questions as a valid outcome", func(t *testing.T) {
		questions, _, err := AskQuestions(ctx, stubPlanner([]string{`{"questions":[]}`}, true), "g", cwd, 5)
		if err != nil {
			t.Fatal(err)
		}
		if questions == nil || len(questions) != 0 {
			t.Fatalf("questions = %#v, want []", questions)
		}
	})

	t.Run("falls through to generation when the question list is unreadable", func(t *testing.T) {
		// Better to plan with no answers than to burn a round-trip re-asking.
		questions, cost, err := AskQuestions(ctx, stubPlanner([]string{"I have no questions!"}, true), "g", cwd, 5)
		if err != nil {
			t.Fatal(err)
		}
		if questions == nil || len(questions) != 0 {
			t.Fatalf("questions = %#v, want []", questions)
		}
		closeTo(t, cost, 0.05)
	})

	t.Run("throws when the planner process itself fails", func(t *testing.T) {
		_, _, err := AskQuestions(ctx, stubPlanner([]string{"x"}, false), "g", cwd, 5)
		gen := asGenerationError(t, err)
		if gen.Message != "planner failed" || gen.LastOutput != "x" {
			t.Fatalf("error = %+v", gen)
		}
	})

	// Not in the TypeScript: QuestionSchema's defaults and requirements.
	t.Run("defaults why and suggested, and refuses a question without a string id", func(t *testing.T) {
		questions, _, err := AskQuestions(ctx, stubPlanner([]string{`{"questions":[{"id":"q1","question":"a?","extra":1}]}`}, true), "g", cwd, 5)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(questions, []Question{{ID: "q1", Question: "a?"}}) {
			t.Fatalf("questions = %#v", questions)
		}
		for _, bad := range []string{
			`{"questions":[{"id":1,"question":"a?"}]}`,
			`{"questions":[{"id":"q1"}]}`,
			`{"questions":[{"id":"q1","question":"a?","why":null}]}`,
			`{"questions":{}}`,
			`[]`,
		} {
			questions, cost, err := AskQuestions(ctx, stubPlanner([]string{bad}, true), "g", cwd, 5)
			if err != nil || len(questions) != 0 {
				t.Fatalf("%s: questions = %#v, err = %v", bad, questions, err)
			}
			closeTo(t, cost, 0.05)
		}
	})
}

func TestGeneratePrompts(t *testing.T) {
	match := func(t *testing.T, prompt, pattern string) {
		t.Helper()
		if !regexp.MustCompile(pattern).MatchString(prompt) {
			t.Fatalf("prompt does not match /%s/:\n%s", pattern, prompt)
		}
	}
	contains := func(t *testing.T, prompt, want string) {
		t.Helper()
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt does not contain %q:\n%s", want, prompt)
		}
	}

	t.Run("tells the interviewer this is its only chance to ask", func(t *testing.T) {
		prompt := InterviewPrompt("build a thing", 6)
		match(t, prompt, `ONLY time you may ask`)
		match(t, prompt, `AT MOST 6 questions`)
		match(t, prompt, `(?i)no follow-up round`)
	})

	t.Run("requires a real suggested answer, since most users press Enter", func(t *testing.T) {
		match(t, InterviewPrompt("g", 3), `not "it depends"`)
	})

	t.Run("warns the planner that vagueness becomes an unattended assumption", func(t *testing.T) {
		match(t, PlanPrompt("g", []Answer{}, "", ""), `files as an ADR`)
		match(t, PlanPrompt("g", []Answer{}, "", ""), `CANNOT ask questions`)
	})

	t.Run("carries answers into the planning prompt, marking accepted defaults", func(t *testing.T) {
		prompt := PlanPrompt("g", []Answer{{Question: "Which store?", Answer: "postgres", Defaulted: true}}, "", "")
		contains(t, prompt, "Which store?")
		contains(t, prompt, "postgres")
		contains(t, prompt, "accepted your suggestion")
	})

	t.Run("makes the spec authoritative over the goal line when one exists", func(t *testing.T) {
		prompt := PlanPrompt("see the spec", []Answer{}, "", "# Spec\n\n## Non-goals\n- no caching")
		contains(t, prompt, "## The specification")
		contains(t, prompt, "This is authoritative")
		contains(t, prompt, "no caching")
		match(t, prompt, `respect its non-goals`)
	})

	t.Run("omits the spec block entirely when there is no spec", func(t *testing.T) {
		if strings.Contains(PlanPrompt("g", []Answer{}, "", ""), "## The specification") {
			t.Fatal("prompt has a spec block without a spec")
		}
	})

	t.Run("quotes validation errors verbatim when repairing", func(t *testing.T) {
		prompt := PlanPrompt("g", []Answer{}, `tasks.0.deps: unknown task "T9"`, "")
		contains(t, prompt, `unknown task "T9"`)
		match(t, prompt, `Do not restructure the rest`)
	})
}

// failingProvider is failingProvider of tests/generate.test.ts: a planner
// whose every run fails with the given provider failure.
func failingProvider(failure types.ProviderFailure) *scriptedPlanner {
	return &scriptedPlanner{script: []func() types.AgentRun{func() types.AgentRun {
		f := failure
		return types.AgentRun{Text: "", Ok: false, Error: strRef(failure.Message), ProviderFailure: &f, CostUsd: 0, CostKnown: boolRef(true), DurationMs: 1}
	}}}
}

func TestAPlannerProviderFailure(t *testing.T) {
	cwd := t.TempDir()
	ctx := context.Background()
	fatal := types.ProviderFailure{Kind: types.ProviderFatal, Message: "Not logged in"}
	transient := types.ProviderFailure{Kind: types.ProviderTransient, Message: "rate limit exceeded"}

	t.Run("formats as planner unavailable: <provider>: <message>", func(t *testing.T) {
		if got := PlannerUnavailableMessage("codex", fatal); got != "planner unavailable: codex: Not logged in" {
			t.Fatalf("message = %q", got)
		}
	})

	t.Run("makes generatePlan throw PlannerUnavailableError after one invoke, with no repair retry", func(t *testing.T) {
		planner := failingProvider(fatal)
		_, err := GeneratePlan(ctx, planner, GenerateOptions{Goal: "g", Cwd: cwd, Answers: []Answer{}, MaxAttempts: 3})

		unavailable := asUnavailable(t, err)
		gen := asGenerationError(t, err)
		if err.Error() != "planner unavailable: claude: Not logged in" {
			t.Fatalf("message = %q", err.Error())
		}
		if gen.Message != "planner unavailable: claude: Not logged in" || gen.LastOutput != "" {
			t.Fatalf("as PlanGenerationError = %+v", gen)
		}
		if unavailable.Provider != "claude" {
			t.Fatalf("provider = %q", unavailable.Provider)
		}
		if unavailable.Failure != fatal {
			t.Fatalf("failure = %+v", unavailable.Failure)
		}
		if unavailable.LastOutput != "" {
			t.Fatalf("lastOutput = %q", unavailable.LastOutput)
		}
		if len(planner.prompts) != 1 {
			t.Fatalf("calls = %d", len(planner.prompts))
		}
	})

	t.Run("carries a transient kind through unchanged", func(t *testing.T) {
		planner := failingProvider(transient)
		_, err := GeneratePlan(ctx, planner, GenerateOptions{Goal: "g", Cwd: cwd, Answers: []Answer{}})

		unavailable := asUnavailable(t, err)
		if unavailable.Failure.Kind != "transient" {
			t.Fatalf("kind = %q", unavailable.Failure.Kind)
		}
		if unavailable.Error() != "planner unavailable: claude: rate limit exceeded" {
			t.Fatalf("message = %q", unavailable.Error())
		}
		if len(planner.prompts) != 1 {
			t.Fatalf("calls = %d", len(planner.prompts))
		}
	})

	t.Run("makes askQuestions throw PlannerUnavailableError after one invoke", func(t *testing.T) {
		planner := failingProvider(fatal)
		_, _, err := AskQuestions(ctx, planner, "g", cwd, 5)

		asUnavailable(t, err)
		if err.Error() != "planner unavailable: claude: Not logged in" {
			t.Fatalf("message = %q", err.Error())
		}
		if len(planner.prompts) != 1 {
			t.Fatalf("calls = %d", len(planner.prompts))
		}
	})

	// 'makes generateSpec throw PlannerUnavailableError after one invoke'
	// drives generateSpec (src/spec/spec.ts), which a later task ports.

	t.Run("leaves a failure without providerFailure on the repair path", func(t *testing.T) {
		var repairs []string
		planner := &scriptedPlanner{script: []func() types.AgentRun{
			func() types.AgentRun {
				return types.AgentRun{Text: "", Ok: false, Error: strRef("exit 1"), CostUsd: 0, CostKnown: boolRef(true), DurationMs: 1}
			},
			func() types.AgentRun {
				return types.AgentRun{Text: validPlan, Ok: true, CostUsd: 0, CostKnown: boolRef(true), DurationMs: 1}
			},
		}}

		result, err := GeneratePlan(ctx, planner, GenerateOptions{
			Goal: "g", Cwd: cwd, Answers: []Answer{},
			OnAttempt: func(_ int, problems string) { repairs = append(repairs, problems) },
		})
		if err != nil {
			t.Fatal(err)
		}
		if result.Attempts != 2 {
			t.Fatalf("attempts = %d", result.Attempts)
		}
		if len(planner.prompts) != 2 {
			t.Fatalf("calls = %d", len(planner.prompts))
		}
		// [undefined, 'exit 1']: the empty string is undefined here.
		if !reflect.DeepEqual(repairs, []string{"", "exit 1"}) {
			t.Fatalf("repairs = %q", repairs)
		}
	})

	// 'leaves a generateSpec failure without providerFailure on the repair
	// path' drives generateSpec (src/spec/spec.ts), which a later task ports.

	// Not in the TypeScript: Invoke's own error is returned as it is.
	t.Run("returns an error from Invoke unchanged", func(t *testing.T) {
		boom := errors.New("spawn failed")
		planner := erroringPlanner{err: boom}
		if _, err := GeneratePlan(ctx, planner, GenerateOptions{Goal: "g", Cwd: cwd}); err != boom {
			t.Fatalf("GeneratePlan error = %v", err)
		}
		if _, _, err := AskQuestions(ctx, planner, "g", cwd, 5); err != boom {
			t.Fatalf("AskQuestions error = %v", err)
		}
	})
}

type erroringPlanner struct{ err error }

func (erroringPlanner) Provider() string { return "claude" }
func (erroringPlanner) Label() string    { return "planner" }
func (p erroringPlanner) Invoke(context.Context, string, agents.InvokeOptions) (types.AgentRun, error) {
	return types.AgentRun{}, p.err
}

var writeTools = []string{"Edit", "Write", "NotebookEdit", "MultiEdit"}

// configWith is configWith of tests/planner-config.test.ts.
func configWith(t *testing.T, planner map[string]any) config.Config {
	t.Helper()
	agentsRaw := obj{"builder": obj{"provider": "claude"}}
	if planner != nil {
		agentsRaw["planner"] = planner
	}
	return mustConfig(t, obj{"agents": agentsRaw, "policy": obj{"review": false}})
}

func modelRef(s string) *string { return &s }

func TestConfiguredPlannerAgent(t *testing.T) {
	t.Run("is exactly plannerAgent(model) when no planner is configured", func(t *testing.T) {
		if got := ConfiguredPlannerAgent(nil, nil); !reflect.DeepEqual(got, PlannerAgent("")) {
			t.Fatalf("got %+v", got)
		}
		if got := ConfiguredPlannerAgent(nil, modelRef("opus-x")); !reflect.DeepEqual(got, PlannerAgent("opus-x")) {
			t.Fatalf("got %+v", got)
		}
		cfg := configWith(t, nil)
		if got := ConfiguredPlannerAgent(&cfg, modelRef("opus-x")); !reflect.DeepEqual(got, PlannerAgent("opus-x")) {
			t.Fatalf("got %+v", got)
		}
	})

	for _, sandbox := range []string{"workspace-write", "danger-full-access"} {
		t.Run("forces a codex planner configured "+sandbox+" to read-only", func(t *testing.T) {
			cfg := configWith(t, obj{"provider": "codex", "sandbox": sandbox})
			agent := ConfiguredPlannerAgent(&cfg, nil)
			if agent.Provider != "codex" || agent.Sandbox != "read-only" {
				t.Fatalf("provider = %q, sandbox = %q", agent.Provider, agent.Sandbox)
			}
		})
	}

	t.Run("holds a bypassPermissions claude planner to acceptEdits without the write tools", func(t *testing.T) {
		cfg := configWith(t, obj{"provider": "claude", "permission_mode": "bypassPermissions", "disallowed_tools": arr("Bash")})
		agent := ConfiguredPlannerAgent(&cfg, nil)
		if agent.Provider != "claude" || agent.PermissionMode != "acceptEdits" {
			t.Fatalf("provider = %q, permission_mode = %q", agent.Provider, agent.PermissionMode)
		}
		for _, tool := range append([]string{"Bash"}, writeTools...) {
			if !slices.Contains(agent.DisallowedTools, tool) {
				t.Fatalf("disallowed_tools = %v, missing %s", agent.DisallowedTools, tool)
			}
		}
	})

	model := func(a config.Agent) string {
		if a.Model == nil {
			return "<undefined>"
		}
		return *a.Model
	}

	t.Run("lets --model override the configured model", func(t *testing.T) {
		cfg := configWith(t, obj{"provider": "codex", "model": "gpt-configured"})
		if m := model(ConfiguredPlannerAgent(&cfg, nil)); m != "gpt-configured" {
			t.Fatalf("model = %q", m)
		}
		if m := model(ConfiguredPlannerAgent(&cfg, modelRef("gpt-flag"))); m != "gpt-flag" {
			t.Fatalf("model = %q", m)
		}
	})

	t.Run("lets an explicitly empty --model replace the configured model", func(t *testing.T) {
		cfg := configWith(t, obj{"provider": "codex", "model": "gpt-configured"})
		if m := model(ConfiguredPlannerAgent(&cfg, modelRef(""))); m != "" {
			t.Fatalf("model = %q", m)
		}
		if m := model(ConfiguredPlannerAgent(&cfg, nil)); m != "gpt-configured" {
			t.Fatalf("model = %q", m)
		}
	})
}

func TestReplanAgent(t *testing.T) {
	t.Run("runs a codex planner override read-only", func(t *testing.T) {
		cfg := mustConfig(t, obj{
			"agents": obj{"builder": obj{"provider": "claude"}, "planner": obj{"provider": "codex", "sandbox": "danger-full-access"}},
			"policy": obj{"review": false},
		})
		if got, want := ReplanAgent(cfg), ConfiguredPlannerAgent(&cfg, nil); !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
		if s := ReplanAgent(cfg).Sandbox; s != "read-only" {
			t.Fatalf("sandbox = %q", s)
		}
	})

	t.Run("falls back to the default planner on a claude builder model", func(t *testing.T) {
		cfg := mustConfig(t, obj{
			"agents": obj{"builder": obj{"provider": "claude", "model": "builder-model"}},
			"policy": obj{"review": false},
		})
		if got := ReplanAgent(cfg); !reflect.DeepEqual(got, PlannerAgent("builder-model")) {
			t.Fatalf("got %+v", got)
		}
	})
}

// describe('kalfa plan and kalfa spec') of tests/planner-config.test.ts
// drives the CLI:
//   - plan uses a codex agents.planner, read-only, and writes the plan from its reply. The CLI half is G5.
//   - plan --model overrides the configured planner model. The CLI half is G5.
//   - plan with an explicitly empty --model drops the configured planner model. The CLI half is G5.
//   - plan uses exactly the default planner without agents.planner. The CLI half is G5.
//   - plan uses exactly the default planner with no kalfa.yaml at all. The CLI half is G5.
//   - plan fails with the config error when kalfa.yaml does not load. The CLI half is G5.
//   - spec uses a codex agents.planner, read-only. The CLI half is G5.
//   - spec uses exactly the default planner without agents.planner. The CLI half is G5.
