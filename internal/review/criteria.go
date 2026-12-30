package review

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/prompts"
	"github.com/singoesdeep/kalfa/internal/types"
)

// The review of a product against its criteria (docs/BEYOND-TESTS.md B3).
//
// There is no test behind this answer, so it fails closed: only a verdict the
// reviewer can be held to counts, and a criterion without one blocks the task.

// ReasonCannotSee is the reason a product with images is blocked when its
// reviewer cannot look at them.
const ReasonCannotSee = "reviewer cannot see images"

// Outcome is what a criteria review means for the attempt.
type Outcome string

// The outcomes.
const (
	OutcomePass  Outcome = "pass"
	OutcomeRetry Outcome = "retry"
	OutcomeBlock Outcome = "block"
)

// CriteriaOptions is what ReviewCriteria needs.
type CriteriaOptions struct {
	Reviewer agents.Invoker
	// Task has the criteria.
	Task plan.Task
	Cwd  string
	// Files are what the reviewer is given to judge: relative to Cwd, or
	// absolute for files outside it.
	Files []string
	// Screenshots says which of Files a gate made, by the same path.
	Screenshots []prompts.Screenshot
	// CanSee is whether the reviewer can open an image.
	CanSee bool
	// ImageFlag is agents.InvokeOptions.ImageFlag.
	ImageFlag bool
	Policy    config.Policy
	// The rest is as in ReviewOptions.
	SystemPrompt string
	Capture      func(kind, content string) string
	OnSpawn      func(agents.SpawnInfo)
	OnOutput     func(stream, chunk string)
	MaxBudgetUsd *float64
}

// DroppedVerdict is a verdict that does not count, and why.
type DroppedVerdict struct {
	// Number is the criterion's number as the reviewer wrote it.
	Number string `json:"number"`
	// Its Criterion is empty when no criterion has that number.
	types.CriterionVerdict
	Reason string `json:"reason"`
}

// CriteriaResult is the outcome of one criteria review.
type CriteriaResult struct {
	Outcome Outcome `json:"outcome"`
	// Reason says why the outcome is not a pass. Empty on a pass.
	Reason string `json:"reason,omitempty"`
	// Feedback is what a retry has to be told. Empty unless the outcome is a
	// retry.
	Feedback string `json:"feedback,omitempty"`
	// Verdicts has exactly one verdict per criterion, in order.
	Verdicts []types.CriterionVerdict `json:"verdicts"`
	// Dropped are the verdicts that did not count.
	Dropped []DroppedVerdict `json:"dropped"`
	// Review has the findings, the cost and the paths of the captures, as for
	// a diff review. Its Error is set when there was no usable answer; the
	// outcome is then a block.
	Review types.ReviewResult `json:"review"`
}

// ReviewCriteria asks opts.Reviewer to judge a product against its task's
// criteria. A reviewer that fails, stops at its budget or answers unreadably
// comes back as a result with Review.Error set. An error from Invoke itself,
// which is how a provider pause arrives, is returned as is.
func ReviewCriteria(ctx context.Context, opts CriteriaOptions) (CriteriaResult, error) {
	criteria := opts.Task.Criteria
	files := make([]string, len(opts.Files))
	var images, readDirs []string
	for i, file := range opts.Files {
		files[i] = filepath.ToSlash(filepath.Clean(file))
		absolute := file
		if !filepath.IsAbs(file) {
			absolute = filepath.Join(opts.Cwd, file)
		}
		if prompts.IsImagePath(files[i]) {
			images = append(images, absolute)
		} else if dir := filepath.Dir(absolute); filepath.IsAbs(file) && !slices.Contains(readDirs, dir) {
			readDirs = append(readDirs, dir)
		}
	}

	// Nothing to judge, or nobody to judge it: no money is spent to learn so.
	switch {
	case len(images) > 0 && !opts.CanSee:
		return blocked(criteria, ReasonCannotSee), nil
	case len(criteria) == 0:
		return blocked(criteria, "the task has no criteria to review against"), nil
	case len(files) == 0:
		return blocked(criteria, "there are no files to review"), nil
	}

	// The process may run elsewhere, so an image's path must not depend on it.
	for i, image := range images {
		if abs, err := filepath.Abs(image); err == nil {
			images[i] = abs
		}
	}

	prompt := prompts.CriteriaReviewPrompt(opts.Task, files, opts.Screenshots)
	capture := func(kind, content string) *string {
		if opts.Capture == nil {
			return nil
		}
		if p := opts.Capture(kind, content); p != "" {
			return &p
		}
		return nil
	}
	capture("request", stringifyIndented(struct {
		Reviewer         string   `json:"reviewer"`
		Task             string   `json:"task"`
		BlockingSeverity string   `json:"blockingSeverity"`
		Criteria         []string `json:"criteria"`
		Files            []string `json:"files"`
		PromptChars      int      `json:"promptChars"`
	}{opts.Reviewer.Label(), opts.Task.ID, opts.Policy.BlockingSeverity, criteria, files, jsstr.Len(prompt)}))

	run, err := opts.Reviewer.Invoke(ctx, prompt, agents.InvokeOptions{
		Cwd:          opts.Cwd,
		OutputSchema: prompts.CriteriaReviewOutputSchema,
		SystemPrompt: opts.SystemPrompt,
		MaxBudgetUsd: opts.MaxBudgetUsd,
		OnSpawn:      opts.OnSpawn,
		OnOutput:     opts.OnOutput,
		Images:       images,
		ImageFlag:    opts.ImageFlag,
		ReadDirs:     readDirs,
	})
	if err != nil {
		return CriteriaResult{}, err
	}

	review := types.ReviewResult{
		Findings:   []types.ReviewFinding{},
		Blocking:   []types.ReviewFinding{},
		Discarded:  []types.ReviewFinding{},
		CostUsd:    run.CostUsd,
		DurationMs: run.DurationMs,
	}
	costFields(run, &review)
	if run.Text != "" {
		review.RawPath = capture("raw", run.Text)
	}
	if run.Note != nil && *run.Note != "" {
		review.Note = run.Note
	}
	failed := func(message string) (CriteriaResult, error) {
		r := blocked(criteria, "the review failed: "+message)
		review.Error = &message
		r.Review = review
		return r, nil
	}

	if !run.Ok {
		if run.Error != nil && *run.Error != "" {
			return failed(*run.Error)
		}
		return failed("reviewer failed")
	}
	// Ok with a budget stop is an answer codex wrote before it was killed. A
	// diff review uses it; here it may be an answer to only part of the work.
	if review.BudgetExceeded != nil {
		message := "the reviewer was stopped at its budget"
		if review.Note != nil {
			message += ": " + *review.Note
		}
		return failed(message)
	}
	answers, findings, ok := parseCriteriaPayload(run.Text)
	if !ok {
		return failed("reviewer returned unparseable output: " + jsstr.Slice(run.Text, 0, 500))
	}

	verdicts, dropped := judge(answers, criteria, files)
	checked := checkProductFindings(findings, files)
	review.Findings = checked.All
	review.Discarded = checked.Discarded
	review.Blocking = BlockingFindings(checked.Standing, opts.Policy.BlockingSeverity)
	review.FindingsPath = capture("findings", stringifyIndented(struct {
		Criteria  []types.CriterionVerdict `json:"criteria"`
		Dropped   []DroppedVerdict         `json:"dropped"`
		Findings  []types.ReviewFinding    `json:"findings"`
		Discarded []types.ReviewFinding    `json:"discarded"`
	}{verdicts, dropped, checked.All, checked.Discarded})+"\n")

	r := CriteriaResult{Verdicts: verdicts, Dropped: dropped, Review: review}
	r.Outcome, r.Reason, r.Feedback = decide(verdicts, review.Blocking)
	return r, nil
}

// blocked is the result of a review that gave no verdicts.
func blocked(criteria []string, reason string) CriteriaResult {
	r := CriteriaResult{
		Outcome:  OutcomeBlock,
		Reason:   reason,
		Verdicts: make([]types.CriterionVerdict, len(criteria)),
		Dropped:  []DroppedVerdict{},
	}
	for i, criterion := range criteria {
		r.Verdicts[i] = cannotTell(criterion, reason)
	}
	return r
}

func cannotTell(criterion, why string) types.CriterionVerdict {
	return types.CriterionVerdict{Criterion: criterion, Verdict: types.VerdictCannotTell, Saw: why, Files: []string{}}
}

// criterionAnswer is one entry of the reviewer's `criteria`, unchecked.
type criterionAnswer struct {
	number  string
	verdict string
	saw     string
	files   []string
}

// parseCriteriaPayload reads a criteria review's answer the way
// ParseReviewPayload reads a diff review's. Both lists must be there. It
// checks types only: judge decides which verdicts count.
func parseCriteriaPayload(text string) ([]criterionAnswer, []types.ReviewFinding, bool) {
	for _, candidate := range payloadCandidates(text) {
		obj, ok := decodeObject(candidate)
		if !ok {
			continue
		}
		answers, ok := parseAnswers(obj)
		if !ok {
			continue
		}
		if findings, ok := parseFindings(obj); ok {
			return answers, findings, true
		}
	}
	return nil, nil, false
}

func parseAnswers(obj map[string]any) ([]criterionAnswer, bool) {
	items, ok := obj["criteria"].([]any)
	if !ok {
		return nil, false
	}
	answers := make([]criterionAnswer, len(items))
	for i, item := range items {
		entry, ok := item.(map[string]any)
		if !ok {
			return nil, false
		}
		number, ok := entry["criterion"].(json.Number)
		if !ok {
			return nil, false
		}
		a := criterionAnswer{number: number.String(), files: []string{}}
		if a.verdict, ok = entry["verdict"].(string); !ok {
			return nil, false
		}
		if a.saw, ok = entry["saw"].(string); !ok {
			return nil, false
		}
		if entry["files"] != nil {
			named, ok := entry["files"].([]any)
			if !ok {
				return nil, false
			}
			for _, v := range named {
				file, ok := v.(string)
				if !ok {
					return nil, false
				}
				if jsstr.Trim(file) != "" {
					a.files = append(a.files, file)
				}
			}
		}
		answers[i] = a
	}
	return answers, true
}

// judge gives every criterion exactly one verdict: the reviewer's, when there
// is one that counts, or `cannot tell`.
func judge(answers []criterionAnswer, criteria, files []string) ([]types.CriterionVerdict, []DroppedVerdict) {
	index := func(a criterionAnswer) int {
		n, err := strconv.ParseFloat(a.number, 64)
		for i := range criteria {
			if err == nil && n == float64(i+1) {
				return i
			}
		}
		return -1
	}
	// Contradictions are looked for before anything is dropped: otherwise a
	// `not met` dropped for its file would leave a `met` standing.
	words := make([]string, len(criteria))
	seen := make([]bool, len(criteria))
	contradicted := make([]bool, len(criteria))
	for _, a := range answers {
		if i := index(a); i >= 0 {
			contradicted[i] = contradicted[i] || seen[i] && words[i] != a.verdict
			words[i], seen[i] = a.verdict, true
		}
	}

	verdicts := make([]types.CriterionVerdict, len(criteria))
	kept := make([]bool, len(criteria))
	why := make([][]string, len(criteria))
	dropped := []DroppedVerdict{}
	for _, a := range answers {
		i := index(a)
		verdict := types.CriterionVerdict{Verdict: a.verdict, Saw: a.saw, Files: a.files}
		reason := ""
		if i < 0 {
			reason = "there is no criterion " + a.number
		} else {
			verdict.Criterion = criteria[i]
			switch {
			case contradicted[i]:
				reason = "the reviewer gave contradicting verdicts for this criterion"
			case a.verdict != types.VerdictMet && a.verdict != types.VerdictNotMet && a.verdict != types.VerdictCannotTell:
				reason = "`" + a.verdict + "` is not a verdict"
			case len(a.files) == 0:
				reason = "it names no file"
			default:
				reason = notGiven(a.files, files)
			}
			if reason == "" && kept[i] {
				reason = "it repeats a verdict already counted"
			}
		}
		if reason != "" {
			dropped = append(dropped, DroppedVerdict{Number: a.number, CriterionVerdict: verdict, Reason: reason})
			if a.verdict == types.VerdictCannotTell && jsstr.Trim(a.saw) != "" {
				// It blocks either way, and the reviewer said why.
				reason += " (it said: " + a.saw + ")"
			}
			if i >= 0 && !slices.Contains(why[i], reason) {
				why[i] = append(why[i], reason)
			}
			continue
		}
		verdicts[i], kept[i] = verdict, true
	}
	for i, criterion := range criteria {
		switch {
		case kept[i]:
		case len(why[i]) > 0:
			verdicts[i] = cannotTell(criterion, "the reviewer's verdict was dropped: "+strings.Join(why[i], "; "))
		default:
			verdicts[i] = cannotTell(criterion, "the reviewer gave no verdict for this criterion")
		}
	}
	return verdicts, dropped
}

// notGiven is why a verdict's files do not hold up, or "".
func notGiven(named, given []string) string {
	for _, name := range named {
		claim := NormalizeClaimPath(name)
		if !slices.ContainsFunc(given, func(file string) bool { return PathsMatch(claim, file) }) {
			return "it names `" + name + "`, which the reviewer was not given"
		}
	}
	return ""
}

// checkProductFindings is CheckFindings against the files the reviewer was
// given. Only the reasons differ: there is no diff here to speak of.
func checkProductFindings(findings []types.ReviewFinding, files []string) CheckedFindings {
	checked := CheckFindings(findings, files)
	// The copies in Discarded and Standing share these checks.
	for _, f := range checked.All {
		switch f.Check.Status {
		case "supported":
			f.Check.Reason = strPtr("`" + *f.File + "` was given to the reviewer")
		case "unsupported":
			f.Check.Reason = strPtr("is about `" + *f.File + "`, which the reviewer was not given " +
				"(" + strconv.Itoa(len(files)) + " file(s) given)")
		}
	}
	return checked
}

// decide is what the verdicts and the blocking findings mean for the attempt.
func decide(verdicts []types.CriterionVerdict, blocking []types.ReviewFinding) (outcome Outcome, reason, feedback string) {
	var unclear, unmet, sections []string
	for i, v := range verdicts {
		name := strconv.Itoa(i+1) + ". \"" + v.Criterion + "\""
		saw := v.Saw
		if jsstr.Trim(saw) == "" {
			saw = "(the reviewer did not say)"
		}
		switch v.Verdict {
		case types.VerdictMet:
		case types.VerdictNotMet:
			unmet = append(unmet, name)
			sections = append(sections, "Criterion "+name+" is not met.\n  the reviewer saw: "+saw)
		default:
			unclear = append(unclear, name+" ("+saw+")")
		}
	}
	if len(unclear) > 0 {
		return OutcomeBlock, "the reviewer cannot tell whether these criteria are met: " + strings.Join(unclear, "; "), ""
	}
	if len(unmet) == 0 && len(blocking) == 0 {
		return OutcomePass, "", ""
	}
	var reasons []string
	if len(unmet) > 0 {
		reasons = append(reasons, "criteria not met: "+strings.Join(unmet, "; "))
	}
	if len(blocking) > 0 {
		reasons = append(reasons, strconv.Itoa(len(blocking))+" blocking finding(s)")
		sections = append(sections, FormatFindings(blocking))
	}
	return OutcomeRetry, strings.Join(reasons, "; "), strings.Join(sections, "\n\n")
}
