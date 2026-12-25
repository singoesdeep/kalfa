package runner

import (
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/singoesdeep/kalfa/internal/adr"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/gates"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

// Parallel lanes. See lanes.go for the shape; these are the parts that need
// the Runner's events, journal, gates and state (src/runner/runner.ts).
//
// Every lane is a goroutine running runTask. The scheduler (runLanes) stays
// on Run's goroutine: it starts lanes, and handles their completions one at
// a time (ADR 0326).

// serialized runs fn holding the lane lock: the one section that may touch
// the run worktree, its branch, or the board. The lock is not re-entrant;
// nothing fn calls may take it again.
func (r *Runner) serialized(fn func() error) error {
	var err error
	r.lanes.lock.run(func() { err = fn() })
	return err
}

// landedStatus is the status a lane's attempt loop returns after laneLand:
// done when the task landed, "" (keep going) otherwise.
func landedStatus(landed bool) state.TaskStatus {
	if landed {
		return state.TaskDone
	}
	return ""
}

// recoverInterruptedLanes handles, on resume, tasks an interrupted run left
// in their own worktrees.
//
// Restarted from the run tip rather than continued — what a half-finished
// builder left is not something to build on unexamined, and its lane was
// cut from a tip that has since moved. Nothing is thrown away silently: any
// work in the lane is committed to `<run-branch>--<task>-interrupted` first,
// and the journal says so.
func (r *Runner) recoverInterruptedLanes(runBranch string) error {
	store := r.opts.Store
	for _, record := range store.Run().Tasks.Values() {
		if record.Worktree == nil || *record.Worktree == "" || record.Status == state.TaskDone {
			continue
		}
		id := record.ID
		worktree := *record.Worktree
		if err := checkLanePath(r.workDir, worktree); err != nil {
			return err
		}
		parkedBranch := ""
		if exists(worktree) {
			// A lane git cannot read has nothing recoverable in it.
			parkedBranch = r.parkInterrupted(runBranch, id, worktree)
		}
		if err := discardLaneIn(r.workDir, worktree, laneBranch(runBranch, id)); err != nil {
			return err
		}
		if err := store.SetStatus(id, state.TaskPending, nil); err != nil {
			return err
		}
		if err := store.Unset(id, "worktree"); err != nil {
			return err
		}
		if err := r.event("task_restarted", fields{}.add("taskId", id).add("worktree", worktree).
			add("reason", "interrupted while running in its own worktree — discarded, restarted from the run branch tip").
			str("parkedBranch", parkedBranch)...); err != nil {
			return err
		}
		r.emit(Event{Type: "task_restarted", Fields: fields{}.add("taskId", id).str("parkedBranch", parkedBranch)})
	}
	return nil
}

// parkInterrupted commits an interrupted lane's work and, when it is not on
// the run branch already, keeps it on `<run-branch>--<task>-interrupted`.
// Best effort: any git failure leaves nothing parked.
func (r *Runner) parkInterrupted(runBranch, taskID, worktree string) string {
	clean, err := git.IsClean(worktree)
	if err != nil {
		return ""
	}
	if !clean {
		if _, err := git.CommitAll(worktree, "kalfa: work of "+taskID+" interrupted mid-task\n\nkalfa-run: "+r.opts.RunID); err != nil {
			return ""
		}
	}
	head, err := git.HeadSha(worktree)
	if err != nil || git.IsAncestor(r.workDir, head, "HEAD") {
		return ""
	}
	branch := interruptedBranchFor(runBranch, taskID)
	if git.SetBranch(r.workDir, branch, head) != nil {
		return ""
	}
	return branch
}

// laneResult is a finished lane, as the scheduler receives it.
type laneResult struct {
	task   plan.Task
	ctx    *taskContext
	status state.TaskStatus
	err    error
}

// runLanes is the scheduler. Up to `parallel` ready tasks run at once,
// started in topological order; a task is ready when all its dependencies
// are done. It returns why the run stopped early.
//
// Completions are handled one at a time, in the order they finish, and
// nothing new starts while one is being handled — so a replan after a block
// always sees a still world, and the dependents of a blocked task are judged
// only after the planner has had its say. The tasks already running carry
// on meanwhile; a replan may not change them, and may depend on them.
//
// `abort_after_consecutive_blocks` counts in completion order: a task that
// lands resets it, a block adds one. Stopping lets the tasks already running
// finish — they have been paid for — and starts nothing new.
//
// An error, in a lane or here, stops anything new from starting; the lanes
// already running are waited for, then the first error is returned
// (ADR 0326).
func (r *Runner) runLanes() (string, error) {
	cfg := r.opts.Config
	store := r.opts.Store
	lanes := r.lanes
	// At most `parallel` lanes are in flight, and each sends once: a lane
	// never blocks on its result.
	results := make(chan laneResult, lanes.parallel)
	// In the order they started: the planner is told them in this order.
	inFlight := []string{}
	isInFlight := func(id string) bool {
		for _, f := range inFlight {
			if f == id {
				return true
			}
		}
		return false
	}
	handled := newHandledSet()
	consecutiveBlocks := 0
	stoppedEarly := ""
	var failure error
	fail := func(err error) {
		if err != nil && failure == nil {
			failure = err
		}
	}
	started := 0

	for {
		if stoppedEarly == "" {
			stoppedEarly = r.providerWait.Reason()
		}
		if stoppedEarly == "" && r.aborted() {
			stoppedEarly = "aborted by user"
		}

		if stoppedEarly == "" && failure == nil && !r.providerWait.IsWaiting() {
			order := plan.TopoOrder(r.currentPlan())
			for _, task := range order {
				if r.providerWait.Reason() != "" || r.providerWait.IsWaiting() {
					break
				}
				if len(inFlight) >= lanes.parallel {
					break
				}
				if handled.has[task.ID] {
					continue
				}

				// Resume: a task committed by an earlier attempt at this run id
				// is done.
				if store.IsDone(task.ID) {
					handled.add(task.ID)
					r.emit(Event{Type: "task_done", Fields: fields{}.add("taskId", task.ID).add("status", string(state.TaskDone))})
					continue
				}

				unmet := []string{}
				never := false
				for _, dep := range task.Deps {
					if !store.IsDone(dep) {
						unmet = append(unmet, dep)
						// A dependency this invocation already dealt with, that
						// did not land and is not running: it never will.
						if handled.has[dep] && !isInFlight(dep) {
							never = true
						}
					}
				}
				if never {
					handled.add(task.ID)
					if err := r.serialized(func() error { return r.skipTask(task, unmet) }); err != nil {
						fail(err)
						break
					}
					continue
				}
				// Waits for a dependency in flight or still to come.
				if len(unmet) > 0 {
					continue
				}

				if hit := r.runCeilingHit(); hit != "" {
					stoppedEarly = hit
					break
				}

				handled.add(task.ID)
				lanes.start(task.ID)
				r.emit(Event{Type: "task_start", Fields: fields{}.add("task", task).add("index", started).add("total", len(order))})
				started++
				ctx := newTaskContext(r.workDir)
				inFlight = append(inFlight, task.ID)
				go func(task plan.Task, ctx *taskContext) {
					status, err := r.runLane(task, ctx)
					results <- laneResult{task: task, ctx: ctx, status: status, err: err}
				}(task, ctx)
			}
		}

		if len(inFlight) == 0 {
			break
		}
		done := <-results
		for i, id := range inFlight {
			if id == done.task.ID {
				inFlight = append(inFlight[:i:i], inFlight[i+1:]...)
				break
			}
		}
		lanes.finish(done.task.ID)

		if done.err != nil {
			// A lane that failed has left the run in a state nothing here
			// understands. Stop starting work, let the others finish, then
			// fail.
			fail(done.err)
			if stoppedEarly == "" {
				stoppedEarly = "kalfa failed in " + done.task.ID + ": " + done.err.Error()
			}
			fail(r.event("lane_failed", field("taskId", done.task.ID), field("error", done.err.Error())))
			continue
		}
		// Interrupted: left running, for a resume. Nothing to count.
		if done.status == state.TaskRunning || done.status == state.TaskPending {
			continue
		}
		if done.ctx.costStop != nil && done.ctx.costStop.scope == "run" {
			if stoppedEarly == "" {
				stoppedEarly = done.ctx.costStop.reason
			}
			continue
		}
		if stoppedEarly != "" || r.providerWait.Reason() != "" || failure != nil {
			continue
		}

		if done.status == state.TaskDone {
			consecutiveBlocks = 0
			continue
		}
		consecutiveBlocks++
		if consecutiveBlocks >= cfg.Policy.AbortAfterConsecutiveBlocks {
			stoppedEarly = strconv.Itoa(consecutiveBlocks) + " consecutive tasks blocked — stopping rather than burning budget"
			continue
		}
		// Holds the lock for the planner's whole run: a landing meanwhile
		// would read, to the tamper check, as the planner changing the
		// repository.
		running := append([]string{}, inFlight...)
		fail(r.serialized(func() error {
			_, err := r.replan(done.task, handled, done.ctx.blockDetail, running)
			return err
		}))
	}

	// Not empty (an interrupted lane, kept for resume) or never made: either
	// way it stays.
	_ = os.Remove(lanes.tasksRoot)
	if failure != nil {
		return "", failure
	}
	return stoppedEarly, nil
}

// runLane is one lane: admitted through the machine's load (ADR 0314),
// then the task's attempts. The admission is released when the lane ends,
// however it ends. A lane the run was stopped for while it waited never
// started, and stays pending.
func (r *Runner) runLane(task plan.Task, ctx *taskContext) (state.TaskStatus, error) {
	release, ok, err := r.admitLane(task.ID)
	defer release()
	if err != nil {
		return "", err
	}
	if !ok {
		return state.TaskPending, nil
	}
	return r.runTask(task, ctx)
}

// laneCut cuts the task's lane from the run tip — again, after a failed
// landing — and runs isolation.setup in it. It returns a status only when
// the task cannot go on: setup failed (blocked) or the run was interrupted
// (running).
func (r *Runner) laneCut(task plan.Task, ctx *taskContext, attempt int) (state.TaskStatus, error) {
	lanes := r.lanes
	cfg := r.opts.Config
	if err := r.phase(task.ID, attempt, state.PhaseWorktree, ""); err != nil {
		return "", err
	}
	var lane laneState
	if err := r.serialized(func() error {
		cut := 1
		if ctx.lane != nil {
			if err := lanes.discardLane(ctx.lane.worktree, ctx.lane.branch); err != nil {
				return err
			}
			cut = ctx.lane.cut + 1
		}
		next, err := lanes.cutLane(task.ID, cut)
		if err != nil {
			return err
		}
		lane = next
		return r.opts.Store.SetStatus(task.ID, state.TaskRunning, func(t *state.TaskRecord) {
			worktree := next.worktree
			t.Worktree = &worktree
		})
	}); err != nil {
		return "", err
	}
	ctx.lane = &lane
	ctx.dir = lane.worktree
	if err := r.event("task_worktree", field("taskId", task.ID), field("attempt", attempt), field("worktree", lane.worktree),
		field("branch", lane.branch), field("base", lane.base), field("cut", lane.cut)); err != nil {
		return "", err
	}

	// Every lane is a bare checkout. Copying or linking node_modules from
	// the run worktree would share mutable state between tasks running at
	// once; installing again is slower and honest.
	setup := cfg.Isolation.Setup
	for index, command := range setup {
		name := "setup-" + strconv.Itoa(index+1)
		var sinks *gates.GateSinks
		if artifacts := r.opts.Artifacts; artifacts != nil {
			stdout, err := artifacts.Sink(task.ID, attempt, "setup/"+name+".stdout.log")
			if err != nil {
				return "", err
			}
			stderr, err := artifacts.Sink(task.ID, attempt, "setup/"+name+".stderr.log")
			if err != nil {
				return "", err
			}
			stdout.Write("# " + jsstr.ISOString(time.Now()) + "  $ " + command + "  (in " + lane.worktree + ")\n")
			sinks = &gates.GateSinks{Stdout: gateSink(stdout), Stderr: gateSink(stderr)}
		}
		stdoutPath, stderrPath := "", ""
		if sinks != nil {
			stdoutPath, stderrPath = sinks.Stdout.Path, sinks.Stderr.Path
		}
		r.emit(Event{Type: "setup", Fields: fields{}.add("taskId", task.ID).add("command", command).add("index", index).
			add("total", len(setup))})
		if err := r.event("setup_started", fields{}.add("taskId", task.ID).add("command", command).add("index", index).
			str("stdoutPath", stdoutPath)...); err != nil {
			return "", err
		}
		var obs *gates.GateObserver
		if sinks != nil {
			obs = &gates.GateObserver{Sinks: func(config.Gate) *gates.GateSinks { return sinks }}
		}
		// Setup is not a gate of the task: no lane, no slot (ADR 0312).
		result := gates.RunGate(r.ctx, config.Gate{
			Name:           name,
			Run:            command,
			Required:       true,
			TimeoutMs:      cfg.Isolation.SetupTimeoutMs,
			MaxOutputChars: 4000,
		}, lane.worktree, obs)
		r.emit(Event{Type: "setup", Fields: fields{}.add("taskId", task.ID).add("command", command).add("index", index).
			add("total", len(setup)).add("ok", result.Ok).add("exitCode", result.ExitCode).add("durationMs", result.DurationMs).
			str("stdoutPath", stdoutPath)})
		if err := r.event("setup_finished", fields{}.add("taskId", task.ID).add("command", command).add("index", index).
			add("ok", result.Ok).add("exitCode", result.ExitCode).add("durationMs", result.DurationMs).
			str("stdoutPath", stdoutPath).str("stderrPath", stderrPath)...); err != nil {
			return "", err
		}
		if r.aborted() {
			return state.TaskRunning, nil
		}
		if !result.Ok {
			exit := strconv.Itoa(result.ExitCode)
			ctx.lastFeedback = []types.Feedback{{
				Kind:   "gate",
				Source: name,
				Detail: "setup `" + command + "` exited " + exit + " in the task's worktree " + lane.worktree + "\n" + result.Output,
			}}
			return r.blockTask(task, "setup `"+command+"` failed in its worktree (exit "+exit+") — no agent was started",
				lane.adrsBefore, ctx)
		}
	}
	return "", nil
}

// laneDiscard, after a block: the lane's worktree and scratch branch go;
// its work was parked first.
func (r *Runner) laneDiscard(task plan.Task, ctx *taskContext) error {
	if ctx.lane != nil && r.lanes != nil {
		if err := r.lanes.discardLane(ctx.lane.worktree, ctx.lane.branch); err != nil {
			return err
		}
	}
	return r.opts.Store.Unset(task.ID, "worktree")
}

// laneLanding is what laneLand needs of the attempt that passed.
type laneLanding struct {
	task       plan.Task
	attempt    int
	ctx        *taskContext
	adrsBefore int
	// The attempt's evidence; the landing adds to it.
	evidence *[]string
	// The attempt's record(outcome, extra).
	record func(state.AttemptOutcome, attemptExtra) error
	// What the attempt record carries when the task lands.
	passed           attemptExtra
	landedOverReview *state.LandedOverReview
	// Set when the work lands without a review it could not afford
	// (ADR 0323, ADR 0328): why.
	unreviewed string
}

// landingGate is one gate result as landing_gates journals it.
type landingGate struct {
	Name     string  `json:"name"`
	Ok       bool    `json:"ok"`
	ExitCode int     `json:"exitCode"`
	Command  *string `json:"command,omitempty"`
	// Set only for a gate that declares outputs.
	Outputs        []string `json:"outputs,omitempty"`
	SkippedOutputs []string `json:"skippedOutputs,omitempty"`
}

// laneLand lands a passed attempt on the run branch, one landing at a time.
//
//  1. take Kalfa's own files out of the lane's work, renumber its decision
//     records against the run branch, and commit it in the lane;
//  2. rebase that commit onto the run branch tip — a conflict aborts the
//     rebase and fails the attempt;
//  3. fast-forward the run branch to it: linear, one commit per task;
//  4. if other tasks landed since the lane was cut, run this task's
//     required gates again on the run branch — each change passed alone,
//     the combination never ran — and revert the landing if they fail.
//
// The run branch is never reset: a bad landing is undone by a revert, and
// both commits stay in history. It reports whether the task landed, and the
// feedback for the next attempt when it did not.
func (r *Runner) laneLand(l laneLanding) (bool, []types.Feedback, error) {
	lanes := r.lanes
	lane := l.ctx.lane
	task, attempt := l.task, l.attempt
	cfg := r.opts.Config
	store := r.opts.Store
	if err := r.phase(task.ID, attempt, state.PhaseLanding, ""); err != nil {
		return false, nil, err
	}

	landed := false
	var feedback []types.Feedback
	err := r.serialized(func() error {
		count, err := adrCount(lane.worktree)
		if err != nil {
			return err
		}
		adrsWritten := float64(max(0, count-l.adrsBefore))
		carried, err := restoreBookkeeping(lane.worktree)
		if err != nil {
			return err
		}
		renumbered, err := renumberAdrs(lane.worktree, r.workDir)
		if err != nil {
			return err
		}
		if len(renumbered) > 0 {
			// The lane's own source comments, tests and docs still cite the
			// old numbers; the reviewer's findings do too, hence the map on
			// record.
			rewritten, err := rewriteAdrReferences(lane.worktree, lane.base, renumbered)
			if err != nil {
				return err
			}
			if err := r.event("adrs_renumbered", field("taskId", task.ID), field("attempt", attempt),
				field("renumbered", renumbered), field("rewritten", rewritten)); err != nil {
				return err
			}
		}
		own, err := git.CommitAll(lane.worktree, r.commitMessage(task, attempt))
		if err != nil {
			return err
		}

		tip, err := git.HeadSha(r.workDir)
		if err != nil {
			return err
		}
		over := []string{}
		for _, id := range lanes.landedSince(lane.landedSeq) {
			if id != task.ID {
				over = append(over, id)
			}
		}

		commit := ""
		if own != "" {
			if !git.IsAncestor(lane.worktree, tip, "HEAD") {
				rebased := git.RebaseOnto(lane.worktree, tip)
				if !rebased.OK {
					feedback, err = r.landingFailed(l, landingFailure{kind: "conflict", over: over, files: rebased.Files,
						conflict: rebased.Conflict})
					return err
				}
			}
			head, err := git.HeadSha(lane.worktree)
			if err != nil {
				return err
			}
			if err := git.MergeFastForward(r.workDir, head); err != nil {
				return err
			}
			if commit, err = git.HeadSha(r.workDir); err != nil {
				return err
			}
			lanes.addLanding(task.ID, commit, landingLanded)
		}

		gatesRerun := false
		if commit != "" && len(over) > 0 {
			required := []config.Gate{}
			for _, g := range gates.GatesForTask(cfg.Gates, task.Gates) {
				if g.Required {
					required = append(required, g)
				}
			}
			if len(required) > 0 {
				gatesRerun = true
				lines, err := git.StatusLines(r.workDir)
				if err != nil {
					return err
				}
				before := map[string]bool{}
				for _, line := range lines {
					before[line] = true
				}
				// The run's one pool of slots and the lane's CPU share, as
				// every other gate of a lane (ADR 0313).
				var observerErr error
				results := gates.RunGatesIn(r.ctx, required, r.workDir,
					r.gateObserver(l.ctx, task.ID, attempt, "landing-gates", &observerErr),
					r.gateLane(task.ID, attempt, &observerErr))
				// Whatever the gates wrote stays out of the next bookkeeping
				// commit.
				if err := restoreTree(r.workDir, before); err != nil {
					return err
				}
				if observerErr != nil {
					return observerErr
				}
				for _, g := range results {
					*l.evidence = append(*l.evidence, gateEvidence(g)...)
				}
				r.emit(Event{Type: "gates_done", Fields: fields{}.add("taskId", task.ID).add("attempt", attempt).add("results", results)})
				journalled := make([]landingGate, len(results))
				for i, g := range results {
					journalled[i] = landingGate{Name: g.Name, Ok: g.Ok, ExitCode: g.ExitCode, Command: g.Command,
						Outputs: g.Outputs, SkippedOutputs: g.SkippedOutputs}
				}
				if err := r.event("landing_gates", field("taskId", task.ID), field("attempt", attempt), field("over", over),
					field("commit", commit), field("results", journalled)); err != nil {
					return err
				}
				failed := gates.BlockingFailures(results, required)
				// Ctrl-C while those gates ran: the combination was never
				// verified. Reverted all the same — an unverified landing does
				// not stay on the run branch — but said for what it is, and
				// the task is left for a resume to restart rather than
				// charged with a failure.
				interrupted := r.aborted()
				if len(failed) > 0 || interrupted {
					names := make([]string, len(failed))
					for i, g := range failed {
						names[i] = g.Name
					}
					subject := "kalfa: revert " + task.ID + " — its gates failed on the run branch after it landed"
					why := "On the combination, " + strings.Join(names, ", ") + " failed. It will be retried from here."
					if interrupted {
						subject = "kalfa: revert " + task.ID + " — interrupted before its gates finished on the run branch"
						why = "The run was stopped while its gates re-ran on the combination. It restarts on resume."
					}
					revert, err := git.RevertCommit(r.workDir, commit, strings.Join([]string{
						subject,
						"",
						task.ID + " passed on its own and landed on top of " + strings.Join(over, ", ") + ".",
						why,
						"",
						"kalfa-run: " + r.opts.RunID,
					}, "\n"))
					if err != nil {
						return err
					}
					lanes.addLanding(task.ID, revert, landingReverted)
					feedback, err = r.landingFailed(l, landingFailure{kind: "reverted", over: over, gates: results,
						failed: failed, revert: revert, commit: commit, interrupted: interrupted})
					return err
				}
			}
		}

		outcome := state.OutcomePassed
		if l.landedOverReview != nil {
			outcome = state.OutcomeReviewFailed
		}
		if err := l.record(outcome, l.passed); err != nil {
			return err
		}
		d := decision{Outcome: outcome, Next: "commit", Evidence: *l.evidence}
		if l.landedOverReview != nil {
			d.Blocking = l.ctx.reviewRounds[len(l.ctx.reviewRounds)-1]
		}
		if l.unreviewed != "" {
			reason := "landed unreviewed: " + l.unreviewed + "; the gates passed"
			r.emit(Event{Type: "review_unaffordable", Fields: fields{}.add("taskId", task.ID).add("attempt", attempt).add("reason", reason)})
			if err := r.event("review_unaffordable", field("taskId", task.ID), field("attempt", attempt), field("reason", reason)); err != nil {
				return err
			}
			d.Reason = &reason
		}
		if len(renumbered) > 0 {
			d.AdrsRenumbered = renumbered
		}
		if err := r.recordDecision(task.ID, attempt, d); err != nil {
			return err
		}
		if carried != "" {
			if err := r.opts.Journal.AppendBlocked(carried, r.workDir); err != nil {
				return err
			}
		}
		if _, err := adr.RefreshAdrIndex(r.workDir); err != nil {
			return err
		}
		if err := r.markTaskDone(l.ctx, task.ID, func(t *state.TaskRecord) {
			t.AdrsWritten = &adrsWritten
			if commit != "" {
				c := commit
				t.Commit = &c
			}
		}, l.landedOverReview); err != nil {
			return err
		}
		if err := store.Unset(task.ID, "worktree"); err != nil {
			return err
		}
		if err := r.refreshBoard(true); err != nil {
			return err
		}
		artifactsDir, err := r.artifactsDir(task.ID, attempt)
		if err != nil {
			return err
		}
		if err := r.event("task_landed", fields{}.add("taskId", task.ID).add("attempt", attempt).str("commit", commit).
			add("over", over).add("gatesRerun", gatesRerun).add("renumbered", renumbered)...); err != nil {
			return err
		}
		if err := r.event("task_done", fields{}.add("taskId", task.ID).add("attempt", attempt).str("commit", commit).
			str("artifactsDir", artifactsDir)...); err != nil {
			return err
		}
		if err := r.commitBookkeeping("kalfa: landed " + task.ID); err != nil {
			return err
		}
		if commit != "" {
			r.emit(Event{Type: "landed", Fields: fields{}.add("taskId", task.ID).add("attempt", attempt).add("commit", commit).
				add("over", over).add("gatesRerun", gatesRerun)})
		}
		r.emit(Event{Type: "task_done", Fields: fields{}.add("taskId", task.ID).add("status", string(state.TaskDone)).
			str("commit", commit).str("artifactsDir", artifactsDir)})
		if err := lanes.discardLane(lane.worktree, lane.branch); err != nil {
			return err
		}
		landed = true
		return nil
	})
	return landed, feedback, err
}

// landingFailure is how a landing did not stick.
type landingFailure struct {
	// "conflict" or "reverted".
	kind     string
	over     []string
	files    []string
	conflict string
	gates    []types.GateResult
	failed   []types.GateResult
	revert   string
	commit   string
	// The run was stopped while the gates re-ran: not the task's failure.
	interrupted bool
}

// landingFailed records a landing that did not stick as a failed attempt;
// the lane is cut again next time. It returns the feedback for the next
// attempt.
func (r *Runner) landingFailed(l laneLanding, f landingFailure) ([]types.Feedback, error) {
	task, attempt, ctx := l.task, l.attempt, l.ctx
	others := "other work"
	if len(f.over) > 0 {
		others = strings.Join(f.over, ", ")
	}
	// The attempt passed, then did not land: recorded with how, and with
	// the landing's gates when they ran.
	extra := l.passed
	extra.landing = f.kind
	extra.stoppedBy = ""
	if f.gates != nil {
		extra.gates = f.gates
	}
	if f.interrupted {
		if err := l.record(state.OutcomeGateFailed, extra); err != nil {
			return nil, err
		}
		if err := r.event("landing_reverted", fields{}.add("taskId", task.ID).add("attempt", attempt).add("with", f.over).
			str("revert", f.revert).str("commit", f.commit).
			add("reason", "interrupted before its gates finished on the combined tree")...); err != nil {
			return nil, err
		}
		ctx.lane.fresh = true
		return []types.Feedback{}, nil
	}

	again := "Your worktree has been reset to the new tip of the run branch, which includes " +
		"their work. Redo this task on top of it."
	var detail string
	if f.kind == "conflict" {
		detail = "Your change conflicts with " + others + " that landed while you worked; here is the conflict.\n" +
			again + "\n\n"
		if len(f.files) > 0 {
			detail += "Conflicting files: " + strings.Join(f.files, ", ") + "\n\n"
		}
		detail += jsstr.Slice(f.conflict, 0, 6000)
	} else {
		failures := make([]string, len(f.failed))
		for i, g := range f.failed {
			output := g.Output
			if output == "" {
				output = "(no output)"
			}
			failures[i] = g.Name + " (exit " + strconv.Itoa(g.ExitCode) + "):\n" + output
		}
		detail = "Your change passed on its own, then landed on top of " + others + ", which landed while you " +
			"worked — and on the combination these gates failed, so it was reverted " +
			"(" + jsstr.Slice(f.revert, 0, 8) + ").\n" + again + "\n\n" + strings.Join(failures, "\n\n")
	}

	if f.conflict != "" && r.opts.Artifacts != nil {
		ref, err := r.opts.Artifacts.Write(task.ID, attempt, "landing.conflict.txt", f.conflict)
		if err != nil {
			return nil, err
		}
		*l.evidence = append(*l.evidence, ref.Path)
	}
	feedback := []types.Feedback{{Kind: "gate", Source: "landing", Detail: detail}}
	if err := l.record(state.OutcomeGateFailed, extra); err != nil {
		return nil, err
	}
	ctx.lastFeedback = feedback
	if f.gates != nil {
		ctx.lastGateResults = f.gates
	}
	var reason string
	if f.kind == "conflict" {
		reason = "conflicts with " + others
		if len(f.files) > 0 {
			reason += " in " + strings.Join(f.files, ", ")
		}
	} else {
		names := make([]string, len(f.failed))
		for i, g := range f.failed {
			names[i] = g.Name
		}
		reason = "gates failed after landing on top of " + others + ": " + strings.Join(names, ", ") + "; reverted"
	}
	d := decision{Outcome: state.OutcomeGateFailed, Next: retryOrBlock(attempt, r.opts.Config.Policy.MaxAttempts),
		Reason: &reason, Evidence: *l.evidence}
	for _, g := range f.failed {
		d.Gates = append(d.Gates, decisionGate{Name: g.Name, Command: g.Command, ExitCode: g.ExitCode, StdoutPath: g.StdoutPath})
	}
	if err := r.recordDecision(task.ID, attempt, d); err != nil {
		return nil, err
	}
	journalled := fields{}.add("taskId", task.ID).add("attempt", attempt).add("with", f.over)
	if f.kind == "conflict" {
		journalled = journalled.add("files", f.files)
	}
	journalled = journalled.str("revert", f.revert).str("commit", f.commit).add("reason", reason)
	typ := "landing_reverted"
	if f.kind == "conflict" {
		typ = "landing_conflict"
	}
	if err := r.event(typ, journalled...); err != nil {
		return nil, err
	}
	emitted := fields{}.add("taskId", task.ID).add("attempt", attempt).add("kind", f.kind).add("with", f.over)
	if f.kind == "conflict" {
		emitted = emitted.add("files", f.files)
	}
	r.emit(Event{Type: "landing_failed", Fields: emitted.str("revert", f.revert)})
	ctx.lane.fresh = true
	return feedback, nil
}
