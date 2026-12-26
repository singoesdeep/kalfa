package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/planning"
	"github.com/singoesdeep/kalfa/internal/spec"
	"github.com/singoesdeep/kalfa/internal/state"
)

// newPlanCmd is `kalfa plan [goal]` (program.ts).
func newPlanCmd(env *Env) *command {
	c := newCommand(env, "plan", "Generate a validated kalfa.plan.json by inspecting this repository")
	c.argument("[goal]", "what the run should accomplish; optional once docs/SPEC.md exists")
	c.option("-o, --out <path>", "where to write the plan").withDefault("kalfa.plan.json")
	c.option("-m, --model <model>", "model for the planner")
	c.option("--no-interview", "skip the questions and generate straight from the goal")
	c.option("-q, --questions <n>", "maximum questions to ask").withDefault("6")
	c.option("-f, --force", "overwrite an existing plan file")
	c.option("--print-prompt", "print the planning prompt and exit — no API call")
	c.setAction(func(ctx context.Context, inv *Invocation) error {
		opts := planOptions{plannerOptions: plannerOptions{interview: true}}
		opts.model, opts.hasModel = inv.String("model")
		if v, ok := inv.Value("interview"); ok && v == false {
			opts.interview = false
		}
		opts.questions, _ = inv.String("questions")
		opts.force = inv.Bool("force")
		opts.out, _ = inv.String("out")
		opts.printPrompt = inv.Bool("printPrompt")
		var goal *string
		if len(inv.Args) > 0 {
			goal = &inv.Args[0]
		}
		return planAction(ctx, env, goal, opts)
	})
	return c
}

// planOptions are the parsed options of `kalfa plan`.
type planOptions struct {
	plannerOptions
	out         string
	printPrompt bool
}

// resolveIn is path.resolve(cwd, p).
func resolveIn(cwd, p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(cwd, p)
}

// planAction is the action of `kalfa plan` (program.ts). goalArg nil is an
// omitted goal.
func planAction(ctx context.Context, env *Env, goalArg *string, opts planOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	cwd := env.Cwd
	outPath := resolveIn(cwd, opts.out)
	specText, hasSpec := spec.ReadSpec(cwd)

	// With a spec on disk the goal line is optional: the spec is the real
	// source of truth, and repeating it on the command line invites drift.
	goal := ""
	if goalArg != nil {
		goal = *goalArg
	} else if hasSpec {
		goal = "See " + spec.SPECPath + " — it is authoritative."
	}
	if goal == "" {
		return fail(env, "no goal given and no "+spec.SPECPath+" to plan from.\n"+
			"  write one:  kalfa spec \"<what you want built>\"\n"+
			"  or pass a goal:  kalfa plan \"<goal>\"")
	}

	if opts.printPrompt {
		// Printing needs no config: one that does not load only means that the
		// prompt says nothing about screenshots.
		cfg, err := plannerConfigFor(cwd)
		if err != nil {
			cfg = nil
		}
		screens := planning.DetectScreens(ctx, cfg, env.CapabilityProbe)
		writeString(env.Stdout, planning.PlanPromptWithScreens(goal, []planning.Answer{}, "", specText, screens)+"\n")
		return nil
	}
	if pathExists(outPath) && !opts.force {
		return fail(env, opts.out+" already exists — pass --force to overwrite it")
	}
	if !git.IsRepo(cwd) {
		return fail(env, "not a git repository — plan from inside the repo you want built")
	}

	planner, cfg, err := plannerInvoker(env, cwd, opts.modelFlag())
	if err != nil {
		return err
	}
	ctx, stop := cancelOnInterrupt(ctx, env)
	defer stop()

	costUsd := 0.0
	if hasSpec {
		writeString(env.Stdout, "planning from "+spec.SPECPath+"\n")
	}

	// A spec has already been through the interview; asking again is asking
	// twice for the same information.
	answers, err := runInterview(ctx, env, planner, goal, cwd, opts.interview && !hasSpec,
		questionCount(opts.questions), func(spent float64) { costUsd += spent })
	if err != nil {
		return err
	}

	writeString(env.Stdout, "writing the plan...\n")
	screens := planning.DetectScreens(ctx, cfg, env.CapabilityProbe)
	err = writePlan(ctx, env, planner, goal, cwd, outPath, answers, specText, screens, opts.out, &costUsd)
	if err == nil {
		return nil
	}
	var genErr *planning.PlanGenerationError
	if !errors.As(err, &genErr) {
		return err
	}
	writeString(env.Stderr, "kalfa: "+genErr.Message+"\n")
	if genErr.LastOutput != "" {
		scratch := filepath.Join(cwd, state.StateDir, "last-plan-attempt.txt")
		if _, err := state.EnsureStateDir(cwd, state.StateDir); err != nil {
			return err
		}
		if err := os.WriteFile(scratch, []byte(genErr.LastOutput), 0o666); err != nil {
			return err
		}
		writeString(env.Stderr, "the planner's last output is in "+scratch+"\n")
	}
	return &ExitError{Code: 1}
}

// writePlan is the try block of the plan action: generate, write, report.
func writePlan(ctx context.Context, env *Env, planner agents.Invoker, goal, cwd, outPath string,
	answers []planning.Answer, specText string, screens planning.Screens, out string, costUsd *float64) error {
	result, err := planning.GeneratePlan(ctx, planner, planning.GenerateOptions{
		Goal:    goal,
		Cwd:     cwd,
		Answers: answers,
		Spec:    specText,
		Screens: screens,
		OnAttempt: func(attempt int, errs string) {
			if attempt > 1 {
				writeString(env.Stdout, "  attempt "+strconv.Itoa(attempt)+" — previous plan failed validation:\n")
				for _, line := range firstLines(errs, 5) {
					writeString(env.Stdout, "    "+line+"\n")
				}
			}
		},
	})
	if err != nil {
		return err
	}
	*costUsd += result.CostUsd

	text, err := stringifyIndent(result.Plan)
	if err != nil {
		return err
	}
	if err := os.WriteFile(outPath, []byte(text), 0o666); err != nil {
		return err
	}

	p := result.Plan
	writeString(env.Stdout, "\nwrote "+out+" — "+strconv.Itoa(len(p.Tasks))+" tasks, "+usd(*costUsd)+"\n\n")
	generated := plan.AnalyseDeps(p)
	for i, task := range plan.TopoOrder(p) {
		deps := ""
		if len(task.Deps) > 0 {
			deps = "  <- " + strings.Join(task.Deps, ", ")
		}
		cost := ""
		if blast := generated.Cascade[task.ID]; blast > 0 {
			cost = "   [" + strconv.Itoa(blast) + " skipped if it blocks]"
		}
		writeString(env.Stdout, fmt.Sprintf("  %2d. %s: %s%s%s\n", i+1, task.ID, task.Title, deps, cost))
	}
	// The planner is the one that invents dependencies, so this is the first
	// moment the reader can act on it — before the plan is ever run.
	if advice := plan.FormatDepWarnings(p, ""); len(advice) > 0 {
		writeString(env.Stdout, "\n"+strings.Join(advice, "\n")+"\n")
	}
	writeString(env.Stdout, "\nRead it before running. Every vague `details` field becomes an\n"+
		"assumption recorded as an ADR that nobody will be awake to catch.\n"+
		"Then: kalfa run\n")
	return nil
}
