package cli

import (
	"context"
	"errors"

	"github.com/singoesdeep/kalfa/internal/config"
)

// newValidateCmd is `kalfa validate` (program.ts).
func newValidateCmd(env *Env) *command {
	c := newCommand(env, "validate", "Check the config and plan without running anything")
	c.option("-c, --config <path>", "config file")
	c.option("-p, --plan <path>", "plan file").withDefault("kalfa.plan.json")
	c.setAction(func(_ context.Context, inv *Invocation) error {
		configPath, _ := inv.String("config")
		planPath, _ := inv.String("plan")
		err := validate(env, configPath, planPath)
		var cfgErr *config.ConfigError
		if errors.As(err, &cfgErr) {
			return fail(env, cfgErr.Message)
		}
		return err
	})
	return c
}

// validate loads the config and the plan and writes the report the
// TypeScript action writes; config.RenderValidate holds its text.
func validate(env *Env, configPath, planPath string) error {
	cfg, cfgPath, err := config.LoadConfig(env.Cwd, configPath)
	if err != nil {
		return err
	}
	p, resolvedPlan, err := config.LoadPlan(env.Cwd, planPath)
	if err != nil {
		return err
	}
	writeString(env.Stdout, config.RenderValidate(cfg, cfgPath, p, resolvedPlan))
	return nil
}
