package cli

// newStatusCmd is `kalfa status` (program.ts).
func newStatusCmd(env *Env) *command {
	c := newCommand(env, "status", "Where the current run got to")
	c.option("-p, --plan <path>", "plan file").withDefault("kalfa.plan.json")
	c.option("--json", "machine-readable output")
	c.option("-w, --watch", "follow the run until it finishes; exits 0 clean, 2 needs you, 3 the run died")
	c.option("--interval <ms>", "how often --watch checks for new events").withDefault("1000")
	c.setAction(notPorted(env, "status"))
	return c
}
