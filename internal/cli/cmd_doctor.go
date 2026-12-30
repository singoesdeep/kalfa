package cli

import (
	"context"

	"github.com/singoesdeep/kalfa/internal/doctor"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/state"
)

// newDoctorCmd is `kalfa doctor` (program.ts).
func newDoctorCmd(env *Env) *command {
	c := newCommand(env, "doctor", "Check that this repository and machine are ready for a run")
	c.option("-c, --config <path>", "config file")
	c.option("-p, --plan <path>", "plan file").withDefault("kalfa.plan.json")
	c.option("--json", "machine-readable output")
	c.setAction(func(ctx context.Context, inv *Invocation) error {
		// The state directory is claimed first, for the same reason `run`
		// does it: doctor's clean-tree check would otherwise report Kalfa's
		// own operator logs as the user's uncommitted work.
		if git.IsRepo(env.Cwd) {
			if _, err := state.EnsureStateDir(env.Cwd, state.StateDir); err != nil {
				return err
			}
		}
		configPath, _ := inv.String("config")
		planPath, _ := inv.String("plan")
		report, err := doctor.RunDoctor(ctx, doctor.DoctorOptions{
			Cwd: env.Cwd, ConfigPath: configPath, PlanPath: planPath, FindBrowser: env.FindBrowser,
		})
		if err != nil {
			return err
		}
		if inv.Bool("json") {
			text, err := stringifyIndent(report)
			if err != nil {
				return err
			}
			writeString(env.Stdout, text)
		} else {
			writeString(env.Stdout, doctor.RenderReport(report)+"\n")
		}
		if !report.OK {
			return &ExitError{Code: 1}
		}
		return nil
	})
	return c
}
