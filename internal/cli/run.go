package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/capability"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/notify"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/process"
	"github.com/singoesdeep/kalfa/internal/runner"
	"github.com/singoesdeep/kalfa/internal/state"
)

// exitProcess is process.exit for the second Ctrl-C of a run. Tests replace
// it; nothing else calls it (ADR 0259).
var exitProcess = os.Exit

// runOptions are the parsed options of `kalfa run`.
type runOptions struct {
	config string
	plan   string
	// runID is opts.runId; hasRunID says it was given at all.
	runID    string
	hasRunID bool
	dryRun   bool
	force    bool
	fresh    bool
	verbose  bool
	jsonl    bool
	// artifacts is false only for --no-artifacts.
	artifacts bool
}

// lockedWriter serialises writes: the renderer, the signal relay and the
// prose all write to the same stream, and parallel lanes emit events from
// more than one goroutine.
type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l lockedWriter) write(text string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	writeString(l.w, text)
}

// runAction is the action of `kalfa run` (program.ts).
func runAction(ctx context.Context, env *Env, opts runOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	cwd := env.Cwd
	var mu sync.Mutex
	stdout := lockedWriter{&mu, env.Stdout}.write
	stderr := lockedWriter{&mu, env.Stderr}.write

	cfg, _, err := config.LoadConfig(cwd, opts.config)
	var p plan.Plan
	var planPath string
	if err == nil {
		p, planPath, err = config.LoadPlan(cwd, opts.plan)
	}
	if err != nil {
		var configErr *config.ConfigError
		if errors.As(err, &configErr) {
			return fail(env, configErr.Message)
		}
		return err
	}

	if opts.dryRun {
		for i, task := range plan.TopoOrder(p) {
			stdout(fmt.Sprintf("%2d. %s: %s\n", i+1, task.ID, task.Title))
		}
		stdout("\n")
		for _, line := range plan.FormatWaves(p, cfg.Policy.Parallel, "  ") {
			stdout(line + "\n")
		}
		return nil
	}

	// An interrupted run is the common case for wanting to start again, and
	// starting a *new* one instead silently redoes work already paid for.
	previous, err := state.ReadRunRecord(cwd, state.StateDir)
	if err != nil {
		var stateErr *state.StateError
		if errors.As(err, &stateErr) {
			return fail(env, stateErr.Message+"\n  "+state.RemedyFor(stateErr.Problem))
		}
		return err
	}
	resuming := opts.runID != "" && previous != nil && previous.RunID == opts.runID
	if opts.runID == "" && !opts.fresh && previous != nil && previous.FinishedAt == nil {
		done := 0
		for _, t := range previous.Tasks.Values() {
			if t.Status == state.TaskDone {
				done++
			}
		}
		return fail(env, "run "+previous.RunID+" was interrupted and never finished ("+fmt.Sprint(done)+" task(s) done).\n"+
			"  resume it:      kalfa run --run-id "+previous.RunID+"\n"+
			"  start over:     kalfa run --new\n"+
			"Starting a new run would redo work you have already paid for.")
	}
	if opts.runID == "" && previous != nil && previous.FinishedAt != nil {
		var parent *string
		if p.ParentRunID != "" {
			parent = &p.ParentRunID
		}
		stdout(freshRunNote(previous, p, parent))
	}

	runID := opts.runID
	if !opts.hasRunID {
		runID = state.MakeRunId(time.Now())
	}

	// A resumed run continues the way it started, whatever the config says
	// now. No recorded mode means an older, in-place run.
	mode := cfg.Isolation.Mode
	if resuming {
		mode = "none"
		if previous.Isolation != nil {
			mode = *previous.Isolation
		}
	}
	// Warnings before the run proper. Under --jsonl stdout is the event
	// stream and belongs to its consumer, so prose goes to stderr.
	say := stdout
	if opts.jsonl {
		say = stderr
	}
	if resuming && mode != cfg.Isolation.Mode {
		say("note: run " + runID + " was started with isolation.mode " + mode + "; resuming it that way " +
			"(the config now says " + cfg.Isolation.Mode + ").\n\n")
	}

	// Refuse to start, and tell whoever is not watching: the "run failed
	// before task execution" notification, fired before the exit.
	refuseToStart := func(message string) error {
		payload := jsstr.NewObject()
		payload.Set("event", "failed")
		payload.Set("runId", runID)
		payload.Set("goal", p.Goal)
		payload.Set("error", message)
		paths := jsstr.NewObject()
		paths.Set("tasks", "TASKS.md")
		paths.Set("blocked", "BLOCKED.md")
		paths.Set("journal", ".kalfa/journal.jsonl")
		paths.Set("adrs", "docs/adr/README.md")
		payload.Set("paths", paths)
		if warning := notify.Notify(cfg.Notify, notify.Env{Event: "failed", RunID: runID}, notifyBody(payload), cwd); warning != "" {
			stderr("kalfa: " + warning + "\n")
		}
		return fail(env, message)
	}

	if err := preflight(cwd, resuming, mode, say); err != nil {
		var pre *preflightError
		if errors.As(err, &pre) {
			return refuseToStart(pre.message)
		}
		return err
	}

	// A task no configured agent can do is refused now, not in the night. A
	// resumed run is checked the same way: the config may have changed.
	if _, err := capability.Require(ctx, cfg, env.CapabilityProbe, p); err != nil {
		return refuseToStart(err.Error())
	}

	// One run per working tree. Two would interleave commits and clobber
	// each other's state.
	lock, err := state.AcquireLock(cwd, state.AcquireOptions{RunID: runID, Command: "kalfa run", Force: opts.force})
	if err != nil {
		var lockErr *state.LockError
		if errors.As(err, &lockErr) {
			return refuseToStart(lockErr.Message)
		}
		return err
	}
	// process.once('exit', release): every way out of here.
	release := lock.Release
	defer release()

	// Where the run works. The worktree is made (or found again) only after
	// the lock is held, so two runs can never race to create it.
	workspace := runner.Workspace{Mode: "none", Repo: cwd, WorkDir: cwd, Action: "in-place"}
	if mode == "worktree" {
		prepare := runner.PrepareOptions{Repo: cwd, RunID: runID, Policy: cfg.Policy, Isolation: cfg.Isolation}
		if resuming && previous.Worktree != nil && *previous.Worktree != "" {
			prepare.RecordedPath = *previous.Worktree
		}
		workspace, err = runner.PrepareWorktree(prepare)
		if err != nil {
			var wsErr *runner.WorkspaceError
			var gitErr *git.GitError
			if errors.As(err, &wsErr) || errors.As(err, &gitErr) {
				release()
				return refuseToStart(err.Error())
			}
			return err
		}
	}

	redactor := state.NewRedactor(cfg.Observability.RedactPatterns, os.Environ())
	store, err := state.NewStateStore(cwd, runID, planPath, state.StateDir, state.StoreOptions{})
	if err != nil {
		return err
	}
	j, err := journal.New(cwd, runID, state.StateDir, redactor, nil)
	if err != nil {
		return err
	}
	var artifacts *state.ArtifactStore
	if cfg.Observability.Artifacts && opts.artifacts {
		if artifacts, err = state.NewArtifactStore(cwd, runID, redactor, state.StateDir); err != nil {
			return err
		}
	}

	var setup []string
	if workspace.Mode == "worktree" {
		if err := worktreeReady(cwd, cfg, workspace, store, j, say); err != nil {
			return err
		}
		// Setup runs in a fresh checkout, and again in one whose last setup
		// never finished. A reused worktree that was set up keeps its install.
		fresh := workspace.Action != "reused" || !truthyString(store.Run().SetupCompletedAt)
		if len(cfg.Isolation.Setup) > 0 && fresh {
			setup = cfg.Isolation.Setup
		}
	}

	// The first Ctrl-C stops after the current step; the second kills.
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	signals := make(chan os.Signal, 2)
	stopSignals := env.NotifySignals(signals)
	defer stopSignals()
	finished := make(chan struct{})
	defer close(finished)
	go func() {
		select {
		case <-signals:
		case <-finished:
			return
		}
		stdout("\n\nstopping after the current step — press Ctrl-C again to kill\n")
		cancel()
		select {
		case <-signals:
			// Agents and gates lead their own process groups on POSIX,
			// so the terminal's SIGINT no longer reaches them: end them
			// before exiting rather than leave a builder editing the
			// worktree after the user force-quit.
			process.KillAll()
			release()
			exitProcess(130)
		case <-finished:
		}
	}()

	startedAt := time.Now()
	options := runner.Options{
		Cwd: cwd, WorkDir: workspace.WorkDir, Config: cfg, Plan: p, PlanPath: planPath,
		RunID: runID, Store: store, Journal: j, Artifacts: artifacts,
		MachineProbe:     process.SystemProbe{},
		MachineGateSlots: process.NewMachineGateSlots(cfg.Policy.MachineSlots()),
		InsideGate:       process.InsideGate(),
		CapabilityProbe:  env.CapabilityProbe,
		Version:          Version,
	}
	if len(setup) > 0 {
		options.Setup = setup
		options.SetupTimeoutMs = cfg.Isolation.SetupTimeoutMs
	}
	if !opts.jsonl {
		writeRunStart(stdout, options, workspace)
	}
	options.OnEvent = createRenderer(renderOptions{verbose: opts.verbose, jsonl: opts.jsonl, write: stdout})

	// Once a `keep: false` worktree is gone, its files are only on the branch.
	worktreeRemoved := false
	// For people a command to run; for the notify payload a git object name.
	inWork := func(rel string, human bool) string {
		switch {
		case workspace.Mode != "worktree":
			return rel
		case worktreeRemoved:
			prefix := ""
			if human {
				prefix = "git show "
			}
			return prefix + workspace.Branch + ":" + rel
		default:
			return filepath.Join(workspace.WorkDir, rel)
		}
	}

	// The terminal-state notification, fired once, on every way out of here.
	announce := func(event, errText string, hasErr bool) {
		record := store.Run()
		counts := store.Counts()
		countsObj := jsstr.NewObject()
		for _, status := range state.TaskStatuses {
			countsObj.Set(string(status), counts[status])
		}
		costUsd := store.TotalCostUsd()
		payload := jsstr.NewObject()
		payload.Set("event", event)
		payload.Set("runId", runID)
		branch := ""
		if truthyString(record.Branch) {
			branch = *record.Branch
			payload.Set("branch", branch)
		}
		payload.Set("goal", p.Goal)
		payload.Set("counts", countsObj)
		if n := record.ReviewedCount(); n > 0 {
			payload.Set("reviewedNotTested", n)
		}
		payload.Set("costUsd", costUsd)
		if record.CostIncomplete != nil && *record.CostIncomplete {
			payload.Set("costIncomplete", true)
		}
		if record.CostEstimated != nil && *record.CostEstimated {
			payload.Set("costEstimated", true)
		}
		if truthyString(record.StoppedEarly) {
			payload.Set("stoppedEarly", *record.StoppedEarly)
		}
		worktree := ""
		if workspace.Mode == "worktree" {
			worktree = workspace.WorkDir
			payload.Set("worktree", worktree)
		}
		// The board, the report and the decisions are in the work dir; the
		// journal and the evidence stay in this checkout's `.kalfa/`.
		paths := jsstr.NewObject()
		paths.Set("tasks", inWork("TASKS.md", false))
		paths.Set("blocked", inWork("BLOCKED.md", false))
		paths.Set("journal", ".kalfa/journal.jsonl")
		paths.Set("adrs", inWork("docs/adr/README.md", false))
		runDir := ""
		if truthyString(record.RunDir) {
			runDir = *record.RunDir
			paths.Set("runDir", runDir)
		}
		payload.Set("paths", paths)
		if hasErr {
			payload.Set("error", errText)
		}
		warning := notify.Notify(cfg.Notify, notify.Env{
			Event: event, RunID: runID, Branch: branch, RunDir: runDir, Worktree: worktree,
			Done: counts[state.TaskDone], Blocked: counts[state.TaskBlocked], Skipped: counts[state.TaskSkipped],
			CostUsd: costUsd,
		}, notifyBody(payload), cwd)
		if warning != "" {
			stderr("kalfa: " + warning + "\n")
		}
	}

	summary, err := runner.New(withTestInvoker(options)).Run(runCtx)
	release()
	if err != nil {
		// The run died mid-flight. Whoever is asleep still needs telling.
		announce("failed", err.Error(), true)
		return err
	}
	counts := summary.Counts
	providerUnavailable := strings.HasPrefix(summary.StoppedEarly, agents.ProviderUnavailablePrefix)

	// `running` after the run has ended means interrupted in a parallel
	// lane: unfinished, and restarted by a resume — not a clean finish.
	needsYou := counts[state.TaskBlocked] > 0 || counts[state.TaskSkipped] > 0 || counts[state.TaskRunning] > 0

	// In --jsonl mode stdout belongs to the consumer; the human summary goes
	// to stderr rather than corrupting the stream with prose.
	out := say

	writeRunTotals(out, summary, store.Run(), startedAt, time.Now())
	// keep: false removes the directory, never the branch, and only here —
	// after a run that ended on its own.
	if workspace.Mode == "worktree" && !cfg.Isolation.Keep && !providerUnavailable {
		if warning := runner.RemoveRunWorktree(cwd, workspace.WorkDir); warning != "" {
			out("kalfa: " + warning + "\n")
		} else {
			worktreeRemoved = true
		}
	}

	if workspace.Mode == "worktree" {
		for _, line := range runner.ReviewHints(store.Run(), runner.ReviewHintsOptions{}) {
			out(line + "\n")
		}
	} else if summary.Branch != "" {
		out("branch " + summary.Branch + "\n")
	}
	if summary.StoppedEarly != "" && !providerUnavailable {
		out("stopped early: " + summary.StoppedEarly + "\n")
	}
	if needsYou {
		out("read " + inWork("BLOCKED.md", true) + " for what needs you\n")
	}
	out("read " + inWork("docs/adr/README.md", true) + " for what it decided instead of asking\n")
	if artifacts != nil {
		out("every attempt's full evidence is in " + artifacts.Rel(artifacts.Dir) + "/artifacts/\n")
	}
	var result error
	if providerUnavailable || needsYou {
		out("resume with: kalfa run --run-id " + runID + "\n")
		code := 2
		if providerUnavailable {
			code = 1
		}
		result = &ExitError{Code: code}
	}

	switch {
	case providerUnavailable:
		announce("failed", "", false)
	case needsYou:
		announce("blocked", "", false)
	default:
		announce("completed", "", false)
	}
	return result
}

// worktreeReady records the worktree the moment it exists, before setup or
// any task can fail — a resume finds it through this, and only through
// this — then says what is worth saying about it.
func worktreeReady(cwd string, cfg config.Config, workspace runner.Workspace, store *state.StateStore,
	j *journal.Journal, say func(string)) error {
	startBranch, err := git.CurrentBranch(cwd)
	if err != nil {
		return err
	}
	isolation, worktree := "worktree", workspace.WorkDir
	meta := state.RunMeta{Isolation: &isolation, Worktree: &worktree}
	if !truthyString(store.Run().BaseCommit) {
		head, err := git.HeadSha(cwd)
		if err != nil {
			return err
		}
		meta.BaseCommit = &head
	}
	if !truthyString(store.Run().BaseBranch) && startBranch != "HEAD" {
		meta.BaseBranch = &startBranch
	}
	if err := store.SetRunMeta(meta); err != nil {
		return err
	}
	if err := j.Event("worktree_ready",
		journal.Field{Key: "action", Value: workspace.Action},
		journal.Field{Key: "worktree", Value: workspace.WorkDir},
		journal.Field{Key: "branch", Value: workspace.Branch},
	); err != nil {
		return err
	}

	// Shared with `kalfa auto`, which prints the same warning per invocation.
	if missing := runner.SetupWarning(cfg.Isolation.Setup, workspace.WorkDir); missing != "" {
		say(missing)
	}
	inside, err := runner.IsInside(cwd, workspace.WorkDir)
	if err != nil {
		return err
	}
	if inside {
		say("warning: the worktree is inside the repository (" + workspace.WorkDir + "). Your own test\n" +
			"runner, type checker and linter may pick up this second copy. Point isolation.dir\n" +
			"outside the repository.\n\n")
	}
	return nil
}

// truthyString is a JavaScript truthiness test of an optional string.
func truthyString(s *string) bool { return s != nil && *s != "" }

// notifyBody is JSON.stringify(payload, null, 2).
func notifyBody(payload *jsstr.Object) string {
	text, err := jsstr.StringifyIndent([]byte(jsstr.Encode(payload)), "  ")
	if err != nil {
		// Encode always writes valid JSON.
		panic(err)
	}
	return text
}

// preflightError is PreflightError: a reason not to start the run at all.
type preflightError struct{ message string }

func (e *preflightError) Error() string { return e.message }

// preflight is everything that must be true before an unattended run
// starts.
//
// The dirty-tree rule is relaxed when resuming: a run killed mid-task leaves
// that task's work in the tree by design, so it is reported rather than
// refused. Kalfa's own state directory is claimed before the check, so its
// own operator logs never count as the user's dirty tree. A worktree starts
// from HEAD, so in that mode uncommitted work is only warned about.
func preflight(cwd string, resuming bool, mode string, say func(string)) error {
	if !git.IsRepo(cwd) {
		return &preflightError{"not a git repository — kalfa relies on git for commits and rollback"}
	}
	if !git.HasCommits(cwd) {
		return &preflightError{"this repository has no commits yet — make an initial commit first"}
	}
	if _, err := state.EnsureStateDir(cwd, state.StateDir); err != nil {
		return err
	}

	changes, err := runner.UncommittedChanges(cwd)
	if err != nil {
		return err
	}
	if len(changes) == 0 {
		return nil
	}
	if mode == "worktree" {
		say(runner.UncommittedWarning(changes))
		return nil
	}

	lines := make([]string, 0, len(changes))
	for _, c := range changes {
		lines = append(lines, git.FormatStatusLine(c))
	}
	if len(lines) > 10 {
		lines = lines[:10]
	}
	if !resuming {
		indented := make([]string, len(lines))
		for i, l := range lines {
			indented[i] = "  " + l
		}
		return &preflightError{"working tree is dirty — commit or stash first, so kalfa can tell its own work from yours:\n" +
			strings.Join(indented, "\n")}
	}
	var b strings.Builder
	b.WriteString("resuming with uncommitted work in the tree — treating it as the interrupted task's:\n")
	for _, l := range lines {
		b.WriteString("  " + l + "\n")
	}
	b.WriteString("\n")
	say(b.String())
	return nil
}
