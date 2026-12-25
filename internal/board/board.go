// Package board ports src/board/board.ts: TASKS.md, the board.
//
// .kalfa/state.json already records everything, but it is JSON in a hidden
// directory: you cannot glance at it, it does not diff usefully, and no agent
// is going to read it. The board is the same information rendered for the two
// readers who actually need it mid-run — you, from another terminal, and the
// next task, which starts with no memory of the previous ones.
//
// It is bounded by design. The decision records grow without limit as a run
// proceeds; the board is always exactly one row per task, so handing it to a
// task costs the same on task 30 as on task 1.
//
// Written after every status change, so a run killed mid-task still leaves an
// accurate board behind.
//
// The Go API shape (CostLabel's format, CostCaveat's boolean, PlainOptions,
// WriteBoard's error) is ADR 0210.
package board

import (
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/planning"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/validation"
)

var marker = map[state.TaskStatus]string{
	state.TaskDone:    "x",
	state.TaskBlocked: "!",
	state.TaskSkipped: "-",
	state.TaskRunning: "~",
	state.TaskPending: " ",
}

var label = map[state.TaskStatus]string{
	state.TaskDone:    "done",
	state.TaskBlocked: "blocked",
	state.TaskSkipped: "skipped",
	state.TaskRunning: "running",
	state.TaskPending: "pending",
}

func usd(n float64) string {
	return "$" + jsstr.ToFixed(n, 4)
}

// truthy is a JavaScript truthiness test of an optional string: false for
// absent and for "".
func truthy(s *string) bool { return s != nil && *s != "" }

func isTrue(b *bool) bool { return b != nil && *b }

// task looks up run.tasks[id]. Own keys only, as ADR 0175 reads lookups that
// JavaScript would also resolve on Object.prototype.
func task(run *state.RunRecord, id string) *state.TaskRecord {
	rec, ok := run.Tasks.Get(id)
	if !ok {
		return nil
	}
	return rec
}

func statusOf(rec *state.TaskRecord) state.TaskStatus {
	if rec == nil {
		return state.TaskPending
	}
	return rec.Status
}

// CostLabel is costLabel: a run total, marked by how far it can be trusted.
//
// `~$x` when some of it is an estimate from token counts, `$x+` when some
// agent reported nothing usable and the figure is a floor, `~$x+` when both.
// Shared by the board, `kalfa status` and the end-of-run line, so the three
// cannot disagree about what a number means. A nil format is the default,
// `$` and four decimals. Only run's CostIncomplete and CostEstimated are read.
func CostLabel(totalUsd float64, run *state.RunRecord, format func(float64) string) string {
	if format == nil {
		format = usd
	}
	out := ""
	if isTrue(run.CostEstimated) {
		out += "~"
	}
	out += format(totalUsd)
	if isTrue(run.CostIncomplete) {
		out += "+"
	}
	return out
}

// CostCaveat is costCaveat: a one-line explanation of a CostLabel's marks.
// The boolean is false where the TypeScript returns undefined: the label has
// no marks.
func CostCaveat(run *state.RunRecord) (string, bool) {
	var parts []string
	if isTrue(run.CostEstimated) {
		parts = append(parts,
			"part of this cost is ESTIMATED (~) from token counts and a price table — "+
				"override `pricing` in kalfa.yaml if your rates differ")
	}
	if isTrue(run.CostIncomplete) {
		parts = append(parts,
			"part of this cost is UNKNOWN (+): an agent reported neither cost nor usable token counts, "+
				"so the total is a floor and max_run_cost_usd was enforced against that floor")
	}
	if len(parts) == 0 {
		return "", false
	}
	return strings.Join(parts, "; "), true
}

// lastFailure is the last attempt's outcome, which is what you want to know
// about a failure. "" where the TypeScript returns "" or undefined.
func lastFailure(rec *state.TaskRecord) string {
	if rec == nil || len(rec.Attempts) == 0 {
		return ""
	}
	last := rec.Attempts[len(rec.Attempts)-1]
	if last.StoppedBy != nil && *last.StoppedBy == "cost_ceiling" {
		return "stopped by the cost ceiling before review"
	}
	if last.Landing != nil && *last.Landing == "conflict" {
		return "passed, then conflicted with work that landed while it ran"
	}
	if last.Landing != nil && *last.Landing == "reverted" {
		return "passed, landed, failed the gates on the combined tree, and was reverted"
	}
	switch last.Outcome {
	case state.OutcomeGateFailed:
		var failed []string
		for _, g := range last.Gates {
			if !g.Ok && !isTrue(g.Skipped) {
				failed = append(failed, g.Name)
			}
		}
		if len(failed) > 0 {
			return "gate `" + strings.Join(failed, "`, `") + "` failed"
		}
		return "a gate failed"
	case state.OutcomeReviewFailed:
		if last.BlockingFindings > 0 {
			s := "s"
			if last.BlockingFindings == 1 {
				s = ""
			}
			return validation.FormatNumber(last.BlockingFindings) + " blocking review finding" + s
		}
		return "the reviewer could not be read"
	case state.OutcomeAgentFailed:
		return "the worker did not complete"
	}
	return ""
}

// productLink links a product from TASKS.md, which is at the root its path is
// relative to.
func productLink(path string) string {
	return "[" + state.CodeSpan(path) + "](" + (&url.URL{Path: path}).String() + ")"
}

// RetiredWithHistory is retiredWithHistory: tasks a replan took out of the
// plan that still have history in this run — the task that blocked and
// caused it, above all.
//
// The revised plan no longer names them, so a board drawn from the plan alone
// would quietly lose the one row that explains why the plan changed. They are
// listed after the plan's own tasks, with the status they ended in.
func RetiredWithHistory(p plan.Plan, run *state.RunRecord) []plan.Task {
	inPlan := map[string]bool{}
	for _, t := range p.Tasks {
		inPlan[t.ID] = true
	}
	seen := map[string]bool{}
	var out []plan.Task
	for _, replan := range run.Replans {
		for _, t := range replan.Retired {
			if inPlan[t.ID] || seen[t.ID] || task(run, t.ID) == nil {
				continue
			}
			seen[t.ID] = true
			out = append(out, plan.Task{
				ID:         t.ID,
				Title:      t.Title,
				Details:    "",
				Deps:       []string{},
				Files:      []string{},
				Acceptance: []string{},
			})
		}
	}
	return out
}

// retiredBy is which revision retired a task, for its row on the board.
func retiredBy(run *state.RunRecord, id string) (int, bool) {
	for _, r := range run.Replans {
		for _, t := range r.Retired {
			if t.ID == id {
				return r.Revision, true
			}
		}
	}
	return 0, false
}

func inPlan(p plan.Plan, id string) bool {
	for _, t := range p.Tasks {
		if t.ID == id {
			return true
		}
	}
	return false
}

// RenderBoard is renderBoard: TASKS.md's content.
func RenderBoard(p plan.Plan, run *state.RunRecord) string {
	ordered := append(plan.TopoOrder(p), RetiredWithHistory(p, run)...)
	counts := map[state.TaskStatus]int{}
	for _, t := range ordered {
		counts[statusOf(task(run, t.ID))]++
	}
	// Two sums, each from 0, in Object.values order, then added: a
	// floating-point sum depends on its association.
	taskCost := 0.0
	for _, t := range run.Tasks.Values() {
		taskCost += t.CostUsd
	}
	replanCost := 0.0
	for _, r := range run.Replans {
		replanCost += r.CostUsd
	}
	// Never present a floor, or an estimate, as if it were the bill.
	totalLabel := CostLabel(taskCost+replanCost, run, nil)

	var summaryParts []string
	summaryParts = append(summaryParts, strconv.Itoa(counts[state.TaskDone])+"/"+strconv.Itoa(len(ordered))+" done")
	if counts[state.TaskBlocked] > 0 {
		summaryParts = append(summaryParts, strconv.Itoa(counts[state.TaskBlocked])+" blocked")
	}
	if counts[state.TaskSkipped] > 0 {
		summaryParts = append(summaryParts, strconv.Itoa(counts[state.TaskSkipped])+" skipped")
	}
	if counts[state.TaskRunning] > 0 {
		summaryParts = append(summaryParts, strconv.Itoa(counts[state.TaskRunning])+" running")
	}
	if counts[state.TaskPending] > 0 {
		summaryParts = append(summaryParts, strconv.Itoa(counts[state.TaskPending])+" pending")
	}
	if totalLabel != "" {
		summaryParts = append(summaryParts, totalLabel)
	}
	summary := strings.Join(summaryParts, " · ")

	runLine := "**Run:** `" + run.RunID + "`"
	if truthy(run.Branch) {
		runLine += " · branch `" + *run.Branch + "`"
	}
	runLine += " · started " + run.StartedAt
	statusLine := "**Status:** in progress"
	if truthy(run.FinishedAt) {
		statusLine = "**Finished:** " + *run.FinishedAt
	}

	lines := []string{
		"# Tasks",
		"",
		"Written by Kalfa. Regenerated on every status change — edits here are lost.",
		"",
		"**Goal:** " + p.Goal,
		"",
		runLine,
		statusLine,
		"",
		summary,
		"",
	}
	if isTrue(run.CostIncomplete) {
		lines = append(lines,
			"> Costs are a FLOOR, not a total (`+`): an agent reported neither its",
			"> cost nor token counts Kalfa could price, so its spend is missing here.",
			"",
		)
	}
	if isTrue(run.CostEstimated) {
		lines = append(lines,
			"> Costs marked `~` include ESTIMATES: codex reports tokens, not dollars,",
			"> and Kalfa priced them from a table (`pricing` in kalfa.yaml). Not a bill.",
			"",
		)
	}
	if run.Parallel != nil && *run.Parallel > 1 {
		lines = append(lines,
			"Up to "+strconv.Itoa(*run.Parallel)+" tasks run at once, each in its own worktree, and land on the",
			"run branch one at a time. This board is rewritten at every landing, block and skip;",
			"`kalfa status` is live.",
			"",
		)
	}
	lines = append(lines,
		"| # | Task | Status | Attempts | Commit | Cost |",
		"|---|---|---|---|---|---|",
	)

	for i, t := range ordered {
		rec := task(run, t.ID)
		status := statusOf(rec)
		statusCell := label[status]
		if rec.ReviewedOnly() {
			statusCell += ", " + state.CheckedByReview
		}
		if rec != nil && rec.LandedOverReview != nil {
			statusCell += ", landed over review (" + strconv.Itoa(len(rec.LandedOverReview.Findings)) + " blocking)"
		}
		// A task whose review could not run for budget landed on its gates (ADR 0323).
		if status == state.TaskDone && len(rec.Attempts) > 0 {
			if by := rec.Attempts[len(rec.Attempts)-1].StoppedBy; by != nil && *by == "review_budget" {
				statusCell += ", landed unreviewed (review budget)"
			}
		}
		if revision, ok := retiredBy(run, t.ID); ok && !inPlan(p, t.ID) {
			statusCell += ", replanned (rev " + strconv.Itoa(revision) + ")"
		}
		attempts := 0
		if rec != nil {
			attempts = len(rec.Attempts)
		}
		commit := "—"
		if rec != nil && truthy(rec.Commit) {
			commit = "`" + jsstr.Slice(*rec.Commit, 0, 8) + "`"
		}
		cost := "—"
		if rec != nil {
			cost = usd(rec.CostUsd)
		}
		lines = append(lines,
			"| "+strconv.Itoa(i+1)+" | `["+marker[status]+"]` "+t.ID+": "+t.Title+" "+
				"| "+statusCell+" "+
				"| "+strconv.Itoa(attempts)+" "+
				"| "+commit+" "+
				"| "+cost+" |",
		)
	}

	var landedTasks []plan.Task
	for _, t := range ordered {
		if rec := task(run, t.ID); rec != nil && rec.LandedOverReview != nil {
			landedTasks = append(landedTasks, t)
		}
	}
	if len(landedTasks) > 0 {
		lines = append(lines, "", "## Landed over review", "")
		for _, t := range landedTasks {
			landed := task(run, t.ID).LandedOverReview
			lines = append(lines,
				"### "+t.ID+": "+t.Title,
				"",
				strconv.Itoa(len(landed.Findings))+" unresolved blocking finding(s). Evidence in `"+landed.EvidenceDir+"/` under the original checkout.",
				"",
			)
			for _, finding := range landed.Findings {
				lines = append(lines, "- "+finding)
			}
			lines = append(lines, "")
		}
	}

	if n := run.ReviewedCount(); n > 0 {
		lines = append(lines,
			"",
			"## Reviewed, not tested",
			"",
			"A reviewer judged these tasks against their criteria. No test stands behind them.",
			"",
		)
		for _, t := range ordered {
			rec := task(run, t.ID)
			if !rec.ReviewedOnly() {
				continue
			}
			lines = append(lines, "### "+t.ID+": "+t.Title, "")
			for _, line := range state.CriterionLines(rec.Criteria, "**") {
				lines = append(lines, "- "+line)
			}
			for _, path := range rec.Products {
				lines = append(lines, "- Product: "+productLink(path))
			}
			lines = append(lines, "")
		}
		lines = append(lines, state.ReviewedSummary(n), "")
	}

	// The plan the run finished on is not the plan it started with. Said up
	// front, change by change, because a plan that changed silently overnight
	// is worse than one that failed loudly.
	if len(run.Replans) > 0 {
		lines = append(lines,
			"",
			"## Plan revised",
			"",
			"A task blocked and the planner was consulted to revise what had not run yet.",
			"Done tasks were never touched. Each change and its stated reason:",
			"",
		)
		for _, replan := range run.Replans {
			if replan.Outcome == "revised" {
				lines = append(lines, "### Revision "+strconv.Itoa(replan.Revision)+" — after "+replan.Trigger.ID+" blocked", "")
				if truthy(replan.Summary) {
					lines = append(lines, *replan.Summary, "")
				}
				for _, change := range replan.Changes {
					lines = append(lines, "- "+planning.DescribeChange(change))
				}
				lines = append(lines, "")
				if truthy(replan.PlanFile) {
					line := "Plan: `" + *replan.PlanFile + "`"
					if truthy(replan.RationaleFile) {
						line += " · rationale: `" + *replan.RationaleFile + "`"
					}
					lines = append(lines, line+" · "+usd(replan.CostUsd), "")
				}
				if len(replan.Warnings) > 0 {
					lines = append(lines, "```")
					lines = append(lines, replan.Warnings...)
					lines = append(lines, "```", "")
				}
			} else {
				reason := "no usable revision"
				if replan.Error != nil {
					reason = *replan.Error
				}
				lines = append(lines,
					"### Replanning after "+replan.Trigger.ID+" failed",
					"",
					strings.SplitN(reason, "\n", 2)[0],
					"",
					"Its dependents were skipped, as they would have been without replanning. "+usd(replan.CostUsd),
					"",
				)
			}
		}
	}

	// Above "Needs you", because a test that moved with the implementation is
	// the thing most worth a human's eyes and the thing least likely to have
	// announced itself as a problem.
	type touched struct {
		task  plan.Task
		files []string
	}
	var touchedTests []touched
	for _, t := range ordered {
		if rec := task(run, t.ID); rec != nil && len(rec.ProtectedPaths) > 0 {
			touchedTests = append(touchedTests, touched{t, rec.ProtectedPaths})
		}
	}
	if len(touchedTests) > 0 {
		lines = append(lines,
			"",
			"## Tests and checks were modified",
			"",
			"These tasks changed files that are supposed to be judging the work.",
			"That is sometimes right and sometimes how a bad change gets through.",
			"Read these diffs first.",
			"",
		)
		for _, entry := range touchedTests {
			rec := task(run, entry.task.ID)
			lines = append(lines, "### "+entry.task.ID+": "+entry.task.Title, "")
			for _, file := range entry.files {
				lines = append(lines, "- `"+file+"`")
			}
			var where string
			switch {
			case truthy(rec.Commit):
				where = "`git show " + jsstr.Slice(*rec.Commit, 0, 8) + "`"
			case truthy(rec.BlockedBranch):
				where = "(not landed — the work is on `" + *rec.BlockedBranch + "`)"
			default:
				where = "(not committed — the work is in the stash)"
			}
			lines = append(lines, "", where, "")
		}
	}

	// A reviewer that made a claim about a file the diff never touched is worth
	// a line whether or not the task went on to pass — especially then, because
	// nothing else in the morning would mention it.
	var refuted []touched
	for _, t := range ordered {
		if rec := task(run, t.ID); rec != nil && len(rec.DiscardedFindings) > 0 {
			refuted = append(refuted, touched{t, rec.DiscardedFindings})
		}
	}
	if len(refuted) > 0 {
		lines = append(lines,
			"",
			"## Review findings the diff did not support",
			"",
			"These findings claimed this diff changed a file that `git` shows it did",
			"not touch. They were discarded: they never blocked a task and never cost",
			"an attempt. Listed because a reviewer inventing a change is a fact about",
			"the review, not about the code.",
			"",
		)
		for _, entry := range refuted {
			lines = append(lines, "### "+entry.task.ID+": "+entry.task.Title, "")
			for _, line := range entry.files {
				lines = append(lines, "- "+line)
			}
			lines = append(lines, "")
		}
	}

	// A run that resolved every task without recording one decision is worth
	// noticing. It means either the spec left nothing to assume — the good case
	// — or assumptions were made and never written down. Kalfa cannot tell which;
	// it can refuse to let the question go unasked.
	adrs := 0.0
	for _, t := range run.Tasks.Values() {
		if t.AdrsWritten != nil {
			adrs += *t.AdrsWritten
		}
	}
	if counts[state.TaskDone] > 0 && adrs == 0 {
		lines = append(lines,
			"",
			"## No decisions were recorded",
			"",
			strconv.Itoa(counts[state.TaskDone])+" task(s) completed and none produced a decision record.",
			"That is the right outcome if the spec left nothing open. If it did leave",
			"something open, the assumption was made anyway and is now only visible in",
			"the diff.",
			"",
		)
	}

	var stuck []plan.Task
	for _, t := range ordered {
		if rec := task(run, t.ID); rec != nil && (rec.Status == state.TaskBlocked || rec.Status == state.TaskSkipped) {
			stuck = append(stuck, t)
		}
	}
	runBranch := "HEAD"
	if run.Branch != nil {
		runBranch = *run.Branch
	}
	if len(stuck) > 0 {
		lines = append(lines, "", "## Needs you", "")
		for _, t := range stuck {
			rec := task(run, t.ID)
			lines = append(lines, "### "+t.ID+": "+t.Title, "")
			lines = append(lines, "- **Status:** "+label[rec.Status])
			if truthy(rec.Reason) {
				lines = append(lines, "- **Reason:** "+*rec.Reason)
			}
			if failure := lastFailure(rec); failure != "" {
				lines = append(lines, "- **Last attempt:** "+failure)
			}
			if rec.Status == state.TaskBlocked && len(rec.Criteria) > 0 {
				lines = append(lines, "- **Criteria, at the last review:**")
				for _, line := range state.CriterionLines(rec.Criteria, "**") {
					lines = append(lines, "  - "+line)
				}
			}
			// Named here because a blocked task's records are inside the stash, so
			// the reader who goes looking in docs/adr/ finds nothing and concludes
			// the worker never reasoned about it. It usually did — at length.
			if rec.AdrsWritten != nil && *rec.AdrsWritten != 0 {
				where := "in `docs/adr/`"
				if truthy(rec.StashRef) {
					where = "inside the stash below"
				} else if truthy(rec.BlockedBranch) {
					where = "on the branch below"
				}
				lines = append(lines,
					"- **Decisions recorded:** "+validation.FormatNumber(*rec.AdrsWritten)+" — its own account of why, "+where)
			}
			if truthy(rec.BlockedBranch) {
				lines = append(lines,
					"- **Abandoned work:** committed to branch `"+*rec.BlockedBranch+"` — "+
						"`git log -p "+runBranch+".."+*rec.BlockedBranch+"` to read it, "+
						"`git cherry-pick "+runBranch+".."+*rec.BlockedBranch+"` to bring it over")
			}
			if truthy(rec.StashRef) {
				lines = append(lines,
					"- **Abandoned work:** parked in stash `"+jsstr.Slice(*rec.StashRef, 0, 8)+"` — "+
						"`git stash list` to find it, `git stash apply` to bring it back")
			}
			lines = append(lines, "")
		}
	}

	// `running` on a finished run is a task interrupted in a parallel lane; a
	// resume restarts it. Mid-run it is simply running, and not outstanding.
	resumable := counts[state.TaskPending] > 0 || counts[state.TaskBlocked] > 0 || counts[state.TaskSkipped] > 0 ||
		(truthy(run.FinishedAt) && counts[state.TaskRunning] > 0)
	// A heading directly after a table row is not a heading in strict
	// Markdown; it renders as another row of the table.
	lines = append(lines, "", "## Next", "")
	switch {
	case resumable:
		lines = append(lines, "- `kalfa run --run-id "+run.RunID+"` — retry what is unfinished; done tasks are skipped")
		if run.ActivePlan != nil {
			// A resume follows the run's own revision; an edited plan file is ignored.
			lines = append(lines, "- This run was replanned: a resume follows `"+run.ActivePlan.Path+"`, not `kalfa.plan.json`. To change the plan by hand, start a new run")
		} else {
			lines = append(lines, "- Fix the plan first if a task blocked because it was wrong, not because it was hard")
		}
	case len(landedTasks) > 0:
	default:
		lines = append(lines, "- Nothing outstanding. Review the diff: `git log --oneline`, `docs/adr/`.")
	}
	if len(landedTasks) > 0 {
		lines = append(lines, "- Run `kalfa followup --run-id "+run.RunID+"` to plan work on the unresolved review findings.")
	}
	lines = append(lines, "")

	return strings.Join(lines, "\n")
}

// WriteBoard is writeBoard: RenderBoard written to TASKS.md in cwd, through
// git.CheckedTreePath. It returns the error the TypeScript throws.
func WriteBoard(cwd string, p plan.Plan, run *state.RunRecord) error {
	path, err := git.CheckedTreePath(cwd, "TASKS.md", "file")
	if err != nil {
		return err
	}
	return os.WriteFile(path, []byte(RenderBoard(p, run)), 0o666)
}

// PlainOptions is renderBoardPlain's options.
type PlainOptions struct {
	// Interrupted: no process is running this run any more, so a task still
	// marked running is not running — it is interrupted, and a resume
	// restarts it. Off by default, which is the board as it has always been.
	Interrupted bool
}

// padEnd is String.prototype.padEnd with spaces, counting UTF-16 units.
func padEnd(s string, width int) string {
	if n := jsstr.Len(s); n < width {
		return s + strings.Repeat(" ", width-n)
	}
	return s
}

// RenderBoardPlain is renderBoardPlain: one line per task, for the terminal.
// Same data, no markdown.
func RenderBoardPlain(p plan.Plan, run *state.RunRecord, opts PlainOptions) string {
	statusLabel := func(status state.TaskStatus) string {
		if status == state.TaskRunning && opts.Interrupted {
			return "interrupted"
		}
		return label[status]
	}
	topo := plan.TopoOrder(p)
	retired := RetiredWithHistory(p, run)
	ordered := append(topo, retired...)
	// Math.max() of nothing is -Infinity, which pads nothing; 0 does the same.
	width := 0
	for _, t := range ordered {
		width = max(width, jsstr.Len(t.ID))
	}
	lines := make([]string, 0, len(ordered))
	for i, t := range ordered {
		rec := task(run, t.ID)
		status := statusOf(rec)
		attempts := ""
		if rec != nil && len(rec.Attempts) > 1 {
			attempts = "  (" + strconv.Itoa(len(rec.Attempts)) + " attempts)"
		}
		commit := ""
		if rec != nil && truthy(rec.Commit) {
			commit = "  " + jsstr.Slice(*rec.Commit, 0, 8)
		}
		// Carried into the terminal view too: a task that rewrote a test is the
		// one thing worth noticing at a glance, not only in the markdown board.
		tests := ""
		if rec != nil && len(rec.ProtectedPaths) > 0 {
			tests = "  [tests modified]"
		}
		// retired.includes(task): the retired tasks are the ones after the
		// plan's own, and no retired id is in the plan.
		replanned := ""
		if i >= len(topo) {
			if revision, ok := retiredBy(run, t.ID); ok {
				replanned = "  [replanned, rev " + strconv.Itoa(revision) + "]"
			}
		}
		parked := ""
		if status == state.TaskBlocked && rec != nil && truthy(rec.BlockedBranch) {
			parked = "  [work on " + *rec.BlockedBranch + "]"
		}
		churn := ""
		if rec != nil && rec.LandedOverReview != nil {
			churn = "  [landed over review, " + strconv.Itoa(len(rec.LandedOverReview.Findings)) + " blocking]"
		}
		reviewed := ""
		if rec.ReviewedOnly() {
			reviewed = "  [" + state.CheckedByReview + "]"
		}
		lines = append(lines, "  ["+marker[status]+"] "+padEnd(t.ID, width)+"  "+padEnd(statusLabel(status), 8)+
			commit+attempts+tests+replanned+parked+churn+reviewed+"  "+t.Title)
		if rec.ReviewedOnly() || (status == state.TaskBlocked && len(rec.Criteria) > 0) {
			for _, line := range state.CriterionLines(rec.Criteria, "") {
				lines = append(lines, "        "+line)
			}
		}
		if rec.ReviewedOnly() {
			for _, path := range rec.Products {
				lines = append(lines, "        product: "+state.OneLine(path))
			}
		}
	}
	// Every running task, with where it is running: with parallel lanes there
	// can be several, each in a worktree of its own.
	var running []plan.Task
	anyWorktree := false
	for _, t := range ordered {
		if rec := task(run, t.ID); rec != nil && rec.Status == state.TaskRunning {
			running = append(running, t)
			if truthy(rec.Worktree) {
				anyWorktree = true
			}
		}
	}
	if len(running) > 1 || anyWorktree {
		heading := "running now"
		if opts.Interrupted {
			heading = "interrupted"
		}
		lines = append(lines, "", "  "+heading+": "+strconv.Itoa(len(running)))
		for _, t := range running {
			line := "    " + t.ID
			if rec := task(run, t.ID); truthy(rec.Worktree) {
				line += "  " + *rec.Worktree
			}
			lines = append(lines, line)
		}
	}
	if len(run.Replans) > 0 {
		revised := 0
		for _, r := range run.Replans {
			if r.Outcome == "revised" {
				revised++
			}
		}
		line := "  plan revised " + strconv.Itoa(revised) + " time(s)"
		if revised < len(run.Replans) {
			line += ", " + strconv.Itoa(len(run.Replans)-revised) + " replan(s) failed"
		}
		lines = append(lines, "", line+" — see \"Plan revised\" in TASKS.md")
	}
	return strings.Join(lines, "\n")
}
