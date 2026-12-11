package planning

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/types"
)

// scriptedPlanner is the scripted() agent of tests/replan.test.ts: it
// remembers what it was asked and, past the end of its script, repeats the
// last step.
type scriptedPlanner struct {
	mu      sync.Mutex
	script  []func() types.AgentRun
	prompts []string
}

func (s *scriptedPlanner) Provider() string { return "claude" }
func (s *scriptedPlanner) Label() string    { return "planner" }

func (s *scriptedPlanner) Invoke(_ context.Context, prompt string, _ agents.InvokeOptions) (types.AgentRun, error) {
	s.mu.Lock()
	s.prompts = append(s.prompts, prompt)
	step := s.script[min(len(s.prompts)-1, len(s.script)-1)]
	s.mu.Unlock()
	return step(), nil
}

func boolRef(b bool) *bool    { return &b }
func strRef(s string) *string { return &s }
func okText(text string) types.AgentRun {
	return types.AgentRun{Text: text, Ok: true, CostUsd: 0.01, CostKnown: boolRef(true), DurationMs: 5}
}

// goodRevision is GOOD_REVISION of tests/replan.test.ts.
func goodRevision() map[string]any {
	return obj{
		"summary": "T2 demanded the impossible; rewritten narrower, and docs never needed it.",
		"tasks": arr(
			obj{"id": "T2b", "title": "the possible one", "details": "narrower", "deps": arr("T1")},
			obj{"id": "T3", "title": "docs", "deps": arr()},
		),
		"changes": arr(
			obj{"kind": "rewrite", "task": "T2", "into": arr("T2b"), "why": "the acceptance criterion could not be met"},
			obj{"kind": "remove_dep", "task": "T3", "dep": "T2", "why": "docs do not import T2 code"},
			obj{"kind": "edit", "task": "T3", "why": "dependency removed"},
		),
	}
}

func answer(payload any) func() types.AgentRun {
	text, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	return func() types.AgentRun { return okText(string(text)) }
}

// TestRequestingARevisionFromAnUnavailablePlanner ports
// describe('requesting a revision from an unavailable planner').
func TestRequestingARevisionFromAnUnavailablePlanner(t *testing.T) {
	p := mustPlan(t, obj{"version": 1, "goal": "g", "tasks": arr(obj{"id": "T1", "title": "one"})})
	input := ReplanInput{
		Plan:    p,
		Trigger: p.Tasks[0],
		Reason:  "no attempt passed",
		Done:    []DoneTask{},
		Settled: []string{},
		UsedIDs: []string{"T1"},
	}
	repo := t.TempDir()

	t.Run("stops at the first provider failure and names the provider, not the revision", func(t *testing.T) {
		failed := func() types.AgentRun {
			return types.AgentRun{
				Text:            "",
				Ok:              false,
				Error:           strRef("Not logged in"),
				ProviderFailure: &types.ProviderFailure{Kind: types.ProviderFatal, Message: "Not logged in"},
				CostUsd:         0,
				CostKnown:       boolRef(true),
				DurationMs:      1,
			}
		}
		agent := &scriptedPlanner{script: []func() types.AgentRun{failed, answer(goodRevision())}}

		result, err := RequestRevision(context.Background(), agent, input, RequestOptions{Cwd: repo, MaxTries: 3})
		if err != nil {
			t.Fatal(err)
		}

		if result.Revision != nil {
			t.Fatalf("revision = %+v, want none", result.Revision)
		}
		if result.Error != "planner unavailable: claude: Not logged in" {
			t.Fatalf("error = %q", result.Error)
		}
		if !strings.HasPrefix(result.Error, "planner unavailable: ") {
			t.Fatalf("error = %q", result.Error)
		}
		if strings.Contains(result.Error, "did not produce a valid revision") {
			t.Fatalf("error = %q", result.Error)
		}
		if result.Tries != 1 {
			t.Fatalf("tries = %d, want 1", result.Tries)
		}
		if len(agent.prompts) != 1 {
			t.Fatalf("prompts = %d, want 1", len(agent.prompts))
		}
	})

	t.Run("still repairs a failed run that is not a provider failure", func(t *testing.T) {
		failed := func() types.AgentRun {
			return types.AgentRun{Text: "", Ok: false, Error: strRef("exit 1"), CostUsd: 0, CostKnown: boolRef(true), DurationMs: 1}
		}
		agent := &scriptedPlanner{script: []func() types.AgentRun{failed}}

		result, err := RequestRevision(context.Background(), agent, input, RequestOptions{Cwd: repo, MaxTries: 2})
		if err != nil {
			t.Fatal(err)
		}

		if !strings.Contains(result.Error, "did not produce a valid revision in 2 tries") {
			t.Fatalf("error = %q", result.Error)
		}
		if len(agent.prompts) != 2 {
			t.Fatalf("prompts = %d, want 2", len(agent.prompts))
		}
	})
}
