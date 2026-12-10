package runner

import (
	"strconv"
	"strings"
	"time"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/gates"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/state"
)

// SetupError is a setup command that failed; nothing was spent on agents.
type SetupError struct {
	Message string
}

func (e *SetupError) Error() string { return e.Message }

// defaultSetupTimeoutMs is the per-command ceiling when Options.SetupTimeoutMs
// is not set: 30 minutes.
const defaultSetupTimeoutMs = 30 * 60 * 1000

// runSetup runs isolation.setup once in the work dir, before the first task.
//
// A fresh worktree has no node_modules and no build output. Without an
// install every gate fails for a reason that has nothing to do with the
// work, and each task burns all its attempts discovering that. So a setup
// failure stops the run here, with the full output on disk, at the cost of
// nothing but the setup itself. The failure is a *SetupError.
func (r *Runner) runSetup(commands []string) error {
	journal, store, artifacts := r.opts.Journal, r.opts.Store, r.opts.Artifacts
	cwd := r.workDir
	// Before any task has run, the tree should be exactly the branch, so
	// anything at all is setup's doing — including what a failed setup left
	// behind in a worktree that is now being reused. Afterwards, only what is
	// new counts.
	before := map[string]bool{}
	if store.Run().Tasks.Len() > 0 {
		lines, err := git.StatusLines(cwd)
		if err != nil {
			return err
		}
		for _, line := range lines {
			before[line] = true
		}
	}
	timeoutMs := r.opts.SetupTimeoutMs
	if timeoutMs == 0 {
		timeoutMs = defaultSetupTimeoutMs
	}

	for index, command := range commands {
		name := "setup-" + strconv.Itoa(index+1)
		var sinks *gates.GateSinks
		if artifacts != nil {
			stdout, err := artifacts.RunSink("setup/" + name + ".stdout.log")
			if err != nil {
				return err
			}
			stderr, err := artifacts.RunSink("setup/" + name + ".stderr.log")
			if err != nil {
				return err
			}
			stdout.Write("# " + jsstr.ISOString(time.Now()) + "  $ " + command + "\n")
			sinks = &gates.GateSinks{Stdout: gateSink(stdout), Stderr: gateSink(stderr)}
		}
		stdoutPath, stderrPath := "", ""
		if sinks != nil {
			stdoutPath, stderrPath = sinks.Stdout.Path, sinks.Stderr.Path
		}
		r.emit(Event{Type: "setup", Fields: fields{}.add("command", command).add("index", index).add("total", len(commands))})
		if err := r.event("setup_started", fields{}.add("command", command).add("index", index).
			str("stdoutPath", stdoutPath)...); err != nil {
			return err
		}

		var obs *gates.GateObserver
		if sinks != nil {
			obs = &gates.GateObserver{Sinks: func(config.Gate) *gates.GateSinks { return sinks }}
		}
		result := gates.RunGate(r.ctx, config.Gate{
			Name:           name,
			Run:            command,
			Required:       true,
			TimeoutMs:      timeoutMs,
			MaxOutputChars: 4000,
		}, cwd, obs)

		r.emit(Event{Type: "setup", Fields: fields{}.add("command", command).add("index", index).add("total", len(commands)).
			add("ok", result.Ok).add("exitCode", result.ExitCode).add("durationMs", result.DurationMs).
			str("stdoutPath", stdoutPath)})
		if err := journal.Event("setup_finished", fields{}.add("command", command).add("index", index).
			add("ok", result.Ok).add("exitCode", result.ExitCode).add("durationMs", result.DurationMs).
			str("stdoutPath", stdoutPath).str("stderrPath", stderrPath)...); err != nil {
			return err
		}

		if !result.Ok {
			message := "setup command `" + command + "` exited " + strconv.Itoa(result.ExitCode) + " in " + cwd +
				" — no agent was started.\n"
			if sinks != nil {
				message += "  full output: " + stdoutPath + ", " + stderrPath + "\n"
			}
			if result.Output != "" {
				lines := strings.Split(result.Output, "\n")
				lines = lines[max(0, len(lines)-15):]
				for i, l := range lines {
					lines[i] = "  | " + l
				}
				message += strings.Join(lines, "\n") + "\n"
			}
			// A resume reuses this worktree, which is right for a fix to
			// kalfa.yaml or the machine and wrong for one committed to the
			// repository: the worktree's branch was cut before that commit.
			return r.failSetup(message,
				"If the fix is in kalfa.yaml or on this machine, resume — setup runs again in the same worktree:\n"+
					"  kalfa run --run-id "+r.opts.RunID+"\n"+
					"If the fix is a commit to the repository, start a new run so the worktree includes it:\n"+
					"  kalfa run --new")
		}
	}

	// Anything setup left that git does not ignore would be committed by the
	// first `git add --all`, into the user's history, as Kalfa bookkeeping.
	after, err := git.StatusLines(cwd)
	if err != nil {
		return err
	}
	left := []string{}
	for _, line := range after {
		if !before[line] {
			left = append(left, line)
		}
	}
	if len(left) > 0 {
		shown := left[:min(len(left), 10)]
		indented := make([]string, len(shown))
		for i, l := range shown {
			indented[i] = "  " + l
		}
		return r.failSetup("setup left files git does not ignore in "+cwd+":\n"+
			strings.Join(indented, "\n")+
			"\n  They would be committed into the run branch.\n",
			"Add them to .gitignore, commit that, and start a new run — this run's worktree was\n"+
				"cut before that commit and would never see it:\n"+
				"  kalfa run --new")
	}

	completed := jsstr.ISOString(time.Now())
	return store.SetRunMeta(state.RunMeta{SetupCompletedAt: &completed})
}

// failSetup journals the failure and returns it as a *SetupError, the
// remedy appended to the message.
func (r *Runner) failSetup(message, remedy string) error {
	if err := r.event("setup_failed", field("error", message)); err != nil {
		return err
	}
	return &SetupError{Message: message + remedy}
}
