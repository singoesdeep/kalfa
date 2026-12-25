package runner

import (
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/adr"
	"github.com/singoesdeep/kalfa/internal/board"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/prompts"
	"github.com/singoesdeep/kalfa/internal/state"
)

// commitBookkeeping commits Kalfa's own files (the board, BLOCKED.md, the
// decision index) when there is anything to commit.
func (r *Runner) commitBookkeeping(message string) error {
	if !r.opts.Config.Policy.CommitPerTask {
		return nil
	}
	clean, err := git.IsClean(r.workDir)
	if err != nil || clean {
		return err
	}
	_, err = git.CommitAll(r.workDir, message)
	return err
}

// setupBranch cuts the run's branch, unless configured to work in place,
// and returns the branch the run is on.
func (r *Runner) setupBranch() (string, error) {
	policy := r.opts.Config.Policy
	if policy.UseCurrentBranch {
		return git.CurrentBranch(r.workDir)
	}
	name := RunBranch(policy, r.opts.RunID)
	if git.BranchExists(r.workDir, name) {
		return git.CurrentBranch(r.workDir)
	}
	if err := git.CreateBranch(r.workDir, name); err != nil {
		return "", err
	}
	return name, nil
}

// refreshBoard re-renders TASKS.md. Called after every status change so a
// run killed mid-task still leaves an accurate board on disk.
func (r *Runner) refreshBoard(now bool) error {
	// In parallel lanes the run worktree may be mid-landing or mid-replan,
	// and a board written under either would be swept into the wrong commit
	// or read as the planner changing the tree. So there the board is
	// written only right before a bookkeeping commit (now), inside the
	// serialized section, and the run worktree is clean everywhere else.
	// State is still written at once; `kalfa status` reads that.
	if r.lanes != nil && !now {
		return nil
	}
	p := r.currentPlan()
	var err error
	r.opts.Store.View(func(run *state.RunRecord) { err = board.WriteBoard(r.workDir, p, run) })
	return err
}

// remainingAfter is the tasks still to come after current, so the reviewer
// can spot a change that paints one of them into a corner.
func (r *Runner) remainingAfter(current plan.Task) []prompts.TaskRef {
	ordered := plan.TopoOrder(r.currentPlan())
	index := -1
	for i, t := range ordered {
		if t.ID == current.ID {
			index = i
			break
		}
	}
	out := []prompts.TaskRef{}
	for _, t := range ordered[index+1:] {
		if !r.opts.Store.IsDone(t.ID) {
			out = append(out, prompts.TaskRef{ID: t.ID, Title: t.Title})
		}
	}
	return out
}

// completedSoFar is the tasks already committed in this run, in plan order.
func (r *Runner) completedSoFar() []prompts.TaskRef {
	out := []prompts.TaskRef{}
	for _, t := range plan.TopoOrder(r.currentPlan()) {
		if r.opts.Store.IsDone(t.ID) {
			out = append(out, prompts.TaskRef{ID: t.ID, Title: t.Title})
		}
	}
	return out
}

// markTaskDone sets the task done with extra applied to its record. A task
// landed over a review that did not converge records it and says so in the
// journal, and one that made a product records it as reviewed only.
func (r *Runner) markTaskDone(ctx *taskContext, taskID string, extra func(*state.TaskRecord), landedOverReview *state.LandedOverReview) error {
	if err := r.opts.Store.SetStatus(taskID, state.TaskDone, func(t *state.TaskRecord) {
		extra(t)
		if ctx.products != nil {
			checked := state.CheckedByReview
			t.Checked, t.Products = &checked, ctx.products
		}
		if landedOverReview != nil {
			t.LandedOverReview = landedOverReview
		}
	}); err != nil {
		return err
	}
	if landedOverReview == nil {
		return nil
	}
	return r.event("task_landed_over_review", field("taskId", taskID), field("attempts", landedOverReview.Attempts),
		field("findings", landedOverReview.Findings))
}

// commitMessage is the commit message a passed task lands with.
func (r *Runner) commitMessage(task plan.Task, attempt int) string {
	return jsstr.Trim(strings.Join([]string{
		task.ID + ": " + task.Title,
		"",
		jsstr.Slice(jsstr.Trim(task.Details), 0, 500),
		"",
		"kalfa-run: " + r.opts.RunID,
		"kalfa-attempts: " + strconv.Itoa(attempt),
	}, "\n"))
}

// adrCount is readAdrs(dir).length.
func adrCount(dir string) (int, error) {
	entries, err := adr.ReadAdrs(dir)
	return len(entries), err
}

// completeTask lands a passed task: its commit, its record, the board.
func (r *Runner) completeTask(task plan.Task, attempt, adrsBefore int, ctx *taskContext, landedOverReview *state.LandedOverReview) (state.TaskStatus, error) {
	count, err := adrCount(ctx.dir)
	if err != nil {
		return "", err
	}
	adrsWritten := float64(max(0, count-adrsBefore))
	artifactsDir, err := r.artifactsDir(task.ID, attempt)
	if err != nil {
		return "", err
	}

	if !r.opts.Config.Policy.CommitPerTask {
		if err := r.markTaskDone(ctx, task.ID, func(t *state.TaskRecord) { t.AdrsWritten = &adrsWritten }, landedOverReview); err != nil {
			return "", err
		}
		if err := r.refreshBoard(false); err != nil {
			return "", err
		}
		if err := r.event("task_done", fields{}.add("taskId", task.ID).add("attempt", attempt).
			str("artifactsDir", artifactsDir)...); err != nil {
			return "", err
		}
		r.emit(Event{Type: "task_done", Fields: fields{}.add("taskId", task.ID).add("status", string(state.TaskDone)).
			str("artifactsDir", artifactsDir)})
		return state.TaskDone, nil
	}

	if err := r.phase(task.ID, attempt, state.PhaseCommit, ""); err != nil {
		return "", err
	}
	commit, err := git.CommitAll(ctx.dir, r.commitMessage(task, attempt))
	if err != nil {
		return "", err
	}
	if err := r.markTaskDone(ctx, task.ID, func(t *state.TaskRecord) {
		t.AdrsWritten = &adrsWritten
		if commit != "" {
			t.Commit = &commit
		}
	}, landedOverReview); err != nil {
		return "", err
	}
	if err := r.refreshBoard(false); err != nil {
		return "", err
	}
	if err := r.event("task_done", fields{}.add("taskId", task.ID).add("attempt", attempt).
		str("commit", commit).str("artifactsDir", artifactsDir)...); err != nil {
		return "", err
	}
	r.emit(Event{Type: "task_done", Fields: fields{}.add("taskId", task.ID).add("status", string(state.TaskDone)).
		str("commit", commit).str("artifactsDir", artifactsDir)})
	return state.TaskDone, nil
}

// skipTask skips a task whose dependencies did not land.
func (r *Runner) skipTask(task plan.Task, unmet []string) error {
	store := r.opts.Store
	reason := "dependencies not satisfied: " + strings.Join(unmet, ", ")
	if err := store.SetStatus(task.ID, state.TaskSkipped, func(t *state.TaskRecord) { t.Reason = &reason }); err != nil {
		return err
	}
	if err := r.refreshBoard(true); err != nil {
		return err
	}
	if err := r.event("task_skipped", field("taskId", task.ID), field("reason", reason)); err != nil {
		return err
	}
	if err := r.opts.Journal.RecordBlocked(task.ID, task.Title, reason, "", r.workDir); err != nil {
		return err
	}
	if err := r.commitBookkeeping("kalfa: skipped " + task.ID); err != nil {
		return err
	}
	r.emit(Event{Type: "task_done", Fields: fields{}.add("taskId", task.ID).add("status", string(state.TaskSkipped)).
		add("reason", reason)})
	return nil
}
