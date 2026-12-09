package cli

import (
	"context"

	"github.com/singoesdeep/kalfa/internal/gc"
)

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
	c.setAction(func(_ context.Context, inv *Invocation) error {
		opts := gcOptions(inv)
		// runGc's errors become 'kalfa: <message>' and exit code 1 (ADR 0229).
		if err := gc.RunCommand(env.Cwd, opts, func(text string) { writeString(env.Stdout, text) }, gc.Seams{}); err != nil {
			return fail(env, err.Error())
		}
		return nil
	})
	return c
}

// gcOptions maps the parsed flags to runGc's options. Artifacts stays nil
// unless --artifacts or --no-artifacts was given, so that
// isolation.gc.artifacts supplies the default.
func gcOptions(inv *Invocation) gc.CommandOptions {
	opts := gc.CommandOptions{Yes: inv.Bool("yes"), JSON: inv.Bool("json")}
	if keep, ok := inv.String("keep"); ok {
		opts.Keep = &keep
	}
	if olderThan, ok := inv.String("olderThan"); ok {
		opts.OlderThan = &olderThan
	}
	if v, ok := inv.Value("artifacts"); ok {
		if artifacts, isBool := v.(bool); isBool {
			opts.Artifacts = &artifacts
		}
	}
	return opts
}
