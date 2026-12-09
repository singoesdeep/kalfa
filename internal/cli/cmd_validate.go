package cli

// newValidateCmd is `kalfa validate` (program.ts).
func newValidateCmd(env *Env) *command {
	c := newCommand(env, "validate", "Check the config and plan without running anything")
	c.option("-c, --config <path>", "config file")
	c.option("-p, --plan <path>", "plan file").withDefault("kalfa.plan.json")
	c.setAction(notPorted(env, "validate"))
	return c
}
