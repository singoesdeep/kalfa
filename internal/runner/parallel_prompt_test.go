package runner

import (
	"context"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/types"
)

// HANDOFF H3c (ADR 0315): a run at parallel 1 hands the builder the prompt
// without the parallel-run testing instruction. Run refuses parallel > 1
// until lanes are ported; the attempt path appends
// prompts.WithParallelTesting(prompt, r.parallel) for both.
func TestRunnerParallelOnePromptHasNoTargetedTestsInstruction(t *testing.T) {
	t.Parallel()
	repo := newRunnerRepo(t)
	rec := &promptRecorder{t: t, repo: repo}
	h := harness(t, repo, nil, []any{task("T1", "one")}, rec)
	if _, err := h.runner.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(rec.prompts) == 0 {
		t.Fatal("the builder was never invoked")
	}
	for _, p := range rec.prompts {
		if strings.Contains(p, "Running tests in a parallel run") || strings.Contains(p, "Run only the tests of what you changed") {
			t.Fatalf("parallel 1 prompt carries the parallel instruction:\n%s", p)
		}
		if !strings.Contains(p, "# Task T1") {
			t.Fatalf("prompt:\n%s", p)
		}
	}
}

// The attempt path's prompt: with parallel 2 both the first and the retry
// prompt carry the targeted-tests instruction; with parallel 1 neither does.
// Run refuses parallel > 1 until lanes are ported, so the parallel is set as
// the lane host will set it.
func TestRunnerBuilderPromptTargetedTests(t *testing.T) {
	t.Parallel()
	const instruction = "Run only the tests of what you changed"
	repo := newRunnerRepo(t)
	h := harness(t, repo, map[string]any{"policy": policy("parallel", 2)}, []any{task("T1", "one")}, newStub(ok))
	r := h.runner
	tk := r.plan.Tasks[0]
	feedback := []types.Feedback{{Kind: "gate", Source: "test", Detail: "FAIL"}}
	for _, tc := range []struct {
		parallel int
		want     bool
	}{{1, false}, {2, true}} {
		r.parallel = tc.parallel
		for attempt := 1; attempt <= 2; attempt++ {
			p := r.builderPrompt(tk, attempt, feedback, nil, []string{"go test ./..."}, "")
			if got := strings.Contains(p, instruction); got != tc.want {
				t.Fatalf("parallel %d attempt %d: instruction present = %v:\n%s", tc.parallel, attempt, got, p)
			}
			if !strings.Contains(p, "# Task T1") {
				t.Fatalf("prompt:\n%s", p)
			}
		}
	}
}
