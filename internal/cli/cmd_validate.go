package cli

import (
	"context"
	"errors"
	"strings"

	"github.com/singoesdeep/kalfa/internal/capability"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/gates"
	"github.com/singoesdeep/kalfa/internal/plan"
)

// newValidateCmd is `kalfa validate` (program.ts).
func newValidateCmd(env *Env) *command {
	c := newCommand(env, "validate", "Check the config and plan without running anything")
	c.option("-c, --config <path>", "config file")
	c.option("-p, --plan <path>", "plan file").withDefault("kalfa.plan.json")
	c.setAction(func(ctx context.Context, inv *Invocation) error {
		if ctx == nil {
			ctx = context.Background()
		}
		configPath, _ := inv.String("config")
		planPath, _ := inv.String("plan")
		err := validate(ctx, env, configPath, planPath)
		var cfgErr *config.ConfigError
		if errors.As(err, &cfgErr) {
			return fail(env, cfgErr.Message)
		}
		return err
	})
	return c
}

// validate loads the config and the plan and writes the report the
// TypeScript action writes; config.RenderValidate holds its text. A plan with
// non-build tasks also needs agents that can carry them out, and the report
// then says which.
func validate(ctx context.Context, env *Env, configPath, planPath string) error {
	cfg, cfgPath, err := config.LoadConfig(env.Cwd, configPath)
	if err != nil {
		return err
	}
	p, resolvedPlan, err := config.LoadPlan(env.Cwd, planPath)
	if err != nil {
		return err
	}
	caps, err := capability.Require(ctx, cfg, env.CapabilityProbe, p)
	if err != nil {
		return fail(env, err.Error())
	}
	routes, err := renderRoutes(cfg, caps, p)
	if err != nil {
		return err
	}
	const ok = "\nok\n"
	report := strings.TrimSuffix(config.RenderValidate(cfg, cfgPath, p, resolvedPlan), ok)
	writeString(env.Stdout, report+routes+renderDesignWarnings(cfg, p)+ok)
	return nil
}

// renderRoutes is a line per non-build task saying who makes its product and
// who reviews it; "" when there is none.
func renderRoutes(cfg config.Config, caps []capability.AgentCaps, p plan.Plan) (string, error) {
	var b strings.Builder
	for _, task := range p.Tasks {
		if !task.IsProduct() {
			continue
		}
		choice, err := capability.Pick(cfg, caps, task)
		if err != nil {
			return "", err
		}
		if b.Len() == 0 {
			b.WriteString("\n")
		}
		b.WriteString("  " + task.ID + " (" + task.KindOrBuild() + "): made by " + agentName(choice.Role, choice.Producer) +
			", reviewed by " + agentName(choice.ReviewerRole, choice.Reviewer))
		if capability.SameModel(choice.Producer, choice.Reviewer) {
			b.WriteString(" (the same model: a weaker review)")
		}
		b.WriteString("\n")
	}
	return b.String(), nil
}

// renderDesignWarnings is a warning per design task none of whose own gates
// declares image outputs; "" when there is none. It follows the routes, which
// have a line for each of these tasks.
func renderDesignWarnings(cfg config.Config, p plan.Plan) string {
	var b strings.Builder
	for _, task := range p.Tasks {
		if task.KindOrBuild() != plan.KindDesign ||
			len(gates.DeclaringImages(gates.GatesForTask(cfg.Gates, task.Gates))) > 0 {
			continue
		}
		b.WriteString("  warning:  " + task.ID + " (design): none of its gates declares image outputs, so its\n" +
			"            screenshots have to come from the builder itself, saved under\n" +
			"            its `output`, " + task.ProductPath() + ". Give it a gate with `outputs`,\n" +
			"            for example one that uses `kalfa snap`.\n")
	}
	return b.String()
}

// agentName is a role with its provider and model: "artist (command:sdxl)".
func agentName(role string, agent config.Agent) string {
	name := agent.Provider
	if agent.Model != nil && *agent.Model != "" {
		name += ":" + *agent.Model
	}
	return role + " (" + name + ")"
}
