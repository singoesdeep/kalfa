package cli

import (
	"context"
	"strings"
)

// newStatusCmd is `kalfa status` (program.ts). Text that starts with
// 'kalfa: ' goes to stderr, everything else to stdout.
func newStatusCmd(env *Env) *command {
	c := newCommand(env, "status", "Where the current run got to")
	c.option("-p, --plan <path>", "plan file").withDefault("kalfa.plan.json")
	c.option("--json", "machine-readable output")
	c.option("-w, --watch", "follow the run until it finishes; exits 0 clean, 2 needs you, 3 the run died")
	c.option("--interval <ms>", "how often --watch checks for new events").withDefault("1000")
	c.setAction(func(_ context.Context, inv *Invocation) error {
		if inv.Bool("watch") {
			return fail(env, "kalfa status --watch is not ported to Go yet")
		}
		planPath, _ := inv.String("plan")
		code, err := showStatus(statusOptions{
			Cwd:      env.Cwd,
			PlanPath: planPath,
			JSON:     inv.Bool("json"),
			Write: func(text string) {
				if strings.HasPrefix(text, "kalfa: ") {
					writeString(env.Stderr, text)
				} else {
					writeString(env.Stdout, text)
				}
			},
		})
		if err != nil {
			return err
		}
		if code != 0 {
			return &ExitError{Code: code}
		}
		return nil
	})
	return c
}
