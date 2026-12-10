package planning

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// In the TypeScript, onTry is `journal.event('replan_try', ...)`: a write
// that throws escapes requestRevision before the planner is asked, so the
// run stops without spending anything more. The Go loop must stop the same
// way rather than note the error and keep asking.
func TestReplanAfterBlockStopsWhenTheReplanTryWriteFails(t *testing.T) {
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q")
	gitIn(t, repo, "config", "user.email", "test@example.com")
	gitIn(t, repo, "config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "add", "--all")
	gitIn(t, repo, "commit", "-q", "-m", "init")

	cfg, issues := config.Parse(obj{"agents": obj{"builder": obj{"provider": "claude"}}, "policy": obj{"review": false}})
	if len(issues) > 0 {
		t.Fatalf("config: %v", issues)
	}
	p := mustPlan(t, obj{"version": 1, "goal": "g", "tasks": arr(obj{"id": "T1", "title": "one"})})
	store, err := state.NewStateStore(repo, "run-1", "kalfa.plan.json", "", state.StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}

	// Once replan_start is written, the journal file becomes a directory, so
	// the next append — replan_try — fails.
	var j *journal.Journal
	j, err = journal.New(repo, "run-1", "", nil, func(event map[string]any) {
		if event["type"] != "replan_start" {
			return
		}
		if err := os.Remove(j.Path()); err != nil {
			t.Error(err)
		}
		if err := os.Mkdir(j.Path(), 0o755); err != nil {
			t.Error(err)
		}
	})
	if err != nil {
		t.Fatal(err)
	}

	// Never valid, so a loop that kept going would ask all three times.
	planner := &scriptedPlanner{script: []func() types.AgentRun{func() types.AgentRun { return okText("no json") }}}

	_, err = ReplanAfterBlock(context.Background(), ReplanHost{
		Cwd:      repo,
		RunID:    "run-1",
		Config:   cfg,
		PlanPath: "kalfa.plan.json",
		Plan:     p,
		Store:    store,
		Journal:  j,
		Planner:  func() agents.Invoker { return planner },
		Trigger:  p.Tasks[0],
		Reason:   "no attempt passed",
	})

	if err == nil {
		t.Fatal("ReplanAfterBlock returned no error, want the replan_try write error")
	}
	if len(planner.prompts) != 0 {
		t.Fatalf("planner was asked %d times after the replan_try write failed, want 0", len(planner.prompts))
	}
}
