// Package queue ports src/queue: running the goals of kalfa.queue.json one
// after another. plangoal.go is src/queue/plan-goal.ts.
package queue

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/capability"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/planning"
	"github.com/singoesdeep/kalfa/internal/runner"
	"github.com/singoesdeep/kalfa/internal/types"
)

// Non-interactive planning of one queued goal (docs/QUEUE.md, `kalfa auto
// --queue` step 3). No interview and no answers: whatever the goal leaves
// open becomes the builder's ADRs. Writes no files and runs no git; the
// caller commits the plan.

// The GoalPlanOutcome kinds, the TypeScript discriminants verbatim.
const (
	OutcomePlanned     = "planned"
	OutcomeInvalid     = "invalid"
	OutcomeUnavailable = "unavailable"
)

// GoalPlanOutcome is the TypeScript union GoalPlanOutcome as one struct
// (ADR 0235). Kind says which member it is; the fields of the other members
// are zero:
//   - "planned": Plan (non-nil), CostUsd, Attempts;
//   - "invalid": Reason, CostUsd;
//   - "unavailable": Fatal, Reason, CostUsd.
type GoalPlanOutcome struct {
	Kind     string
	Plan     *plan.Plan
	CostUsd  float64
	Attempts int
	Reason   string
	Fatal    bool
}

// PlanGoalOptions is PlanGoalOptions. The TypeScript signal is the ctx of
// PlanGoal.
type PlanGoalOptions struct {
	Goal plan.Goal
	// The planning worktree: the branch this goal builds on.
	Cwd    string
	Config *config.Config
	// Test seam: builds the planner invoker from the configured agent. Nil
	// means agents.NewAgentInvoker with the config's pricing.
	MakePlanner func(agent config.Agent) agents.Invoker
	// CapabilityProbe asks the CLIs whether a design can be reviewed, when a
	// gate of Config declares image outputs. nil means capability.ProbeCLI.
	CapabilityProbe capability.Probe
}

// isInside is plan-goal.ts's own isInside: true when path is root or lies
// beneath it, decided lexically as path.relative does. A path on another
// volume (filepath.Rel fails, Node returns an absolute path) is not inside.
func isInside(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// absolute is Node's path.resolve(p): absolute and clean.
func absolute(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return filepath.Clean(p)
}

// resolveFrom is Node's path.resolve(abs, p) for an absolute abs, with the
// path.win32 forms filepath.Join gets wrong: a rooted path without a volume
// (`\x`, `/x`) resolves on abs's volume, and a drive-relative path (`C:x`)
// against abs when the drive is abs's, otherwise against that drive's
// current directory. It is runner's resolveFrom, which is unexported.
func resolveFrom(abs, p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	if vol := filepath.VolumeName(p); vol != "" {
		if strings.EqualFold(vol, filepath.VolumeName(abs)) {
			return filepath.Join(abs, p[len(vol):])
		}
		return absolute(p)
	}
	if p != "" && os.IsPathSeparator(p[0]) {
		return filepath.Clean(filepath.VolumeName(abs) + p)
	}
	return filepath.Join(abs, p)
}

// readGoalSpec is readGoalSpec: the goal's spec text for the planner, or
// the reason the goal fails (invalid non-empty). Containment is decided on
// the canonical path the operating system itself resolves
// (runner.RealPath, realpathSync.native), and the file read is that
// canonical path, so the file checked is the file read. err is what the
// TypeScript would throw: the worktree's own real path, the stat or the read
// failing.
func readGoalSpec(cwd, specPath string) (spec, invalid string, err error) {
	outside := "spec " + specPath + " is outside the repository"
	missing := "spec " + specPath + " does not exist on the branch this goal builds on"
	root := absolute(cwd)
	target := resolveFrom(root, specPath)
	if !isInside(root, target) {
		return "", outside, nil
	}

	real, realErr := runner.RealPath(target)
	if realErr != nil {
		return "", missing, nil
	}
	// A link inside the worktree, to a file or a directory, may still lead out of it.
	realRoot, err := runner.RealPath(root)
	if err != nil {
		return "", "", err
	}
	if !isInside(realRoot, real) {
		return "", outside, nil
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", "", err
	}
	if !info.Mode().IsRegular() {
		return "", missing, nil
	}

	contents, err := os.ReadFile(real)
	if err != nil {
		return "", "", err
	}
	// readFileSync(..., 'utf8') replaces invalid UTF-8 with U+FFFD.
	text := strings.ToValidUTF8(string(contents), "�")
	return "The document is " + specPath + " in this repository; read it there as well.\n\n" + text, "", nil
}

// counting is counting: the planner with its spend counted, so an outcome
// that ends in an error still reports what the attempts before it cost.
// Everything else (provider, label) is the planner's own.
type counting struct {
	planner agents.Invoker
	spent   float64
}

func (c *counting) Provider() string { return c.planner.Provider() }
func (c *counting) Label() string    { return c.planner.Label() }

func (c *counting) Invoke(ctx context.Context, prompt string, opts agents.InvokeOptions) (types.AgentRun, error) {
	run, err := c.planner.Invoke(ctx, prompt, opts)
	if err != nil {
		return run, err
	}
	c.spent += run.CostUsd
	return run, nil
}

// PlanGoal is planGoal. It returns an error where the TypeScript throws:
// an error from the planner's Invoke (ADR 0227), or the spec's real path,
// stat or read failing past the checks (ADR 0235).
func PlanGoal(ctx context.Context, opts PlanGoalOptions) (GoalPlanOutcome, error) {
	spec := ""
	if opts.Goal.Spec != nil {
		text, invalid, err := readGoalSpec(opts.Cwd, *opts.Goal.Spec)
		if err != nil {
			return GoalPlanOutcome{}, err
		}
		if invalid != "" {
			return GoalPlanOutcome{Kind: OutcomeInvalid, Reason: invalid, CostUsd: 0}, nil
		}
		spec = text
	}

	agent := planning.ConfiguredPlannerAgent(opts.Config, nil)
	var planner agents.Invoker
	if opts.MakePlanner != nil {
		planner = opts.MakePlanner(agent)
	} else {
		var pricing map[string]config.Price
		if opts.Config != nil {
			pricing = opts.Config.Pricing
		}
		planner = agents.NewAgentInvoker(agent, pricing)
	}
	invoker := &counting{planner: planner}

	result, err := planning.GeneratePlan(ctx, invoker, planning.GenerateOptions{
		Goal:    opts.Goal.Goal,
		Cwd:     opts.Cwd,
		Answers: []planning.Answer{},
		Spec:    spec,
		Screens: planning.DetectScreens(ctx, opts.Config, opts.CapabilityProbe),
	})
	if err == nil {
		p := result.Plan
		return GoalPlanOutcome{Kind: OutcomePlanned, Plan: &p, CostUsd: result.CostUsd, Attempts: result.Attempts}, nil
	}
	// PlannerUnavailableError first: it also matches PlanGenerationError (ADR 0226).
	var unavailable *planning.PlannerUnavailableError
	if errors.As(err, &unavailable) {
		return GoalPlanOutcome{
			Kind:    OutcomeUnavailable,
			Fatal:   unavailable.Failure.Kind == types.ProviderFatal,
			Reason:  unavailable.Error(),
			CostUsd: invoker.spent,
		}, nil
	}
	var generation *planning.PlanGenerationError
	if errors.As(err, &generation) {
		return GoalPlanOutcome{Kind: OutcomeInvalid, Reason: generation.Error(), CostUsd: invoker.spent}, nil
	}
	return GoalPlanOutcome{}, err
}
