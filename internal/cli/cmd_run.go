package cli

// newRunCmd is `kalfa run` (program.ts).
func newRunCmd(env *Env) *command {
	c := newCommand(env, "run", "Run the plan unattended")
	c.option("-c, --config <path>", "config file")
	c.option("-p, --plan <path>", "plan file").withDefault("kalfa.plan.json")
	c.option("--run-id <id>", "resume an existing run instead of starting a new one")
	c.option("--dry-run", "print the execution order and exit")
	c.option("--force", "take the run lock even if another run appears to hold it")
	c.option("--new", "start a fresh run even though an earlier one was interrupted")
	c.option("-v, --verbose", "print every command, tool call and gate line as it happens")
	c.option("--jsonl", "emit the structured event stream on stdout instead of prose")
	c.option("--no-artifacts", "do not persist per-attempt stdout, gate output or reviews")
	c.setAction(notPorted(env, "run"))
	return c
}
