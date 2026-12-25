package auto

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/state"
)

var reasons = map[state.EndReason]string{
	state.EndInterrupted:         "interrupted and ready to resume",
	state.EndProviderUnavailable: "provider unavailable",
	state.EndRunStopped:          "run stopped early",
	state.EndConverged:           "converged",
	state.EndMaxRounds:           "follow-up round limit reached",
	state.EndStalled:             "open findings stopped decreasing",
	state.EndCost:                "chain cost limit reached",
	state.EndFollowupFailed:      "follow-up failed",
}

// inline is text.replace(/\s+/g, ' ').trim(), with JavaScript's \s.
func inline(text string) string {
	var b strings.Builder
	space := false
	for _, r := range text {
		if jsstr.IsSpace(r) {
			space = true
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(r)
	}
	return b.String()
}

// AutoSummary is the result of an autopilot chain. A nil pointer is the
// TypeScript's undefined.
type AutoSummary struct {
	ChainID     string
	Reason      state.EndReason
	Rounds      int
	CostUsd     float64
	FinalBranch *string
	ReportPath  string
	Detail      *string
	// The tasks the chain's last round that ran left blocked or skipped:
	// work its final branch is missing (ADR 0322). Empty when there are none.
	Unfinished []string
}

// WriteReport writes the chain's REPORT.md, .kalfa/auto/<chainId>/REPORT.md,
// through state.WriteAtomic.
func WriteReport(cwd string, chain state.ChainState, result AutoSummary) error {
	reasonText, ok := reasons[result.Reason]
	if !ok {
		reasonText = "undefined"
	}
	branchText := "no run branch"
	if result.FinalBranch != nil {
		branchText = *result.FinalBranch
	}
	lines := []string{
		"# " + reasonText + " · " + strconv.Itoa(result.Rounds) + " follow-up round(s) · $" +
			jsstr.ToFixed(result.CostUsd, 4) + " · " + branchText,
		"",
	}
	if result.Detail != nil && *result.Detail != "" {
		lines = append(lines, inline(*result.Detail), "")
	}
	if result.FinalBranch != nil && *result.FinalBranch != "" {
		finalBranch := *result.FinalBranch
		lines = append(lines, "## Take the result", "", "```sh",
			"git log --oneline "+chain.BaseCommit+".."+finalBranch,
			"git diff "+chain.BaseCommit+"..."+finalBranch,
			"git merge "+finalBranch, "```", "")
	}
	lines = append(lines, "## Rounds", "",
		"| Round | Run | Branch | Done | Blocked | Raised | Fixed | Rejected | Cost |",
		"| --- | --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |",
	)
	for index, run := range chain.Runs {
		lines = append(lines, "| "+strconv.Itoa(index)+" | "+run.RunID+" | "+
			strings.ReplaceAll(run.Branch, "|", `\|`)+" | "+strconv.Itoa(run.Done)+" | "+
			strconv.Itoa(len(run.Blocked))+" | "+strconv.Itoa(run.Raised)+" | "+
			strconv.Itoa(run.Fixed)+" | "+strconv.Itoa(run.Rejected)+" | $"+
			jsstr.ToFixed(run.CostUsd, 4)+" |")
	}
	if n := chain.ReviewedCount(); n > 0 {
		lines = append(lines, "", "## Reviewed, not tested", "")
		for index, run := range chain.Runs {
			for _, task := range run.Reviewed {
				heading := "### Round " + strconv.Itoa(index) + " / " + task.TaskID
				if task.Title != "" {
					heading += ": " + inline(task.Title)
				}
				// Not links: the products are on the round's branch, and this
				// file is in the checkout.
				lines = append(lines, heading, "", inline(task.Kind)+" · "+state.CheckedByReview+" · on branch "+run.Branch, "")
				for _, line := range state.CriterionLines(task.Criteria, "**") {
					lines = append(lines, "- "+line)
				}
				for _, path := range task.Products {
					lines = append(lines, "- Product: "+state.CodeSpan(path))
				}
				lines = append(lines, "")
			}
		}
		lines = append(lines, state.ReviewedSummary(n))
	}
	lines = append(lines, "", "## Blocked tasks", "")
	var blocked []string
	for _, run := range chain.Runs {
		for _, task := range run.Blocked {
			reason := "see BLOCKED.md"
			if task.Reason != nil {
				reason = *task.Reason
			}
			parked := run.Branch + ":BLOCKED.md"
			if task.Parked != nil {
				parked = *task.Parked
			}
			blocked = append(blocked, "- "+run.RunID+" / "+task.TaskID+" — "+inline(reason)+" ("+parked+")")
		}
	}
	if len(blocked) == 0 {
		blocked = []string{"None."}
	}
	lines = append(lines, blocked...)
	lines = append(lines, "", "## Residual findings", "")
	if len(chain.Residual) == 0 {
		lines = append(lines, "None recorded.", "")
	}
	for _, severity := range []string{"blocker", "major", "minor"} {
		var findings []string
		for _, finding := range chain.Residual {
			if finding.Severity != severity {
				continue
			}
			location := "no file"
			if finding.File != nil && *finding.File != "" {
				location = *finding.File
				if finding.Line != nil {
					location += ":" + strconv.Itoa(*finding.Line)
				}
			}
			findings = append(findings, "- "+finding.ID+" · "+location+" · "+inline(finding.Message))
		}
		if len(findings) == 0 {
			continue
		}
		lines = append(lines, "### "+severity, "")
		lines = append(lines, findings...)
		lines = append(lines, "")
	}
	lines = append(lines, "## Tasks that changed protected paths", "")
	var protectedTasks []string
	for round, run := range chain.Runs {
		for _, task := range run.Protected {
			protectedTasks = append(protectedTasks, "- Round "+strconv.Itoa(round)+" / "+task.TaskID+" — "+strings.Join(task.Paths, ", "))
		}
	}
	if len(protectedTasks) == 0 {
		protectedTasks = []string{"None."}
	}
	lines = append(lines, protectedTasks...)
	lines = append(lines, "")
	return state.WriteAtomic(cwd, filepath.Join(state.AutoDir(cwd), chain.ChainID, "REPORT.md"), strings.Join(lines, "\n"))
}
