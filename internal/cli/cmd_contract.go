package cli

// newContractCmd is `kalfa contract` (program.ts).
func newContractCmd(env *Env) *command {
	c := newCommand(env, "contract", "Print the autonomy contract handed to every agent")
	c.setAction(notPorted(env, "contract"))
	return c
}
