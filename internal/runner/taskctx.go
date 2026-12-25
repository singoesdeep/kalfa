package runner

import (
	"github.com/singoesdeep/kalfa/internal/gates"
	"github.com/singoesdeep/kalfa/internal/review"
	"github.com/singoesdeep/kalfa/internal/types"
)

// costStop is a cost ceiling that stopped a task mid-way. Scope "run" also
// stops the run once the task has been blocked; "task" stops only that task.
type costStop struct {
	scope  string
	reason string
}

// taskContext is TaskContext of src/runner/runner.ts: everything one task
// carries through its attempts. Kept off the Runner so two tasks could be in
// flight at once; on the one-at-a-time path there is exactly one, and dir is
// the run's work dir. An empty string is the TypeScript's undefined.
type taskContext struct {
	// Where this task's builder, gates and diff run.
	dir string
	// Baseline for parking unfinished serial work on a provider stop.
	attemptHead string
	// Carried out of the attempt loop so a blocked task can explain itself.
	lastFeedback    []types.Feedback
	lastReport      string
	lastGateResults []types.GateResult
	lastStashRef    string
	// The final attempt's artifact directory, cited by the block report.
	lastArtifactsDir string
	lastEvidence     []string
	// The attempt before the current one, so a retry can cite what caused it.
	previousEvidence []string
	// Sinks handed to the running gate, so its start event can name their
	// paths.
	gateSinks map[string]*gates.GateSinks
	costStop  *costStop
	// What the block reported, handed to the planner if it replans.
	blockDetail string
	// The blocking findings of each attempt the reviewer blocked, in order.
	// When every attempt ended there with nothing repeated, the block says the
	// review did not converge.
	reviewRounds [][]types.ReviewFinding
	// Set by the block when the review did not converge.
	nonConvergence *review.NonConvergence
	// The files of a product that passed its review, for the record once the
	// task lands. Nil for a build task.
	products []string
	// Parallel lanes only: the task's own worktree and landing state.
	lane *laneState
}

func newTaskContext(dir string) *taskContext {
	return &taskContext{
		dir:              dir,
		lastFeedback:     []types.Feedback{},
		lastGateResults:  []types.GateResult{},
		lastEvidence:     []string{},
		previousEvidence: []string{},
		reviewRounds:     [][]types.ReviewFinding{},
		gateSinks:        map[string]*gates.GateSinks{},
	}
}
