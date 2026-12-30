package review

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/prompts"
	"github.com/singoesdeep/kalfa/internal/types"
)

// The cross-model review gate (src/review/review.ts).
//
// This is where "quality" actually comes from. The builder cannot be trusted
// to grade its own homework — not because it lies, but because whatever
// misunderstanding produced the bug also produces the self-assessment. A
// different vendor's model reading only the diff shares the least of that
// misunderstanding; a different model from the same vendor shares more, and
// the same model reviewing itself shares the most.

// ReviewOptions ports ReviewOptions in src/review/review.ts. The
// TypeScript AbortSignal is the ctx argument of ReviewTask.
type ReviewOptions struct {
	// Reviewer is the agent asked for the review. Only Label and Invoke are
	// used.
	Reviewer     agents.Invoker
	Task         plan.Task
	Cwd          string
	GateCommands []string
	Policy       config.Policy
	// `agents.reviewer.system_prompt_append`: the project's own instructions
	// for its reviewer. Empty means absent.
	SystemPrompt string
	// Nil means absent.
	ProtectedCallout *string
	Upcoming         []prompts.TaskRef
	// The files this diff actually touches, for checking the findings
	// against. Nil means not supplied: no finding is checked. A non-nil
	// empty slice is supplied, and checks every claim against no files.
	ChangedFiles []string
	// The images the task's gates made, by absolute paths. Without any the
	// review is of the diff alone.
	Screenshots []prompts.Screenshot
	// Whether the reviewer can open an image. When it cannot, it is told so
	// and gets none.
	CanSee bool
	// See agents.InvokeOptions.ImageFlag.
	ImageFlag bool
	// Persist a piece of the review and return the path it landed at. kind
	// is "request", "raw" or "findings". An empty path means none.
	Capture func(kind, content string) string
	// Passed through to the invoker, so the reviewer is as visible as the
	// builder.
	OnSpawn  func(agents.SpawnInfo)
	OnOutput func(stream, chunk string)
	// The most this review may spend — see agents.InvokeOptions.MaxBudgetUsd.
	MaxBudgetUsd *float64
}

// InlineDiffMaxChars caps the diff carried in the prompt, in UTF-16 units;
// past it the reviewer is told to use git.
const InlineDiffMaxChars = 80000

// InlineDiff is the pending diff, for the review prompt. It never fails: a
// tree git cannot diff still gets a review, just without the inline copy, so
// any git error returns nil. A nil changedFiles is read from git.
func InlineDiff(cwd string, changedFiles []string) *prompts.Diff {
	full, err := git.PendingDiff(cwd, git.DefaultPendingDiffMaxChars)
	if err != nil {
		return nil
	}
	truncated := jsstr.Len(full) > InlineDiffMaxChars
	files := changedFiles
	if files == nil {
		files, err = git.PendingFiles(cwd)
		if err != nil {
			return nil
		}
	}
	patch := full
	if truncated {
		// TODO(port): ADR 0185. slice(0, INLINE_DIFF_MAX_CHARS) counts UTF-16
		// units and can split a surrogate pair; jsstr.Slice keeps that, as
		// U+FFFD.
		patch = jsstr.Slice(full, 0, InlineDiffMaxChars)
	}
	return &prompts.Diff{Files: files, Patch: patch, Truncated: truncated}
}

// stringifyIndented is JSON.stringify(v, null, 2) for a value whose JSON
// encoding is already in the key order JavaScript would write: no HTML
// escaping, U+2028 and U+2029 written raw, no trailing newline.
func stringifyIndented(v any) string {
	var raw bytes.Buffer
	enc := json.NewEncoder(&raw)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		panic("review: cannot encode capture: " + err.Error())
	}
	compact, err := jsstr.Stringify(raw.Bytes())
	if err != nil {
		panic("review: cannot encode capture: " + err.Error())
	}
	var out bytes.Buffer
	if err := json.Indent(&out, []byte(compact), "", "  "); err != nil {
		panic("review: cannot indent capture: " + err.Error())
	}
	return out.String()
}

// costFields carries a run's cost provenance onto the review result.
func costFields(run types.AgentRun, r *types.ReviewResult) {
	quality := run.Quality()
	known := quality != types.CostUnknown
	r.CostQuality = &quality
	r.CostKnown = &known
	if run.BudgetExceeded != nil && *run.BudgetExceeded {
		t := true
		r.BudgetExceeded = &t
	}
}

func nonNil(f []types.ReviewFinding) []types.ReviewFinding {
	if f == nil {
		return []types.ReviewFinding{}
	}
	return f
}

// ReviewTask runs one review: it asks opts.Reviewer to review the pending
// diff and returns its findings, split into blocking and discarded. A
// reviewer that fails or returns unparseable output comes back as a result
// with Error set, never as "no findings". An error from Invoke itself is
// returned as is.
func ReviewTask(ctx context.Context, opts ReviewOptions) (types.ReviewResult, error) {
	reviewer, task, cwd, gateCommands, policy := opts.Reviewer, opts.Task, opts.Cwd, opts.GateCommands, opts.Policy
	callout := ""
	if opts.ProtectedCallout != nil {
		callout = *opts.ProtectedCallout
	}
	upcoming := opts.Upcoming
	if upcoming == nil {
		upcoming = []prompts.TaskRef{}
	}
	diff := InlineDiff(cwd, opts.ChangedFiles)
	prompt := prompts.WithScreenshots(prompts.ReviewPrompt(task, gateCommands, callout, upcoming, diff),
		opts.Screenshots, opts.CanSee)
	// What the reviewer was given to look at.
	var shots []prompts.Screenshot
	var images []string
	if opts.CanSee {
		shots = opts.Screenshots
		for _, s := range shots {
			images = append(images, filepath.FromSlash(s.Path))
		}
	}

	capture := func(kind, content string) *string {
		if opts.Capture == nil {
			return nil
		}
		if p := opts.Capture(kind, content); p != "" {
			return &p
		}
		return nil
	}

	commands := gateCommands
	if commands == nil {
		commands = []string{}
	}
	capture("request", stringifyIndented(struct {
		Reviewer         string   `json:"reviewer"`
		Task             string   `json:"task"`
		BlockingSeverity string   `json:"blockingSeverity"`
		GateCommands     []string `json:"gateCommands"`
		ProtectedCallout *string  `json:"protectedCallout"`
		PromptChars      int      `json:"promptChars"`
	}{
		Reviewer:         reviewer.Label(),
		Task:             task.ID,
		BlockingSeverity: policy.BlockingSeverity,
		GateCommands:     commands,
		ProtectedCallout: opts.ProtectedCallout,
		PromptChars:      jsstr.Len(prompt),
	}))

	run, err := reviewer.Invoke(ctx, prompt, agents.InvokeOptions{
		Cwd:          cwd,
		OutputSchema: prompts.ReviewOutputSchema,
		SystemPrompt: opts.SystemPrompt,
		MaxBudgetUsd: opts.MaxBudgetUsd,
		OnSpawn:      opts.OnSpawn,
		OnOutput:     opts.OnOutput,
		Images:       images,
		ImageFlag:    opts.ImageFlag && len(images) > 0,
	})
	if err != nil {
		return types.ReviewResult{}, err
	}

	var rawPath *string
	if run.Text != "" {
		rawPath = capture("raw", run.Text)
	}
	var note *string
	if run.Note != nil && *run.Note != "" {
		note = run.Note
	}

	failed := func(message string) (types.ReviewResult, error) {
		r := types.ReviewResult{
			Findings:   []types.ReviewFinding{},
			Blocking:   []types.ReviewFinding{},
			Discarded:  []types.ReviewFinding{},
			CostUsd:    run.CostUsd,
			DurationMs: run.DurationMs,
			Error:      &message,
			Note:       note,
			RawPath:    rawPath,
		}
		costFields(run, &r)
		return r, nil
	}

	if !run.Ok {
		// run.error ?? 'reviewer failed': only an absent error is replaced.
		if run.Error != nil {
			return failed(*run.Error)
		}
		return failed("reviewer failed")
	}

	findings, ok := ParseReviewPayload(run.Text)
	if !ok {
		// An unreadable review must not silently pass the work. It is
		// reported as an error and the caller decides; it never counts as
		// "no findings".
		// TODO(port): ADR 0185. slice(0, 500) counts UTF-16 units and can
		// split a surrogate pair; jsstr.Slice keeps that, as U+FFFD.
		return failed("reviewer returned unparseable output: " + jsstr.Slice(run.Text, 0, 500))
	}
	findings = nonNil(findings)
	if len(shots) > 0 {
		changed := opts.ChangedFiles
		if changed == nil && diff != nil {
			changed = diff.Files
		}
		findings = citeScreenshots(findings, shots, changed)
	}

	// The one check on the reviewer. A finding that says the diff did
	// something the diff did not do is reported and then ignored — it never
	// blocks, and it never costs an attempt.
	var checked CheckedFindings
	if opts.ChangedFiles != nil {
		checked = checkFindings(findings, opts.ChangedFiles, shots)
	} else {
		checked = CheckedFindings{All: findings, Discarded: []types.ReviewFinding{}, Standing: findings}
	}
	checked.All = nonNil(checked.All)
	checked.Discarded = nonNil(checked.Discarded)

	findingsPath := capture("findings", stringifyIndented(struct {
		Findings  []types.ReviewFinding `json:"findings"`
		Discarded []types.ReviewFinding `json:"discarded"`
	}{checked.All, checked.Discarded})+"\n")

	r := types.ReviewResult{
		Findings:     checked.All,
		Blocking:     nonNil(BlockingFindings(checked.Standing, policy.BlockingSeverity)),
		Discarded:    checked.Discarded,
		CostUsd:      run.CostUsd,
		DurationMs:   run.DurationMs,
		Note:         note,
		RawPath:      rawPath,
		FindingsPath: findingsPath,
	}
	costFields(run, &r)
	return r, nil
}
