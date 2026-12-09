package cli

import (
	"context"

	"github.com/singoesdeep/kalfa/internal/prompts"
)

// newContractCmd is `kalfa contract` (program.ts).
func newContractCmd(env *Env) *command {
	c := newCommand(env, "contract", "Print the autonomy contract handed to every agent")
	c.setAction(func(_ context.Context, _ *Invocation) error {
		writeString(env.Stdout, prompts.AutonomyContract+"\n")
		return nil
	})
	return c
}
