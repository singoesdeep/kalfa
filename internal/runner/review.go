package runner

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/capability"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/prompts"
	"github.com/singoesdeep/kalfa/internal/review"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

// reviewerSystemPrompt is a reviewer's own system prompt: only what the
// project added to that agent. The autonomy contract is the builder's; the reviewer's
// instructions are its review prompt, so with nothing configured there is
// nothing to send, and "" is returned.
func reviewerSystemPrompt(reviewer *config.Agent) string {
	if reviewer == nil || reviewer.SystemPromptAppend == nil || *reviewer.SystemPromptAppend == "" {
		return ""
	}
	return "## Project-specific instructions\n\n" + *reviewer.SystemPromptAppend
}

// reviewCall is the options object of invokeReview.
type reviewCall struct {
	reviewer agents.Invoker
	// Set when a product is judged against its task's criteria instead of a
	// diff; the verdicts are left on it.
	product      *productRun
	ctx          *taskContext
	task         plan.Task
	attempt      int
	gateCommands []string
	// Nil when no protected path was touched.
	callout *string
	// The attempt's evidence list; every artifact the review writes is
	// appended to it.
	evidence *[]string
	// What the diff actually touches, for checking findings against.
	changedFiles []string
	// The attempt's gate results, for the screenshots among their outputs.
	gateResults []types.GateResult
	second      bool
	// What this review may spend; nil when no ceiling is set.
	maxBudgetUsd *float64
	// What the attempt has spent so far, charged to the task when the
	// provider pauses the run during this review.
	spentUsd float64
}

// gateScreenshots is the image outputs of a build task's gates that are on
// disk, by absolute path.
func (r *Runner) gateScreenshots(results []types.GateResult) []prompts.Screenshot {
	var shots []prompts.Screenshot
	for _, g := range results {
		for _, output := range g.Outputs {
			if !prompts.IsImagePath(output) {
				continue
			}
			// Artifacts are under the user's checkout, not the worktree.
			full, err := filepath.Abs(filepath.Join(r.opts.Cwd, filepath.FromSlash(output)))
			if err != nil || !exists(full) {
				continue
			}
			shot := prompts.NewScreenshot(g.Name, full)
			shot.Artifact = output
			shots = append(shots, shot)
		}
	}
	return shots
}

// reviewerSight is whether the configured reviewer can open an image, and if
// not why, and whether its CLI takes images as arguments.
func (r *Runner) reviewerSight() (canSee, imageFlag bool, why string) {
	why = "no reviewer is configured"
	for _, caps := range r.capabilities() {
		if caps.Role != "reviewer" {
			continue
		}
		for _, result := range caps.Results {
			if result.Capability == capability.See {
				why = result.Detail
			}
		}
		return caps.Has(capability.See), caps.ImageFlag, why
	}
	return false, false, why
}

// invokeReview runs the reviewer, keeping its complete response on disk:
// its request, its raw text, its parsed findings, and its streams as they
// arrive — the same treatment the builder gets.
//
// The artifact capture and the spawn callback have no way to fail inside
// review.ReviewTask. The first error either meets is kept and returned once
// the review has finished, which ends the run. See ADR 0216.
func (r *Runner) invokeReview(c reviewCall) (types.ReviewResult, error) {
	reviewer := c.reviewer
	taskID, attempt := c.task.ID, c.attempt
	prefix, phase := "review", state.PhaseReview
	if c.second {
		prefix, phase = "review.second", state.PhaseSecondOpinion
	}
	started := time.Now()
	label := reviewer.Label()
	artifacts := r.opts.Artifacts

	var stdout, stderr *state.ArtifactSink
	if artifacts != nil {
		var err error
		if stdout, err = artifacts.Sink(taskID, attempt, prefix+".stdout.log"); err != nil {
			return types.ReviewResult{}, err
		}
		if stderr, err = artifacts.Sink(taskID, attempt, prefix+".stderr.log"); err != nil {
			stdout.Close()
			return types.ReviewResult{}, err
		}
	}
	withPaths := func(fs fields) fields {
		if stdout != nil {
			fs = fs.add("stdoutPath", stdout.Path)
		}
		if stderr != nil {
			fs = fs.add("stderrPath", stderr.Path)
		}
		return fs
	}
	// Sinks create their file on first write, as the builder's do, so a
	// silent reviewer still leaves none — but a stuck one leaves whatever it
	// managed to say.
	closeSinks := func() []string {
		paths := []string{}
		for _, sink := range []*state.ArtifactSink{stdout, stderr} {
			if sink != nil {
				paths = append(paths, sink.Close().Path)
			}
		}
		return paths
	}

	var held error
	keep := func(err error) {
		if err != nil && held == nil {
			held = err
		}
	}

	policy := r.opts.Config.Policy
	opts := review.ReviewOptions{
		Reviewer:         r.providerInvoker(reviewer, taskID),
		Task:             c.task,
		Cwd:              c.ctx.dir,
		GateCommands:     c.gateCommands,
		Policy:           policy,
		SystemPrompt:     reviewerSystemPrompt(r.opts.Config.Agents.Reviewer),
		ProtectedCallout: c.callout,
		Upcoming:         r.remainingAfter(c.task),
		MaxBudgetUsd:     c.maxBudgetUsd,
		OnSpawn: func(info agents.SpawnInfo) {
			fs := fields{}.add("taskId", taskID).add("attempt", attempt).add("phase", string(phase)).
				add("name", label).add("command", info.CommandLine)
			if info.Pid != 0 {
				fs = fs.add("pid", info.Pid)
			}
			keep(r.commandStart(withPaths(fs)))
		},
		OnOutput: func(stream, chunk string) {
			if stream == "stdout" {
				if stdout != nil {
					stdout.Write(chunk)
				}
			} else if stderr != nil {
				stderr.Write(chunk)
			}
		},
	}
	if policy.VerifyReviewClaims {
		// Non-nil even when empty: nil tells ReviewTask not to check at all.
		opts.ChangedFiles = append([]string{}, c.changedFiles...)
	}
	blind := ""
	if c.product == nil {
		// Without screenshots nothing is probed.
		if opts.Screenshots = r.gateScreenshots(c.gateResults); len(opts.Screenshots) > 0 {
			var why string
			opts.CanSee, opts.ImageFlag, why = r.reviewerSight()
			// An interrupted detection found out nothing worth recording.
			if !opts.CanSee && !r.aborted() {
				blind = "the reviewer could not see the screenshots: " + why
			}
		}
	}
	if artifacts != nil {
		opts.Capture = func(kind, content string) string {
			name := prefix + ".request.json"
			switch kind {
			case "raw":
				name = prefix + ".raw.txt"
			case "findings":
				name = prefix + ".findings.json"
			}
			ref, err := artifacts.Write(taskID, attempt, name, content)
			if err != nil {
				keep(err)
				return ""
			}
			*c.evidence = append(*c.evidence, ref.Path)
			return ref.Path
		}
	}

	var result types.ReviewResult
	var err error
	if c.product != nil {
		result, err = r.reviewProduct(c.product, opts)
	} else {
		result, err = review.ReviewTask(r.ctx, opts)
	}
	if err != nil {
		closeSinks()
		var paused *agents.ProviderPaused
		if errors.As(err, &paused) {
			if cerr := r.opts.Store.AddTaskCost(taskID, c.spentUsd); cerr != nil {
				return types.ReviewResult{}, cerr
			}
		}
		return types.ReviewResult{}, err
	}
	if blind != "" {
		if hasText(result.Note) {
			blind = *result.Note + "; " + blind
		}
		result.Note = &blind
	}
	*c.evidence = append(*c.evidence, closeSinks()...)
	if held != nil {
		return types.ReviewResult{}, held
	}

	if err := r.commandEnd(withPaths(fields{}.add("taskId", taskID).add("attempt", attempt).
		add("phase", string(phase)).add("name", label).add("ok", !hasText(result.Error)).
		add("durationMs", sinceMs(started)))); err != nil {
		return types.ReviewResult{}, err
	}

	// A review that only arrived because Kalfa went and took it must say so.
	if hasText(result.Note) {
		note := *result.Note
		r.emit(Event{Type: "agent_note", Fields: fields{}.add("taskId", taskID).add("attempt", attempt).
			add("name", label).add("note", note)})
		if err := r.event("agent_note", fields{}.add("taskId", taskID).add("attempt", attempt).
			add("phase", string(phase)).add("name", label).add("note", note)...); err != nil {
			return types.ReviewResult{}, err
		}
	}

	// Announced whatever the task goes on to do. The case that most needs
	// saying is the quiet one: a task that passes because the only blocker
	// against it was a claim about a file the diff never touched.
	if len(result.Discarded) > 0 {
		r.emit(Event{Type: "claims_discarded", Fields: fields{}.add("taskId", taskID).add("attempt", attempt).
			add("second", c.second).add("findings", result.Discarded)})
		if err := r.event("review_claims_discarded", fields{}.add("taskId", taskID).add("attempt", attempt).
			add("phase", string(phase)).add("findings", result.Discarded)...); err != nil {
			return types.ReviewResult{}, err
		}
		store := r.opts.Store
		record := store.Task(taskID)
		lines := append(append([]string{}, record.DiscardedFindings...), review.FormatDiscarded(result.Discarded)...)
		if err := store.SetStatus(taskID, record.Status, func(t *state.TaskRecord) { t.DiscardedFindings = lines }); err != nil {
			return types.ReviewResult{}, err
		}
		if err := r.refreshBoard(false); err != nil {
			return types.ReviewResult{}, err
		}
	}
	return result, nil
}

// hasText is the TypeScript's truthiness of an optional string.
func hasText(s *string) bool {
	return s != nil && *s != ""
}

// recordNonConvergence journals a review that did not converge.
func (r *Runner) recordNonConvergence(taskID string, churn *review.NonConvergence) error {
	return r.event("review_not_converging", field("taskId", taskID), field("attempts", churn.Attempts),
		field("blockingPerAttempt", churn.BlockingPerAttempt),
		field("blockingSeverity", r.opts.Config.Policy.BlockingSeverity))
}

// joinInts is `numbers.join(', ')`.
func joinInts(numbers []int) string {
	parts := make([]string, len(numbers))
	for i, n := range numbers {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ", ")
}

// nonConvergenceDetail is what to do about a review that did not converge.
// The findings may all be real; what the report must not do is read like the
// work was broken.
func (r *Runner) nonConvergenceDetail(nc *review.NonConvergence) string {
	severity := r.opts.Config.Policy.BlockingSeverity
	runID := r.opts.RunID
	lines := []string{
		"REVIEW NOT CONVERGING: the gates passed on all " + strconv.Itoa(nc.Attempts) + " attempts and every review blocked, " +
			"each time on findings no earlier attempt had (" + joinInts(nc.BlockingPerAttempt) + " blocking).",
		"  The work may be sound and the reviewer finding ever more edge cases. Read the findings below",
		"  and the evidence before deciding which it is.",
	}
	if severity != "blocker" {
		lines = append(lines,
			"  If findings at '"+severity+"' are not worth blocking on, set in kalfa.yaml:",
			"    policy:",
			"      blocking_severity: blocker",
			"  then resume: kalfa run --run-id "+runID,
		)
	} else {
		lines = append(lines,
			"  It is already blocking only on 'blocker' findings. Consider narrowing the review with",
			"  agents.reviewer.system_prompt_append, or tightening the task's details, then resume:",
			"  kalfa run --run-id "+runID,
		)
	}
	return strings.Join(lines, "\n")
}

// reviewWithoutArtifacts is a parsed review that no findings artifact was
// written for, kept for reviewLanding.
type reviewWithoutArtifacts struct {
	attempt  int
	findings []types.ReviewFinding
}

// collapseSpace is `text.replace(/\s+/g, ' ')`, with JavaScript's \s.
func collapseSpace(text string) string {
	var b strings.Builder
	inSpace := false
	for _, c := range text {
		if jsstr.IsSpace(c) {
			if !inSpace {
				b.WriteByte(' ')
			}
			inSpace = true
			continue
		}
		inSpace = false
		b.WriteRune(c)
	}
	return b.String()
}

// reviewLanding is the record of a task landed over a review that did not
// converge (policy.on_review_churn: land). The parsed reviews followup needs
// are kept even when general artifacts are off; their destinations are
// checked before the fallback store is built, because building it creates
// the run directory, and a linked `.kalfa/runs` must not get one.
func (r *Runner) reviewLanding(taskID string, churn *review.NonConvergence, rounds [][]types.ReviewFinding,
	without []reviewWithoutArtifacts) (*state.LandedOverReview, error) {
	cwd, runID, cfg := r.opts.Cwd, r.opts.RunID, r.opts.Config
	redactor := state.NewRedactor(cfg.Observability.RedactPatterns, os.Environ())
	stateDir, err := filepath.Rel(cwd, filepath.Dir(r.opts.Journal.Path()))
	if err != nil {
		return nil, err
	}
	artifacts := r.opts.Artifacts
	runDirectory := filepath.Join(cwd, stateDir, "runs", runID)
	if artifacts != nil {
		runDirectory = artifacts.Dir
	}
	evidenceDir := filepath.Join(runDirectory, "artifacts", state.Safe(taskID))
	if _, err := git.CheckedTreePath(cwd, evidenceDir, "directory"); err != nil {
		return nil, err
	}
	for _, w := range without {
		if _, err := git.CheckedTreePath(cwd, filepath.Join(evidenceDir, strconv.Itoa(w.attempt), "review.findings.json"), "file"); err != nil {
			return nil, err
		}
	}
	if artifacts == nil {
		if artifacts, err = state.NewArtifactStore(cwd, runID, redactor, stateDir); err != nil {
			return nil, err
		}
	}
	for _, w := range without {
		text, err := indentJSON(struct {
			Findings []types.ReviewFinding `json:"findings"`
		}{w.findings})
		if err != nil {
			return nil, err
		}
		if _, err := artifacts.Write(taskID, w.attempt, "review.findings.json", text+"\n"); err != nil {
			return nil, err
		}
	}
	findings := []string{}
	for _, round := range rounds {
		for _, finding := range round {
			empty := ""
			finding.Suggestion = &empty
			findings = append(findings, collapseSpace(redactor.Redact(review.FormatFindings([]types.ReviewFinding{finding})).Text))
		}
	}
	return &state.LandedOverReview{
		Attempts:         churn.Attempts,
		BlockingSeverity: cfg.Policy.BlockingSeverity,
		Findings:         findings,
		EvidenceDir:      artifacts.Rel(evidenceDir),
	}, nil
}
