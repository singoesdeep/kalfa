package runner

import (
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
)

// blockedDetail is what the human needs in order to adjudicate: the last
// thing that stopped the task, and the worker's answer to it. "" when there
// is nothing to say.
func (r *Runner) blockedDetail(ctx *taskContext) string {
	parts := []string{}

	if len(ctx.lastGateResults) > 0 {
		failed := []string{}
		for _, g := range ctx.lastGateResults {
			if !g.Ok && (g.Skipped == nil || !*g.Skipped) {
				failed = append(failed, g.Name)
			}
		}
		if len(failed) == 0 {
			parts = append(parts, "GATES: all passed on the final attempt.")
		} else {
			parts = append(parts, "GATES: failed — "+strings.Join(failed, ", "))
		}
	}

	for _, item := range ctx.lastFeedback {
		parts = append(parts, strings.ToUpper(item.Kind)+" ("+item.Source+"):\n"+jsstr.Slice(item.Detail, 0, 1500))
	}

	// Where the untruncated version of everything above lives.
	if ctx.lastArtifactsDir != "" {
		lines := []string{"FULL EVIDENCE: " + ctx.lastArtifactsDir + "/"}
		// This report is committed in the worktree; the evidence is not.
		if r.workDir != r.opts.Cwd {
			lines = append(lines, "  (paths are under "+r.opts.Cwd+")")
		}
		for _, path := range unique(ctx.lastEvidence) {
			lines = append(lines, "  "+path)
		}
		parts = append(parts, strings.Join(lines, "\n"))
	}

	if ctx.lastReport != "" {
		// The recovery hint has to match reality.
		var hint string
		switch {
		case ctx.lastStashRef != "":
			hint = "the work is in the stash below and only needs committing."
		// G3:lanes
		// A lane's parked branch: "the work is on the branch below and only
		// needs bringing over."
		default:
			hint = "check `git log` and `git status` for where the work ended up — " +
				"nothing was stashed for this task."
		}
		parts = append(parts, "WORKER'S FINAL REPORT:\n"+jsstr.Slice(ctx.lastReport, 0, 1500)+"\n\n"+
			"If the worker is right and the blocker above is wrong, "+hint)
	}

	return strings.Join(parts, "\n\n")
}

// blockTask blocks the task: its work parked, its report written.
func (r *Runner) blockTask(task plan.Task, reason string, adrsBefore int, ctx *taskContext) (state.TaskStatus, error) {
	// G3:lanes
	// In a lane the block is serialized with the other lanes and the lane
	// discarded afterwards.
	return r.blockTaskNow(task, reason, adrsBefore, ctx)
}

// blockTaskNow stashes the task's work, records it blocked, and writes
// BLOCKED.md after the stash, so the report survives the work it describes.
func (r *Runner) blockTaskNow(task plan.Task, reason string, adrsBefore int, ctx *taskContext) (state.TaskStatus, error) {
	store := r.opts.Store
	cwd := r.workDir

	attempt := len(store.Task(task.ID).Attempts)

	// Counted here, before the stash, because the stash takes them with it.
	count, err := adrCount(ctx.dir)
	if err != nil {
		return "", err
	}
	adrsWritten := max(0, count-adrsBefore)

	stashRef := ""
	// G3:lanes
	// In a lane the work is committed to a branch of its own instead.
	if r.opts.Config.Policy.StashFailedWork {
		clean, err := git.IsClean(cwd)
		if err != nil {
			return "", err
		}
		if !clean {
			if err := r.phase(task.ID, attempt, state.PhaseStash, ""); err != nil {
				return "", err
			}
			stashRef, err = git.StashAll(cwd, "kalfa "+r.opts.RunID+" blocked "+task.ID)
			if err != nil {
				return "", err
			}
		}
	}
	if err := r.phase(task.ID, attempt, state.PhaseBlocked, reason); err != nil {
		return "", err
	}
	ctx.lastStashRef = stashRef

	if err := store.SetStatus(task.ID, state.TaskBlocked, func(t *state.TaskRecord) {
		t.Reason = &reason
		if adrsWritten > 0 {
			n := float64(adrsWritten)
			t.AdrsWritten = &n
		}
		if stashRef != "" {
			t.StashRef = &stashRef
		}
	}); err != nil {
		return "", err
	}
	// After the stash, never before: `git stash push -u` would sweep the
	// board away with the abandoned work.
	if err := r.refreshBoard(true); err != nil {
		return "", err
	}
	if err := r.event("task_blocked", fields{}.add("taskId", task.ID).add("attempt", attempt).add("reason", reason).
		add("adrsWritten", adrsWritten).str("stashRef", stashRef).str("artifactsDir", ctx.lastArtifactsDir).
		add("evidence", unique(ctx.lastEvidence))...); err != nil {
		return "", err
	}

	sections := []string{}
	// A review that did not converge puts its explanation first.
	if ctx.nonConvergence != nil {
		sections = append(sections, r.nonConvergenceDetail(ctx.nonConvergence))
	}
	if d := r.blockedDetail(ctx); d != "" {
		sections = append(sections, d)
	}
	// The records are the worker's own account of why it did what it did,
	// and on a blocked task they are inside the stash rather than the tree.
	if adrsWritten > 0 {
		where := "  See docs/adr/."
		if stashRef != "" {
			where = "  In the stash below, under docs/adr/. They are not in your tree."
		}
		// G3:lanes
		// A lane's parked branch: "  On the branch below, under docs/adr/.
		// They are not on the run branch."
		sections = append(sections, "DECISIONS RECORDED: "+strconv.Itoa(adrsWritten)+
			" — the worker's own account of its choices.\n"+where)
	}
	// G3:lanes
	// A lane's parked branch adds its ABANDONED WORK section here.
	if stashRef != "" {
		sections = append(sections, strings.Join([]string{
			"ABANDONED WORK: parked in stash " + stashRef,
			"  git stash list          find it",
			// By sha, not `stash@{0}` and never `pop`: the stash stack is
			// shared by every worktree of the repository.
			"  git stash apply " + stashRef,
			"                          bring it back into the working tree",
		}, "\n"))
	}
	detail := strings.Join(sections, "\n\n")
	if err := r.opts.Journal.RecordBlocked(task.ID, task.Title, reason, detail, cwd); err != nil {
		return "", err
	}
	ctx.blockDetail = detail
	// BLOCKED.md is written after the stash on purpose: the report must
	// survive even though the work it describes was parked.
	if err := r.commitBookkeeping("kalfa: blocked " + task.ID); err != nil {
		return "", err
	}
	r.emit(Event{Type: "task_done", Fields: fields{}.add("taskId", task.ID).add("status", string(state.TaskBlocked)).
		add("reason", reason).str("artifactsDir", ctx.lastArtifactsDir)})
	return state.TaskBlocked, nil
}
