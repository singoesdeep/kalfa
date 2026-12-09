package cli

// newPlanCmd is `kalfa plan [goal]` (program.ts).
func newPlanCmd(env *Env) *command {
	c := newCommand(env, "plan", "Generate a validated kalfa.plan.json by inspecting this repository")
	c.argument("[goal]", "what the run should accomplish; optional once docs/SPEC.md exists")
	c.option("-o, --out <path>", "where to write the plan").withDefault("kalfa.plan.json")
	c.option("-m, --model <model>", "model for the planner")
	c.option("--no-interview", "skip the questions and generate straight from the goal")
	c.option("-q, --questions <n>", "maximum questions to ask").withDefault("6")
	c.option("-f, --force", "overwrite an existing plan file")
	c.option("--print-prompt", "print the planning prompt and exit — no API call")
	c.setAction(notPorted(env, "plan"))
	return c
}
