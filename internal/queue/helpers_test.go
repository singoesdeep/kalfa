package queue

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/types"
)

// Fixtures shared by the queue tests. stub is stubPlanner of
// tests/queue-plan-goal.test.ts: an Invoker that replies with replies in
// turn, repeating the last, each run costing 0.05, and records the prompts
// it was given and the agents it was made from. len(prompts) is the invoke
// count.
type stub struct {
	replies         []string
	providerFailure *types.ProviderFailure
	prompts         []string
	agents          []config.Agent
}

var _ agents.Invoker = (*stub)(nil)

func stubPlanner(replies []string, providerFailure *types.ProviderFailure) *stub {
	return &stub{replies: replies, providerFailure: providerFailure}
}

func (s *stub) Provider() string { return "claude" }
func (s *stub) Label() string    { return "stub" }

func (s *stub) Invoke(_ context.Context, prompt string, _ agents.InvokeOptions) (types.AgentRun, error) {
	text := s.replies[min(len(s.prompts), len(s.replies)-1)]
	s.prompts = append(s.prompts, prompt)
	known := true
	run := types.AgentRun{Text: text, Ok: s.providerFailure == nil, CostUsd: 0.05, CostKnown: &known, DurationMs: 10}
	if s.providerFailure != nil {
		failure := *s.providerFailure
		message := failure.Message
		run.ProviderFailure = &failure
		run.Error = &message
	}
	return run, nil
}

// make is the stub's makePlanner: it records the agent and returns the stub.
func (s *stub) make(agent config.Agent) agents.Invoker {
	s.agents = append(s.agents, agent)
	return s
}

const validPlan = `{"version":1,"goal":"do the thing","tasks":[{"id":"T1","title":"first","details":"d","deps":[],"files":[],"acceptance":["a"]}]}`

// parsedValidPlan is JSON.parse(validPlan) as the plan the planner returns.
func parsedValidPlan(t *testing.T) plan.Plan {
	t.Helper()
	var raw any
	if err := json.Unmarshal([]byte(validPlan), &raw); err != nil {
		t.Fatal(err)
	}
	p, issues := plan.ParsePlan(raw)
	if len(issues) > 0 {
		t.Fatalf("validPlan does not parse: %v", issues)
	}
	return p
}

// testConfig is the test file's ConfigSchema.parse(...): a claude builder,
// a codex planner with model p-model, and no review.
func testConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg, issues := config.Parse(map[string]any{
		"agents": map[string]any{
			"builder": map[string]any{"provider": "claude"},
			"planner": map[string]any{"provider": "codex", "model": "p-model"},
		},
		"policy": map[string]any{"review": false},
	})
	if len(issues) > 0 {
		t.Fatalf("config does not parse: %v", issues)
	}
	return &cfg
}

// goal is the test file's goal(extra): G1, "Add kalfa gc", running, with an
// optional spec.
func goal(spec *string) plan.Goal {
	return plan.Goal{ID: "G1", Goal: "Add kalfa gc", Status: "running", Spec: spec}
}

func ref[T any](v T) *T { return &v }

// closeTo is toBeCloseTo (and expect.closeTo) with its default precision of
// 2 digits.
func closeTo(t *testing.T, got, want float64) {
	t.Helper()
	if math.Abs(got-want) >= 0.005 {
		t.Fatalf("costUsd = %v, want close to %v", got, want)
	}
}

// dirLink makes link a directory link to target, as symlinkSync(target,
// link, 'junction') does: a junction on Windows, where a symbolic link needs
// privileges, and a symbolic link elsewhere. The link is removed (not what
// it leads to) when the test ends, before the temp directories go.
func dirLink(t *testing.T, target, link string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Fatalf("cannot create a junction: %v %s", err, out)
		}
	} else if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(link) })
}

// listTree is readdirSync(dir, { recursive: true }): every entry below dir,
// relative to it, sorted.
func listTree(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(path string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == dir {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		out = append(out, rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}
