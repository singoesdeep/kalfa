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
	"github.com/singoesdeep/kalfa/internal/review"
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
	// A lane's work stays in its worktree and is not stashed: a resume
	// parks it on a branch and restarts the task.
	if ctx.lane == nil && r.opts.Config.Policy.CommitPerTask {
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
	worktree := ""
	if ctx.lane != nil {
		worktree = ctx.lane.worktree
	}
	if err := r.event("task_interrupted", fields{}.add("taskId", task.ID).str("worktree", worktree).
		str("stashRef", stashRef)...); err != nil {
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
	// Set only for a gate with serve.
	ServeLogPath *string `json:"serveLogPath,omitempty"`
	// Set only for a gate that declares outputs.
	Outputs        []string `json:"outputs,omitempty"`
	SkippedOutputs []string `json:"skippedOutputs,omitempty"`
}

// builderPrompt is the builder's prompt for an attempt: the task prompt for
// the first, the retry prompt after, and in a run with parallel above 1 the
// targeted-tests instruction appended to either (ADR 0315). A task that makes
// a product has prompts of its own, without adrInstructions, and every kind is
// told what the product tasks it depends on made.
func (r *Runner) builderPrompt(task plan.Task, attempt int, feedback []types.Feedback, prior []prompts.PriorAttempt, gateCommands []string, adrInstructions string) string {
	var prompt string
	switch {
	case task.IsProduct() && attempt == 1:
		prompt = prompts.ProductTaskPrompt(task, gateCommands, r.completedSoFar())
	case task.IsProduct():
		prompt = prompts.ProductRetryPrompt(task, attempt, feedback, prior, gateCommands)
	case attempt == 1:
		prompt = prompts.TaskPrompt(task, gateCommands, r.completedSoFar(), adrInstructions)
	default:
		prompt = prompts.RetryPrompt(task, attempt, feedback, prior, gateCommands, adrInstructions)
	}
	prompt = prompts.WithDependencyProducts(prompt, r.dependencyProducts(task))
	return prompts.WithParallelTesting(prompt, r.parallel)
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
	wantsReview := cfg.Policy.Review
	if task.Review != nil {
		wantsReview = *task.Review
	}

	var adrsBefore int
	if r.lanes != nil {
		// Its own worktree, cut from the run branch tip, set up from scratch.
		if err := store.SetStatus(task.ID, state.TaskRunning, nil); err != nil {
			return "", err
		}
		if err := r.event("task_start", field("taskId", task.ID), field("title", task.Title), field("lane", true)); err != nil {
			return "", err
		}
		started, err := r.laneCut(task, ctx, 1)
		if err != nil || started != "" {
			return started, err
		}
		adrsBefore = ctx.lane.adrsBefore
	} else {
		if err := store.SetStatus(task.ID, state.TaskRunning, nil); err != nil {
			return "", err
		}
		var err error
		if adrsBefore, err = adrCount(ctx.dir); err != nil {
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
	}

	by, reviewer := r.taskBuilder(), r.reviewer
	// Nil for a build task. Nothing below that lets work through without a
	// review that passed may apply when it is set.
	product, refusal, err := r.startProduct(task, ctx)
	if err != nil {
		return "", err
	}
	if refusal != "" {
		return r.blockTask(task, refusal, adrsBefore, ctx)
	}
	if product != nil {
		by, reviewer, wantsReview = product.by, product.reviewer, true
	}
	// Kept of the task ceiling for the review before the builder starts.
	reserve := r.reviewReserve(wantsReview && reviewer != nil)

	feedback := []types.Feedback{}
	// Every attempt's failure, not just the last, so a worker can recognise
	// when it is going round in circles.
	prior := []prompts.PriorAttempt{}
	allGatesPassed := true
	reviewsWithout := []reviewWithoutArtifacts{}

	maxAttempts := cfg.Policy.MaxAttempts
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if err := r.providerWait.Check(); err != nil {
			return "", err
		}
		if r.aborted() {
			break
		}
		// A grant from the previous attempt is in the store by now.
		if r.lanes != nil {
			r.lanes.clearGrant(task.ID)
		}
		// A landing that conflicted or was reverted: start again from the
		// tip. Before the budget check, because it spends nothing and can
		// take a while (setup), during which other lanes' grants change.
		if ctx.lane != nil && ctx.lane.fresh && ctx.costStop == nil {
			recut, err := r.laneCut(task, ctx, attempt)
			if err != nil || recut != "" {
				return recut, err
			}
			adrsBefore = ctx.lane.adrsBefore
			if r.aborted() {
				break
			}
		}

		// Before every attempt, not only between tasks: one task's retries
		// can spend what was left of the whole run.
		allow := r.builderBudget(task.ID, r.budget(task.ID, 0), reserve)
		stop := ctx.costStop
		if stop == nil {
			stop = allow.hit
		}
		if stop != nil {
			ctx.costStop = stop
			break
		}
		cwd := ctx.dir
		if refusal := product.refusesOutput(cwd, attempt); refusal != "" {
			return r.blockTask(task, refusal, adrsBefore, ctx)
		}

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
			add("headBefore", headBefore).str("artifactsDir", artifactsDir).with(product.route())...); err != nil {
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
		adrInstructions := ""
		if product == nil {
			next, err := adr.NextAdrNumber(cwd)
			if err != nil {
				return "", err
			}
			adrInstructions = adr.AdrInstructions(next, task.ID)
		}
		// A function of its own, so that the ports named in the prompt are
		// let go on every way out, and before the gates run.
		run, err := func() (builderRun, error) {
			commands, shots, release := r.builderScreenshots(by, taskGates, gateCommands)
			defer release()
			prompt := prompts.WithBuilderScreenshots(
				r.builderPrompt(task, attempt, feedback, prior, commands, adrInstructions), shots)
			if product.answersWithDocument() {
				// Last, because it overrides what is said before it.
				prompt = prompts.WithDocumentAsAnswer(prompt, task, cfg.Policy.WebAllow, cfg.Policy.WebDeny)
			}
			if cfg.Observability.CapturePrompts && r.opts.Artifacts != nil {
				ref, err := r.opts.Artifacts.Write(task.ID, attempt, "builder.prompt.md", prompt)
				if err != nil {
					return builderRun{}, err
				}
				evidence = append(evidence, ref.Path)
				ctx.lastEvidence = evidence
			}

			if err := r.phase(task.ID, attempt, state.PhaseBuilder, by.invoker.Label()); err != nil {
				return builderRun{}, err
			}
			r.grant(task.ID, 0, allow.remaining)
			return r.invokeBuilder(ctx, by, task.ID, attempt, prompt, &evidence, allow.remaining)
		}()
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

		record := func(outcome state.AttemptOutcome, extra attemptExtra) error {
			records := make([]state.GateRecord, len(extra.gates))
			for i, g := range extra.gates {
				records[i] = state.GateRecord{GateResult: g}
			}
			a := state.AttemptRecord{
				Attempt:          float64(attempt),
				AgentCostUsd:     run.CostUsd,
				ReviewCostUsd:    extra.reviewCostUsd,
				DurationMs:       float64(sinceMs(attemptStart)),
				Gates:            records,
				ReviewFindings:   float64(extra.reviewFindings),
				BlockingFindings: float64(extra.blockingFindings),
				Outcome:          outcome,
			}
			if artifactsDir != "" {
				a.ArtifactsDir = &artifactsDir
			}
			if product != nil {
				producer := by.invoker.Label()
				a.Producer = &producer
			}
			if extra.stoppedBy != "" {
				a.StoppedBy = &extra.stoppedBy
			}
			if extra.landing != "" {
				a.Landing = &extra.landing
			}
			return store.AddAttempt(task.ID, a)
		}

		if !run.Ok {
			if err := record(state.OutcomeAgentFailed, attemptExtra{}); err != nil {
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
			feedback = []types.Feedback{{Kind: "agent", Source: by.invoker.Label(), Detail: detail}}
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

		// After the reset, which takes a screenshot the worker committed out of
		// HEAD again.
		removeLeftScreenshots(cwd, task, taskGates)

		// Before anything looks at the tree as a whole: an output git ignores
		// leaves it unchanged, and deserves its real reason.
		if product != nil {
			product.citations = nil
			problem := product.writeAnswer(cwd, run.Text)
			if problem == "" {
				problem, err = clearSnapshots(cwd, task)
			}
			if err == nil && problem == "" {
				problem, err = r.checkProduct(ctx, product, false, nil)
			}
			if err != nil {
				return "", err
			}
			if problem != "" {
				feedback, err = r.productFailed(ctx, task, attempt, productFeedback(problem), nil, record)
				if err != nil {
					return "", err
				}
				continue
			}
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
			if err := record(state.OutcomeAgentFailed, attemptExtra{}); err != nil {
				return "", err
			}
			feedback = []types.Feedback{{
				Kind:   "agent",
				Source: by.invoker.Label(),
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
		// A task that makes a product writes none.
		if product == nil {
			if _, err := adr.RefreshAdrIndex(cwd); err != nil {
				return "", err
			}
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

		// Kalfa's own gate on a research task, before the configured ones.
		citations, refusal, err := r.checkCitations(ctx, product, attempt, taskGates, &evidence)
		if err != nil {
			return "", err
		}
		ctx.lastEvidence = evidence
		if refusal != "" {
			if err := record(state.OutcomeGateFailed, attemptExtra{}); err != nil {
				return "", err
			}
			if err := r.recordDecision(task.ID, attempt, decision{
				Outcome: state.OutcomeGateFailed, Next: "block", Reason: &refusal, Evidence: evidence,
			}); err != nil {
				return "", err
			}
			return r.blockTask(task, refusal, adrsBefore, ctx)
		}
		citationsFailed := citations != nil && !citations.Ok

		// configured is what the task's own gates said; gateResults has the
		// citations before them.
		configured := []types.GateResult{}
		var gateLoad *gateLoad
		if len(taskGates) > 0 && !citationsFailed {
			var observerErr error
			var obs *gates.GateObserver
			obs, gateLoad = r.watchGates(r.gateObserver(ctx, task.ID, attempt, "gates", &observerErr))
			configured = gates.RunGatesIn(r.ctx, taskGates, cwd, obs, r.gateLane(task.ID, attempt, &observerErr))
			if observerErr != nil {
				return "", observerErr
			}
		}
		gateResults := configured
		if citations != nil {
			gateResults = append([]types.GateResult{*citations}, configured...)
		}
		ctx.lastGateResults = gateResults
		for _, g := range gateResults {
			evidence = append(evidence, gateEvidence(g)...)
		}
		ctx.lastEvidence = evidence
		r.emit(Event{Type: "gates_done", Fields: fields{}.add("taskId", task.ID).add("attempt", attempt).add("results", gateResults)})
		results := make([]gateJournal, len(gateResults))
		for i, g := range gateResults {
			results[i] = gateJournal{
				Name: g.Name, Ok: g.Ok, ExitCode: g.ExitCode, Command: g.Command, DurationMs: g.DurationMs,
				Skipped: g.Skipped, StdoutPath: g.StdoutPath, StderrPath: g.StderrPath,
				ServeLogPath: g.ServeLogPath, Outputs: g.Outputs, SkippedOutputs: g.SkippedOutputs,
			}
		}
		if err := r.event("gates_done", field("taskId", task.ID), field("attempt", attempt),
			field("phase", string(state.PhaseGate)), field("results", results)); err != nil {
			return "", err
		}

		if citationsFailed {
			feedback, err = r.productFailed(ctx, task, attempt,
				types.Feedback{Kind: "gate", Source: citations.Name, Detail: citations.Output}, gateResults, record)
			if err != nil {
				return "", err
			}
			continue
		}

		// Again, and for the last time before the review: a gate may write
		// files, or remove them.
		problem := ""
		if product != nil {
			if problem, err = r.checkProduct(ctx, product, true, gateResults); err != nil {
				return "", err
			}
		}

		failed := gates.BlockingFailures(configured, taskGates)
		for _, g := range gateResults {
			if !g.Ok && (g.Skipped == nil || !*g.Skipped) {
				allGatesPassed = false
			}
		}
		if len(failed) > 0 {
			if err := record(state.OutcomeGateFailed, attemptExtra{gates: gateResults}); err != nil {
				return "", err
			}
			feedback = make([]types.Feedback, len(failed))
			for i, g := range failed {
				detail := g.Output
				if detail == "" {
					detail = "exited " + strconv.Itoa(g.ExitCode) + " with no output"
				}
				feedback[i] = types.Feedback{Kind: "gate", Source: g.Name, Detail: detail, LoadNote: gateLoad.note(g.Name)}
			}
			if problem != "" {
				feedback = append(feedback, productFeedback(problem))
			}
			ctx.lastFeedback = feedback
			reasons := make([]string, len(failed))
			cited := make([]decisionGate, len(failed))
			for i, g := range failed {
				reasons[i] = gateFailure(g)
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

		if problem != "" {
			feedback, err = r.productFailed(ctx, task, attempt, productFeedback(problem), gateResults, record)
			if err != nil {
				return "", err
			}
			continue
		}

		// Detected before the review, because it changes what the review is
		// told to do: a test that moves with the implementation is the one
		// thing a reviewer must not take on trust. Read once and used twice:
		// the files this diff touches decide both what the reviewer is warned
		// about and, afterwards, which of its findings survive.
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

		var callout *string
		if len(touched) > 0 {
			text := gates.ProtectedPathsCallout(touched)
			callout = &text
		}

		var passed attemptExtra
		var landedOverReview *state.LandedOverReview
		if wantsReview && reviewer != nil {
			label := reviewer.Label()
			// The builder's spend this attempt is real but not yet in the store.
			// It gets at least the reserve of the task ceiling (ADR 0323).
			reviewAllowance := r.budgetAtLeast(task.ID, run.CostUsd, reserve)
			if reviewAllowance.hit != nil && gatesProved(gateResults) && product == nil {
				// The review cannot run for budget, but the gates passed: the
				// work lands, reported as unreviewed, instead of being lost.
				if ctx.lane != nil {
					// In a lane it lands on the run branch like any other
					// passed attempt (ADR 0328).
					why := reviewAllowance.hit.reason + " before review"
					landed, fb, err := r.laneLand(laneLanding{task: task, attempt: attempt, ctx: ctx, adrsBefore: adrsBefore,
						evidence: &evidence, record: record, passed: attemptExtra{gates: gateResults, stoppedBy: stoppedByReviewBudget},
						unreviewed: why})
					ctx.lastEvidence = evidence
					if err != nil || landed {
						return landedStatus(landed), err
					}
					feedback = fb
					ctx.lastFeedback = fb
					continue
				}
				if err := r.landUnreviewed(task.ID, attempt, reviewAllowance.hit.reason+" before review", evidence, func() error {
					return record(state.OutcomePassed, attemptExtra{gates: gateResults, stoppedBy: stoppedByReviewBudget})
				}); err != nil {
					return "", err
				}
				return r.completeTask(task, attempt, adrsBefore, ctx, nil)
			}
			if reviewAllowance.hit != nil {
				// Recorded, so the builder's cost lands in the totals; then the
				// task stops the way an interrupted one does — stashed and
				// reported.
				if err := record(state.OutcomeReviewFailed, attemptExtra{gates: gateResults, stoppedBy: "cost_ceiling"}); err != nil {
					return "", err
				}
				reason := reviewAllowance.hit.reason + " before review — the work is unreviewed"
				if err := r.recordDecision(task.ID, attempt, decision{
					Outcome: state.OutcomeReviewFailed, Next: "block", Reason: &reason, Evidence: evidence,
				}); err != nil {
					return "", err
				}
				ctx.costStop = reviewAllowance.hit
				break
			}
			if err := r.phase(task.ID, attempt, state.PhaseReview, label); err != nil {
				return "", err
			}
			r.grant(task.ID, run.CostUsd, reviewAllowance.remaining)
			rv, err := r.invokeReview(reviewCall{
				ctx: ctx, task: task, attempt: attempt, gateCommands: gateCommands, callout: callout,
				reviewer: reviewer, product: product,
				evidence: &evidence, changedFiles: pendingFiles, gateResults: gateResults, spentUsd: run.CostUsd,
				maxBudgetUsd: reviewAllowance.remaining,
			})
			ctx.lastEvidence = evidence
			if err != nil {
				return "", err
			}
			if rv.BudgetExceeded != nil && *rv.BudgetExceeded {
				ctx.costStop = r.exhausted(task.ID, run.CostUsd+rv.CostUsd, reviewAllowance.binding)
			}
			emitted := fields{}.add("taskId", task.ID).add("attempt", attempt).add("findings", len(rv.Findings)).
				add("blocking", len(rv.Blocking)).add("details", rv.Findings)
			if hasText(rv.Error) {
				emitted = emitted.add("error", *rv.Error)
			}
			if hasText(rv.FindingsPath) {
				emitted = emitted.add("findingsPath", *rv.FindingsPath)
			}
			if hasText(rv.RawPath) {
				emitted = emitted.add("rawPath", *rv.RawPath)
			}
			r.emit(Event{Type: "review_done", Fields: emitted})
			if err := r.noteCost(rv.Quality()); err != nil {
				return "", err
			}
			if err := r.event("review_done", fields{}.add("taskId", task.ID).add("attempt", attempt).
				add("phase", string(state.PhaseReview)).add("findings", rv.Findings).add("blocking", len(rv.Blocking)).
				ptr("error", rv.Error).ptr("findingsPath", rv.FindingsPath).ptr("rawPath", rv.RawPath).
				with(product.verdicts())...); err != nil {
				return "", err
			}

			if hasText(rv.Error) && rv.BudgetExceeded != nil && *rv.BudgetExceeded && r.providerWait.Reason() == "" &&
				gatesProved(gateResults) && product == nil {
				// Stopped at its own budget before it could answer: the gates
				// passed, so the work lands, reported as unreviewed. The
				// review's own budget stop is not the run's: a ceiling that
				// is really reached stops the next attempt's budget check.
				ctx.costStop = nil
				if ctx.lane != nil {
					why := "the review reached its budget: " + *rv.Error
					landed, fb, err := r.laneLand(laneLanding{task: task, attempt: attempt, ctx: ctx, adrsBefore: adrsBefore,
						evidence: &evidence, record: record, passed: attemptExtra{gates: gateResults, reviewCostUsd: rv.CostUsd,
							stoppedBy: stoppedByReviewBudget}, unreviewed: why})
					ctx.lastEvidence = evidence
					if err != nil || landed {
						return landedStatus(landed), err
					}
					feedback = fb
					ctx.lastFeedback = fb
					continue
				}
				if err := r.landUnreviewed(task.ID, attempt, "the review reached its budget: "+*rv.Error, evidence, func() error {
					return record(state.OutcomePassed, attemptExtra{gates: gateResults, reviewCostUsd: rv.CostUsd,
						stoppedBy: stoppedByReviewBudget})
				}); err != nil {
					return "", err
				}
				return r.completeTask(task, attempt, adrsBefore, ctx, nil)
			}
			if hasText(rv.Error) {
				// The run was stopped for an unavailable provider while this
				// review was in flight. The task pauses for the resume, with
				// this attempt's spend kept, instead of being blocked on an
				// error that came after the stop.
				if r.providerWait.Reason() != "" {
					if err := store.AddTaskCost(task.ID, run.CostUsd+rv.CostUsd); err != nil {
						return "", err
					}
					if err := r.providerWait.Check(); err != nil {
						return "", err
					}
				}
				// A reviewer that cannot run must not be a silent pass. It is
				// also not the builder's fault, so it does not consume a retry
				// as a code failure — it is surfaced and the task is blocked.
				if err := record(state.OutcomeReviewFailed, attemptExtra{gates: gateResults, reviewCostUsd: rv.CostUsd}); err != nil {
					return "", err
				}
				reason := "reviewer could not run: " + *rv.Error
				if err := r.recordDecision(task.ID, attempt, decision{
					Outcome: state.OutcomeReviewFailed, Next: "block", Reason: &reason, Evidence: evidence,
				}); err != nil {
					return "", err
				}
				return r.blockTask(task, reason, adrsBefore, ctx)
			}

			if product != nil {
				fb, reason, err := r.judgeProduct(ctx, task, attempt, product, rv, gateResults, record)
				if err != nil {
					return "", err
				}
				if reason != "" {
					return r.blockTask(task, reason, adrsBefore, ctx)
				}
				if fb != nil {
					feedback = fb
					continue
				}
			}

			blocking := rv.Blocking
			reviewCostUsd := rv.CostUsd

			// Second opinion, but only where it changes the outcome. On the
			// last attempt a blocking finding does not cost a retry, it costs
			// the work: everything gets stashed. And a reviewer is not an
			// oracle — re-asking once, when the gates are green and the
			// alternative is throwing the work away, is worth one extra
			// review call. ADR 0182: the runner orchestrates it.
			lastChance := attempt == maxAttempts
			wantsSecond := len(blocking) > 0 && lastChance && cfg.Policy.ReviewSecondOpinion && product == nil
			// A second opinion is a review like any other and gets the same
			// check. Without the budget for it the first finding stands.
			secondAllowance := r.budget(task.ID, run.CostUsd+reviewCostUsd)
			if wantsSecond && secondAllowance.hit != nil {
				if err := r.event("second_opinion_skipped", field("taskId", task.ID), field("attempt", attempt),
					field("reason", secondAllowance.hit.reason)); err != nil {
					return "", err
				}
				if secondAllowance.hit.scope == "run" {
					ctx.costStop = secondAllowance.hit
				}
			}
			if wantsSecond && secondAllowance.hit == nil {
				r.emit(Event{Type: "second_opinion", Fields: fields{}.add("taskId", task.ID).add("attempt", attempt)})
				if err := r.phase(task.ID, attempt, state.PhaseSecondOpinion, label); err != nil {
					return "", err
				}
				r.grant(task.ID, run.CostUsd+reviewCostUsd, secondAllowance.remaining)
				second, err := r.invokeReview(reviewCall{
					ctx: ctx, task: task, attempt: attempt, gateCommands: gateCommands, callout: callout,
					reviewer: reviewer, evidence: &evidence, changedFiles: pendingFiles, gateResults: gateResults, second: true,
					spentUsd: run.CostUsd + reviewCostUsd, maxBudgetUsd: secondAllowance.remaining,
				})
				ctx.lastEvidence = evidence
				if err != nil {
					return "", err
				}
				if err := r.noteCost(second.Quality()); err != nil {
					return "", err
				}
				if second.BudgetExceeded != nil && *second.BudgetExceeded {
					ctx.costStop = r.exhausted(task.ID, run.CostUsd+reviewCostUsd+second.CostUsd, secondAllowance.binding)
				}
				reviewCostUsd += second.CostUsd
				// Only a clean second read overturns the block. An unreadable
				// one is not evidence of anything, so the original finding
				// stands.
				withdrawn := !hasText(second.Error) && len(second.Blocking) == 0
				if err := r.event("second_opinion", fields{}.add("taskId", task.ID).add("attempt", attempt).
					add("phase", string(state.PhaseSecondOpinion)).add("firstFindings", rv.Blocking).
					add("secondFindings", second.Blocking).ptr("error", second.Error).
					ptr("findingsPath", second.FindingsPath).ptr("rawPath", second.RawPath).
					add("withdrawn", withdrawn)...); err != nil {
					return "", err
				}
				if withdrawn {
					blocking = []types.ReviewFinding{}
					done := fields{}.add("taskId", task.ID).add("attempt", attempt).add("findings", len(second.Findings)).
						add("blocking", 0).add("details", second.Findings)
					if hasText(second.FindingsPath) {
						done = done.add("findingsPath", *second.FindingsPath)
					}
					r.emit(Event{Type: "review_done", Fields: done})
				}
			}

			passed = attemptExtra{
				gates: gateResults, reviewCostUsd: reviewCostUsd,
				reviewFindings: len(rv.Findings), blockingFindings: len(blocking),
			}
			if len(blocking) > 0 {
				ctx.reviewRounds = append(ctx.reviewRounds, blocking)
				if cfg.Policy.OnReviewChurn == "land" && product == nil {
					if !hasText(rv.FindingsPath) {
						reviewsWithout = append(reviewsWithout, reviewWithoutArtifacts{attempt: attempt, findings: rv.Findings})
					}
					if lastChance && allGatesPassed && ctx.costStop == nil && !r.aborted() &&
						len(ctx.reviewRounds) == attempt {
						if churn := review.DetectNonConvergence(ctx.reviewRounds); churn != nil {
							if err := r.providerWait.Check(); err != nil {
								return "", err
							}
							if err := r.recordNonConvergence(task.ID, churn); err != nil {
								return "", err
							}
							landedOverReview, err = r.reviewLanding(task.ID, churn, ctx.reviewRounds, reviewsWithout)
							if err != nil {
								return "", err
							}
						}
					}
				}
				if landedOverReview == nil {
					if err := record(state.OutcomeReviewFailed, passed); err != nil {
						return "", err
					}
					detail := review.FormatFindings(blocking)
					feedback = []types.Feedback{{Kind: "review", Source: label, Detail: detail}}
					ctx.lastFeedback = feedback
					if err := r.recordDecision(task.ID, attempt, decision{
						Outcome: state.OutcomeReviewFailed, Next: retryOrBlock(attempt, maxAttempts), Reason: &detail,
						Blocking: blocking, Evidence: evidence,
					}); err != nil {
						return "", err
					}
					continue
				}
			}
		} else if product != nil {
			// startProduct blocks a task without a reviewer; were that ever to
			// change, the work must still not land.
			return r.blockTask(task, "there is no reviewer for a task that only a review can check", adrsBefore, ctx)
		} else {
			passed = attemptExtra{gates: gateResults}
		}

		if ctx.lane != nil {
			// Landing is part of the attempt: a conflict with work that
			// landed meanwhile, or gates that fail on the combination, is a
			// failed attempt like any other — fed back, and retried from the
			// new tip.
			landed, fb, err := r.laneLand(laneLanding{task: task, attempt: attempt, ctx: ctx, adrsBefore: adrsBefore,
				evidence: &evidence, record: record, passed: passed, landedOverReview: landedOverReview})
			ctx.lastEvidence = evidence
			if err != nil || landed {
				return landedStatus(landed), err
			}
			feedback = fb
			ctx.lastFeedback = fb
			// A conflict or failed combined-tree gate is now the final failure.
			if landedOverReview != nil {
				ctx.reviewRounds = [][]types.ReviewFinding{}
			}
			continue
		}

		outcome := state.OutcomePassed
		var landedBlocking []types.ReviewFinding
		if landedOverReview != nil {
			outcome = state.OutcomeReviewFailed
			landedBlocking = ctx.reviewRounds[len(ctx.reviewRounds)-1]
		}
		if err := record(outcome, passed); err != nil {
			return "", err
		}
		if err := r.recordDecision(task.ID, attempt, decision{
			Outcome: outcome, Next: "commit", Blocking: landedBlocking, Evidence: evidence,
		}); err != nil {
			return "", err
		}
		return r.completeTask(task, attempt, adrsBefore, ctx, landedOverReview)
	}

	if err := r.providerWait.Check(); err != nil {
		return "", err
	}
	// Interrupted, in a lane: left running, with its worktree, for a resume
	// to discard and restart. Blocking it would park half a builder's work as
	// if it had failed on its merits, and spend a replan on it.
	if ctx.lane != nil && r.aborted() && ctx.costStop == nil {
		r.lanes.clearGrant(task.ID)
		if err := r.event("task_interrupted", field("taskId", task.ID), field("worktree", ctx.lane.worktree)); err != nil {
			return "", err
		}
		return state.TaskRunning, nil
	}

	// Every attempt reached review and blocked there, each time on something
	// new: the work kept passing its gates while the bar kept moving.
	if ctx.costStop == nil && len(ctx.reviewRounds) == maxAttempts {
		ctx.nonConvergence = review.DetectNonConvergence(ctx.reviewRounds)
	}
	if ctx.nonConvergence != nil {
		if err := r.recordNonConvergence(task.ID, ctx.nonConvergence); err != nil {
			return "", err
		}
	}

	var reason string
	switch {
	case ctx.costStop != nil:
		reason = ctx.costStop.reason + " — stopped after " + strconv.Itoa(len(store.Task(task.ID).Attempts)) +
			" attempt(s), before the task passed"
	case ctx.nonConvergence != nil:
		reason = "reviewer not converging: gates passed on all " + strconv.Itoa(ctx.nonConvergence.Attempts) +
			" attempts, and each review blocked on new findings (" + joinInts(ctx.nonConvergence.BlockingPerAttempt) +
			"), none repeated from an earlier attempt"
	default:
		reason = "no attempt passed verification in " + strconv.Itoa(maxAttempts) + " attempts"
	}
	return r.blockTask(task, reason, adrsBefore, ctx)
}

// stoppedByReviewBudget is an attempt's stoppedBy when it landed unreviewed
// because its review could not run for budget (ADR 0323).
const stoppedByReviewBudget = "review_budget"

// gatesProved reports whether an attempt's gates ran and passed: at least
// one gate ran, and every gate that ran passed. Only such work may land when
// its review cannot run for budget.
func gatesProved(results []types.GateResult) bool {
	ran := false
	for _, g := range results {
		if g.Skipped != nil && *g.Skipped {
			continue
		}
		if !g.Ok {
			return false
		}
		ran = true
	}
	return ran
}

// landUnreviewed records that a task whose gates passed lands without a
// review because the review could not run for budget: the attempt (through
// recordAttempt), a review_unaffordable event and the commit decision, all
// naming why.
func (r *Runner) landUnreviewed(taskID string, attempt int, why string, evidence []string, recordAttempt func() error) error {
	if err := recordAttempt(); err != nil {
		return err
	}
	reason := "landed unreviewed: " + why + "; the gates passed"
	r.emit(Event{Type: "review_unaffordable", Fields: fields{}.add("taskId", taskID).add("attempt", attempt).add("reason", reason)})
	if err := r.event("review_unaffordable", field("taskId", taskID), field("attempt", attempt), field("reason", reason)); err != nil {
		return err
	}
	return r.recordDecision(taskID, attempt, decision{
		Outcome: state.OutcomePassed, Next: "commit", Reason: &reason, Evidence: evidence,
	})
}

// attemptExtra is what an attempt record carries beyond the builder's run:
// the `extra` of the TypeScript's record(outcome, extra).
type attemptExtra struct {
	gates            []types.GateResult
	reviewCostUsd    float64
	reviewFindings   int
	blockingFindings int
	// "" is absent.
	stoppedBy string
	// Parallel lanes: "conflict" or "reverted" when the attempt passed but
	// did not land. "" is absent.
	landing string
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
func (r *Runner) invokeBuilder(ctx *taskContext, by maker, taskID string, attempt int, prompt string, evidence *[]string, maxBudgetUsd *float64) (builderRun, error) {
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
	label := by.invoker.Label()
	var spawnErr error

	opts := agents.InvokeOptions{
		Cwd:          ctx.dir,
		SystemPrompt: by.systemPrompt,
		OutputDir:    by.outputDir(ctx.dir),
		Width:        by.width,
		Height:       by.height,
		CodexSearch:  by.search,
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

	run, err := r.providerInvoker(by.invoker, taskID).Invoke(r.ctx, prompt, opts)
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
