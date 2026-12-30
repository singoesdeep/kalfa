package queue

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
)

// report.go is src/queue/report.ts: `.kalfa/queue/<queueId>/REPORT.md`
// (docs/QUEUE.md Q2, "Report and status"), written whenever a queue ends or
// stops resumably.

var reportReasons = map[string]string{
	"no_pending":           "no pending goals left",
	"max_goals":            "goal limit reached",
	"cost":                 "queue cost limit reached",
	"blocked":              "a chain left tasks blocked or skipped",
	"abandoned":            "abandoned for a new queue (kalfa auto --queue --new)",
	"interrupted":          "interrupted and ready to resume",
	"provider_unavailable": "provider unavailable, ready to resume",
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

// cell is inline(text).replaceAll('|', '\\|').
func cell(text string) string {
	return strings.ReplaceAll(inline(text), "|", `\|`)
}

// StartedGoals is startedGoals: pointers to the goals this queue moved out of
// pending, in the order it started them. A goal started at or after the
// queue's own start counts.
//
// The TypeScript compares and sorts startedAt with >= and localeCompare.
// Byte order gives the same result: both are toISOString's fixed-width text,
// whose first difference is a digit, and ICU orders the digits as their
// bytes do. The sort is stable, as Array.prototype.sort is.
func StartedGoals(st *state.QueueState) []*plan.Goal {
	started := []*plan.Goal{}
	for i := range st.Goals {
		g := &st.Goals[i]
		if g.StartedAt != nil && *g.StartedAt >= st.StartedAt {
			started = append(started, g)
		}
	}
	slices.SortStableFunc(started, func(a, b *plan.Goal) int { return strings.Compare(*a.StartedAt, *b.StartedAt) })
	return started
}

// QueueGoalCounts is what goalCounts returns: done and failed goals among the
// goals a queue started.
type QueueGoalCounts struct {
	Done   int
	Failed int
}

// GoalCounts is goalCounts: done and failed goals among the ones this queue
// started.
func GoalCounts(st *state.QueueState) QueueGoalCounts {
	var counts QueueGoalCounts
	for _, g := range StartedGoals(st) {
		switch g.Status {
		case plan.GoalStatus("done"):
			counts.Done++
		case plan.GoalStatus("failed"):
			counts.Failed++
		}
	}
	return counts
}

// QueueFinalBranch is queueFinalBranch: the branch holding every done goal's
// work, the latest started goal's branch that still exists, else the initial
// plan's. Goals stack, so it is the tip. "" means none.
func QueueFinalBranch(cwd string, st *state.QueueState) string {
	exists := func(branch *string) string {
		if branch != nil && *branch != "" && git.BranchExists(cwd, *branch) {
			return *branch
		}
		return ""
	}
	started := StartedGoals(st)
	for i := len(started) - 1; i >= 0; i-- {
		if branch := exists(started[i].FinalBranch); branch != "" {
			return branch
		}
	}
	if st.InitialPlan != nil {
		return exists(st.InitialPlan.FinalBranch)
	}
	return ""
}

// QueueReportPath is queueReportPath: <cwd>/.kalfa/queue/<queueId>/REPORT.md.
func QueueReportPath(cwd, queueID string) string {
	return filepath.Join(state.QueueDir(cwd), queueID, "REPORT.md")
}

// roundsOf is the follow-up rounds a chain ran, counted as autopilot counts
// them for its own summary.
func roundsOf(chain state.ChainState) int {
	rounds := 0
	for i, run := range chain.Runs {
		if i > 0 && run.Status != "pending" {
			rounds++
		}
	}
	return rounds
}

// WriteQueueReport is writeQueueReport: it writes the report through
// state.WriteAtomic and returns its path. err is what the TypeScript throws:
// reading the chains or writing the file failing.
func WriteQueueReport(cwd string, st state.QueueState) (string, error) {
	reason := "interrupted"
	if st.EndReason != nil {
		reason = string(*st.EndReason)
	} else if st.LastStop != nil {
		reason = string(st.LastStop.Reason)
	}
	finalBranch := ""
	if st.FinalBranch != nil {
		finalBranch = *st.FinalBranch
	} else {
		finalBranch = QueueFinalBranch(cwd, &st)
	}
	counts := GoalCounts(&st)
	chainList, err := state.ReadChains(cwd, state.StateDir)
	if err != nil {
		return "", err
	}
	chains := map[string]state.ChainState{}
	// new Map(entries): a later entry with the same key wins.
	for _, chain := range chainList {
		chains[chain.ChainID] = chain
	}
	// Under the goal counts, so "done" is not read as "tested".
	reviewed := 0
	if st.InitialPlan != nil {
		reviewed += chains[st.InitialPlan.ChainID].ReviewedCount()
	}
	for _, g := range st.Goals {
		if g.ChainID != nil {
			reviewed += chains[*g.ChainID].ReviewedCount()
		}
	}
	link := func(chainID string) string { return "../../auto/" + chainID + "/REPORT.md" }

	reasonText, ok := reportReasons[reason]
	if !ok {
		reasonText = reason
	}
	lines := []string{
		"# Queue " + st.QueueID + " · " + reasonText + " (" + reason + ")",
		"",
		strconv.Itoa(counts.Done) + " done, " + strconv.Itoa(counts.Failed) + " failed · $" + jsstr.ToFixed(st.CostUsd, 4),
		"",
	}
	if summary := state.ReviewedSummary(reviewed); summary != "" {
		lines = append(lines, summary, "")
	}
	if st.LastStop != nil && st.EndReason == nil {
		lines = append(lines, "Stopped: "+inline(st.LastStop.Detail), "", "Continue it with `kalfa auto --queue --resume`.", "")
	}

	lines = append(lines, "## Goals", "",
		"| Goal | Status | Rounds | Cost | End reason | Goal text |",
		"| --- | --- | ---: | ---: | --- | --- |")
	for _, g := range st.Goals {
		rounds := "-"
		if g.ChainID != nil && *g.ChainID != "" {
			if chain, ok := chains[*g.ChainID]; ok {
				rounds = strconv.Itoa(roundsOf(chain))
			}
		}
		cost := "-"
		if g.CostUSD != nil {
			cost = "$" + jsstr.ToFixed(*g.CostUSD, 4)
		}
		var parts []string
		if g.EndReason != nil && *g.EndReason != "" {
			parts = append(parts, *g.EndReason)
		}
		if g.Status == plan.GoalStatus("failed") && g.Reason != nil && *g.Reason != "" {
			parts = append(parts, "failed: "+*g.Reason)
		}
		end := strings.Join(parts, " · ")
		if end == "" {
			end = "-"
		}
		lines = append(lines, "| "+g.ID+" | "+string(g.Status)+" | "+rounds+" | "+cost+" | "+cell(end)+" | "+cell(g.Goal)+" |")
	}
	lines = append(lines, "")

	lines = append(lines, "## Take the result", "")
	if finalBranch != "" {
		lines = append(lines, "Final branch: "+finalBranch, "",
			"Goals stack: each goal is planned and run on the branch of the goal before it, so this branch "+
				"holds every done goal's work.", "",
			"```sh", "git switch "+finalBranch, "# or, from your own branch:", "git merge "+finalBranch, "```", "")
	} else {
		lines = append(lines, "Final branch: none (no goal left a branch)", "")
	}

	lines = append(lines, "## Chain reports", "")
	var reports []string
	if st.InitialPlan != nil {
		reports = append(reports, "- initial plan · chain "+st.InitialPlan.ChainID+": [REPORT.md]("+link(st.InitialPlan.ChainID)+")")
	}
	for _, g := range st.Goals {
		if g.ChainID != nil && *g.ChainID != "" {
			reports = append(reports, "- "+g.ID+" · chain "+*g.ChainID+": [REPORT.md]("+link(*g.ChainID)+")")
		}
	}
	if len(reports) == 0 {
		reports = []string{"No goal ran a chain."}
	}
	lines = append(lines, reports...)
	lines = append(lines, "")

	path := QueueReportPath(cwd, st.QueueID)
	if err := state.WriteAtomic(cwd, path, strings.Join(lines, "\n")); err != nil {
		return "", err
	}
	return path, nil
}
