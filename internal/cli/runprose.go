package cli

import (
	"strings"
	"time"

	"github.com/singoesdeep/kalfa/internal/board"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/runner"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// writeRunStart is writeRunStart (src/cli/run-prose.ts): the lines a run
// prints before its first event. Of run it reads Cwd, RunID, Plan, Config
// and Journal, the TypeScript's Pick of RunnerOptions.
func writeRunStart(out func(string), run runner.Options, workspace runner.Workspace) {
	out("kalfa run " + run.RunID + "\n" + run.Plan.Goal + "\n")
	if workspace.Mode == "worktree" {
		out("worktree " + workspace.WorkDir + " (" + workspace.Action + ") on " + workspace.Branch +
			" — your checkout is not touched\n")
		if parallel := run.Config.Policy.Parallel; parallel > 1 {
			text := "parallel up to " + validation.FormatNumber(float64(parallel)) +
				" tasks — each in a worktree under " + runner.TasksRootFor(workspace.WorkDir)
			if setup := run.Config.Isolation.Setup; len(setup) > 0 {
				text += ", set up with " + strings.Join(setup, " && ")
			}
			out(text + "\n")
		}
	}
	out("events in " + state.RepoRelative(run.Cwd, run.Journal.Path()) + " · follow with: kalfa status --watch\n\n")
}

// writeRunTotals is writeRunTotals: the line a run ends on. The elapsed
// time is now - startedAt, both given, where the TypeScript reads
// Date.now() (ADR 0258).
func writeRunTotals(out func(string), summary runner.RunSummary, record *state.RunRecord, startedAt, now time.Time) {
	counts := summary.Counts
	count := func(s state.TaskStatus) string { return validation.FormatNumber(float64(counts[s])) }
	text := "\n" + count(state.TaskDone) + " done, " + count(state.TaskBlocked) + " blocked, " +
		count(state.TaskSkipped) + " skipped"
	if counts[state.TaskRunning] > 0 {
		text += ", " + count(state.TaskRunning) + " interrupted (a resume restarts them)"
	}
	elapsedMs := float64(now.Sub(startedAt).Milliseconds())
	text += "  ·  " + board.CostLabel(summary.CostUsd, record, statusUsd) +
		"  ·  " + jsstr.ToFixed(elapsedMs/1000, 1) + "s\n"
	out(text)
	if reviewed := state.ReviewedSummary(record.ReviewedCount()); reviewed != "" {
		out(reviewed + "\n")
	}
	if caveat, ok := board.CostCaveat(record); ok {
		out(caveat + "\n")
	}
}
