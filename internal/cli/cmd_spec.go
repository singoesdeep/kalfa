package cli

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/planning"
	"github.com/singoesdeep/kalfa/internal/spec"
)

// newSpecCmd is `kalfa spec <goal>` (program.ts).
func newSpecCmd(env *Env) *command {
	c := newCommand(env, "spec", "Write docs/PRD.md and docs/SPEC.md by inspecting this repository")
	c.argument("<goal>", "what you want built, in a sentence or two")
	c.option("-m, --model <model>", "model for the planner")
	c.option("--no-interview", "skip the questions")
	c.option("-q, --questions <n>", "maximum questions to ask").withDefault("6")
	c.option("-f, --force", "overwrite existing documents")
	c.setAction(func(ctx context.Context, inv *Invocation) error {
		opts := plannerOptions{interview: true}
		opts.model, opts.hasModel = inv.String("model")
		if v, ok := inv.Value("interview"); ok && v == false {
			opts.interview = false
		}
		opts.questions, _ = inv.String("questions")
		opts.force = inv.Bool("force")
		return specAction(ctx, env, inv.Args[0], opts)
	})
	return c
}

// plannerOptions are the options `kalfa spec` and `kalfa plan` share.
type plannerOptions struct {
	model    string
	hasModel bool
	// interview is false only for --no-interview.
	interview bool
	questions string
	force     bool
}

func (o plannerOptions) modelFlag() *string {
	if !o.hasModel {
		return nil
	}
	m := o.model
	return &m
}

// specAction is the action of `kalfa spec` (program.ts).
func specAction(ctx context.Context, env *Env, goal string, opts plannerOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	cwd := env.Cwd
	if !git.IsRepo(cwd) {
		return fail(env, "not a git repository — spec from inside the repo you want built")
	}
	for _, rel := range []string{spec.PRDPath, spec.SPECPath} {
		if pathExists(filepath.Join(cwd, rel)) && !opts.force {
			return fail(env, rel+" already exists — pass --force to overwrite it")
		}
	}

	planner, _, err := plannerInvoker(env, cwd, opts.modelFlag())
	if err != nil {
		return err
	}
	ctx, stop := cancelOnInterrupt(ctx, env)
	defer stop()

	costUsd := 0.0
	answers, err := runInterview(ctx, env, planner, goal, cwd, opts.interview,
		questionCount(opts.questions), func(spent float64) { costUsd += spent })
	if err != nil {
		return err
	}

	writeString(env.Stdout, "writing the specification...\n")
	result, err := planning.GenerateSpec(ctx, planner, planning.GenerateSpecOptions{
		Goal:    goal,
		Cwd:     cwd,
		Answers: answers,
		OnAttempt: func(attempt int, problems string) {
			if attempt > 1 {
				writeString(env.Stdout, "  attempt "+strconv.Itoa(attempt)+" — previous draft rejected:\n")
				for _, line := range firstLines(problems, 4) {
					writeString(env.Stdout, "    "+line+"\n")
				}
			}
		},
	})
	if err != nil {
		var genErr *planning.PlanGenerationError
		if errors.As(err, &genErr) {
			return fail(env, genErr.Message)
		}
		return err
	}
	costUsd += result.CostUsd
	prd, specPath, err := planning.WriteSpec(cwd, result.Docs)
	if err != nil {
		return err
	}

	writeString(env.Stdout, "\nwrote "+prd+" and "+specPath+" — "+usd(costUsd)+"\n\n")
	writeString(env.Stdout, "Read SPEC.md, and pay attention to its Non-goals section — that is what\n"+
		"stops an unattended agent building things nobody asked for.\n\n"+
		"Then: kalfa plan\n")
	return nil
}

// firstLines is text.split('\n').slice(0, n).
func firstLines(text string, n int) []string {
	lines := strings.Split(text, "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return lines
}
