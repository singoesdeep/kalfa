package cli

// newInitCmd is `kalfa init` (program.ts).
func newInitCmd(env *Env) *command {
	c := newCommand(env, "init", "Write a starter kalfa.yaml, kalfa.plan.json, and the agent skill")
	c.option("-f, --force", "overwrite existing files")
	c.setAction(notPorted(env, "init"))
	return c
}
