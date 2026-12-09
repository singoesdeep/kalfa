package cli

import (
	"context"
	"strings"

	"github.com/singoesdeep/kalfa/internal/followup"
)

// newFollowupCmd is `kalfa followup` (program.ts).
func newFollowupCmd(env *Env) *command {
	c := newCommand(env, "followup", "Carry a run's review findings forward: the kalfa.findings.json ledger, a findings list and a follow-up plan")
	c.option("--run-id <id>", "the run to follow up (default: the most recent one)")
	c.option("--force", "overwrite an existing kalfa.plan.json")
	c.setAction(func(_ context.Context, inv *Invocation) error {
		// Reads .kalfa/ and writes three files. Calls no agents and spends nothing.
		policy, err := followup.PolicyFor(env.Cwd, "")
		if err != nil {
			return fail(env, err.Error())
		}
		runID, _ := inv.String("runId")
		code, err := followup.Followup(followup.FollowupOptions{
			Cwd:                env.Cwd,
			RunID:              runID,
			Force:              inv.Bool("force"),
			MaxFollowupRounds:  policy.MaxFollowupRounds,
			MaxFindingsPerTask: policy.MaxFindingsPerTask,
			Write: func(text string) {
				if strings.HasPrefix(text, "kalfa: ") {
					writeString(env.Stderr, text)
				} else {
					writeString(env.Stdout, text)
				}
			},
		})
		// An error is the exception the TypeScript lets escape, with nothing
		// printed for it (ADR 0232); Run prints it (ADR 0248).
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
