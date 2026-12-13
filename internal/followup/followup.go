package followup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
)

// `kalfa followup` itself: followup() of src/followup/followup.ts.
//
// It calls no agents, runs no git, and spends nothing: it reads .kalfa/ and
// writes three files. A human starts the next run.

// parentOf is the parent of a run, when the plan it ran (or its state)
// names one; "" for none. An unreadable state is no parent.
func parentOf(cwd, runID, stateDir string) string {
	record, err := state.ReadRunRecord(cwd, stateDir)
	if err != nil || record == nil || record.RunID != runID {
		return ""
	}
	if record.ParentRunID != nil && *record.ParentRunID != "" {
		return *record.ParentRunID
	}
	planPath := record.PlanPath
	if record.ActivePlan != nil {
		planPath = record.ActivePlan.Path
	}
	if planPath == "" {
		return ""
	}
	if !filepath.IsAbs(planPath) {
		planPath = filepath.Join(cwd, planPath)
	}
	if parent, ok := stringField(readJSON(planPath), "parentRunId"); ok && parent != "" {
		return parent
	}
	return ""
}

// trendLine is `trend: <RenderTrend>` for the ledger with the run being
// followed up counted in its round.
func trendLine(cwd, stateDir string, ledger []plan.LedgerEntry, runID string, round int) (string, error) {
	trend, err := RoundTrends(cwd, stateDir, ledger, &TrendRun{RunID: runID, Round: round})
	if err != nil {
		return "", err
	}
	return "trend: " + RenderTrend(trend), nil
}

// Followup runs `kalfa followup` and returns its exit code. Everything it
// prints goes through opts.Write. Where the TypeScript followup() catches a
// failure and prints it with `kalfa: `, so does Followup, returning 1 and a
// nil error. Where the TypeScript lets an exception escape, Followup returns
// 1 and that error, having printed nothing, and keeps whatever it wrote
// before it (ADR 0232).
func Followup(opts FollowupOptions) (int, error) {
	cwd, write := opts.Cwd, opts.Write
	stateCwd := opts.StateCwd
	if stateCwd == "" {
		stateCwd = cwd
	}
	stateDir := stateDirOr(opts.StateDir)
	failWith := func(message string) (int, error) {
		write("kalfa: " + message + "\n")
		return 1, nil
	}

	runID := opts.RunID
	if runID == "" {
		id, ok, err := DefaultRunID(stateCwd, stateDir)
		if err != nil {
			return failWith(err.Error())
		}
		if !ok || id == "" {
			return failWith("no run to follow up — nothing has run in this repository")
		}
		runID = id
	}
	if !isDir(filepath.Join(runsDir(stateCwd, stateDir), runID)) {
		return failWith("no run " + runID + ": " + stateDir + "/runs/" + runID + " does not exist")
	}

	// An unreadable review stops followup before anything is written:
	// treating it as "no findings" would publish an incomplete list and plan.
	collected, err := ReadRunFindings(stateCwd, runID, stateDir)
	if err != nil {
		return failWith(err.Error())
	}

	ledger, err := plan.ReadLedger(cwd)
	if err != nil {
		return failWith(err.Error())
	}

	round := opts.Round
	if round == 0 {
		round = RoundFor(ledger, runID, parentOf(stateCwd, runID, stateDir))
	}
	mergeResult, err := MergeRunFindings(ledger, collected, round)
	if err != nil {
		return 1, err
	}
	merged, added, planFiles := mergeResult.Ledger, mergeResult.Added, mergeResult.PlanFiles
	planEntries := make([]plan.LedgerEntry, len(merged.Findings))
	for i, f := range merged.Findings {
		if file, ok := planFiles[f.ID]; ok {
			f.File = &file
		}
		planEntries[i] = f
	}

	// SPEC W5 round cap. Checked before the plan-file test, which a
	// follow-up round nearly always trips (its parent is found through that
	// plan), and not lifted by --force. Nothing is written.
	maxRounds := opts.MaxFollowupRounds
	if maxRounds == 0 {
		maxRounds = DefaultMaxFollowupRounds
	}
	if round > maxRounds {
		var residual []plan.LedgerEntry
		for _, f := range merged.Findings {
			if f.Status == plan.FindingOpen {
				residual = append(residual, f)
			}
		}
		trend, err := trendLine(stateCwd, stateDir, merged.Findings, runID, round)
		if err != nil {
			return 1, err
		}
		lines := []string{
			"kalfa: run " + runID + " is follow-up round " + strconv.Itoa(round) +
				", past policy.max_followup_rounds (" + strconv.Itoa(maxRounds) + "); " +
				"not planning another round. Nothing was written.",
			"",
			"residual risk: " + strconv.Itoa(len(residual)) + " open finding(s) (" + countsLine(SeverityCounts(residual)) + ")",
		}
		for _, f := range residual {
			lines = append(lines, findingLine(f))
		}
		lines = append(lines, "", trend)
		write(strings.Join(lines, "\n") + "\n")
		return 1, nil
	}

	// SPEC W4 step 5: an existing plan file is never replaced without
	// --force, and there is no other test. Checked before anything is
	// written, so a refusal leaves the ledger, the findings list and the
	// plan as they were.
	if !opts.Force && exists(filepath.Join(cwd, PlanFile)) {
		return failWith(PlanFile + " already exists; not overwriting it. Pass --force to replace it.")
	}

	var fromRun, open []plan.LedgerEntry
	for _, f := range planEntries {
		if f.RunID != runID {
			continue
		}
		fromRun = append(fromRun, f)
		if f.Status == plan.FindingOpen {
			open = append(open, f)
		}
	}

	if err := plan.WriteLedger(cwd, merged); err != nil {
		return 1, err
	}
	docPath := filepath.Join(cwd, ReviewDir, "findings-"+runID+".md")
	if err := os.MkdirAll(filepath.Dir(docPath), 0o755); err != nil {
		return 1, err
	}
	if err := os.WriteFile(docPath, []byte(RenderFindingsDoc(runID, round, open)), 0o644); err != nil {
		return 1, err
	}
	docRel := "docs/review/findings-" + runID + ".md"

	planned := open
	if opts.SelectOpen != nil {
		planned = nil
		for _, f := range planEntries {
			if f.Status == plan.FindingOpen && opts.SelectOpen(f) {
				planned = append(planned, f)
			}
		}
	}
	next, hasPlan, err := BuildFollowupPlan(runID, round, planned, planEntries, opts.MaxFindingsPerTask)
	if err != nil {
		return 1, err
	}
	if next, hasPlan, err = WithRetries(runID, round, next, hasPlan, opts.Retry); err != nil {
		return 1, err
	}
	// `kalfa run` refuses to start fresh over an unfinished run in state.
	// Unreadable state: `kalfa run` will say so itself.
	unfinished := false
	if record, err := state.ReadRunRecord(stateCwd, stateDir); err == nil && record != nil {
		unfinished = record.FinishedAt == nil || *record.FinishedAt == ""
	}
	runCommand := "kalfa run"
	if unfinished {
		runCommand = "kalfa run --new"
	}
	if hasPlan {
		raw, err := json.Marshal(next)
		if err != nil {
			return 1, err
		}
		text, err := jsstr.StringifyIndent(raw, "  ")
		if err != nil {
			return 1, err
		}
		if err := os.WriteFile(filepath.Join(cwd, PlanFile), []byte(text+"\n"), 0o644); err != nil {
			return 1, err
		}
	}

	trend, err := trendLine(stateCwd, stateDir, merged.Findings, runID, round)
	if err != nil {
		return 1, err
	}
	out := []string{
		"run " + runID + ", round " + strconv.Itoa(round) + ": " + strconv.Itoa(len(fromRun)) +
			" finding(s) in the ledger, " + strconv.Itoa(len(added)) + " new.",
		"open: " + strconv.Itoa(len(open)) + " (" + countsLine(SeverityCounts(open)) + ")",
		trend,
		"",
		"wrote " + plan.LedgerFile,
		"wrote " + docRel,
	}
	if hasPlan {
		out = append(out, "wrote "+PlanFile+" (parentRunId "+runID+"):")
		for _, task := range next.Tasks {
			after := ""
			if len(task.Deps) > 0 {
				after = " (after " + strings.Join(task.Deps, ", ") + ")"
			}
			out = append(out, "  "+task.ID+": "+task.Title+after)
		}
		out = append(out,
			"",
			"next:",
			"  kalfa validate",
			"  git add "+plan.LedgerFile+" "+docRel+" "+PlanFile,
			`  git commit -m "kalfa: follow up review findings of run `+runID+`"`,
			"  "+runCommand,
		)
	} else {
		out = append(out,
			"no open findings: "+PlanFile+" left as it is.",
			"",
			"next:",
			"  git add "+plan.LedgerFile+" "+docRel,
			`  git commit -m "kalfa: review findings of run `+runID+`"`,
		)
	}
	write(strings.Join(out, "\n") + "\n")
	return 0, nil
}
