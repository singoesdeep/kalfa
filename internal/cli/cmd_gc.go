package cli

// newGcCmd is `kalfa gc` (gc.ts). --keep and --older-than are checked by
// the action (internal/gc), not by commander.
func newGcCmd(env *Env) *command {
	c := newCommand(env, "gc", "Remove worktrees (and with --artifacts, artifacts) of finished runs; lists only, unless --yes")
	c.option("--keep <n>", "keep the newest n finished runs (default: isolation.gc.keep, else 3)")
	c.option("--older-than <days>", "only runs that finished more than this many days ago (default: isolation.gc.older_than_days)")
	c.option("--artifacts", "also remove each run's .kalfa/runs/<id>/artifacts/ (default: isolation.gc.artifacts)")
	c.option("--no-artifacts", "keep artifacts even when isolation.gc.artifacts is true")
	c.option("--yes", "remove; without it gc only lists what it would remove")
	c.option("--json", "print the plan or the results as JSON")
	c.setAction(notPorted(env, "gc"))
	return c
}
