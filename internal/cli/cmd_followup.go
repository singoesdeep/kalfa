package cli

// newFollowupCmd is `kalfa followup` (program.ts).
func newFollowupCmd(env *Env) *command {
	c := newCommand(env, "followup", "Carry a run's review findings forward: the kalfa.findings.json ledger, a findings list and a follow-up plan")
	c.option("--run-id <id>", "the run to follow up (default: the most recent one)")
	c.option("--force", "overwrite an existing kalfa.plan.json")
	c.setAction(notPorted(env, "followup"))
	return c
}
