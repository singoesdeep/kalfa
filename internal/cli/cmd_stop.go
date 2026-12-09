package cli

// newStopCmd is `kalfa stop` (program.ts).
func newStopCmd(env *Env) *command {
	c := newCommand(env, "stop", "Stop the running build or autopilot chain and leave it resumable")
	c.setAction(notPorted(env, "stop"))
	return c
}
