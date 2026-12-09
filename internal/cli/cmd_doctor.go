package cli

// newDoctorCmd is `kalfa doctor` (program.ts).
func newDoctorCmd(env *Env) *command {
	c := newCommand(env, "doctor", "Check that this repository and machine are ready for a run")
	c.option("-c, --config <path>", "config file")
	c.option("-p, --plan <path>", "plan file").withDefault("kalfa.plan.json")
	c.option("--json", "machine-readable output")
	c.setAction(notPorted(env, "doctor"))
	return c
}
