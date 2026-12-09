package auto

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/followup"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/planning"
	"github.com/singoesdeep/kalfa/internal/runner"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

// Ported from tests/auto.test.ts, lines 561-1240: resuming a chain, and the
// writes refused through linked directories. No case in this range asserts
// on showStatus or watchRun output.

// none is options(() => []).
func none(runner.Options) []finding { return nil }

// chainFile is join(cwd, '.kalfa', 'auto', `${chainId}.json`).
func (f *fixture) chainFile(chainID string) string {
	return filepath.Join(f.cwd, ".kalfa", "auto", chainID+".json")
}

// editJSON is JSON.parse(read(file)), edit, then
// writeFileSync(file, JSON.stringify(saved)). Numbers keep their text.
func (f *fixture) editJSON(file string, edit func(saved map[string]any)) {
	f.t.Helper()
	decoder := json.NewDecoder(bytes.NewReader([]byte(f.read(file))))
	decoder.UseNumber()
	var saved map[string]any
	if err := decoder.Decode(&saved); err != nil {
		f.t.Fatal(err)
	}
	edit(saved)
	text, err := json.Marshal(saved)
	if err != nil {
		f.t.Fatal(err)
	}
	f.writeFile(file, string(text))
}

// stripChainPlan deletes the saved plan of a chain and returns it.
func (f *fixture) stripChainPlan(chainID string) any {
	f.t.Helper()
	var original any
	f.editJSON(f.chainFile(chainID), func(saved map[string]any) {
		p, ok := saved["plan"]
		if !ok {
			f.t.Fatal("the chain has no saved plan")
		}
		original = p
		delete(saved, "plan")
	})
	return original
}

// record is readRunRecord(cwd).
func (f *fixture) record() *state.RunRecord {
	f.t.Helper()
	record, err := state.ReadRunRecord(f.cwd, state.StateDir)
	if err != nil {
		f.t.Fatal(err)
	}
	return record
}

// chainByID is readChains(cwd).find((c) => c.chainId === chainID).
func (f *fixture) chainByID(chainID string) *state.ChainState {
	f.t.Helper()
	chains, err := state.ReadChains(f.cwd, state.StateDir)
	if err != nil {
		f.t.Fatal(err)
	}
	for i := range chains {
		if chains[i].ChainID == chainID {
			return &chains[i]
		}
	}
	return nil
}

// task is record.tasks[id], nil when absent.
func task(record *state.RunRecord, id string) *state.TaskRecord {
	if record == nil {
		return nil
	}
	rec, ok := record.Tasks.Get(id)
	if !ok {
		return nil
	}
	return rec
}

func taskStatus(record *state.RunRecord, id string) state.TaskStatus {
	if rec := task(record, id); rec != nil {
		return rec.Status
	}
	return ""
}

func planTaskIDs(p *plan.Plan) []string {
	if p == nil {
		return nil
	}
	ids := []string{}
	for _, task := range p.Tasks {
		ids = append(ids, task.ID)
	}
	return ids
}

// eventIs is event.type === typ && event.taskId === taskID (taskID "" for
// any).
func eventIs(event runner.Event, typ, taskID string) bool {
	if event.Type != typ {
		return false
	}
	if taskID == "" {
		return true
	}
	id, _ := event.Get("taskId")
	return id == taskID
}

// abortOn runs opts with a fresh AbortController that aborts on the first
// runner event match accepts, as onEvent: (event) => { if (...)
// controller.abort(); } does. The TypeScript abort reaches the runner's
// signal synchronously; the watch follows ctx on another goroutine, so the
// callback waits until the runner's own context is done (ADR 0238).
func abortOn(t *testing.T, opts Options, match func(runner.Event) bool) AutoSummary {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	var runCtx context.Context
	base := opts.Run
	opts.Run = func(c context.Context, run runner.Options) (runner.RunSummary, error) {
		mu.Lock()
		runCtx = c
		mu.Unlock()
		return base(c, run)
	}
	opts.OnEvent = func(event runner.Event) {
		if !match(event) {
			return
		}
		cancel()
		mu.Lock()
		c := runCtx
		mu.Unlock()
		if c != nil {
			<-c.Done()
		}
	}
	result, err := RunAutopilot(ctx, opts)
	if err != nil {
		t.Fatalf("RunAutopilot: %v", err)
	}
	return result
}

// pauseAfterT1 is pauseAfterT1(opts) of the TypeScript tests.
func pauseAfterT1(t *testing.T, opts Options) AutoSummary {
	t.Helper()
	paused := abortOn(t, opts, func(event runner.Event) bool { return eventIs(event, "task_done", "T1") })
	if paused.Reason != state.EndInterrupted {
		t.Fatalf("paused reason = %s (detail %s)", paused.Reason, optText(paused.Detail))
	}
	return paused
}

// pauseInFollowup runs opts with a follow-up that aborts once its output is
// written, before the follow-up commit.
func pauseInFollowup(t *testing.T, opts Options) AutoSummary {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opts.Followup = func(args followup.FollowupOptions) (int, error) {
		code, err := followup.Followup(args)
		cancel()
		return code, err
	}
	paused, err := RunAutopilot(ctx, opts)
	if err != nil {
		t.Fatalf("RunAutopilot: %v", err)
	}
	return paused
}

func resuming(opts Options) Options {
	opts.Resume = true
	return opts
}

func wantChainResult(t *testing.T, result AutoSummary, chainID string, reason state.EndReason) {
	t.Helper()
	if result.ChainID != chainID || result.Reason != reason {
		t.Fatalf("result = {chainId %s, reason %s}, want {chainId %s, reason %s} (detail %s)",
			result.ChainID, result.Reason, chainID, reason, optText(result.Detail))
	}
}

// fixturesRoot is resolve(sep, 'kalfa-fixtures'): on Windows, under the
// current drive's root.
func fixturesRoot(t *testing.T, parts ...string) string {
	t.Helper()
	root, err := filepath.Abs(string(filepath.Separator))
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(append([]string{root, "kalfa-fixtures"}, parts...)...)
}

var (
	winExpandingTest = regexp.MustCompile("[$`%!\"‘-„]")
	winSpaceTest     = regexp.MustCompile(`[ \t]`)
	winMetaTest      = regexp.MustCompile(`[\^&|<>()]`)
	winPlainTest     = regexp.MustCompile(`^[A-Za-z0-9_.:\\/-]+$`)
	posixPlainTest   = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)
)

// expectPlanArgument is the recovery for a current round zero whose custom
// plan path is path, which holds the inherited temporary directory. The
// command ends with --plan and the exact path: bare when it holds only
// characters the platform's shells take literally (on POSIX that includes
// @, %, +, = and ,), otherwise in the platform's quotes. On Windows, a path
// no shell takes literally gets the snapshot edit instead (ADRs 0112, 0115).
func expectPlanArgument(t *testing.T, detail *string, runID, path, cwdPath string) {
	t.Helper()
	windows := runtime.GOOS == "windows"
	if windows && (winExpandingTest.MatchString(path) || (!winSpaceTest.MatchString(path) && winMetaTest.MatchString(path))) {
		file := filepath.Join(cwdPath, ".kalfa", "auto", runID+".json")
		if strings.Contains(optText(detail), "--plan") {
			t.Fatalf("detail %q names --plan", optText(detail))
		}
		wantContains(t, optText(detail), `put that plan in the "plan" field of `+file+`, then run kalfa auto --resume`)
		return
	}
	plain := posixPlainTest
	quoted := "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
	if windows {
		plain = winPlainTest
		quoted = `"` + path + `"`
	}
	literal := quoted
	if plain.MatchString(path) {
		literal = path
	}
	expected := "kalfa run --run-id " + runID + " --plan " + literal
	if detail == nil || !strings.HasSuffix(*detail, expected) {
		t.Fatalf("detail %q does not end with %q", optText(detail), expected)
	}
}

// namesCustomPlan is namesCustomPlan of the TypeScript tests.
func namesCustomPlan(t *testing.T, f *fixture) {
	t.Helper()
	custom := filepath.Join(f.cwd, "plans", "custom.json")
	f.writePlan("T1", "T2")
	f.writeFile(custom, f.read(filepath.Join(f.cwd, "kalfa.plan.json")))
	opts := f.options(none, overrides{}, true, nil)
	start := opts
	start.PlanPath = "plans/custom.json"
	paused := pauseAfterT1(t, start)
	f.stripChainPlan(paused.ChainID)

	resumed := run(t, resuming(opts))
	if resumed.Reason != state.EndInterrupted {
		t.Fatalf("reason = %s", resumed.Reason)
	}
	wantContains(t, optText(resumed.Detail), "has no saved copy of its initial plan")
	expectPlanArgument(t, resumed.Detail, paused.ChainID, custom, f.cwd)
}

// moveRepository moves the checkout to dir and makes it the fixture's cwd.
func moveRepository(t *testing.T, f *fixture, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(f.cwd, dir); err != nil {
		t.Fatal(err)
	}
	f.cwd = dir
}

// customPlanRoundZero pauses a legacy chain whose current round zero started
// from the plan at relative (under cwd), and strips its saved plan. It
// returns the options, the paused chain and the plan's absolute path.
func customPlanRoundZero(t *testing.T, f *fixture, relative string) (Options, AutoSummary, string) {
	t.Helper()
	custom := filepath.Join(f.cwd, filepath.FromSlash(relative))
	f.writePlan("T1", "T2")
	f.writeFile(custom, f.read(filepath.Join(f.cwd, "kalfa.plan.json")))
	opts := f.options(none, overrides{}, true, nil)
	start := opts
	start.PlanPath = relative
	paused := pauseAfterT1(t, start)
	f.stripChainPlan(paused.ChainID)
	return opts, paused, custom
}

// recordPlanPath points the chain's recorded plan path at fixed, after
// checking it recorded want.
func recordPlanPath(t *testing.T, f *fixture, chainID, want, fixed string) {
	t.Helper()
	f.editJSON(f.chainFile(chainID), func(saved map[string]any) {
		if saved["planPath"] != want {
			t.Fatalf("planPath = %v, want %s", saved["planPath"], want)
		}
		saved["planPath"] = fixed
	})
}

// describe('autopilot'), the resume cases.
func TestAutopilotResume(t *testing.T) {
	t.Parallel()

	t.Run("resumes after output was written but before the follow-up commit", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		opts := f.options(nil, overrides{}, true, nil)
		paused := pauseInFollowup(t, opts)
		first := f.chain().Runs[0]
		if paused.Reason != state.EndInterrupted {
			t.Fatalf("reason = %s (detail %s)", paused.Reason, optText(paused.Detail))
		}
		if report := f.report(paused); !strings.HasPrefix(report, "# interrupted") {
			t.Fatalf("report = %q", report)
		}
		if phase := f.chain().Phase; phase != "followup" {
			t.Fatalf("phase = %s", phase)
		}
		if !exists(filepath.Join(first.Worktree, "kalfa.plan.json")) {
			t.Fatal("the follow-up plan was not written")
		}
		if subject := f.git("log", "-1", "--format=%s", first.Branch); strings.Contains(subject, "follow up review") {
			t.Fatalf("subject = %q", subject)
		}
		resume := resuming(opts)
		resume.Run = func(ctx context.Context, run runner.Options) (runner.RunSummary, error) {
			if run.Plan.ParentRunID != first.RunID {
				t.Errorf("parentRunId = %q, want %q", run.Plan.ParentRunID, first.RunID)
			}
			return opts.Run(ctx, run)
		}
		resumed := run(t, resume)
		wantChainResult(t, resumed, paused.ChainID, state.EndConverged)
		if resumed.Rounds != 1 {
			t.Fatalf("rounds = %d", resumed.Rounds)
		}
		if subject := f.git("log", "-1", "--format=%s", first.Branch); subject != "kalfa: follow up review findings of run "+first.RunID {
			t.Fatalf("subject = %q", subject)
		}
	})

	t.Run("settles a worktree once when resuming a follow-up that recorded no stop", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		opts := f.options(nil, overrides{isolation: map[string]any{"keep": false}}, true, nil)
		paused := pauseInFollowup(t, opts)
		first := f.chain().Runs[0]
		if phase := f.chain().Phase; phase != "followup" {
			t.Fatalf("phase = %s", phase)
		}
		// Simulate a process that died before recording its stop.
		f.editJSON(f.chainFile(paused.ChainID), func(saved map[string]any) { delete(saved, "lastStop") })

		type settlement struct {
			runID string
			kept  bool
		}
		var settled []settlement
		resume := resuming(opts)
		resume.OnWorktreeSettled = func(runID string, kept bool) { settled = append(settled, settlement{runID, kept}) }
		resumed := run(t, resume)
		wantChainResult(t, resumed, paused.ChainID, state.EndConverged)
		if resumed.Rounds != 1 {
			t.Fatalf("rounds = %d", resumed.Rounds)
		}
		if exists(first.Worktree) {
			t.Fatal("the first worktree still exists")
		}
		var firsts []settlement
		for _, s := range settled {
			if s.runID == first.RunID {
				firsts = append(firsts, s)
			}
		}
		if !reflect.DeepEqual(firsts, []settlement{{first.RunID, false}}) {
			t.Fatalf("settled = %v", settled)
		}
		if len(settled) != 2 {
			t.Fatalf("settled = %v", settled)
		}
	})

	t.Run("settles a resumed follow-up round once when its settlement callback stops the invocation", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		opts := f.options(nil, overrides{isolation: map[string]any{"keep": false}}, true, nil)
		paused := pauseInFollowup(t, opts)
		first := f.chain().Runs[0]
		if paused.Reason != state.EndInterrupted {
			t.Fatalf("reason = %s (detail %s)", paused.Reason, optText(paused.Detail))
		}
		if phase := f.chain().Phase; phase != "followup" {
			t.Fatalf("phase = %s", phase)
		}

		ctx, stop := context.WithCancel(context.Background())
		defer stop()
		type settlement struct {
			runID string
			kept  bool
		}
		var settled []settlement
		resume := resuming(opts)
		resume.OnWorktreeSettled = func(runID string, kept bool) {
			settled = append(settled, settlement{runID, kept})
			stop()
		}
		resumed, err := RunAutopilot(ctx, resume)
		if err != nil {
			t.Fatal(err)
		}
		wantChainResult(t, resumed, paused.ChainID, state.EndInterrupted)
		chain := f.chain()
		if len(chain.Runs) != 2 {
			t.Fatalf("runs = %d", len(chain.Runs))
		}
		if branches := f.git("branch", "--list", chain.Runs[1].Branch); branches != "" {
			t.Fatalf("branch %s exists: %q", chain.Runs[1].Branch, branches)
		}
		if exists(first.Worktree) {
			t.Fatal("the first worktree still exists")
		}
		if !reflect.DeepEqual(settled, []settlement{{first.RunID, false}}) {
			t.Fatalf("settled = %v", settled)
		}
	})

	t.Run("uses the completed run when interruption precedes the follow-up checkpoint", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		opts := f.options(nil, overrides{}, true, nil)
		paused := abortOn(t, opts, func(event runner.Event) bool { return eventIs(event, "run_end", "") })
		if paused.Reason != state.EndInterrupted {
			t.Fatalf("reason = %s (detail %s)", paused.Reason, optText(paused.Detail))
		}
		if phase := f.chain().Phase; phase != "run" {
			t.Fatalf("phase = %s", phase)
		}
		if record := f.record(); record == nil || !truthy(record.FinishedAt) {
			t.Fatal("the run did not finish")
		}
		resume := resuming(opts)
		resume.Run = func(ctx context.Context, run runner.Options) (runner.RunSummary, error) {
			if run.Plan.ParentRunID != paused.ChainID {
				t.Errorf("parentRunId = %q, want %q", run.Plan.ParentRunID, paused.ChainID)
			}
			return opts.Run(ctx, run)
		}
		resumed := run(t, resume)
		wantChainResult(t, resumed, paused.ChainID, state.EndConverged)
		if resumed.Rounds != 1 {
			t.Fatalf("rounds = %d", resumed.Rounds)
		}
	})

	t.Run("resumes the interrupted run in place and preserves its completed task", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.writePlan("T1", "T2")
		opts := f.options(none, overrides{}, true, nil)
		paused := pauseAfterT1(t, opts)
		first := f.record()
		if paused.Reason != state.EndInterrupted {
			t.Fatalf("reason = %s", paused.Reason)
		}
		if taskStatus(first, "T1") != state.TaskDone {
			t.Fatalf("T1 = %s", taskStatus(first, "T1"))
		}
		if taskStatus(first, "T2") == state.TaskDone {
			t.Fatal("T2 is done")
		}

		// Which task each builder invocation of the resume belongs to: the
		// runner runs one task at a time and starts each attempt with
		// attempt_start.
		var mu sync.Mutex
		current := ""
		builds := map[string]int{}
		f.onBuild = func() {
			mu.Lock()
			defer mu.Unlock()
			builds[current]++
		}
		resume := resuming(opts)
		resume.OnEvent = func(event runner.Event) {
			if event.Type == "attempt_start" {
				id, _ := event.Get("taskId")
				mu.Lock()
				current, _ = id.(string)
				mu.Unlock()
			}
		}
		resumed := run(t, resume)
		finished := f.record()
		wantChainResult(t, resumed, paused.ChainID, state.EndConverged)
		if resumed.Rounds != 0 {
			t.Fatalf("rounds = %d", resumed.Rounds)
		}
		if finished.RunID != first.RunID {
			t.Fatalf("runId = %s, want %s", finished.RunID, first.RunID)
		}
		if optText(task(finished, "T1").Commit) != optText(task(first, "T1").Commit) || task(first, "T1").Commit == nil {
			t.Fatalf("T1 commit = %s, want %s", optText(task(finished, "T1").Commit), optText(task(first, "T1").Commit))
		}
		if taskStatus(finished, "T2") != state.TaskDone {
			t.Fatalf("T2 = %s", taskStatus(finished, "T2"))
		}
		if finished.StoppedEarly != nil {
			t.Fatalf("stoppedEarly = %s", *finished.StoppedEarly)
		}
		mu.Lock()
		defer mu.Unlock()
		if builds["T1"] != 0 || builds["T2"] == 0 {
			t.Fatalf("builder invocations on resume = %v", builds)
		}
	})

	// it.each([...])('prints a resume line, not the previous end, when resuming with %s')
	for _, c := range []struct {
		title   string
		crashed bool
		reason  string
	}{
		{"prints a resume line, not the previous end, when resuming with an explicit lastStop", false, "interrupted"},
		{"prints a resume line, not the previous end, when resuming with no lastStop and the round running", true,
			"the previous invocation exited before recording a stop"},
	} {
		t.Run(c.title, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.writePlan("T1", "T2")
			inbox := filepath.Join(f.root, "inbox.jsonl")
			hook := filepath.Join(f.root, "notify.cjs")
			f.writeFile(hook, "const fs = require('node:fs'); fs.appendFileSync("+jsstr.Encode(inbox)+
				", JSON.stringify(JSON.parse(fs.readFileSync(0, 'utf8'))) + '\\n');")
			opts := f.options(none, overrides{notify: map[string]any{"command": `node "` + hook + `"`}}, true, nil)
			paused := pauseAfterT1(t, opts)
			if chain := f.chain(); chain.Phase != "run" || optText(chain.LastStop) != "interrupted" {
				t.Fatalf("chain = {phase %s, lastStop %s}", chain.Phase, optText(chain.LastStop))
			}
			if c.crashed {
				// Simulate a process that died mid-round before recording its stop.
				f.editJSON(f.chainFile(paused.ChainID), func(saved map[string]any) {
					delete(saved, "lastStop")
					saved["runs"].([]any)[0].(map[string]any)["status"] = "running"
				})
			}
			if err := os.RemoveAll(inbox); err != nil {
				t.Fatal(err)
			}

			var mu sync.Mutex
			var log []string
			resume := resuming(opts)
			resume.Write = func(message string) {
				mu.Lock()
				defer mu.Unlock()
				log = append(log, message)
			}
			resume.OnChainEvent = func(event map[string]any) {
				mu.Lock()
				defer mu.Unlock()
				log = append(log, "event:"+event["type"].(string))
			}
			resumed := run(t, resume)
			mu.Lock()
			defer mu.Unlock()
			wantChainResult(t, resumed, paused.ChainID, state.EndConverged)
			if resumed.Rounds != 0 {
				t.Fatalf("rounds = %d", resumed.Rounds)
			}
			resumeLine := "resuming chain " + paused.ChainID + " at round 0 (run), last stopped: " + c.reason + "\n"
			count := func(line string) int {
				n := 0
				for _, l := range log {
					if l == line {
						n++
					}
				}
				return n
			}
			if count(resumeLine) != 1 {
				t.Fatalf("log = %q", log)
			}
			roundStart := slices.IndexFunc(log, func(line string) bool { return strings.HasPrefix(line, "round 0 · run ") })
			if roundStart <= slices.Index(log, resumeLine) {
				t.Fatalf("log = %q", log)
			}
			beforeRound := log[:roundStart]
			if slices.Contains(beforeRound, "event:auto_end") {
				t.Fatalf("auto_end before the round: %q", log)
			}
			joined := strings.Join(beforeRound, "")
			if strings.Contains(joined, "Autopilot report:") || strings.Contains(joined, "exited before recording a stop.") {
				t.Fatalf("the previous end was printed: %q", log)
			}
			if count("event:auto_end") != 1 {
				t.Fatalf("log = %q", log)
			}
			if slices.Index(log, "event:auto_end") <= roundStart {
				t.Fatalf("log = %q", log)
			}
			var ends []map[string]any
			for _, line := range strings.Split(strings.TrimSpace(f.read(inbox)), "\n") {
				var event map[string]any
				if err := json.Unmarshal([]byte(line), &event); err != nil {
					t.Fatal(err)
				}
				if event["event"] == "auto_end" {
					ends = append(ends, event)
				}
			}
			if len(ends) != 1 || ends[0]["chainId"] != paused.ChainID || ends[0]["reason"] != "converged" {
				t.Fatalf("auto_end notifications = %v", ends)
			}
		})
	}

	t.Run("resumes a run interrupted during its final task even when that task blocks on abort", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		opts := f.options(none, overrides{policy: map[string]any{"max_attempts": 1}}, true, nil)
		pause := opts
		pause.Run = func(runCtx context.Context, run runner.Options) (runner.RunSummary, error) {
			run.MakeInvoker = func(string) agents.Invoker {
				return stub(func(string, agents.InvokeOptions) types.AgentRun {
					cancel()
					// controller.abort() aborts the run's signal synchronously in
					// the TypeScript; the watch follows ctx on another goroutine.
					<-runCtx.Done()
					result := agentResult("aborted", 0.01)
					result.Ok = false
					return result
				})
			}
			return runner.New(run).Run(runCtx)
		}
		paused, err := RunAutopilot(ctx, pause)
		if err != nil {
			t.Fatal(err)
		}
		if paused.Reason != state.EndInterrupted {
			t.Fatalf("reason = %s (detail %s)", paused.Reason, optText(paused.Detail))
		}
		if stopped := optText(f.record().StoppedEarly); stopped != "aborted by user" {
			t.Fatalf("stoppedEarly = %q", stopped)
		}
		resumed := run(t, resuming(opts))
		wantChainResult(t, resumed, paused.ChainID, state.EndConverged)
		if resumed.Rounds != 0 {
			t.Fatalf("rounds = %d", resumed.Rounds)
		}
		if status := taskStatus(f.record(), "T1"); status != state.TaskDone {
			t.Fatalf("T1 = %s", status)
		}
	})

	t.Run("resumes an archived interrupted round after a separate run finishes", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.writePlan("T1", "T2")
		opts := f.options(none, overrides{}, true, nil)
		paused := pauseAfterT1(t, opts)
		first := f.record()
		if paused.Reason != state.EndInterrupted {
			t.Fatalf("reason = %s", paused.Reason)
		}
		if first.FinishedAt == nil || optText(first.StoppedEarly) != "aborted by user" {
			t.Fatalf("first = {finishedAt %v, stoppedEarly %q}", first.FinishedAt, optText(first.StoppedEarly))
		}
		if taskStatus(first, "T1") != state.TaskDone {
			t.Fatalf("T1 = %s", taskStatus(first, "T1"))
		}
		if n := len(task(first, "T1").Attempts); n != 1 {
			t.Fatalf("T1 attempts = %d", n)
		}
		if taskStatus(first, "T2") == state.TaskDone {
			t.Fatal("T2 is done")
		}
		firstState := f.read(filepath.Join(f.cwd, ".kalfa", "state.json"))

		// The intervening run uses a different plan at the same path.
		f.writePlan("X1")
		separate := run(t, f.options(none, overrides{}, true, nil))
		separateRecord := f.record()
		separateState := f.read(filepath.Join(f.cwd, ".kalfa", "state.json"))
		wantChainResult(t, separate, separateRecord.RunID, state.EndConverged)
		if separateRecord.RunID == first.RunID {
			t.Fatal("the separate run reused the first run id")
		}
		if got := f.read(filepath.Join(f.cwd, ".kalfa", "runs", first.RunID, "state.json")); got != firstState {
			t.Fatalf("archived state = %q, want %q", got, firstState)
		}

		resumed := run(t, resuming(opts))
		finished := f.record()
		wantChainResult(t, resumed, paused.ChainID, state.EndConverged)
		if resumed.CostUsd != 0.02 {
			t.Fatalf("costUsd = %v", resumed.CostUsd)
		}
		if finished.RunID != first.RunID {
			t.Fatalf("runId = %s, want %s", finished.RunID, first.RunID)
		}
		if !reflect.DeepEqual(task(finished, "T1"), task(first, "T1")) {
			t.Fatalf("T1 = %+v, want %+v", task(finished, "T1"), task(first, "T1"))
		}
		if taskStatus(finished, "T2") != state.TaskDone {
			t.Fatalf("T2 = %s", taskStatus(finished, "T2"))
		}
		if task(finished, "X1") != nil {
			t.Fatal("X1 is in the resumed run")
		}
		wantContains(t, f.git("log", "--format=%s", f.chainByID(paused.ChainID).Runs[0].Branch), "T2: Build T2")
		if got := f.read(filepath.Join(f.cwd, ".kalfa", "runs", separateRecord.RunID, "state.json")); got != separateState {
			t.Fatalf("separate state = %q, want %q", got, separateState)
		}
	})

	t.Run("refuses to resume a started round zero whose chain has no saved plan", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.writePlan("T1", "T2")
		opts := f.options(none, overrides{}, true, nil)
		paused := pauseAfterT1(t, opts)
		var planPath string
		f.editJSON(f.chainFile(paused.ChainID), func(saved map[string]any) {
			if _, ok := saved["plan"]; !ok {
				t.Fatal("the chain has no saved plan")
			}
			planPath, _ = saved["planPath"].(string)
			delete(saved, "plan")
		})
		f.writePlan("X1")

		resumed := run(t, resuming(opts))
		if resumed.Reason != state.EndInterrupted {
			t.Fatalf("reason = %s", resumed.Reason)
		}
		wantContains(t, optText(resumed.Detail), "has no saved copy of its initial plan")
		// The whole message, as missingPlanMessage words it for a current
		// round zero started from kalfa.plan.json.
		want := "autopilot chain " + paused.ChainID + " has no saved copy of its initial plan, and " + planPath +
			" may no longer be the plan run " + paused.ChainID + " started with; once that plan is restored there," +
			" resume the run with kalfa run --run-id " + paused.ChainID
		if got := optText(resumed.Detail); got != want {
			t.Fatalf("detail = %q, want %q", got, want)
		}
		if task(f.record(), "X1") != nil {
			t.Fatal("X1 is in the run")
		}
		if taskStatus(f.record(), "T2") == state.TaskDone {
			t.Fatal("T2 is done")
		}
	})

	t.Run("resumes a legacy chain interrupted after a replan from the round's revision-zero plan", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.writePlan("T1", "T2")
		var original map[string]any
		if err := json.Unmarshal([]byte(f.read(filepath.Join(f.cwd, "kalfa.plan.json"))), &original); err != nil {
			t.Fatal(err)
		}
		opts := f.options(none, overrides{}, true, nil)
		paused := pauseAfterT1(t, opts)
		first := f.record()
		if taskStatus(first, "T1") != state.TaskDone {
			t.Fatalf("T1 = %s", taskStatus(first, "T1"))
		}

		// The replanner's on-disk result: revision zero, the active revision, and the record pointing at it.
		runDir := filepath.Join(f.cwd, ".kalfa", "runs", first.RunID)
		if err := os.MkdirAll(runDir, 0o755); err != nil {
			t.Fatal(err)
		}
		parse := func(raw map[string]any) plan.Plan {
			p, issues := plan.ParsePlan(raw)
			if len(issues) > 0 {
				t.Fatalf("plan: %v", issues)
			}
			return p
		}
		revised := map[string]any{}
		for k, v := range original {
			revised[k] = v
		}
		revised["tasks"] = []any{original["tasks"].([]any)[0], map[string]any{"id": "T2b", "title": "Build T2b"}}
		if _, err := planning.WriteRevision(runDir, 1, parse(revised), "# Revision 1\n", parse(original)); err != nil {
			t.Fatal(err)
		}
		f.editJSON(filepath.Join(f.cwd, ".kalfa", "state.json"), func(saved map[string]any) {
			saved["activePlan"] = map[string]any{"path": ".kalfa/runs/" + first.RunID + "/plan.rev-1.json", "revision": 1}
		})
		f.stripChainPlan(paused.ChainID)
		f.writePlan("X1")

		resumed := run(t, resuming(opts))
		finished := f.record()
		wantChainResult(t, resumed, paused.ChainID, state.EndConverged)
		if finished.RunID != first.RunID {
			t.Fatalf("runId = %s, want %s", finished.RunID, first.RunID)
		}
		if !reflect.DeepEqual(task(finished, "T1"), task(first, "T1")) {
			t.Fatalf("T1 = %+v, want %+v", task(finished, "T1"), task(first, "T1"))
		}
		if taskStatus(finished, "T2b") != state.TaskDone {
			t.Fatalf("T2b = %s", taskStatus(finished, "T2b"))
		}
		if taskStatus(finished, "T2") == state.TaskDone {
			t.Fatal("T2 is done")
		}
		if task(finished, "X1") != nil {
			t.Fatal("X1 is in the run")
		}
		if !hasEvent(journalEvents(t, f.cwd, first.RunID), map[string]any{"type": "plan_resumed", "revision": float64(1)}, nil) {
			t.Fatal("no plan_resumed event for revision 1")
		}
		chains, err := state.ReadChains(f.cwd, state.StateDir)
		if err != nil {
			t.Fatal(err)
		}
		if ids := planTaskIDs(chains[0].Plan); !reflect.DeepEqual(ids, []string{"T1", "T2"}) {
			t.Fatalf("chain plan tasks = %v", ids)
		}
	})

	t.Run("saves a legacy chain's fallback plan before round zero creates run state", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		opts := f.options(none, overrides{}, true, nil)
		failing := opts
		failing.journalEvent = func(typ string) error {
			if typ == "auto_round" {
				return errors.New("injected failure before round zero started")
			}
			return nil
		}
		paused := run(t, failing)
		if paused.Reason != state.EndInterrupted {
			t.Fatalf("reason = %s (detail %s)", paused.Reason, optText(paused.Detail))
		}
		if f.record() != nil {
			t.Fatal("run state exists")
		}
		f.stripChainPlan(paused.ChainID)

		// Read the chain from disk inside the runner, before autopilot's interruption handling saves it again,
		// so the assertion stands for a process that dies hard once run state exists.
		var savedBeforeRun []string
		crash := resuming(opts)
		crash.Run = func(context.Context, runner.Options) (runner.RunSummary, error) {
			if chain := f.chainByID(paused.ChainID); chain != nil {
				savedBeforeRun = planTaskIDs(chain.Plan)
			}
			return runner.RunSummary{}, errors.New("injected crash after run state was created")
		}
		crashed := run(t, crash)
		if !reflect.DeepEqual(savedBeforeRun, []string{"T1"}) {
			t.Fatalf("saved before the run = %v", savedBeforeRun)
		}
		if crashed.Reason != state.EndInterrupted || optText(crashed.Detail) != "injected crash after run state was created" {
			t.Fatalf("crashed = {reason %s, detail %q}", crashed.Reason, optText(crashed.Detail))
		}
		if record := f.record(); record == nil || record.RunID != paused.ChainID {
			t.Fatalf("record = %+v", record)
		}
		if ids := planTaskIDs(f.chain().Plan); !reflect.DeepEqual(ids, []string{"T1"}) {
			t.Fatalf("chain plan tasks = %v", ids)
		}
		f.writePlan("X1")

		resumed := run(t, resuming(opts))
		wantChainResult(t, resumed, paused.ChainID, state.EndConverged)
		if taskStatus(f.record(), "T1") != state.TaskDone {
			t.Fatalf("T1 = %s", taskStatus(f.record(), "T1"))
		}
		if task(f.record(), "X1") != nil {
			t.Fatal("X1 is in the run")
		}
	})

	t.Run("names --plan when a legacy chain's current round zero started from a custom plan", func(t *testing.T) {
		t.Parallel()
		namesCustomPlan(t, newFixture(t))
	})

	t.Run("names --plan for a custom plan when the temporary directory holding the repository has spaces", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		moveRepository(t, f, filepath.Join(f.root, "Temp Dir", "repo"))
		namesCustomPlan(t, f)
	})

	// it.each(['build+cache', 'build%cache', 'a@b,c=d'])('names the recovery for a custom plan when the temporary directory holding the repository is under %s')
	for _, dir := range []string{"build+cache", "build%cache", "a@b,c=d"} {
		t.Run("names the recovery for a custom plan when the temporary directory holding the repository is under "+dir, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			moveRepository(t, f, filepath.Join(f.root, dir, "repo"))
			namesCustomPlan(t, f)
		})
	}

	// Pauses a legacy chain whose current round zero started from
	// plans/custom.json, then points the chain's recorded plan path at fixed,
	// an absolute path that does not hold the inherited temporary directory,
	// so its rendering does not depend on TMPDIR or TEMP.
	resumeWithRecordedPlanPath := func(t *testing.T, f *fixture, fixed string) (*string, string, string) {
		t.Helper()
		opts, paused, custom := customPlanRoundZero(t, f, "plans/custom.json")
		chainFile := f.chainFile(paused.ChainID)
		recordPlanPath(t, f, paused.ChainID, custom, fixed)

		resumed := run(t, resuming(opts))
		if resumed.Reason != state.EndInterrupted {
			t.Fatalf("reason = %s", resumed.Reason)
		}
		wantContains(t, optText(resumed.Detail), "has no saved copy of its initial plan, and "+fixed+" ")
		return resumed.Detail, paused.ChainID, chainFile
	}

	// Each rendering is spelled out per platform rather than derived from a shell classification.
	// it.each([...])('renders the exact recovery for a plan path under a controlled parent named $dir')
	for _, c := range []struct{ dir, posix, win32 string }{
		{"build+cache", "bare", "quoted"},
		{"build%cache", "bare", "snapshot"},
		{"a@b,c=d", "bare", "quoted"},
	} {
		t.Run("renders the exact recovery for a plan path under a controlled parent named "+c.dir, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			fixed := fixturesRoot(t, c.dir, "repo", "plans", "custom.json")
			if regexp.MustCompile("[ \t'\"$`!]").MatchString(fixed) {
				t.Fatalf("fixed = %q", fixed)
			}
			detail, chainID, chainFile := resumeWithRecordedPlanPath(t, f, fixed)
			form := c.posix
			if runtime.GOOS == "windows" {
				form = c.win32
			}
			if form == "snapshot" {
				if strings.Contains(optText(detail), "--plan") {
					t.Fatalf("detail %q names --plan", optText(detail))
				}
				if !strings.HasSuffix(optText(detail), `; put that plan in the "plan" field of `+chainFile+`, then run kalfa auto --resume`) {
					t.Fatalf("detail = %q", optText(detail))
				}
				return
			}
			literal := fixed
			if form != "bare" {
				literal = `"` + fixed + `"`
			}
			if !strings.HasSuffix(optText(detail), "resume the run with kalfa run --run-id "+chainID+" --plan "+literal) {
				t.Fatalf("detail = %q", optText(detail))
			}
		})
	}

	// it.each(['custom $HOME.json', 'custom %PATH%.json'])('gives the snapshot edit for a current round zero whose plan path (%s) no Windows shell takes literally')
	for _, name := range []string{"custom $HOME.json", "custom %PATH%.json"} {
		t.Run("gives the snapshot edit for a current round zero whose plan path ("+name+") no Windows shell takes literally", func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			opts, paused, custom := customPlanRoundZero(t, f, "My Repo plans/"+name)

			resumed := run(t, resuming(opts))
			if resumed.Reason != state.EndInterrupted {
				t.Fatalf("reason = %s", resumed.Reason)
			}
			wantContains(t, optText(resumed.Detail), "has no saved copy of its initial plan")
			if runtime.GOOS == "windows" {
				file := f.chainFile(paused.ChainID)
				if strings.Contains(optText(resumed.Detail), "--plan") {
					t.Fatalf("detail %q names --plan", optText(resumed.Detail))
				}
				wantContains(t, optText(resumed.Detail), `put that plan in the "plan" field of `+file+`, then run kalfa auto --resume`)
			} else {
				expectPlanArgument(t, resumed.Detail, paused.ChainID, custom, f.cwd)
			}
		})
	}

	// it.each(['pre^fix.json', 'a&b.json', 'x(1).json'])('gives the snapshot edit for a whitespace-free plan path (%s) cmd.exe changes at the npm shim on Windows')
	for _, name := range []string{"pre^fix.json", "a&b.json", "x(1).json"} {
		t.Run("gives the snapshot edit for a whitespace-free plan path ("+name+") cmd.exe changes at the npm shim on Windows", func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			opts, paused, custom := customPlanRoundZero(t, f, "plans/"+name)

			resumed := run(t, resuming(opts))
			if resumed.Reason != state.EndInterrupted {
				t.Fatalf("reason = %s", resumed.Reason)
			}
			wantContains(t, optText(resumed.Detail), "has no saved copy of its initial plan")
			// PowerShell keeps the double quotes only around an argument with whitespace.
			if runtime.GOOS == "windows" && !winSpaceTest.MatchString(custom) {
				file := f.chainFile(paused.ChainID)
				if strings.Contains(optText(resumed.Detail), "--plan") {
					t.Fatalf("detail %q names --plan", optText(resumed.Detail))
				}
				wantContains(t, optText(resumed.Detail), `put that plan in the "plan" field of `+file+`, then run kalfa auto --resume`)
			} else {
				expectPlanArgument(t, resumed.Detail, paused.ChainID, custom, f.cwd)
			}
		})
	}

	// it.each(['pre<U+FEFF>^fix.json', 'pre<U+00A0>^fix.json'])('gives the snapshot edit on Windows for an absolute plan path whose only whitespace-like character (%j) PowerShell may not quote')
	for _, name := range []string{"pre" + string(rune(0xFEFF)) + "^fix.json", "pre" + string(rune(0x00A0)) + "^fix.json"} {
		t.Run("gives the snapshot edit on Windows for an absolute plan path whose only whitespace-like character (\""+name+"\") PowerShell may not quote", func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			opts, paused, custom := customPlanRoundZero(t, f, "plans/"+name)
			// The chain records the plan's absolute path, which holds the temporary directory
			// and so may hold ordinary spaces. Point it at a fixed absolute path whose only
			// whitespace-like character is the one under test; the recovery only names that path.
			chainFile := f.chainFile(paused.ChainID)
			fixed := fixturesRoot(t, "plans", name)
			if winSpaceTest.MatchString(fixed) {
				t.Fatalf("fixed = %q", fixed)
			}
			recordPlanPath(t, f, paused.ChainID, custom, fixed)

			resumed := run(t, resuming(opts))
			if resumed.Reason != state.EndInterrupted {
				t.Fatalf("reason = %s", resumed.Reason)
			}
			wantContains(t, optText(resumed.Detail), "has no saved copy of its initial plan, and "+fixed+" ")
			if runtime.GOOS == "windows" {
				// Windows PowerShell 5.1 may pass this argument to npm's shim unquoted, and cmd.exe strips the caret.
				if strings.Contains(optText(resumed.Detail), "--plan") {
					t.Fatalf("detail %q names --plan", optText(resumed.Detail))
				}
				wantContains(t, optText(resumed.Detail), `put that plan in the "plan" field of `+chainFile+`, then run kalfa auto --resume`)
			} else {
				expectPlanArgument(t, resumed.Detail, paused.ChainID, fixed, f.cwd)
			}
		})
	}

	t.Run("quotes a custom plan path containing spaces in the current round zero's resume command", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		// The repository sits under a parent whose name holds `%`, which on Windows rules out
		// any command for the recorded absolute path, so this test fails there unless the
		// substitution below takes effect (20261207-095021:F6.3:1). On POSIX `%` is literal.
		// The TypeScript makes the parent with mkdtemp in tmpdir(); here it is made inside
		// the fixture's temporary directory, so the test's cleanup removes it.
		percent, err := os.MkdirTemp(f.root, "kalfa 100%-")
		if err != nil {
			t.Fatal(err)
		}
		moveRepository(t, f, filepath.Join(percent, "repo"))
		opts, paused, custom := customPlanRoundZero(t, f, "my plans/custom plan.json")
		// The recorded absolute path holds the `%` parent (and the inherited temporary
		// directory), which rules out any command on Windows. Point it at a controlled,
		// shell-safe parent so only the spaces under test decide the rendering.
		if !strings.Contains(custom, "%") {
			t.Fatalf("custom = %q", custom)
		}
		fixed := fixturesRoot(t, "my plans", "custom plan.json")
		recordPlanPath(t, f, paused.ChainID, custom, fixed)

		resumed := run(t, resuming(opts))
		quoted := "'" + fixed + "'"
		if runtime.GOOS == "windows" {
			quoted = `"` + fixed + `"`
		}
		if resumed.Reason != state.EndInterrupted {
			t.Fatalf("reason = %s", resumed.Reason)
		}
		wantContains(t, optText(resumed.Detail), "kalfa run --run-id "+paused.ChainID+" --plan "+quoted)
	})

	t.Run("points an archived legacy round zero back to kalfa auto --resume, which keeps its task state", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.writePlan("T1", "T2")
		opts := f.options(none, overrides{}, true, nil)
		paused := pauseAfterT1(t, opts)
		first := f.record()
		original := f.stripChainPlan(paused.ChainID)
		f.writePlan("X1")
		separate := run(t, f.options(none, overrides{}, true, nil))
		if separate.Reason != state.EndConverged {
			t.Fatalf("separate reason = %s", separate.Reason)
		}
		if f.record().RunID == first.RunID {
			t.Fatal("the separate run reused the first run id")
		}

		refused := run(t, resuming(opts))
		chainFile := f.chainFile(paused.ChainID)
		wantChainResult(t, refused, paused.ChainID, state.EndInterrupted)
		wantContains(t, optText(refused.Detail), "has no saved copy of its initial plan")
		if strings.Contains(optText(refused.Detail), "kalfa run --run-id") {
			t.Fatalf("detail = %q", optText(refused.Detail))
		}
		wantContains(t, optText(refused.Detail), `put that plan in the "plan" field of `+chainFile+`, then run kalfa auto --resume`)

		// Follow the instruction.
		f.editJSON(chainFile, func(saved map[string]any) { saved["plan"] = original })
		resumed := run(t, resuming(opts))
		finished := f.record()
		wantChainResult(t, resumed, paused.ChainID, state.EndConverged)
		if finished.RunID != first.RunID {
			t.Fatalf("runId = %s, want %s", finished.RunID, first.RunID)
		}
		if !reflect.DeepEqual(task(finished, "T1"), task(first, "T1")) {
			t.Fatalf("T1 = %+v, want %+v", task(finished, "T1"), task(first, "T1"))
		}
		if taskStatus(finished, "T2") != state.TaskDone {
			t.Fatalf("T2 = %s", taskStatus(finished, "T2"))
		}
		if task(finished, "X1") != nil {
			t.Fatal("X1 is in the run")
		}
	})

	// it.each([...])('reports %s when review evidence is unreadable')
	for _, c := range []struct {
		reason    state.EndReason
		autopilot map[string]any
	}{
		{state.EndMaxRounds, map[string]any{"max_rounds": 0, "max_cost_usd": 0.01}},
		{state.EndCost, map[string]any{"max_cost_usd": 0.01}},
		{state.EndFollowupFailed, map[string]any{}},
	} {
		t.Run("reports "+string(c.reason)+" when review evidence is unreadable", func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			opts := f.options(func(runner.Options) []finding { return []finding{major} }, overrides{autopilot: c.autopilot}, true, nil)
			unreadable := opts
			unreadable.Run = func(ctx context.Context, run runner.Options) (runner.RunSummary, error) {
				summary, err := opts.Run(ctx, run)
				dir, dirErr := run.Artifacts.AttemptDir("T1", 1)
				if dirErr != nil {
					t.Error(dirErr)
				}
				if err := os.WriteFile(filepath.Join(dir, "review.findings.json"), []byte("{"), 0o644); err != nil {
					t.Error(err)
				}
				return summary, err
			}
			result := run(t, unreadable)
			wantReason(t, result, c.reason, 0)
			wantContains(t, f.report(result), "review.findings.json is not valid JSON")
			if n := len(f.chain().Runs); n != 1 {
				t.Fatalf("runs = %d", n)
			}
		})
	}

	t.Run("reconciles an unjournaled running round on resume", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		opts := f.options(none, overrides{}, true, nil)
		failing := opts
		failing.journalEvent = func(typ string) error {
			if typ == "auto_round" {
				return errors.New("injected failure before appending auto_round")
			}
			return nil
		}
		paused := run(t, failing)

		if paused.Reason != state.EndInterrupted || optText(paused.Detail) != "injected failure before appending auto_round" {
			t.Fatalf("paused = {reason %s, detail %q}", paused.Reason, optText(paused.Detail))
		}
		if status := f.chain().Runs[0].Status; status != "running" {
			t.Fatalf("status = %s", status)
		}
		autoRound := func(event map[string]any) bool { return event["type"] == "auto_round" }
		if slices.ContainsFunc(journalEvents(t, f.cwd, paused.ChainID), autoRound) {
			t.Fatal("auto_round was journalled")
		}

		again := resuming(opts)
		again.OnRoundStart = func(runner.Options, runner.Workspace) error { return errors.New("interrupted again") }
		aborted := run(t, again)
		if aborted.Reason != state.EndInterrupted {
			t.Fatalf("aborted reason = %s", aborted.Reason)
		}
		resumed := run(t, resuming(opts))
		wantChainResult(t, resumed, paused.ChainID, state.EndConverged)
		events := journalEvents(t, f.cwd, paused.ChainID)
		var rounds []map[string]any
		for _, event := range events {
			if autoRound(event) {
				rounds = append(rounds, event)
			}
		}
		if len(rounds) != 1 || !hasEvent(rounds, map[string]any{
			"chainId": paused.ChainID, "runId": paused.ChainID, "round": float64(0), "branch": f.chain().Runs[0].Branch,
		}, nil) {
			t.Fatalf("auto_round events = %v", rounds)
		}
		runStart := slices.IndexFunc(events, func(event map[string]any) bool { return event["type"] == "run_start" })
		if slices.IndexFunc(events, autoRound) >= runStart {
			t.Fatalf("auto_round is not before run_start (run_start at %d)", runStart)
		}
	})

	// it.each(['chain state', 'report'])('refuses to write %s through a linked directory')
	for _, destination := range []string{"chain state", "report"} {
		t.Run("refuses to write "+destination+" through a linked directory", func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			target := filepath.Join(f.cwd, "user-files")
			f.writeFile(filepath.Join(target, "REPORT.md"), "user content\n")
			auto := filepath.Join(f.cwd, ".kalfa", "auto")
			if destination == "chain state" {
				if err := os.Mkdir(filepath.Dir(auto), 0o755); err != nil {
					t.Fatal(err)
				}
				junction(t, target, auto)
			}

			opts := f.options(none, overrides{}, true, nil)
			opts.OnRoundStart = func(run runner.Options, _ runner.Workspace) error {
				if destination == "report" {
					junction(t, target, filepath.Join(auto, run.RunID))
				}
				return nil
			}
			_, err := RunAutopilot(context.Background(), opts)
			if err == nil || !strings.Contains(err.Error(), "generated path contains a symbolic link") {
				t.Fatalf("err = %v", err)
			}
			entries, err := os.ReadDir(target)
			if err != nil {
				t.Fatal(err)
			}
			names := []string{}
			for _, entry := range entries {
				names = append(names, entry.Name())
			}
			if !reflect.DeepEqual(names, []string{"REPORT.md"}) {
				t.Fatalf("target holds %v", names)
			}
			if got := f.read(filepath.Join(target, "REPORT.md")); got != "user content\n" {
				t.Fatalf("REPORT.md = %q", got)
			}
		})
	}
}
