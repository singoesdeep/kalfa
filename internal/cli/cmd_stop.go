package cli

import (
	"context"

	"github.com/singoesdeep/kalfa/internal/runner/stop"
)

// newStopCmd is `kalfa stop` (program.ts): the exit code is stopRun's, with
// the real tree kill and everything written to stdout. An error stopRun
// returns where the TypeScript throws becomes 'kalfa: <err>' and 1 (ADR 0248).
func newStopCmd(env *Env) *command {
	c := newCommand(env, "stop", "Stop the running build or autopilot chain and leave it resumable")
	c.setAction(func(_ context.Context, _ *Invocation) error {
		code, err := stop.StopRun(stop.Options{
			Cwd:      env.Cwd,
			TreeKill: stop.SystemTreeKill("", stop.DefaultGraceMs, stop.Inject{}),
			Write:    func(text string) { writeString(env.Stdout, text) },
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
