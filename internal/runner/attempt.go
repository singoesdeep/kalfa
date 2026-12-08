package runner

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/singoesdeep/kalfa/internal/adr"
	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/gates"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/prompts"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

// runTask runs the task's attempts. A provider that stays unavailable (or a
// user abort during a wait) pauses the task: its work is parked and it goes
// back to pending for the resume.
func (r *Runner) runTask(task plan.Task, ctx *taskContext) (state.TaskStatus, error) {
	status, err := r.runTaskAttempts(task, ctx)
	var paused *agents.ProviderPaused
	if err == nil || !errors.As(err, &paused) {
		return status, err
	}
	stashRef := ""
	// G3:lanes
	// A lane's work stays in its worktree and is not stashed.
	if r.opts.Config.Policy.CommitPerTask {
		if ctx.attemptHead != "" {
			head, err := git.HeadSha(ctx.dir)
			if err != nil {
				return "", err
			}
			if head != ctx.attemptHead {
				if err := git.SoftResetTo(ctx.dir, ctx.attemptHead); err != nil {
					return "", err
				}
			}
		}
		stashRef, err = git.StashAll(ctx.dir, "kalfa "+r.opts.RunID+" paused "+task.ID)
		if err != nil {
			return "", err
		}
	}
	if err := r.opts.Store.SetStatus(task.ID, state.TaskPending, func(t *state.TaskRecord) {
		if stashRef != "" {
			t.StashRef = &stashRef
		}
	}); err != nil {
		return "", err
	}
	if err := r.event("task_interrupted", fields{}.add("taskId", task.ID).str("stashRef", stashRef)...); err != nil {
		return "", err
	}
	return state.TaskPending, nil
}

// gateJournal is one gate result as gates_done journals it, in the
// TypeScript literal's key order.
type gateJournal struct {
	Name       string  `json:"name"`
	Ok         bool    `json:"ok"`
	ExitCode   int     `json:"exitCode"`
	Command    *string `json:"command,omitempty"`
	DurationMs float64 `json:"durationMs"`
	Skipped    *bool   `json:"skipped,omitempty"`
	StdoutPath *string `json:"stdoutPath,omitempty"`
	StderrPath *string `json:"stderrPath,omitempty"`
}

// runTaskAttempts is the one-at-a-time attempt loop of a task.
func (r *Runner) runTaskAttempts(task plan.Task, ctx *taskContext) (state.TaskStatus, error) {
	cfg := r.opts.Config
	store := r.opts.Store
	taskGates := gates.GatesForTask(cfg.Gates, task.Gates)
	gateCommands := make([]string, len(taskGates))
	for i, g := range taskGates {
		gateCommands[i] = g.Run
	}
	// G3:review
	// wantsReview is task.review ?? policy.review.

	// G3:lanes
	// In a lane the task's own worktree is cut here instead.
	if err := store.SetStatus(task.ID, state.TaskRunning, nil); err != nil {
		return "", err
	}
	adrsBefore, err := adrCount(ctx.dir)
	if err != nil {
		return "", err
	}
	if err := r.refreshBoard(false); err != nil {
		return "", err
	}
	// Land the board BEFORE the builder starts, so the builder and the
	// reviewer look at nothing but the task's own work.
	if err := r.commitBookkeeping("kalfa: start " + task.ID); err != nil {
		return "", err
	}
	if err := r.event("task_start", field("taskId", task.ID), field("title", task.Title)); err != nil {
		return "", err
	}

	feedback := []types.Feedback{}
	// Every attempt's failure, not just the last, so a worker can recognise
	// when it is going round in circles.
	prior := []prompts.PriorAttempt{}

	maxAttempts := cfg.Policy.MaxAttempts
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if err := r.providerWait.Check(); err != nil {
			return "", err
		}
		if r.aborted() {
			break
		}
		// G3:lanes
		// A lane's grant is cleared here, and a lane whose landing failed is
		// cut again from the tip.

		// Before every attempt, not only between tasks: one task's retries
		// can spend what was left of the whole run.
		allow := r.budget(task.ID, 0)
		stop := ctx.costStop
		if stop == nil {
			stop = allow.hit
		}
		if stop != nil {
			ctx.costStop = stop
			break
		}
		cwd := ctx.dir

		attemptStart := time.Now()
		headBefore, err := git.HeadSha(cwd)
		if err != nil {
			return "", err
		}
		ctx.attemptHead = headBefore
		artifactsDir, err := r.artifactsDir(task.ID, attempt)
		if err != nil {
			return "", err
		}
		// ctx.lastEvidence is this same list in the TypeScript; here it is
		// re-pointed after every append.
		evidence := []string{}
		ctx.previousEvidence = ctx.lastEvidence
		ctx.lastArtifactsDir = artifactsDir
		ctx.lastEvidence = evidence
		if attempt > 1 && len(feedback) > 0 {
			prior = append(prior, prompts.PriorAttempt{Attempt: attempt - 1, Feedback: append([]types.Feedback{}, feedback...)})
		}
		r.emit(Event{Type: "attempt_start", Fields: fields{}.add("taskId", task.ID).add("attempt", attempt).
			add("max", maxAttempts).str("artifactsDir", artifactsDir)})
		// Journalled on entry, not on completion, so a run killed mid-builder
		// still leaves a trace of the attempt.
		if err := r.event("attempt_start", fields{}.add("taskId", task.ID).add("attempt", attempt).
			add("headBefore", headBefore).str("artifactsDir", artifactsDir)...); err != nil {
			return "", err
		}

		if attempt > 1 && len(feedback) > 0 {
			// The cause cites the previous attempt's directory as well.
			causedBy, err := r.artifactsDir(task.ID, attempt-1)
			if err != nil {
				return "", err
			}
			reasons := make([]string, len(feedback))
			for i, f := range feedback {
				firstLine := ""
				for _, l := range strings.Split(f.Detail, "\n") {
					if jsstr.Trim(l) != "" {
						firstLine = l
						break
					}
				}
				reasons[i] = f.Source + ": " + firstLine
			}
			retry := fields{}.add("taskId", task.ID).add("attempt", attempt).
				add("reason", jsstr.Slice(strings.Join(reasons, "; "), 0, 200)).str("causedBy", causedBy)
			if len(ctx.previousEvidence) > 0 {
				retry = retry.add("evidence", append([]string{}, ctx.previousEvidence...))
			}
			r.emit(Event{Type: "retrying", Fields: retry})
			if err := r.event("retry_decision", fields{}.add("taskId", task.ID).add("attempt", attempt).
				str("causedBy", causedBy).add("evidence", ctx.previousEvidence).add("feedback", feedback)...); err != nil {
				return "", err
			}
		}

		if err := r.phase(task.ID, attempt, state.PhasePreparing, ""); err != nil {
			return "", err
		}
		next, err := adr.NextAdrNumber(cwd)
		if err != nil {
			return "", err
		}
		var prompt string
		if attempt == 1 {
			prompt = prompts.TaskPrompt(task, gateCommands, r.completedSoFar(), adr.AdrInstructions(next, task.ID))
		} else {
			prompt = prompts.RetryPrompt(task, attempt, feedback, prior, gateCommands, adr.AdrInstructions(next, task.ID))
		}
		if cfg.Observability.CapturePrompts && r.opts.Artifacts != nil {
			ref, err := r.opts.Artifacts.Write(task.ID, attempt, "builder.prompt.md", prompt)
			if err != nil {
				return "", err
			}
			evidence = append(evidence, ref.Path)
			ctx.lastEvidence = evidence
		}

		if err := r.phase(task.ID, attempt, state.PhaseBuilder, r.builder.Label()); err != nil {
			return "", err
		}
		// G3:lanes
		// The invocation's budget is granted to its lane here.
		run, err := r.invokeBuilder(ctx, task.ID, attempt, prompt, &evidence, allow.remaining)
		if err != nil {
			return "", err
		}
		ctx.lastEvidence = evidence

		ctx.lastReport = run.Text
		if err := r.noteCost(run.Quality()); err != nil {
			return "", err
		}
		var reportPath *string
		if r.opts.Artifacts != nil {
			report := run.Text
			if report == "" {
				report = "(the worker produced no final message)\n"
			}
			ref, err := r.opts.Artifacts.Write(task.ID, attempt, "builder.report.md", report)
			if err != nil {
				return "", err
			}
			reportPath = &ref.Path
			evidence = append(evidence, ref.Path)
			ctx.lastEvidence = evidence
		}

		done := fields{}.add("taskId", task.ID).add("attempt", attempt).add("ok", run.Ok).add("costUsd", run.CostUsd).
			add("durationMs", run.DurationMs).add("toolCalls", run.toolCalls).add("toolEventsSupported", run.ToolEventsSupported).
			ptr("stdoutPath", nonEmpty(run.StdoutPath))
		if run.Error != nil && *run.Error != "" {
			done = done.add("error", *run.Error)
		}
		r.emit(Event{Type: "agent_done", Fields: done})
		journalled := fields{}.add("taskId", task.ID).add("attempt", attempt).add("phase", string(state.PhaseBuilder)).
			add("ok", run.Ok).add("costUsd", run.CostUsd).add("durationMs", run.DurationMs).add("toolCalls", run.toolCalls).
			add("toolEventsSupported", run.ToolEventsSupported).ptr("stdoutPath", run.StdoutPath).
			ptr("stderrPath", run.StderrPath).ptr("toolEventsPath", run.ToolEventsPath).
			ptr("reportPath", reportPath).ptr("error", run.Error).add("summary", jsstr.Slice(run.Text, 0, 2000))
		if err := r.event("agent_done", journalled...); err != nil {
			return "", err
		}

		record := func(outcome state.AttemptOutcome, gateResults []types.GateResult) error {
			records := make([]state.GateRecord, len(gateResults))
			for i, g := range gateResults {
				records[i] = state.GateRecord{GateResult: g}
			}
			a := state.AttemptRecord{
				Attempt:       float64(attempt),
				AgentCostUsd:  run.CostUsd,
				ReviewCostUsd: 0,
				DurationMs:    float64(sinceMs(attemptStart)),
				Gates:         records,
				Outcome:       outcome,
			}
			if artifactsDir != "" {
				a.ArtifactsDir = &artifactsDir
			}
			return store.AddAttempt(task.ID, a)
		}

		if !run.Ok {
			if err := record(state.OutcomeAgentFailed, nil); err != nil {
				return "", err
			}
			// Stopped at its own --max-budget-usd: that is the ceiling, not a
			// code failure, and another attempt would only be stopped again.
			if run.BudgetExceeded != nil && *run.BudgetExceeded {
				ctx.costStop = r.exhausted(task.ID, 0, allow.binding)
			}
			detail := "worker failed"
			if run.Error != nil {
				detail = *run.Error
			}
			feedback = []types.Feedback{{Kind: "agent", Source: r.builder.Label(), Detail: detail}}
			ctx.lastFeedback = feedback
			next := "block"
			if attempt < maxAttempts && ctx.costStop == nil {
				next = "retry"
			}
			if err := r.recordDecision(task.ID, attempt, decision{
				Outcome: state.OutcomeAgentFailed, Next: next, Reason: &detail, Evidence: evidence,
			}); err != nil {
				return "", err
			}
			continue
		}

		// A worker that committed its own work has broken the invariant the
		// gates and the reviewer depend on: the task's changes uncommitted.
		// Soft-resetting puts the content back in the tree byte for byte.
		head, err := git.HeadSha(cwd)
		if err != nil {
			return "", err
		}
		if head != headBefore {
			if err := git.SoftResetTo(cwd, headBefore); err != nil {
				return "", err
			}
			if err := r.event("worker_commit_undone", field("taskId", task.ID), field("attempt", attempt),
				field("headBefore", headBefore)); err != nil {
				return "", err
			}
			r.emit(Event{Type: "worker_committed", Fields: fields{}.add("taskId", task.ID)})
		}

		// "Has this task produced any work at all?" — measured against the
		// last commit, NOT against the start of this attempt: a retry that
		// rightly left an earlier attempt's work alone has produced work.
		tree, err := git.TreeHash(cwd)
		if err != nil {
			return "", err
		}
		headTree, err := git.HeadTreeHash(cwd)
		if err != nil {
			return "", err
		}
		if tree == headTree {
			if err := record(state.OutcomeAgentFailed, nil); err != nil {
				return "", err
			}
			feedback = []types.Feedback{{
				Kind:   "agent",
				Source: r.builder.Label(),
				Detail: "Your previous attempt left the working tree unchanged. No files were " +
					"created or modified. Implement the task by editing files on disk.",
			}}
			ctx.lastFeedback = feedback
			reason := "the working tree was unchanged relative to the last commit"
			if err := r.recordDecision(task.ID, attempt, decision{
				Outcome: state.OutcomeAgentFailed, Next: retryOrBlock(attempt, maxAttempts), Reason: &reason, Evidence: evidence,
			}); err != nil {
				return "", err
			}
			continue
		}

		// The worker may have written decision records. Re-index before the
		// gates run, so a stale index never reaches the next task.
		if _, err := adr.RefreshAdrIndex(cwd); err != nil {
			return "", err
		}

		if err := r.phase(task.ID, attempt, state.PhaseCollectingDiff, ""); err != nil {
			return "", err
		}
		// Captured before the gates, because a gate is allowed to write files
		// and the diff the reviewer is shown is the one that matters.
		if err := r.captureDiff(ctx, task.ID, attempt, &evidence); err != nil {
			return "", err
		}
		ctx.lastEvidence = evidence

		gateResults := []types.GateResult{}
		if len(taskGates) > 0 {
			var observerErr error
			gateResults = gates.RunGates(r.ctx, taskGates, cwd, r.gateObserver(ctx, task.ID, attempt, "gates", &observerErr))
			if observerErr != nil {
				return "", observerErr
			}
		}
		ctx.lastGateResults = gateResults
		for _, g := range gateResults {
			if g.StdoutPath != nil {
				evidence = append(evidence, *g.StdoutPath)
			}
			if g.StderrPath != nil {
				evidence = append(evidence, *g.StderrPath)
			}
		}
		ctx.lastEvidence = evidence
		r.emit(Event{Type: "gates_done", Fields: fields{}.add("taskId", task.ID).add("attempt", attempt).add("results", gateResults)})
		results := make([]gateJournal, len(gateResults))
		for i, g := range gateResults {
			results[i] = gateJournal{
				Name: g.Name, Ok: g.Ok, ExitCode: g.ExitCode, Command: g.Command, DurationMs: g.DurationMs,
				Skipped: g.Skipped, StdoutPath: g.StdoutPath, StderrPath: g.StderrPath,
			}
		}
		if err := r.event("gates_done", field("taskId", task.ID), field("attempt", attempt),
			field("phase", string(state.PhaseGate)), field("results", results)); err != nil {
			return "", err
		}

		failed := gates.BlockingFailures(gateResults, taskGates)
		// G3:review
		// allGatesPassed is tracked here for landing over a review that does
		// not converge.
		if len(failed) > 0 {
			if err := record(state.OutcomeGateFailed, gateResults); err != nil {
				return "", err
			}
			feedback = make([]types.Feedback, len(failed))
			for i, g := range failed {
				detail := g.Output
				if detail == "" {
					detail = "exited " + strconv.Itoa(g.ExitCode) + " with no output"
				}
				feedback[i] = types.Feedback{Kind: "gate", Source: g.Name, Detail: detail}
			}
			ctx.lastFeedback = feedback
			reasons := make([]string, len(failed))
			cited := make([]decisionGate, len(failed))
			for i, g := range failed {
				reasons[i] = g.Name + " exited " + strconv.Itoa(g.ExitCode)
				cited[i] = decisionGate{Name: g.Name, Command: g.Command, ExitCode: g.ExitCode,
					StdoutPath: g.StdoutPath, StderrPath: g.StderrPath}
			}
			reason := strings.Join(reasons, ", ")
			if err := r.recordDecision(task.ID, attempt, decision{
				Outcome: state.OutcomeGateFailed, Next: retryOrBlock(attempt, maxAttempts), Reason: &reason,
				Gates: cited, Evidence: evidence,
			}); err != nil {
				return "", err
			}
			continue
		}

		// Detected before the review, because it changes what the review is
		// told to do.
		pendingFiles, err := git.PendingFiles(cwd)
		if err != nil {
			return "", err
		}
		touched := gates.ProtectedAmong(pendingFiles, cfg.Policy.ProtectedPaths)
		if len(touched) > 0 {
			if err := store.SetStatus(task.ID, state.TaskRunning, func(t *state.TaskRecord) { t.ProtectedPaths = touched }); err != nil {
				return "", err
			}
			if err := r.refreshBoard(false); err != nil {
				return "", err
			}
			if err := r.event("protected_paths_touched", field("taskId", task.ID), field("attempt", attempt),
				field("files", touched)); err != nil {
				return "", err
			}
			r.emit(Event{Type: "protected_touched", Fields: fields{}.add("taskId", task.ID).add("files", touched)})
		}

		// G3:review
		// With review wanted and a reviewer, the reviewer (and on the last
		// attempt a second opinion) runs here; a blocking finding is fed back
		// and retried. Until then every task proceeds as if review were off.

		// G3:lanes
		// In a lane the passed attempt lands on the run branch here.

		if err := record(state.OutcomePassed, gateResults); err != nil {
			return "", err
		}
		if err := r.recordDecision(task.ID, attempt, decision{
			Outcome: state.OutcomePassed, Next: "commit", Evidence: evidence,
		}); err != nil {
			return "", err
		}
		return r.completeTask(task, attempt, adrsBefore, ctx)
	}

	if err := r.providerWait.Check(); err != nil {
		return "", err
	}
	// G3:lanes
	// An interrupted lane is left running, with its worktree, for a resume.

	// G3:review
	// A review that did not converge is detected and journalled here.

	reason := "no attempt passed verification in " + strconv.Itoa(maxAttempts) + " attempts"
	if ctx.costStop != nil {
		reason = ctx.costStop.reason + " — stopped after " + strconv.Itoa(len(store.Task(task.ID).Attempts)) +
			" attempt(s), before the task passed"
	}
	return r.blockTask(task, reason, adrsBefore, ctx)
}

// builderRun is what invokeBuilder returns: the agent's run and how many
// tool calls it reported.
type builderRun struct {
	types.AgentRun
	toolCalls int
}

// nonEmpty is p, or nil when it points at "".
func nonEmpty(p *string) *string {
	if p == nil || *p == "" {
		return nil
	}
	return p
}

// invokeBuilder runs the builder with everything it does written down as it
// happens: its command line and pid the moment it exists, its streams
// persisted while they arrive, and its tool calls as individual events. A
// builder that could not be started is a failed attempt, not the end of the
// run; only a provider stop is returned as an error.
func (r *Runner) invokeBuilder(ctx *taskContext, taskID string, attempt int, prompt string, evidence *[]string, maxBudgetUsd *float64) (builderRun, error) {
	var stdout, stderr, tools *state.ArtifactSink
	if artifacts := r.opts.Artifacts; artifacts != nil {
		var err error
		if stdout, err = artifacts.Sink(taskID, attempt, "builder.stdout.log"); err != nil {
			return builderRun{}, err
		}
		if stderr, err = artifacts.Sink(taskID, attempt, "builder.stderr.log"); err != nil {
			return builderRun{}, err
		}
		if tools, err = artifacts.Sink(taskID, attempt, "builder.tools.jsonl"); err != nil {
			return builderRun{}, err
		}
	}
	// The sinks' paths, in the order every builder event cites them.
	withPaths := func(fs fields) fields {
		if stdout != nil {
			fs = fs.add("stdoutPath", stdout.Path)
		}
		if stderr != nil {
			fs = fs.add("stderrPath", stderr.Path)
		}
		return fs
	}
	closeAll := func() {
		for _, sink := range []*state.ArtifactSink{stdout, stderr, tools} {
			if sink != nil {
				sink.Close()
			}
		}
	}
	started := time.Now()
	toolCalls := 0
	label := r.builder.Label()
	var spawnErr error

	opts := agents.InvokeOptions{
		Cwd:          ctx.dir,
		SystemPrompt: r.systemPrompt(),
		// Mechanical, not a request: these hold even under bypassPermissions.
		DenyCommands: r.opts.Config.Policy.DenyCommands,
		MaxBudgetUsd: maxBudgetUsd,
		OnSpawn: func(info agents.SpawnInfo) {
			fs := fields{}.add("taskId", taskID).add("attempt", attempt).add("phase", string(state.PhaseBuilder)).
				add("name", label).add("command", info.CommandLine)
			if info.Pid != 0 {
				fs = fs.add("pid", info.Pid)
			}
			if err := r.commandStart(withPaths(fs)); err != nil && spawnErr == nil {
				spawnErr = err
			}
		},
		OnOutput: func(stream, chunk string) {
			if stream == "stdout" {
				if stdout != nil {
					stdout.Write(chunk)
				}
			} else if stderr != nil {
				stderr.Write(chunk)
			}
			// The builder's stdout is a JSONL transcript; only stderr is worth
			// echoing raw.
			if stream == "stderr" {
				r.emit(Event{Type: "output", Fields: fields{}.add("taskId", taskID).add("attempt", attempt).
					add("phase", string(state.PhaseBuilder)).add("name", label).add("stream", stream).add("chunk", chunk)})
			}
		},
		OnToolEvent: func(tool types.ToolEvent) {
			toolCalls++
			if tools != nil {
				line, err := compactJSON(toolLine{At: tool.At, Name: tool.Name, Detail: tool.Detail, TaskID: taskID, Attempt: attempt})
				if err == nil {
					tools.Write(line + "\n")
				}
			}
			r.emit(Event{Type: "tool_event", Fields: fields{}.add("taskId", taskID).add("attempt", attempt).add("tool", tool)})
		},
	}

	run, err := r.providerInvoker(r.builder, taskID).Invoke(r.ctx, prompt, opts)
	end := fields{}.add("taskId", taskID).add("attempt", attempt).add("phase", string(state.PhaseBuilder)).add("name", label)
	if err != nil {
		// A builder that could not be spawned at all still leaves a trace,
		// and the run treats it as a failed attempt rather than dying.
		closeAll()
		if jerr := r.commandEnd(end.add("ok", false).add("durationMs", sinceMs(started))); jerr != nil {
			return builderRun{}, jerr
		}
		var paused *agents.ProviderPaused
		if errors.As(err, &paused) {
			return builderRun{}, err
		}
		message := "the worker could not be started: " + err.Error()
		known := true
		return builderRun{
			AgentRun: types.AgentRun{
				Text: "", Ok: false, CostUsd: 0, CostKnown: &known,
				DurationMs: float64(sinceMs(started)), ToolEventsSupported: false, Error: &message,
			},
			toolCalls: toolCalls,
		}, nil
	}
	if spawnErr != nil {
		closeAll()
		return builderRun{}, spawnErr
	}
	if err := r.commandEnd(withPaths(end.add("ok", run.Ok).add("durationMs", sinceMs(started)))); err != nil {
		closeAll()
		return builderRun{}, err
	}

	if stdout != nil {
		*evidence = append(*evidence, stdout.Close().Path)
	}
	if stderr != nil {
		*evidence = append(*evidence, stderr.Close().Path)
	}
	if tools != nil {
		ref := tools.Close()
		if toolCalls > 0 {
			*evidence = append(*evidence, ref.Path)
			run.ToolEventsPath = &ref.Path
		}
	}
	if stdout != nil {
		path := stdout.Path
		run.StdoutPath = &path
	}
	if stderr != nil {
		path := stderr.Path
		run.StderrPath = &path
	}
	return builderRun{AgentRun: run, toolCalls: toolCalls}, nil
}

// retryOrBlock is `attempt < max_attempts ? 'retry' : 'block'`.
func retryOrBlock(attempt, maxAttempts int) string {
	if attempt < maxAttempts {
		return "retry"
	}
	return "block"
}
