package followup

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// RetryTask is a task a run left blocked or skipped, which its follow-up
// plan runs again under its own id (ADR 0322). Only autopilot sets these:
// `kalfa followup` on its own plans findings alone.
type RetryTask struct {
	// The task as the run last had it: its active plan revision's copy.
	Task plan.Task
	// Skipped is true for a task skipped behind a blocked one, false for a
	// blocked task.
	Skipped bool
	// Why the task was blocked or skipped; "" when the run recorded none.
	Reason string
	// Where a blocked task's abandoned work is parked (a branch or a stash
	// ref); "" when none was kept.
	Parked string
}

// retryDetails is a retried task's details: its own, then why the run did
// not finish it. The block reason reaches the builder through the details,
// which the task prompt carries verbatim.
func retryDetails(runID string, r RetryTask) string {
	lines := []string{}
	if strings.TrimSpace(r.Task.Details) != "" {
		lines = append(lines, r.Task.Details, "")
	}
	lines = append(lines, "## Retry")
	if r.Skipped {
		lines = append(lines, "Run "+runID+" skipped this task because a task it depends on was blocked. "+
			"That task is retried in this plan too.")
		if r.Reason != "" {
			lines = append(lines, "", "Skip reason: "+r.Reason)
		}
	} else {
		lines = append(lines, "Run "+runID+" blocked this task. Find out why before changing anything, "+
			"and do not repeat what failed.")
		reason := r.Reason
		if reason == "" {
			reason = "(the run recorded no reason)"
		}
		lines = append(lines, "", "Block reason:", reason)
		if r.Parked != "" {
			lines = append(lines, "", "The blocked attempt's work is parked at "+r.Parked+
				"; reuse what is sound in it, but it did not pass.")
		}
	}
	return strings.Join(lines, "\n")
}

// WithRetries is the follow-up plan of run runID with the retried tasks
// ahead of the findings tasks. findings and hasFindings are what
// BuildFollowupPlan returned. A retried task keeps its id, title, files,
// acceptance, gates, review setting and every product field (kind, output,
// criteria, size, headings); its deps keep only the retried
// tasks, since the others are done on the branch the plan runs on. ok is
// false when there is nothing to retry and no findings plan.
func WithRetries(runID string, round int, findings plan.Plan, hasFindings bool, retry []RetryTask) (plan.Plan, bool, error) {
	if len(retry) == 0 {
		return findings, hasFindings, nil
	}
	retried := map[string]bool{}
	for _, r := range retry {
		retried[r.Task.ID] = true
	}
	tasks := []plan.Task{}
	for _, r := range retry {
		t := r.Task
		t.Details = retryDetails(runID, r)
		deps := []string{}
		for _, dep := range t.Deps {
			if retried[dep] {
				deps = append(deps, dep)
			}
		}
		t.Deps = deps
		if t.Files == nil {
			t.Files = []string{}
		}
		if t.Acceptance == nil {
			t.Acceptance = []string{}
		}
		tasks = append(tasks, t)
	}
	roundText := strconv.Itoa(round)
	goal := "Retry the " + strconv.Itoa(len(retry)) + " task(s) run " + runID + " left blocked or skipped (round " + roundText + ")."
	if hasFindings {
		for _, t := range findings.Tasks {
			if retried[t.ID] {
				return plan.Plan{}, false, errors.New("follow-up task " + t.ID + " has the id of a task it retries")
			}
		}
		tasks = append(tasks, findings.Tasks...)
		goal = strings.TrimSuffix(findings.Goal, ".") + "; and retry the " + strconv.Itoa(len(retry)) +
			" task(s) it left blocked or skipped."
	}
	// Through the schema, as BuildFollowupPlan's plan goes, so a retried
	// task that no longer validates fails here and not in the next run.
	raw, err := json.Marshal(plan.Plan{Version: 1, Goal: goal, ParentRunID: runID, Tasks: tasks})
	if err != nil {
		return plan.Plan{}, false, err
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return plan.Plan{}, false, err
	}
	parsed, issues := plan.ParsePlan(value)
	if len(issues) > 0 {
		return plan.Plan{}, false, errors.New(validation.FormatValidationErrors(issues))
	}
	return parsed, true, nil
}
