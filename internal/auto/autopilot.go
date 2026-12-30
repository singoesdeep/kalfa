package auto

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/singoesdeep/kalfa/internal/capability"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/followup"
	"github.com/singoesdeep/kalfa/internal/gc"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/notify"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/planning"
	"github.com/singoesdeep/kalfa/internal/process"
	"github.com/singoesdeep/kalfa/internal/runner"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// This file ports src/auto/index.ts: runAutopilot, an isolated, locally
// stacked chain of runs and follow-ups. See ADR 0238 for how the
// TypeScript's AbortSignal, throws and optional values map to Go.

// Settings is Partial<AutopilotConfig>: the command-line autopilot settings.
// A nil pointer is an absent key. MaxCostUsd is null when MaxCostUsdSet is
// true and MaxCostUsd is nil, because the TypeScript's null and absent
// differ.
type Settings struct {
	FixSeverity   *string
	MaxRounds     *int
	StallRounds   *int
	MaxCostUsd    *float64
	MaxCostUsdSet bool
}

// StartPoint is where a new chain's round zero starts, instead of the user's
// HEAD and current branch.
type StartPoint struct {
	Sha        string
	BaseBranch string
}

// Options is AutopilotOptions. The TypeScript AbortSignal is the context
// passed to RunAutopilot.
type Options struct {
	Cwd    string
	Config config.Config
	// The explicit `-c` config path, or "" for the default kalfa.yaml. When
	// it is set, or a default config file exists in Cwd when the invocation
	// starts, every round reloads the config from it (ADR 0142).
	ConfigPath string
	PlanPath   string
	Settings   *Settings
	Resume     bool
	// With Resume: resume this chain, not the newest unfinished one. It
	// must exist and not have ended. `kalfa auto --resume --if-needed` sets
	// it to the chain it judged (ADR 0319).
	ResumeChainID string
	// Without Resume: start a new chain even though the last run is
	// unfinished, marking that run abandoned in its run record (ADR 0320).
	New bool
	// Where a new chain's round zero starts. The user's checkout is never
	// switched. Ignored on resume: the saved chain state wins.
	StartPoint *StartPoint
	Write      func(string)
	OnEvent    func(runner.Event)
	// Receives each chain and round journal event the autopilot writes.
	OnChainEvent func(map[string]any)
	// Receives the same events as OnChainEvent, as the journal lines they
	// were written as, before OnChainEvent sees each (ADR 0263).
	OnChainLine func(line string)
	// Called before each round's run starts. An error is the TypeScript
	// callback throwing: the round fails as a run that threw does (ADR 0239).
	OnRoundStart func(runner.Options, runner.Workspace) error
	// Called once a round's worktree is final for this invocation: after
	// cleanup tried to remove it, or when the chain ends without cleaning it.
	// kept is whether the worktree still exists.
	OnWorktreeSettled func(runID string, kept bool)
	// nil means runner.New(o).Run(ctx).
	Run func(context.Context, runner.Options) (runner.RunSummary, error)
	// nil means followup.Followup.
	Followup func(followup.FollowupOptions) (int, error)
	// CapabilityProbe asks the CLIs what the agents can do before a chain
	// starts or resumes a plan with non-build tasks. nil means
	// capability.ProbeCLI.
	CapabilityProbe capability.Probe
	// Version is passed on to runner.Options.
	Version string
	// Test seam: the collection isolation.gc.auto runs when a chain ends. nil
	// means gc.CollectGarbage.
	CollectGarbage func(cwd string, isolation config.Isolation, opts gc.Options) (gc.GcTotals, error)
	// Test seam, the TypeScript tests' spy on Journal.prototype.event: called
	// with each event type autopilot itself journals, before the event is
	// appended. An error is returned in place of the append (ADR 0240).
	journalEvent func(typ string) error
}

// event is j.event(typ, fields): the append, through Options.journalEvent.
func (o Options) event(j *journal.Journal, typ string, fields ...journal.Field) error {
	if o.journalEvent != nil {
		if err := o.journalEvent(typ); err != nil {
			return err
		}
	}
	return j.Event(typ, fields...)
}

// asciiFold is a pattern matching word case-insensitively in ASCII only, as
// a JavaScript regexp's i flag without u does for these letters; Go's (?i)
// would also match the Kelvin sign and the long s.
func asciiFold(word string) string {
	var b strings.Builder
	for _, r := range word {
		lower, upper := strings.ToLower(string(r)), strings.ToUpper(string(r))
		if lower == upper {
			b.WriteString(regexp.QuoteMeta(string(r)))
			continue
		}
		b.WriteString("[" + upper + lower + "]")
	}
	return b.String()
}

var (
	interruptedPattern = regexp.MustCompile(`^(` + asciiFold("aborted by user") + `|` + asciiFold("interrupted") + `)\b`)
	providerPattern    = regexp.MustCompile(`^` + asciiFold("provider unavailable:"))
)

// InterruptedStop reports whether a run stop is one autopilot records as an
// interruption; its worktree is kept for resume.
func InterruptedStop(reason string) bool {
	return interruptedPattern.MatchString(reason)
}

func filesFor(runID string) []string {
	return []string{plan.LedgerFile, "docs/review/findings-" + runID + ".md", followup.PlanFile}
}

const autopilotRequirement = "autopilot requires worktree isolation and commits on separate run branches"

func meetsAutopilotRequirements(cfg config.Config) bool {
	return cfg.Isolation.Mode == "worktree" && !cfg.Policy.UseCurrentBranch && cfg.Policy.CommitPerTask
}

func strPtr(s string) *string { return &s }

// truthy is a JavaScript truthiness test of an optional string.
func truthy(s *string) bool { return s != nil && *s != "" }

// resolvePath is Node's path.resolve(cwd, p).
func resolvePath(cwd, p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(cwd, p)
}

// parsePlanJSON is PlanSchema.parse(JSON.parse(text)). Where zod throws, the
// error holds the issue list (ADR 0238); a JSON error is Go's text.
func parsePlanJSON(text []byte) (plan.Plan, error) {
	var raw any
	if err := json.Unmarshal(text, &raw); err != nil {
		return plan.Plan{}, err
	}
	p, issues := plan.ParsePlan(raw)
	if len(issues) > 0 {
		return plan.Plan{}, errors.New(validation.FormatValidationErrors(issues))
	}
	return p, nil
}

// verifyStartPoint is the full commit sha sha names, or a clear error when it
// does not resolve to a commit.
func verifyStartPoint(cwd, sha string) (string, error) {
	if sha != "" && !strings.HasPrefix(sha, "-") {
		if full, err := git.VerifyCommit(cwd, sha); err == nil {
			return full, nil
		}
	}
	return "", errors.New("autopilot start point " + jsstr.Encode(sha) + " does not resolve to a commit")
}

func isolated(checkout, worktree string) (bool, error) {
	in, err := runner.IsInside(checkout, worktree)
	if err != nil || in {
		return false, err
	}
	in, err = runner.IsInside(worktree, checkout)
	return !in, err
}

func nextRound(cwd string, cfg config.Config, branchTemplate, startPoint, parentRunID string) (state.AutoRound, error) {
	// Normal ids have one-second precision. Fast rounds can finish in the same second.
	now := time.Now()
	checkout, err := git.TopLevel(cwd)
	if err != nil {
		return state.AutoRound{}, err
	}
	for offset := time.Duration(0); ; offset += time.Second {
		runID := state.MakeRunId(now.Add(offset))
		branch := runner.RunBranch(config.Policy{Branch: branchTemplate}, runID)
		worktree := runner.WorktreePathFor(cwd, cfg.Isolation, runID)
		ok, err := isolated(checkout, worktree)
		if err != nil {
			return state.AutoRound{}, err
		}
		if !ok {
			return state.AutoRound{}, errors.New("autopilot requires an isolation.dir outside the user checkout")
		}
		if git.BranchExists(cwd, branch) || exists(worktree) ||
			exists(filepath.Join(cwd, state.StateDir, "runs", runID)) ||
			exists(filepath.Join(state.AutoDir(cwd), runID+".json")) {
			continue
		}
		round := state.AutoRound{
			RunID: runID, Branch: branch, StartPoint: startPoint, Worktree: worktree,
			Status: "pending", Blocked: []state.RoundBlocked{}, Protected: []state.RoundProtected{},
			OpenIDs: []string{},
		}
		if parentRunID != "" {
			round.ParentRunID = strPtr(parentRunID)
		}
		return round, nil
	}
}

func assertIsolated(checkout, worktree string) error {
	ok, err := isolated(checkout, worktree)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("autopilot requires a worktree outside the user checkout")
	}
	return nil
}

func runWorktree(cwd string, round *state.AutoRound) (runner.Workspace, error) {
	checkout, err := git.TopLevel(cwd)
	if err != nil {
		return runner.Workspace{}, err
	}
	if err := assertIsolated(checkout, round.Worktree); err != nil {
		return runner.Workspace{}, err
	}
	workspace, err := runner.PrepareWorktree(runner.PrepareOptions{
		Repo: cwd, RunID: round.RunID, Policy: config.Policy{Branch: round.Branch},
		RecordedPath: round.Worktree, StartPoint: round.StartPoint,
	})
	if err != nil {
		return runner.Workspace{}, err
	}
	workDir, err := runner.RealPath(workspace.WorkDir)
	if err != nil {
		return runner.Workspace{}, err
	}
	if err := assertIsolated(checkout, workDir); err != nil {
		return runner.Workspace{}, err
	}
	workspace.WorkDir = workDir
	return workspace, nil
}

func captureTasks(round *state.AutoRound, record *state.RunRecord, summary *runner.RunSummary) {
	if summary != nil {
		round.CostUsd = summary.CostUsd
	} else if record != nil {
		round.CostUsd = state.RecordCostUsd(record)
	}
	if record == nil {
		return
	}
	tasks := record.Tasks.Values()
	if summary != nil {
		round.Done = summary.Counts[state.TaskDone]
	} else {
		done := 0
		for _, task := range tasks {
			if task.Status == state.TaskDone {
				done++
			}
		}
		round.Done = done
	}
	round.Blocked = []state.RoundBlocked{}
	round.Skipped = nil
	round.Replaced = nil
	round.Protected = []state.RoundProtected{}
	round.Reviewed = nil
	// A replan retires the task it rewrote, split or dropped; its record
	// stays blocked, but its replacements carry the work (ADR 0322).
	retired := map[string]bool{}
	for _, replan := range record.Replans {
		for _, t := range replan.Retired {
			retired[t.ID] = true
		}
	}
	for _, task := range tasks {
		if task.Status == state.TaskSkipped {
			round.Skipped = append(round.Skipped, task.ID)
		}
		if (task.Status == state.TaskSkipped || task.Status == state.TaskBlocked) && retired[task.ID] {
			round.Replaced = append(round.Replaced, task.ID)
		}
		if task.Status == state.TaskBlocked {
			blocked := state.RoundBlocked{TaskID: task.ID}
			if truthy(task.Reason) {
				blocked.Reason = strPtr(*task.Reason)
			}
			// task.blockedBranch ?? task.stashRef ?? task.worktree
			var parked *string
			switch {
			case task.BlockedBranch != nil:
				parked = task.BlockedBranch
			case task.StashRef != nil:
				parked = task.StashRef
			default:
				parked = task.Worktree
			}
			if truthy(parked) {
				blocked.Parked = strPtr(*parked)
			}
			round.Blocked = append(round.Blocked, blocked)
		}
	}
	for _, task := range tasks {
		if len(task.ProtectedPaths) > 0 {
			round.Protected = append(round.Protected, state.RoundProtected{TaskID: task.ID, Paths: task.ProtectedPaths})
		}
		if task.ReviewedOnly() {
			reviewed := state.RoundReviewed{TaskID: task.ID, Criteria: task.Criteria, Products: task.Products}
			if task.Kind != nil {
				reviewed.Kind = *task.Kind
			}
			round.Reviewed = append(round.Reviewed, reviewed)
		}
	}
}

// titleReviewed gives round.Reviewed the titles, which only the plan has. A
// plan that cannot be read costs the report the titles, not the chain its
// round.
func titleReviewed(cwd string, chain *state.ChainState, round *state.AutoRound, index int, record *state.RunRecord) {
	if len(round.Reviewed) == 0 {
		return
	}
	p, err := endedPlan(cwd, chain, round, index, record)
	if err != nil {
		return
	}
	for i := range round.Reviewed {
		for _, t := range p.Tasks {
			if t.ID == round.Reviewed[i].TaskID {
				round.Reviewed[i].Title = t.Title
			}
		}
	}
}

func collectFindings(cwd string, chain *state.ChainState, round *state.AutoRound, index int, selected func(plan.LedgerEntry) bool) error {
	if _, err := git.CheckedTreePath(round.Worktree, plan.LedgerFile, "file"); err != nil {
		return err
	}
	ledger, err := plan.ReadLedger(round.Worktree)
	if err != nil {
		return err
	}
	collected, err := followup.ReadRunFindings(cwd, round.RunID, state.StateDir)
	if err != nil {
		return err
	}
	previous := map[string]bool{}
	if index > 0 {
		for _, id := range chain.Runs[index-1].OpenIDs {
			previous[id] = true
		}
	}
	merge, err := followup.MergeRunFindings(ledger, collected, index+1)
	if err != nil {
		return err
	}
	merged := merge.Ledger.Findings
	round.Raised = len(collected.Findings)
	round.Fixed, round.Rejected = 0, 0
	for _, entry := range merged {
		if previous[entry.ID] && entry.Status == plan.FindingFixed {
			round.Fixed++
		}
		if previous[entry.ID] && entry.Status == plan.FindingRejected {
			round.Rejected++
		}
	}
	runIDs := map[string]bool{}
	for _, run := range chain.Runs {
		runIDs[run.RunID] = true
	}
	chain.Residual = []plan.LedgerEntry{}
	for _, entry := range merged {
		if entry.Status == plan.FindingOpen && runIDs[entry.RunID] {
			chain.Residual = append(chain.Residual, entry)
		}
	}
	counts := followup.SeverityCounts(chain.Residual)
	round.Open = state.SeverityCounts{Blocker: counts.Blocker, Major: counts.Major, Minor: counts.Minor}
	round.OpenIDs = []string{}
	round.OpenAtThreshold = 0
	for _, entry := range chain.Residual {
		round.OpenIDs = append(round.OpenIDs, entry.ID)
		if selected(entry) {
			round.OpenAtThreshold++
		}
	}
	return nil
}

// chainLimit is why the chain must end after round index, or "" for none.
//
// A round that left tasks blocked or skipped is never converged: its
// follow-up retries them. When a task the follow-up retried is blocked or
// skipped again, the chain ends stalled (ADR 0322).
func chainLimit(chain *state.ChainState, index int, findingsKnown bool) state.EndReason {
	unfinished := chain.Runs[index].Unfinished(index)
	if findingsKnown && chain.Runs[index].OpenAtThreshold == 0 && len(unfinished) == 0 {
		return state.EndConverged
	}
	if len(stillUnfinished(chain, index)) > 0 {
		return state.EndStalled
	}
	if index >= chain.Settings.MaxRounds {
		return state.EndMaxRounds
	}
	threshold := chain.Settings.StallRounds
	// Open findings that are not decreasing stall the chain; a round with
	// none open goes on only to retry its unfinished tasks.
	if findingsKnown && index >= threshold && chain.Runs[index].OpenAtThreshold > 0 {
		// chain.runs.slice(-threshold).every(...); stall_rounds is positive.
		stalled := true
		start := max(len(chain.Runs)-threshold, 0)
		for offset, run := range chain.Runs[start:] {
			if run.OpenAtThreshold < chain.Runs[index-threshold+offset].OpenAtThreshold {
				stalled = false
				break
			}
		}
		if stalled {
			return state.EndStalled
		}
	}
	if chain.Settings.MaxCostUsd != nil && totalCost(chain) >= *chain.Settings.MaxCostUsd {
		return state.EndCost
	}
	return ""
}

// stillUnfinished is the tasks round index left blocked or skipped that the
// round before it had left so too: a retry that did not finish them.
func stillUnfinished(chain *state.ChainState, index int) []string {
	if index == 0 {
		return nil
	}
	before := map[string]bool{}
	for _, id := range chain.Runs[index-1].Unfinished(index - 1) {
		before[id] = true
	}
	var again []string
	for _, id := range chain.Runs[index].Unfinished(index) {
		if before[id] {
			again = append(again, id)
		}
	}
	return again
}

func totalCost(chain *state.ChainState) float64 {
	sum := 0.0
	for _, run := range chain.Runs {
		sum += run.CostUsd
	}
	return sum
}

// initialPlan is round zero's plan (ADR 0099): the snapshot saved when the
// chain started. The file at PlanPath may since hold another run's plan. A
// chain saved before snapshots recovers the plan from the round's
// plan.rev-0.json when a replan wrote one (the runner then restores the
// active revision itself), and otherwise may only load the file while round
// zero has no saved run state, because nothing then shows which plan the
// round started with. A recovered plan is saved to the chain before any run
// state exists, so the next resume does not depend on the file again.
func initialPlan(cwd string, chain *state.ChainState, round *state.AutoRound) (plan.Plan, error) {
	if chain.Plan != nil {
		text, err := json.Marshal(chain.Plan)
		if err != nil {
			return plan.Plan{}, err
		}
		return parsePlanJSON(text)
	}
	current, err := state.ReadRunRecord(cwd, state.StateDir)
	if err != nil {
		return plan.Plan{}, err
	}
	isCurrent := current != nil && current.RunID == round.RunID
	var p plan.Plan
	if isCurrent || state.ReadAncestorState(cwd, round.RunID, state.StateDir) != nil {
		zero := planning.RevisionPaths(filepath.Join(cwd, state.StateDir, "runs", round.RunID), 0).Plan
		if !exists(zero) {
			return plan.Plan{}, errors.New(missingPlanMessage(cwd, chain, round, isCurrent))
		}
		p, err = planning.LoadRevision(cwd, zero)
	} else {
		p, _, err = config.LoadPlan(cwd, chain.PlanPath)
	}
	if err != nil {
		return plan.Plan{}, err
	}
	chain.Plan = &p
	if err := state.SaveChain(cwd, *chain); err != nil {
		return plan.Plan{}, err
	}
	return p, nil
}

// resumedPlan is the plan of the round a resume continues. ok is false when
// there is none to check yet: the chain stopped before its next follow-up was
// planned, or was saved before chains kept their plan, when every task was a
// build task.
func resumedPlan(cwd string, chain *state.ChainState) (p plan.Plan, ok bool) {
	if chain.Phase != "run" {
		return plan.Plan{}, false
	}
	if len(chain.Runs) == 1 {
		if chain.Plan == nil {
			return plan.Plan{}, false
		}
		return *chain.Plan, true
	}
	text, err := git.ShowHeadAt(cwd, chain.Runs[len(chain.Runs)-1].StartPoint, followup.PlanFile)
	if err != nil {
		// The round itself reports this, and stops resumably.
		return plan.Plan{}, false
	}
	p, err = parsePlanJSON([]byte(text))
	return p, err == nil
}

// missingPlanMessage is how to continue a legacy chain whose round zero
// started from a plan nothing kept.
func missingPlanMessage(cwd string, chain *state.ChainState, round *state.AutoRound, isCurrent bool) string {
	problem := "autopilot chain " + chain.ChainID + " has no saved copy of its initial plan, and " + chain.PlanPath +
		" may no longer be the plan run " + round.RunID + " started with"
	file := filepath.Join(state.AutoDir(cwd), chain.ChainID+".json")
	snapshot := `put that plan in the "plan" field of ` + file + `, then run kalfa auto --resume`
	if isCurrent {
		// `kalfa run` reads its plan from --plan, which defaults to kalfa.plan.json.
		arg, ok := "", true
		if resolvePath(cwd, followup.PlanFile) != resolvePath(cwd, chain.PlanPath) {
			arg, ok = shellArg(chain.PlanPath)
		}
		// A path no Windows shell can take literally gets the snapshot edit instead (ADR 0112).
		if !ok {
			return problem + "; " + snapshot
		}
		planArg := ""
		if arg != "" {
			planArg = " --plan " + arg
		}
		return problem + "; once that plan is restored there, resume the run with kalfa run --run-id " + round.RunID + planArg
	}
	// The run's state is archived, and only an autopilot resume restores an archive.
	return problem + ", and its task state is archived where only kalfa auto --resume restores it; " + snapshot
}

var (
	winPlainArg   = regexp.MustCompile(`^[A-Za-z0-9_.:\\/-]+$`)
	winExpanding  = regexp.MustCompile("[$`%!\"‘-„]")
	winSpace      = regexp.MustCompile(`[ \t]`)
	winMeta       = regexp.MustCompile(`[\^&|<>()]`)
	posixPlainArg = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)
)

// shellArg is one argument of a command printed for the operator to paste
// (ADRs 0106, 0112, 0115, 0118). ok is false where the TypeScript returns
// undefined: on Windows, an argument with no literal rendering for both
// cmd.exe and PowerShell.
func shellArg(arg string) (string, bool) {
	if runtime.GOOS == "windows" {
		if winPlainArg.MatchString(arg) {
			return arg, true
		}
		if winExpanding.MatchString(arg) {
			return "", false
		}
		if !winSpace.MatchString(arg) && winMeta.MatchString(arg) {
			return "", false
		}
		return `"` + arg + `"`, true
	}
	if posixPlainArg.MatchString(arg) {
		return arg, true
	}
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'", true
}

// notifyBody is JSON.stringify(payload, null, 2).
func notifyBody(payload *jsstr.Object) string {
	text, err := jsstr.StringifyIndent(json.RawMessage(jsstr.Encode(payload)), "  ")
	if err != nil {
		// Encode always writes valid JSON.
		panic(err)
	}
	return text
}

// roundCtx is what executeRound and commitFollowup need from the invocation.
type roundCtx struct {
	opts   Options
	cfg    config.Config
	write  func(string)
	signal context.Context
	// aborted is `signal.aborted`. See RunAutopilot.
	aborted  func() bool
	cwd      string
	redactor *state.Redactor
}

func executeRound(rc roundCtx, chain *state.ChainState, round *state.AutoRound, index int) (runner.RunSummary, error) {
	cwd, cfg := rc.cwd, rc.cfg
	workspace, err := runWorktree(cwd, round)
	if err != nil {
		return runner.RunSummary{}, err
	}
	j, err := journal.New(cwd, round.RunID, state.StateDir, rc.redactor, nil)
	if err != nil {
		return runner.RunSummary{}, err
	}
	planPath := chain.PlanPath
	var p plan.Plan
	if index == 0 {
		if p, err = initialPlan(cwd, chain, round); err != nil {
			return runner.RunSummary{}, err
		}
	} else {
		planPath = filepath.Join(workspace.WorkDir, followup.PlanFile)
		text, err := git.ShowHeadAt(cwd, round.StartPoint, followup.PlanFile)
		if err != nil {
			return runner.RunSummary{}, err
		}
		if p, err = parsePlanJSON([]byte(text)); err != nil {
			return runner.RunSummary{}, err
		}
	}
	store, err := state.NewStateStore(cwd, round.RunID, planPath, state.StateDir, state.StoreOptions{RestoreArchived: true})
	if err != nil {
		return runner.RunSummary{}, err
	}
	artifacts, err := state.NewArtifactStore(cwd, round.RunID, rc.redactor, state.StateDir)
	if err != nil {
		return runner.RunSummary{}, err
	}
	var setup []string
	if workspace.Action != "reused" || !truthy(store.Run().SetupCompletedAt) {
		setup = cfg.Isolation.Setup
	}
	var baseBranch *string
	if index > 0 {
		baseBranch = strPtr(chain.Runs[index-1].Branch)
	} else if chain.BaseBranch != nil {
		baseBranch = strPtr(*chain.BaseBranch)
	}
	meta := state.RunMeta{
		Isolation: strPtr("worktree"), Worktree: strPtr(workspace.WorkDir), Branch: strPtr(round.Branch),
		BaseCommit: strPtr(round.StartPoint),
	}
	if truthy(baseBranch) {
		meta.BaseBranch = baseBranch
	}
	if truthy(round.ParentRunID) {
		meta.ParentRunID = strPtr(*round.ParentRunID)
	}
	if err := store.SetRunMeta(meta); err != nil {
		return runner.RunSummary{}, err
	}
	if err := rc.opts.event(j, "worktree_ready",
		journal.Field{Key: "action", Value: workspace.Action},
		journal.Field{Key: "worktree", Value: workspace.WorkDir},
		journal.Field{Key: "branch", Value: round.Branch},
	); err != nil {
		return runner.RunSummary{}, err
	}
	run := rc.opts.Run
	if run == nil {
		run = func(ctx context.Context, o runner.Options) (runner.RunSummary, error) { return runner.New(o).Run(ctx) }
	}
	announce := func(event, errText string) {
		counts := store.Counts()
		countsObj := jsstr.NewObject()
		for _, status := range []state.TaskStatus{state.TaskPending, state.TaskRunning, state.TaskDone, state.TaskBlocked, state.TaskSkipped} {
			countsObj.Set(string(status), counts[status])
		}
		costUsd := store.TotalCostUsd()
		payload := jsstr.NewObject()
		payload.Set("event", event)
		if errText != "" {
			payload.Set("error", errText)
		}
		payload.Set("runId", round.RunID)
		payload.Set("branch", round.Branch)
		payload.Set("goal", p.Goal)
		payload.Set("worktree", workspace.WorkDir)
		payload.Set("costUsd", costUsd)
		payload.Set("counts", countsObj)
		if n := store.Run().ReviewedCount(); n > 0 {
			payload.Set("reviewedNotTested", n)
		}
		if stopped := store.Run().StoppedEarly; truthy(stopped) {
			payload.Set("stoppedEarly", *stopped)
		}
		runDir := state.RepoRelative(cwd, artifacts.Dir)
		paths := jsstr.NewObject()
		paths.Set("tasks", filepath.Join(workspace.WorkDir, "TASKS.md"))
		paths.Set("blocked", filepath.Join(workspace.WorkDir, "BLOCKED.md"))
		paths.Set("adrs", filepath.Join(workspace.WorkDir, "docs", "adr", "README.md"))
		paths.Set("journal", state.RepoRelative(cwd, j.Path()))
		paths.Set("runDir", runDir)
		payload.Set("paths", paths)
		warning := notify.Notify(cfg.Notify, notify.Env{
			Event: event, RunID: round.RunID, Branch: round.Branch, RunDir: runDir, Worktree: workspace.WorkDir,
			Done: counts[state.TaskDone], Blocked: counts[state.TaskBlocked], Skipped: counts[state.TaskSkipped],
			CostUsd: costUsd,
		}, notifyBody(payload), cwd)
		if warning != "" {
			rc.write("kalfa: " + warning + "\n")
		}
	}
	runCfg := cfg
	runCfg.Policy.Branch = round.Branch
	options := runner.Options{
		Cwd: cwd, WorkDir: workspace.WorkDir, Config: runCfg,
		Plan: p, PlanPath: planPath, RunID: round.RunID, Store: store, Journal: j, Artifacts: artifacts,
		OnEvent: rc.opts.OnEvent, MachineProbe: process.SystemProbe{},
		MachineGateSlots: process.NewMachineGateSlots(cfg.Policy.MachineSlots()),
		InsideGate:       process.InsideGate(),
		CapabilityProbe:  rc.opts.CapabilityProbe,
		Version:          rc.opts.Version,
	}
	if len(setup) > 0 {
		options.Setup = setup
		options.SetupTimeoutMs = cfg.Isolation.SetupTimeoutMs
	}
	var summary runner.RunSummary
	if rc.opts.OnRoundStart != nil {
		err = rc.opts.OnRoundStart(options, workspace)
	}
	if err == nil {
		summary, err = run(rc.signal, options)
	}
	if err != nil {
		announce("failed", err.Error())
		return runner.RunSummary{}, err
	}
	switch {
	case summary.StoppedEarly != "" || rc.aborted():
		announce("failed", "")
	case summary.Counts[state.TaskBlocked] != 0 || summary.Counts[state.TaskSkipped] != 0 || summary.Counts[state.TaskRunning] != 0:
		announce("blocked", "")
	default:
		announce("completed", "")
	}
	return summary, nil
}

type followupResult struct {
	tip   string
	tasks int
}

// commitFollowup plans and commits round's follow-up on its branch. A nil
// result with a nil error is the TypeScript's undefined: the chain was
// stopped while the follow-up ran.
func commitFollowup(rc roundCtx, chain *state.ChainState, round *state.AutoRound, index int, selected func(plan.LedgerEntry) bool) (*followupResult, error) {
	workspace, err := runWorktree(rc.cwd, round)
	if err != nil {
		return nil, err
	}
	workDir := workspace.WorkDir
	message := "kalfa: follow up review findings of run " + round.RunID
	files := filesFor(round.RunID)
	head, err := git.HeadSha(workDir)
	if err != nil {
		return nil, err
	}
	if truthy(round.FollowupCommit) && head != *round.FollowupCommit {
		return nil, errors.New(round.Branch + " moved after its follow-up commit")
	}
	if round.FollowupBase == nil || head != *round.FollowupBase {
		// The branch can have the commit even when the process died before saving the next round.
		subject, err := git.CommitSubject(workDir, head)
		if err != nil {
			return nil, err
		}
		moved := subject != message
		if !moved {
			parent, err := git.RevParse(workDir, head+"^")
			if err != nil {
				return nil, err
			}
			moved = round.FollowupBase == nil || parent != *round.FollowupBase
		}
		if moved {
			return nil, errors.New(round.Branch + " moved while its follow-up was pending")
		}
		text, err := git.ShowHeadAt(workDir, head, followup.PlanFile)
		if err != nil {
			return nil, err
		}
		p, err := parsePlanJSON([]byte(text))
		if err != nil {
			return nil, err
		}
		if p.ParentRunID != round.RunID || len(p.Tasks) == 0 {
			return nil, errors.New("invalid committed follow-up plan")
		}
		return &followupResult{tip: head, tasks: len(p.Tasks)}, nil
	}

	for _, file := range files {
		if _, err := git.CheckedTreePath(workDir, file, "file"); err != nil {
			return nil, err
		}
	}
	retry, err := retryTasks(rc.cwd, chain, round, index)
	if err != nil {
		return nil, err
	}
	var output strings.Builder
	run := rc.opts.Followup
	if run == nil {
		run = followup.Followup
	}
	code, err := run(followup.FollowupOptions{
		Cwd: workDir, StateCwd: rc.cwd, RunID: round.RunID, Round: index + 1, Force: true,
		MaxFollowupRounds: chain.Settings.MaxRounds, MaxFindingsPerTask: chain.MaxFindingsPerTask,
		SelectOpen: selected, Retry: retry, Write: func(line string) { output.WriteString(line) },
	})
	if err != nil {
		return nil, err
	}
	if rc.aborted() {
		return nil, nil
	}
	if code != 0 {
		text := jsstr.Trim(output.String())
		if text == "" {
			text = "follow-up exited with code " + strconv.Itoa(code)
		}
		return nil, errors.New(text)
	}
	for _, file := range files {
		if _, err := git.CheckedTreePath(workDir, file, "file"); err != nil {
			return nil, err
		}
	}
	p, _, err := config.LoadPlan(workDir, followup.PlanFile)
	if err != nil {
		return nil, err
	}
	if p.ParentRunID != round.RunID || len(p.Tasks) == 0 {
		return nil, errors.New("follow-up did not produce a child plan")
	}
	tip, err := git.CommitFiles(workDir, files, message)
	if err != nil {
		return nil, err
	}
	return &followupResult{tip: tip, tasks: len(p.Tasks)}, nil
}

// endedPlan is the plan round index's run ended on: its active revision
// after a replan, or the one it started with.
func endedPlan(cwd string, chain *state.ChainState, round *state.AutoRound, index int, record *state.RunRecord) (plan.Plan, error) {
	switch {
	case record != nil && record.ActivePlan != nil:
		return planning.LoadRevision(cwd, record.ActivePlan.Path)
	case index == 0:
		return initialPlan(cwd, chain, round)
	}
	text, err := git.ShowHeadAt(cwd, round.StartPoint, followup.PlanFile)
	if err != nil {
		return plan.Plan{}, err
	}
	return parsePlanJSON([]byte(text))
}

// retryTasks is the tasks round index left blocked or skipped, as the plan
// the round's run ended on defines them (its active revision after a
// replan), for its follow-up to run again (ADR 0322). A task that plan no
// longer has is not retried.
func retryTasks(cwd string, chain *state.ChainState, round *state.AutoRound, index int) ([]followup.RetryTask, error) {
	ids := round.Unfinished(index)
	if len(ids) == 0 {
		return nil, nil
	}
	record, err := state.ReadRunRecord(cwd, state.StateDir)
	if err != nil {
		return nil, err
	}
	if record == nil || record.RunID != round.RunID {
		record = state.ReadAncestorState(cwd, round.RunID, state.StateDir)
	}
	p, err := endedPlan(cwd, chain, round, index, record)
	if err != nil {
		return nil, err
	}
	tasks := map[string]plan.Task{}
	for _, t := range p.Tasks {
		tasks[t.ID] = t
	}
	blocked := map[string]state.RoundBlocked{}
	for _, b := range round.Blocked {
		blocked[b.TaskID] = b
	}
	retry := []followup.RetryTask{}
	for _, id := range ids {
		task, ok := tasks[id]
		if !ok {
			continue
		}
		r := followup.RetryTask{Task: task}
		if b, ok := blocked[id]; ok {
			r.Reason, r.Parked = optText(b.Reason), optText(b.Parked)
		} else {
			r.Skipped = true
			if record != nil {
				if rec, ok := record.Tasks.Get(id); ok && rec != nil {
					r.Reason = optText(rec.Reason)
				}
			}
		}
		retry = append(retry, r)
	}
	return retry, nil
}

// mergedSettings is AutopilotSchema.parse({ ...config.autopilot, ...settings }).
func mergedSettings(base config.Autopilot, settings *Settings) (config.Autopilot, error) {
	raw := map[string]any{
		"fix_severity": base.FixSeverity,
		"max_rounds":   float64(base.MaxRounds),
		"stall_rounds": float64(base.StallRounds),
		"max_cost_usd": nil,
	}
	if base.MaxCostUsd != nil {
		raw["max_cost_usd"] = *base.MaxCostUsd
	}
	if settings != nil {
		// A nil pointer is a key the settings do not have: the spread keeps
		// config.autopilot's value (ADR 0238).
		if settings.FixSeverity != nil {
			raw["fix_severity"] = *settings.FixSeverity
		}
		if settings.MaxRounds != nil {
			raw["max_rounds"] = float64(*settings.MaxRounds)
		}
		if settings.StallRounds != nil {
			raw["stall_rounds"] = float64(*settings.StallRounds)
		}
		if settings.MaxCostUsd != nil {
			raw["max_cost_usd"] = *settings.MaxCostUsd
		} else if settings.MaxCostUsdSet {
			raw["max_cost_usd"] = nil
		}
	}
	parsed, issues := config.ParseAutopilot(raw)
	if len(issues) > 0 {
		return config.Autopilot{}, errors.New(validation.FormatValidationErrors(issues))
	}
	return parsed, nil
}

// stopResult is advance's { reason, detail }.
type stopResult struct {
	reason state.EndReason
	detail *string
}

// RunAutopilot runs or resumes an isolated, locally stacked chain. ctx is the
// TypeScript AbortSignal. Refusals before a chain starts are returned as
// errors.
func RunAutopilot(ctx context.Context, opts Options) (summary AutoSummary, err error) {
	write := opts.Write
	if write == nil {
		write = func(message string) { _, _ = os.Stdout.WriteString(message) }
	}
	cwd, err := filepath.Abs(opts.Cwd)
	if err != nil {
		return AutoSummary{}, err
	}
	// The configuration this round uses. Rounds reload it from the checkout's
	// kalfa.yaml when the invocation has a file to reload from (ADR 0142).
	cfg := opts.Config
	reloadsConfig := opts.ConfigPath != "" || exists(config.FindConfigPath(cwd, ""))
	if !git.HasCommits(cwd) {
		return AutoSummary{}, errors.New("autopilot requires a git repository with an initial commit")
	}
	if !meetsAutopilotRequirements(cfg) {
		return AutoSummary{}, errors.New(autopilotRequirement)
	}
	release, err := state.AcquireLock(cwd, state.AcquireOptions{RunID: state.MakeRunId(time.Now()), Command: "kalfa auto"})
	if err != nil {
		return AutoSummary{}, err
	}
	stopRequest := WatchAutoStop(ctx, cwd, state.StateDir, release.Info())
	signal := stopRequest.Context()
	// stopRequest.signal.aborted. The watch follows ctx through
	// context.AfterFunc, on another goroutine, while the TypeScript signal
	// aborts synchronously with its parent: ctx is checked too, so a cancel
	// is seen as soon as it happens (ADR 0238).
	aborted := func() bool { return (ctx != nil && ctx.Err() != nil) || signal.Err() != nil }
	// Whether end() saved a resumable interruption. end() runs once, when this
	// invocation stops; an inherited interruption is not an end (ADR 0143).
	interruptionSaved := false
	defer func() {
		stopRequest.Close(interruptionSaved)
		release.Release()
	}()

	previous, err := state.ReadRunRecord(cwd, state.StateDir)
	if err != nil {
		return AutoSummary{}, err
	}
	// An abandoned run was left unfinished on purpose (ADR 0320).
	unfinished := func(record *state.RunRecord) bool {
		return record != nil && !truthy(record.FinishedAt) && !truthy(record.AbandonedAt)
	}
	chain := &state.ChainState{}
	if opts.Resume {
		chains, err := state.ReadChains(cwd, state.StateDir)
		if err != nil {
			return AutoSummary{}, err
		}
		found := -1
		for i := range chains {
			if opts.ResumeChainID != "" && chains[i].ChainID != opts.ResumeChainID {
				continue
			}
			if !chains[i].Ended() {
				found = i
				break
			}
		}
		if found < 0 && opts.ResumeChainID != "" {
			return AutoSummary{}, errors.New("autopilot chain " + opts.ResumeChainID + " is not there to resume, or has ended")
		}
		if found < 0 {
			if len(chains) > 0 {
				latest := chains[0]
				reason := "undefined"
				if latest.EndReason != nil {
					reason = string(*latest.EndReason)
				}
				return AutoSummary{}, errors.New("autopilot chain " + latest.ChainID + " already ended (" + reason + ")")
			}
			return AutoSummary{}, errors.New("no autopilot chain to resume")
		}
		*chain = chains[found]
		// An older version ended a chain provider_unavailable; it resumes
		// like one this version stopped there (ADR 0316).
		if chain.ReopenLegacyProviderStop() {
			if err := state.SaveChain(cwd, *chain); err != nil {
				return AutoSummary{}, err
			}
		}
	} else {
		if unfinished(previous) && !opts.New {
			return AutoSummary{}, errors.New("run " + previous.RunID + " is unfinished; resume it before starting a chain, " +
				"or start over with kalfa auto --new")
		}
		if !strings.Contains(cfg.Policy.Branch, "{run_id}") {
			return AutoSummary{}, errors.New("autopilot requires {run_id} in policy.branch")
		}
		planArg := opts.PlanPath
		if planArg == "" {
			planArg = followup.PlanFile
		}
		p, planPath, err := config.LoadPlan(cwd, planArg)
		if err != nil {
			return AutoSummary{}, err
		}
		// Before anything is saved or abandoned (ADR 0346).
		if _, err := capability.Require(signal, cfg, opts.CapabilityProbe, p); err != nil {
			return AutoSummary{}, err
		}
		settings, err := mergedSettings(cfg.Autopilot, opts.Settings)
		if err != nil {
			return AutoSummary{}, err
		}
		if settings.MaxCostUsd == nil && cfg.Policy.MaxChainCostUsd != nil {
			cost := *cfg.Policy.MaxChainCostUsd
			settings.MaxCostUsd = &cost
		}
		var baseCommit string
		var baseBranch *string
		if opts.StartPoint != nil {
			if baseCommit, err = verifyStartPoint(cwd, opts.StartPoint.Sha); err != nil {
				return AutoSummary{}, err
			}
			// A given baseBranch is recorded as given (ADR 0128).
			baseBranch = strPtr(opts.StartPoint.BaseBranch)
		} else {
			if baseCommit, err = git.HeadSha(cwd); err != nil {
				return AutoSummary{}, err
			}
			// Only the branch inferred from a detached checkout, "HEAD", is left out.
			checkoutBranch, err := git.CurrentBranch(cwd)
			if err != nil {
				return AutoSummary{}, err
			}
			if checkoutBranch != "HEAD" {
				baseBranch = strPtr(checkoutBranch)
			}
		}
		round, err := nextRound(cwd, cfg, cfg.Policy.Branch, baseCommit, "")
		if err != nil {
			return AutoSummary{}, err
		}
		// --new: the run left behind says it was abandoned, in state.json
		// before the new round's store archives it (ADR 0320).
		if unfinished(previous) {
			store, err := state.NewStateStore(cwd, previous.RunID, previous.PlanPath, state.StateDir, state.StoreOptions{})
			if err != nil {
				return AutoSummary{}, err
			}
			if err := store.Abandon(); err != nil {
				return AutoSummary{}, err
			}
			previous = store.Run()
			write("abandoned unfinished run " + previous.RunID + "; starting a new chain\n")
		}
		*chain = state.ChainState{
			ChainID: round.RunID, StartedAt: jsstr.ISOString(time.Now()), Settings: settings,
			MaxFindingsPerTask: cfg.Policy.FollowupMaxFindingsPerTask, BranchTemplate: cfg.Policy.Branch,
			BaseCommit: baseCommit, BaseBranch: baseBranch, PlanPath: planPath, Plan: &p,
			Runs: []state.AutoRound{round}, Residual: []plan.LedgerEntry{}, Phase: "run",
		}
		if err := state.SaveChain(cwd, *chain); err != nil {
			return AutoSummary{}, err
		}
	}
	active := chain.Runs[len(chain.Runs)-1]
	if unfinished(previous) && previous.RunID != active.RunID {
		return AutoSummary{}, errors.New("run " + previous.RunID + " is unfinished; resume it before resuming autopilot")
	}
	if opts.Resume {
		if p, ok := resumedPlan(cwd, chain); ok {
			if _, err := capability.Require(signal, cfg, opts.CapabilityProbe, p); err != nil {
				return AutoSummary{}, err
			}
		}
	}
	redactor := state.NewRedactor(cfg.Observability.RedactPatterns, os.Environ())
	chainJournal, err := journal.New(cwd, chain.ChainID, state.StateDir, redactor, opts.OnChainEvent)
	if err != nil {
		return AutoSummary{}, err
	}
	chainJournal.SetOnLine(opts.OnChainLine)
	if !opts.Resume {
		if err := opts.event(chainJournal, "auto_start",
			journal.Field{Key: "chainId", Value: chain.ChainID},
			journal.Field{Key: "settings", Value: chain.Settings},
		); err != nil {
			return AutoSummary{}, err
		}
	}
	save := func() error { return state.SaveChain(cwd, *chain) }
	selected := func(entry plan.LedgerEntry) bool {
		if !entry.LandedOverReview && config.SeverityRank[entry.Severity] < config.SeverityRank[chain.Settings.FixSeverity] {
			return false
		}
		for _, run := range chain.Runs {
			if run.RunID == entry.RunID {
				return true
			}
		}
		return false
	}
	// A round settles at most once per invocation (ADR 0107, kept by ADR 0143): a stop raised by the
	// settlement callback itself must not make end() report the same round again.
	settledRuns := map[string]bool{}
	settled := func(round state.AutoRound) {
		if settledRuns[round.RunID] {
			return
		}
		settledRuns[round.RunID] = true
		if opts.OnWorktreeSettled != nil {
			opts.OnWorktreeSettled(round.RunID, exists(round.Worktree))
		}
	}
	clean := func(round state.AutoRound) {
		if !cfg.Isolation.Keep && exists(round.Worktree) {
			warning := ""
			checkout, err := git.TopLevel(cwd)
			if err == nil {
				err = assertIsolated(checkout, round.Worktree)
			}
			if err == nil {
				warning = runner.RemoveRunWorktree(cwd, round.Worktree)
			} else {
				warning = "kept the worktree at " + round.Worktree + ": " + err.Error()
			}
			if warning != "" {
				write("kalfa: " + warning + "\n")
			}
		}
		settled(round)
	}
	// Only the end that stops this invocation calls this: an inherited
	// interruption is recorded on resume without an end (ADR 0143).
	end := func(reason state.EndReason, detail *string) (AutoSummary, error) {
		interruptionSaved = false
		var final *state.AutoRound
		for i := len(chain.Runs) - 1; i >= 0; i-- {
			if git.BranchExists(cwd, chain.Runs[i].Branch) {
				final = &chain.Runs[i]
				break
			}
		}
		reportPath := filepath.Join(state.AutoDir(cwd), chain.ChainID, "REPORT.md")
		rounds := 0
		for _, run := range chain.Runs[1:] {
			if run.Status != "pending" {
				rounds++
			}
		}
		result := AutoSummary{
			ChainID: chain.ChainID, Reason: reason, Rounds: rounds, CostUsd: totalCost(chain), ReportPath: reportPath,
			Unfinished: chain.LastRoundUnfinished(),
		}
		if final != nil {
			result.FinalBranch = strPtr(final.Branch)
		}
		if truthy(detail) {
			result.Detail = strPtr(redactor.Redact(*detail).Text)
		}
		// A resumable stop is kept in lastStop, never as the end (ADR 0316).
		resumable := state.ResumableStop(reason)
		if resumable {
			chain.LastStop = strPtr(string(reason))
		} else {
			chain.LastStop = nil
			endReason := reason
			chain.EndReason = &endReason
			chain.Phase = "ended"
		}
		if err := WriteReport(cwd, *chain, result); err != nil {
			return AutoSummary{}, err
		}
		if err := save(); err != nil {
			return AutoSummary{}, err
		}
		interruptionSaved = reason == state.EndInterrupted
		last := chain.Runs[len(chain.Runs)-1]
		endJournal, err := journal.New(cwd, last.RunID, state.StateDir, redactor, opts.OnChainEvent)
		if err != nil {
			return AutoSummary{}, err
		}
		endJournal.SetOnLine(opts.OnChainLine)
		fields := []journal.Field{
			{Key: "chainId", Value: result.ChainID}, {Key: "reason", Value: string(reason)},
			{Key: "rounds", Value: result.Rounds}, {Key: "costUsd", Value: result.CostUsd},
		}
		if result.FinalBranch != nil {
			fields = append(fields, journal.Field{Key: "finalBranch", Value: *result.FinalBranch})
		}
		if err := opts.event(endJournal, "auto_end", fields...); err != nil {
			return AutoSummary{}, err
		}
		payload := jsstr.NewObject()
		payload.Set("chainId", result.ChainID)
		payload.Set("reason", string(result.Reason))
		payload.Set("rounds", result.Rounds)
		payload.Set("costUsd", result.CostUsd)
		payload.Set("reportPath", result.ReportPath)
		if result.FinalBranch != nil {
			payload.Set("finalBranch", *result.FinalBranch)
		}
		if result.Detail != nil {
			payload.Set("detail", *result.Detail)
		}
		payload.Set("event", "auto_end")
		payload.Set("runId", last.RunID)
		env := notify.Env{Event: "auto_end", RunID: last.RunID, CostUsd: result.CostUsd}
		paths := jsstr.NewObject()
		if final != nil {
			payload.Set("branch", final.Branch)
			payload.Set("worktree", final.Worktree)
			env.Branch, env.Worktree = final.Branch, final.Worktree
			paths.Set("tasks", final.Branch+":TASKS.md")
			paths.Set("blocked", final.Branch+":BLOCKED.md")
			paths.Set("adrs", final.Branch+":docs/adr/README.md")
		} else {
			paths.Set("tasks", "TASKS.md")
			paths.Set("blocked", "BLOCKED.md")
			paths.Set("adrs", "docs/adr/README.md")
		}
		paths.Set("journal", state.RepoRelative(cwd, chainJournal.Path()))
		payload.Set("paths", paths)
		if warning := notify.Notify(cfg.Notify, env, notifyBody(payload), cwd); warning != "" {
			write("kalfa: " + warning + "\n")
		}
		if final != nil {
			if !resumable {
				clean(*final)
			} else {
				settled(*final)
			}
		}
		// isolation.gc.auto: collect what finished runs left, as `kalfa gc --yes`
		// would, once the chain has really ended. A failure is a warning only;
		// the chain's result is already decided.
		if !resumable && cfg.Isolation.GC != nil && cfg.Isolation.GC.Auto {
			collect := opts.CollectGarbage
			if collect == nil {
				collect = gc.CollectGarbage
			}
			totals, err := collect(cwd, cfg.Isolation, gc.Defaults(cfg.Isolation.GC))
			if err != nil {
				write("kalfa: warning: gc failed: " + err.Error() + "\n")
			} else {
				write("gc: removed " + strconv.Itoa(totals.Worktrees) + " worktrees, freed " + gc.FormatBytes(totals.FreedBytes) + "\n")
			}
		}
		if truthy(result.Detail) {
			write(*result.Detail + "\n")
		}
		write("Autopilot report: " + reportPath + "\n")
		return result, nil
	}

	if opts.Resume {
		// The previous invocation's stop. One that exited without recording it
		// left a running round or a follow-up behind: record that interruption
		// in chain state only. Its auto_end, report and notification belonged
		// to that invocation, so none is emitted here (ADR 0143).
		lastStop := "the previous invocation exited before recording a stop"
		if chain.LastStop != nil {
			lastStop = *chain.LastStop
		}
		if chain.LastStop == nil && (chain.Phase == "followup" || active.Status == "running") {
			chain.LastStop = strPtr("interrupted")
			if err := save(); err != nil {
				return AutoSummary{}, err
			}
		}
		write("resuming chain " + chain.ChainID + " at round " + strconv.Itoa(len(chain.Runs)-1) +
			" (" + string(chain.Phase) + "), last stopped: " + lastStop + "\n")
	}
	if truthy(chain.LastStop) && !aborted() {
		chain.LastStop = nil
		if err := save(); err != nil {
			return AutoSummary{}, err
		}
	}

	rc := roundCtx{opts: opts, write: write, signal: signal, aborted: aborted, cwd: cwd, redactor: redactor}
	interrupted := stopResult{reason: state.EndInterrupted}
	hasEvent := func(events []map[string]any, match func(map[string]any) bool) bool {
		for _, event := range events {
			if match(event) {
				return true
			}
		}
		return false
	}
	advance := func() (stopResult, error) {
		for {
			index := len(chain.Runs) - 1
			round := &chain.Runs[index]
			roundJournal, err := journal.New(cwd, round.RunID, state.StateDir, redactor, opts.OnChainEvent)
			if err != nil {
				return stopResult{}, err
			}
			roundJournal.SetOnLine(opts.OnChainLine)
			if reloadsConfig {
				// Autopilot settings stay those saved in chain state: they are never recomputed from the file.
				reloaded, _, err := config.LoadConfig(cwd, opts.ConfigPath)
				if err == nil && !meetsAutopilotRequirements(reloaded) {
					err = errors.New(autopilotRequirement)
				}
				if err == nil {
					cfg = reloaded
				} else {
					problem := err.Error()
					write("kalfa.yaml no longer loads: " + problem + "; keeping the configuration the chain started with\n")
					if err := opts.event(roundJournal, "config_reload_failed",
						journal.Field{Key: "path", Value: config.FindConfigPath(cwd, opts.ConfigPath)},
						journal.Field{Key: "problem", Value: problem},
					); err != nil {
						return stopResult{}, err
					}
				}
			}
			if err := release.SetRunID(round.RunID); err != nil {
				return stopResult{}, err
			}
			stopRequest.Check()
			if aborted() {
				return interrupted, nil
			}
			if round.Status == "pending" {
				round.Status = "running"
				chain.LastStop = nil
				if err := save(); err != nil {
					return stopResult{}, err
				}
			}
			events := roundJournal.Read()
			if !hasEvent(events, func(event map[string]any) bool {
				return event["type"] == "auto_round" && event["chainId"] == chain.ChainID && event["runId"] == round.RunID
			}) {
				fields := []journal.Field{
					{Key: "chainId", Value: chain.ChainID}, {Key: "round", Value: index},
					{Key: "runId", Value: round.RunID}, {Key: "branch", Value: round.Branch},
				}
				if round.ParentRunID != nil {
					fields = append(fields, journal.Field{Key: "parentRunId", Value: *round.ParentRunID})
				}
				if err := opts.event(roundJournal, "auto_round", fields...); err != nil {
					return stopResult{}, err
				}
			}
			if chain.Phase == "run" {
				var summary *runner.RunSummary
				record, err := state.ReadRunRecord(cwd, state.StateDir)
				if err != nil {
					return stopResult{}, err
				}
				if record == nil || record.RunID != round.RunID {
					record = state.ReadAncestorState(cwd, round.RunID, state.StateDir)
				}
				// A run a provider outage stopped is resumed like an interrupted one:
				// its pending tasks run again (ADR 0316).
				runEnded := record != nil && truthy(record.FinishedAt) && !InterruptedStop(optText(record.StoppedEarly)) &&
					!providerPattern.MatchString(optText(record.StoppedEarly)) &&
					hasEvent(events, func(event map[string]any) bool {
						at, ok := event["at"].(string)
						return event["runId"] == round.RunID && event["type"] == "run_end" && ok && at >= *record.FinishedAt
					})
				if !runEnded {
					from := chain.BaseCommit
					if index > 0 {
						from = chain.Runs[index-1].Branch
					}
					write("round " + strconv.Itoa(index) + " · run " + round.RunID + " · from " + from + "\n")
					rc.cfg = cfg
					ran, err := executeRound(rc, chain, round, index)
					if err != nil {
						latest, readErr := state.ReadRunRecord(cwd, state.StateDir)
						if readErr != nil {
							return stopResult{}, readErr
						}
						if latest == nil || latest.RunID != round.RunID {
							latest = nil
						}
						captureTasks(round, latest, nil)
						titleReviewed(cwd, chain, round, index, latest)
						if latest != nil && exists(round.Worktree) {
							// Keep the last readable findings snapshot when a crashed run left incomplete evidence.
							_ = collectFindings(cwd, chain, round, index, selected)
						}
						round.Status = "interrupted"
						return stopResult{reason: state.EndInterrupted, detail: strPtr(err.Error())}, nil
					}
					summary = &ran
					if record, err = state.ReadRunRecord(cwd, state.StateDir); err != nil {
						return stopResult{}, err
					}
				}
				var same *state.RunRecord
				if record != nil && record.RunID == round.RunID {
					same = record
				}
				captureTasks(round, same, summary)
				titleReviewed(cwd, chain, round, index, same)
				// summary?.stoppedEarly ?? record?.stoppedEarly
				var stopped *string
				if summary != nil && summary.StoppedEarly != "" {
					stopped = strPtr(summary.StoppedEarly)
				} else if record != nil {
					stopped = record.StoppedEarly
				}
				stopRequest.Check()
				var stopReason state.EndReason
				switch {
				case aborted() || InterruptedStop(optText(stopped)):
					stopReason = state.EndInterrupted
				case providerPattern.MatchString(optText(stopped)):
					stopReason = state.EndProviderUnavailable
				case truthy(stopped):
					stopReason = state.EndRunStopped
				}
				switch stopReason {
				case state.EndInterrupted, state.EndProviderUnavailable:
					round.Status = "interrupted"
				case "":
					round.Status = "finished"
				default:
					round.Status = "stopped"
				}
				var evidenceError *string
				func() {
					// A finished worktree may have been removed before recovery.
					if !exists(round.Worktree) && git.BranchExists(cwd, round.Branch) {
						if _, err := runWorktree(cwd, round); err != nil {
							evidenceError = strPtr(err.Error())
							return
						}
					}
					if err := collectFindings(cwd, chain, round, index, selected); err != nil {
						evidenceError = strPtr(err.Error())
					}
				}()
				if stopReason != "" {
					detail := stopped
					if detail == nil {
						detail = evidenceError
					}
					return stopResult{reason: stopReason, detail: detail}, nil
				}
				limit := chainLimit(chain, index, evidenceError == nil)
				if limit != "" || evidenceError != nil {
					if limit == "" {
						limit = state.EndFollowupFailed
					}
					detail := evidenceError
					if again := stillUnfinished(chain, index); limit == state.EndStalled && len(again) > 0 && detail == nil {
						detail = strPtr("still blocked or skipped after a retry: " + strings.Join(again, ", "))
					}
					return stopResult{reason: limit, detail: detail}, nil
				}
				base, err := git.RevParse(cwd, "refs/heads/"+round.Branch)
				if err != nil {
					return stopResult{}, err
				}
				round.FollowupBase = strPtr(base)
				chain.Phase = "followup"
				chain.LastStop = nil
				if err := save(); err != nil {
					return stopResult{}, err
				}
			}

			stopRequest.Check()
			if aborted() {
				return interrupted, nil
			}
			rc.cfg = cfg
			follow, err := commitFollowup(rc, chain, round, index, selected)
			if err != nil {
				return stopResult{}, err
			}
			if follow == nil {
				return interrupted, nil
			}
			round.FollowupCommit = strPtr(follow.tip)
			if err := save(); err != nil {
				return stopResult{}, err
			}
			if !hasEvent(roundJournal.Read(), func(event map[string]any) bool {
				return event["type"] == "auto_followup" && event["chainId"] == chain.ChainID &&
					event["runId"] == round.RunID && event["commit"] == follow.tip
			}) {
				if err := opts.event(roundJournal, "auto_followup",
					journal.Field{Key: "chainId", Value: chain.ChainID}, journal.Field{Key: "runId", Value: round.RunID},
					journal.Field{Key: "open", Value: round.Open}, journal.Field{Key: "tasksPlanned", Value: follow.tasks},
					journal.Field{Key: "commit", Value: follow.tip},
				); err != nil {
					return stopResult{}, err
				}
			}
			stopRequest.Check()
			if aborted() {
				return interrupted, nil
			}
			next, err := nextRound(cwd, cfg, chain.BranchTemplate, follow.tip, round.RunID)
			if err != nil {
				return stopResult{}, err
			}
			finished := *round
			chain.Runs = append(chain.Runs, next)
			chain.Phase = "run"
			chain.LastStop = nil
			if err := save(); err != nil {
				return stopResult{}, err
			}
			clean(finished)
		}
	}
	stop, err := advance()
	if err != nil {
		reason := state.EndFollowupFailed
		if chain.Phase == "run" {
			reason = state.EndInterrupted
		}
		stop = stopResult{reason: reason, detail: strPtr(err.Error())}
	}
	stopRequest.Check()
	if aborted() {
		stop.reason = state.EndInterrupted
	}
	return end(stop.reason, stop.detail)
}

// optText is `value ?? ”`.
func optText(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
