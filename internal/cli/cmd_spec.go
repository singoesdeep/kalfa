package cli

// newSpecCmd is `kalfa spec <goal>` (program.ts).
func newSpecCmd(env *Env) *command {
	c := newCommand(env, "spec", "Write docs/PRD.md and docs/SPEC.md by inspecting this repository")
	c.argument("<goal>", "what you want built, in a sentence or two")
	c.option("-m, --model <model>", "model for the planner")
	c.option("--no-interview", "skip the questions")
	c.option("-q, --questions <n>", "maximum questions to ask").withDefault("6")
	c.option("-f, --force", "overwrite existing documents")
	c.setAction(notPorted(env, "spec"))
	return c
}
