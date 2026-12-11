package runner

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// This file ports the runner describes of tests/runner.test.ts. The runner
// is exercised against a real git repository in a temp dir, with the agents
// stubbed: git behaviour — commit per task, stash on failure, a clean tree
// between tasks — is the part most worth testing.

// newRunnerRepo is the beforeEach of tests/runner.test.ts.
func newRunnerRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	runnerTemplate.copyTo(t, repo)
	return repo
}

// stubAgent is an invoker whose behaviour is scripted per invocation; past
// the end of the script, the last step repeats.
type stubAgent struct {
	label    string
	provider string
	mu       sync.Mutex
	call     int
	script   []func(prompt string) types.AgentRun
}

func newStub(script ...func(prompt string) types.AgentRun) *stubAgent {
	return &stubAgent{label: "stub", provider: "claude", script: script}
}

func (s *stubAgent) Provider() string { return s.provider }
func (s *stubAgent) Label() string    { return s.label }

func (s *stubAgent) Invoke(_ context.Context, prompt string, _ agents.InvokeOptions) (types.AgentRun, error) {
	s.mu.Lock()
	step := s.script[min(s.call, len(s.script)-1)]
	s.call++
	s.mu.Unlock()
	return step(prompt), nil
}

func boolPtr(b bool) *bool { return &b }

func okRun() types.AgentRun {
	return types.AgentRun{Text: "done", Ok: true, CostUsd: 0.01, CostKnown: boolPtr(true), DurationMs: 5}
}

func ok(string) types.AgentRun { return okRun() }

// writes simulates a worker that edits a file, which is what makes a task
// committable.
func writes(t *testing.T, repo, name, content string) func(string) types.AgentRun {
	return func(string) types.AgentRun {
		writeFile(t, filepath.Join(repo, name), content)
		return okRun()
	}
}

type harnessResult struct {
	runner *Runner
	store  *state.StateStore
}

func (h harnessResult) run(t *testing.T) RunSummary {
	t.Helper()
	summary, err := h.runner.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return summary
}

// harness builds a Runner the way tests/runner.test.ts does: the config and
// the plan through their parsers, so every default applies.
func harness(t *testing.T, repo string, configOver map[string]any, tasks []any, builder agents.Invoker) harnessResult {
	t.Helper()
	cfg := mustConfig(t, configOver)
	p, issues := plan.ParsePlan(map[string]any{"version": 1, "goal": "test", "tasks": tasks})
	if len(issues) > 0 {
		t.Fatalf("plan: %s", validation.FormatValidationErrors(issues))
	}
	store, err := state.NewStateStore(repo, "testrun", "plan.json", "", state.StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	j, err := journal.New(repo, "testrun", "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := New(Options{
		Cwd:      repo,
		Config:   cfg,
		Plan:     p,
		PlanPath: "plan.json",
		RunID:    "testrun",
		Store:    store,
		Journal:  j,
		MakeInvoker: func(role string) agents.Invoker {
			if role != "builder" {
				t.Fatalf("unexpected invoker role %q", role)
			}
			return builder
		},
	})
	return harnessResult{runner: r, store: store}
}

func task(id, title string, extra ...any) map[string]any {
	m := map[string]any{"id": id, "title": title}
	for i := 0; i+1 < len(extra); i += 2 {
		m[extra[i].(string)] = extra[i+1]
	}
	return m
}

func gate(name, run string) map[string]any { return map[string]any{"name": name, "run": run} }

func policy(kv ...any) map[string]any {
	m := map[string]any{"review": false}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return m
}

func lines(s string) []string { return strings.Split(s, "\n") }

func readText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func outcomes(rec *state.TaskRecord) []state.AttemptOutcome {
	out := []state.AttemptOutcome{}
	for _, a := range rec.Attempts {
		out = append(out, a.Outcome)
	}
	return out
}

func TestRunnerTheHappyPath(t *testing.T) {
	t.Parallel()
	t.Run("commits one commit per task and reports done", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := harness(t, repo, nil, []any{task("T1", "first"), task("T2", "second")},
			newStub(writes(t, repo, "a.txt", "x\n"), writes(t, repo, "b.txt", "x\n")))

		summary := h.run(t)

		if summary.Counts[state.TaskDone] != 2 || summary.Counts[state.TaskBlocked] != 0 {
			t.Fatalf("counts = %v", summary.Counts)
		}
		if c := h.store.Task("T1").Commit; c == nil || *c == "" {
			t.Fatal("T1 has no commit")
		}
		// seed + begin-run + (start + task) per task + finish-run
		if n := len(lines(gitIn(t, repo, "log", "--oneline"))); n != 7 {
			t.Fatalf("commits = %d, want 7", n)
		}
		if s := gitIn(t, repo, "status", "--porcelain"); s != "" {
			t.Fatalf("tree is not clean: %q", s)
		}
	})

	// Bookkeeping must land before the builder starts.
	t.Run("keeps its own bookkeeping out of the task commit", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := harness(t, repo, nil, []any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")))
		h.run(t)

		files := []string{}
		for _, f := range lines(gitIn(t, repo, "show", "--name-only", "--format=", "HEAD~1")) {
			if f != "" {
				files = append(files, f)
			}
		}
		if !reflect.DeepEqual(files, []string{"a.txt"}) {
			t.Fatalf("task commit files = %v", files)
		}
	})

	t.Run("records the run id in the commit message, so work is traceable", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := harness(t, repo, nil, []any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")))
		h.run(t)
		if log := gitIn(t, repo, "log", "--format=%B"); !strings.Contains(log, "kalfa-run: testrun") {
			t.Fatalf("log does not name the run:\n%s", log)
		}
	})

	t.Run("cuts a branch for the run", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := harness(t, repo, map[string]any{"policy": policy("branch", "kalfa/{run_id}")},
			[]any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")))
		h.run(t)
		if b := gitIn(t, repo, "rev-parse", "--abbrev-ref", "HEAD"); b != "kalfa/testrun" {
			t.Fatalf("branch = %q", b)
		}
	})
}

func TestRunnerKalfaKeepsItsOwnStateOutOfTheRepository(t *testing.T) {
	t.Parallel()
	// Regression guard. `git add --all` once committed run state into the
	// user's history, and `git stash --include-untracked` once deleted it.
	t.Run("never commits .kalfa and survives a stash", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := harness(t, repo,
			map[string]any{"gates": []any{gate("fails", "exit 1")}, "policy": policy("max_attempts", 1)},
			[]any{task("T1", "a"), task("T2", "b")},
			newStub(writes(t, repo, "a.txt", "x\n"), writes(t, repo, "b.txt", "x\n")))

		h.run(t)

		if files := gitIn(t, repo, "ls-files"); strings.Contains(files, ".kalfa") {
			t.Fatalf("ls-files lists .kalfa:\n%s", files)
		}
		if !exists(filepath.Join(repo, ".kalfa", "state.json")) {
			t.Fatal(".kalfa/state.json is gone")
		}
		if !exists(filepath.Join(repo, ".kalfa", "journal.jsonl")) {
			t.Fatal(".kalfa/journal.jsonl is gone")
		}
	})
}

// flagGate passes once flag (a path relative to the repository) exists.
func flagGate(name, flag string) map[string]any {
	if runtime.GOOS == "windows" {
		return gate(name, "if exist "+filepath.FromSlash(flag)+" (exit 0) else (exit 1)")
	}
	return gate(name, "test -f "+flag)
}

func TestRunnerFailureHandling(t *testing.T) {
	t.Parallel()
	t.Run("retries on a failing gate and commits once it passes", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := harness(t, repo,
			map[string]any{"gates": []any{flagGate("check", "pass.txt")}, "policy": policy("max_attempts", 3)},
			[]any{task("T1", "first")},
			newStub(writes(t, repo, "a.txt", "x\n"), writes(t, repo, "pass.txt", "ok\n")))

		summary := h.run(t)
		if summary.Counts[state.TaskDone] != 1 {
			t.Fatalf("counts = %v", summary.Counts)
		}
		got := outcomes(h.store.Task("T1"))
		want := []state.AttemptOutcome{state.OutcomeGateFailed, state.OutcomePassed}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("outcomes = %v, want %v", got, want)
		}
	})

	t.Run("blocks a task whose gate never passes, and leaves a clean tree behind", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := harness(t, repo,
			map[string]any{"gates": []any{gate("always-fails", "exit 1")}, "policy": policy("max_attempts", 2)},
			[]any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")))

		summary := h.run(t)

		if summary.Counts[state.TaskBlocked] != 1 {
			t.Fatalf("counts = %v", summary.Counts)
		}
		if n := len(h.store.Task("T1").Attempts); n != 2 {
			t.Fatalf("attempts = %d", n)
		}
		// The abandoned work is stashed, not committed and not left in the tree.
		if s := gitIn(t, repo, "status", "--porcelain"); s != "" {
			t.Fatalf("tree is not clean: %q", s)
		}
		if s := gitIn(t, repo, "stash", "list"); !strings.Contains(s, "blocked T1") {
			t.Fatalf("stash list = %q", s)
		}
		// The report and the board survive the stash.
		if !exists(filepath.Join(repo, "BLOCKED.md")) {
			t.Fatal("BLOCKED.md is missing")
		}
		if !slices.Contains(lines(gitIn(t, repo, "log", "--format=%s")), "kalfa: blocked T1") {
			t.Fatal("no bookkeeping commit for the block")
		}
		if !strings.Contains(readText(t, filepath.Join(repo, "TASKS.md")), "blocked") {
			t.Fatal("TASKS.md does not say blocked")
		}
	})

	t.Run("treats an empty diff as a failure rather than a silent pass", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := harness(t, repo, map[string]any{"policy": policy("max_attempts", 2)},
			[]any{task("T1", "first")}, newStub(ok)) // never writes anything

		summary := h.run(t)
		if summary.Counts[state.TaskDone] != 0 || summary.Counts[state.TaskBlocked] != 1 {
			t.Fatalf("counts = %v", summary.Counts)
		}
		for _, o := range outcomes(h.store.Task("T1")) {
			if o != state.OutcomeAgentFailed {
				t.Fatalf("outcomes = %v", outcomes(h.store.Task("T1")))
			}
		}
	})

	// From a live run: attempt 2 correctly concluded the earlier fix was
	// right and changed nothing, and was scored as having done nothing.
	//
	// The TypeScript drives the retry with a reviewer's false blocker; that
	// form is in review_test.go. Here a gate that attempt 1 fails drives it: the flag the gate looks for is inside .git,
	// where the tree hash cannot see it, so attempt 2 still leaves the tree
	// exactly as attempt 1 did. The code under test — the "no work" check
	// measured against the last commit — is the same. See ADR 0212.
	t.Run("does not punish a retry for leaving an earlier attempt's correct work alone", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := harness(t, repo,
			map[string]any{"gates": []any{flagGate("check", ".git/kalfa-flag")}, "policy": policy("max_attempts", 2)},
			[]any{task("T1", "first")},
			newStub(
				writes(t, repo, "a.txt", "the correct fix\n"),
				func(string) types.AgentRun { // changes nothing in the tree on purpose
					writeFile(t, filepath.Join(repo, ".git", "kalfa-flag"), "")
					return okRun()
				},
			))

		summary := h.run(t)

		if summary.Counts[state.TaskDone] != 1 {
			t.Fatalf("counts = %v", summary.Counts)
		}
		got := outcomes(h.store.Task("T1"))
		if len(got) != 2 || got[1] != state.OutcomePassed {
			t.Fatalf("outcomes = %v", got)
		}
		if s := readText(t, filepath.Join(repo, "a.txt")); s != "the correct fix\n" {
			t.Fatalf("a.txt = %q", s)
		}
	})

	t.Run("still fails a first attempt that produced nothing at all", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := harness(t, repo, map[string]any{"policy": policy("max_attempts", 1)},
			[]any{task("T1", "first")}, newStub(ok))
		h.run(t)
		if got := outcomes(h.store.Task("T1")); len(got) != 1 || got[0] != state.OutcomeAgentFailed {
			t.Fatalf("outcomes = %v", got)
		}
	})

	// 'records the dispute in BLOCKED.md so a human can adjudicate' needs a
	// reviewer; it is in review_test.go.

	t.Run("skips a task whose dependency was blocked, instead of building on sand", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := harness(t, repo,
			map[string]any{"gates": []any{gate("fails", "exit 1")}, "policy": policy("max_attempts", 1)},
			[]any{task("T1", "first"), task("T2", "second", "deps", []any{"T1"})},
			newStub(writes(t, repo, "a.txt", "x\n")))

		summary := h.run(t)
		if summary.Counts[state.TaskBlocked] != 1 || summary.Counts[state.TaskSkipped] != 1 {
			t.Fatalf("counts = %v", summary.Counts)
		}
		reason := h.store.Task("T2").Reason
		if reason == nil || *reason != "dependencies not satisfied: T1" {
			t.Fatalf("T2 reason = %v", reason)
		}
	})

	t.Run("stops the run after too many consecutive blocks", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := harness(t, repo,
			map[string]any{
				"gates":  []any{gate("fails", "exit 1")},
				"policy": policy("max_attempts", 1, "abort_after_consecutive_blocks", 2),
			},
			[]any{task("T1", "a"), task("T2", "b"), task("T3", "c")},
			newStub(writes(t, repo, "a.txt", "x\n"), writes(t, repo, "b.txt", "x\n"), writes(t, repo, "c.txt", "x\n")))

		summary := h.run(t)
		if summary.StoppedEarly != "2 consecutive tasks blocked — stopping rather than burning budget" {
			t.Fatalf("stoppedEarly = %q", summary.StoppedEarly)
		}
		if summary.Counts[state.TaskBlocked] != 2 {
			t.Fatalf("counts = %v", summary.Counts)
		}
		if summary.Counts[state.TaskPending]+summary.Counts[state.TaskSkipped] > 1 {
			t.Fatalf("counts = %v", summary.Counts)
		}
	})
}

func TestRunnerResume(t *testing.T) {
	t.Parallel()
	t.Run("skips tasks already marked done by an earlier run of the same id", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		tasks := []any{task("T1", "a"), task("T2", "b")}
		first := harness(t, repo, nil, tasks, newStub(writes(t, repo, "a.txt", "x\n"), writes(t, repo, "b.txt", "x\n")))
		first.run(t)
		commitsAfterFirst := len(lines(gitIn(t, repo, "log", "--oneline")))

		calls := 0
		second := harness(t, repo, nil, tasks, newStub(func(string) types.AgentRun {
			calls++
			return okRun()
		}))
		second.run(t)

		if calls != 0 {
			t.Fatalf("builder was invoked %d times", calls)
		}
		// Only bookkeeping moved: every commit added is Kalfa's own.
		subjects := lines(gitIn(t, repo, "log", "--format=%s"))
		added := subjects[:len(subjects)-commitsAfterFirst]
		if len(added) > 2 {
			t.Fatalf("added commits = %v", added)
		}
		for _, s := range added {
			if !strings.HasPrefix(s, "kalfa: begin run ") && !strings.HasPrefix(s, "kalfa: finish run ") {
				t.Fatalf("unexpected commit %q", s)
			}
		}
	})
}

func TestRunnerAResumedRunIsRunningAgain(t *testing.T) {
	t.Parallel()
	t.Run("clears the earlier finish, so a watcher does not take the resume for over", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		// A finished run with a blocked task, the shape a resume is for.
		first := harness(t, repo,
			map[string]any{"gates": []any{gate("always-fails", "exit 1")}, "policy": policy("max_attempts", 1)},
			[]any{task("T1", "a")}, newStub(writes(t, repo, "a.txt", "x\n")))
		first.run(t)
		if first.store.Run().FinishedAt == nil {
			t.Fatal("the first run has no finishedAt")
		}

		var second harnessResult
		finishedDuringResume := "unset"
		second = harness(t, repo, nil, []any{task("T1", "a")}, newStub(func(p string) types.AgentRun {
			if f := second.store.Run().FinishedAt; f != nil {
				finishedDuringResume = *f
			} else {
				finishedDuringResume = ""
			}
			return writes(t, repo, "a.txt", "x\n")(p)
		}))
		// Put the task back in the queue so the resume has work to do.
		if err := second.store.SetStatus("T1", state.TaskPending, nil); err != nil {
			t.Fatal(err)
		}
		second.run(t)

		if finishedDuringResume != "" {
			t.Fatalf("finishedAt during the resume = %q", finishedDuringResume)
		}
		if second.store.Run().FinishedAt == nil {
			t.Fatal("the resumed run has no finishedAt")
		}
	})
}

func TestRunnerHonestAccounting(t *testing.T) {
	t.Parallel()
	// The TypeScript's unknown cost comes from a codex reviewer; that form is
	// in review_test.go. Here the builder reports the unknown cost, through
	// the same noteCost. See ADR 0212.
	t.Run("flags the run total as incomplete when an agent cannot report its cost", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := harness(t, repo, nil, []any{task("T1", "first")}, newStub(func(string) types.AgentRun {
			writeFile(t, filepath.Join(repo, "a.txt"), "x\n")
			return types.AgentRun{Text: "done", Ok: true, CostUsd: 0, CostKnown: boolPtr(false), DurationMs: 1}
		}))
		h.run(t)
		if v := h.store.Run().CostIncomplete; v == nil || !*v {
			t.Fatalf("costIncomplete = %v", v)
		}
	})

	t.Run("does not flag a run where every agent reported its cost", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := harness(t, repo, nil, []any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")))
		h.run(t)
		if v := h.store.Run().CostIncomplete; v != nil {
			t.Fatalf("costIncomplete = %v", *v)
		}
	})
}

func TestRunnerRetriesSeeTheWholeHistory(t *testing.T) {
	t.Parallel()
	t.Run("tells attempt 3 what attempt 1 failed on, not just attempt 2", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		prompts := []string{}
		recording := newStub(func(p string) types.AgentRun {
			prompts = append(prompts, p)
			writeFile(t, filepath.Join(repo, "a.txt"), "attempt "+string(rune('0'+len(prompts)))+"\n")
			return okRun()
		})
		h := harness(t, repo,
			map[string]any{"gates": []any{gate("always-fails", "exit 1")}, "policy": policy("max_attempts", 3)},
			[]any{task("T1", "first")}, recording)

		h.run(t)

		if len(prompts) != 3 {
			t.Fatalf("prompts = %d", len(prompts))
		}
		for _, want := range []string{"Already tried and failed", "attempt 1 failed on", "attempt 2 failed on"} {
			if !strings.Contains(prompts[2], want) {
				t.Fatalf("attempt 3's prompt lacks %q", want)
			}
		}
		// The first attempt gets the plain task prompt, with no history at all.
		if strings.Contains(prompts[0], "Already tried and failed") {
			t.Fatal("attempt 1's prompt has a history")
		}
	})
}

func TestRunnerAWorkerThatCommitsItsOwnWork(t *testing.T) {
	t.Parallel()
	commitsItself := func(t *testing.T, repo, name string) func(string) types.AgentRun {
		return func(string) types.AgentRun {
			writeFile(t, filepath.Join(repo, name), "work\n")
			gitIn(t, repo, "add", "--all")
			gitIn(t, repo, "commit", "-q", "-m", "the worker committing on its own")
			return okRun()
		}
	}

	t.Run("undoes the commit and treats the work as produced", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := harness(t, repo, map[string]any{"policy": policy("max_attempts", 2)},
			[]any{task("T1", "first")}, newStub(commitsItself(t, repo, "a.txt")))

		summary := h.run(t)

		if summary.Counts[state.TaskDone] != 1 {
			t.Fatalf("counts = %v", summary.Counts)
		}
		if got := outcomes(h.store.Task("T1")); !reflect.DeepEqual(got, []state.AttemptOutcome{state.OutcomePassed}) {
			t.Fatalf("outcomes = %v", got)
		}
		if s := readText(t, filepath.Join(repo, "a.txt")); s != "work\n" {
			t.Fatalf("a.txt = %q", s)
		}
	})

	// The TypeScript reads what the reviewer sees; that form is in
	// review_test.go. A gate sees the same uncommitted diff, so here a gate
	// reports it too. See ADR 0212.
	t.Run("lets the gates and the reviewer see work that was committed away", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := harness(t, repo,
			map[string]any{"gates": []any{gate("diff", "git diff HEAD --name-only")}, "policy": policy("max_attempts", 1)},
			[]any{task("T1", "first")}, newStub(commitsItself(t, repo, "b.txt")))

		h.run(t)

		attempts := h.store.Task("T1").Attempts
		if len(attempts) != 1 || len(attempts[0].Gates) != 1 {
			t.Fatalf("attempts = %+v", attempts)
		}
		if diffSeen := attempts[0].Gates[0].Output; !strings.Contains(diffSeen, "b.txt") {
			t.Fatalf("the gate saw %q", diffSeen)
		}
	})

	t.Run("keeps the work in exactly one commit, Kalfa's own", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := harness(t, repo, nil, []any{task("T1", "first")}, newStub(commitsItself(t, repo, "c.txt")))
		h.run(t)

		subjects := lines(gitIn(t, repo, "log", "--format=%s"))
		if slices.Contains(subjects, "the worker committing on its own") {
			t.Fatalf("the worker's commit survived: %v", subjects)
		}
		if !slices.ContainsFunc(subjects, func(s string) bool { return strings.HasPrefix(s, "T1:") }) {
			t.Fatalf("no task commit: %v", subjects)
		}
	})

	t.Run("returns the branch to its pre-attempt tip when the worker made several commits", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		before := ""
		commitsTwice := func(p string) types.AgentRun {
			before = gitIn(t, repo, "rev-parse", "HEAD")
			commitsItself(t, repo, "d1.txt")(p)
			writeFile(t, filepath.Join(repo, "d2.txt"), "more\n")
			gitIn(t, repo, "add", "--all")
			gitIn(t, repo, "commit", "-q", "-m", "the worker committing again")
			return okRun()
		}
		h := harness(t, repo, map[string]any{"policy": policy("max_attempts", 1)},
			[]any{task("T1", "first")}, newStub(commitsTwice))
		h.run(t)

		if got := outcomes(h.store.Task("T1")); !reflect.DeepEqual(got, []state.AttemptOutcome{state.OutcomePassed}) {
			t.Fatalf("outcomes = %v", got)
		}
		subjects := lines(gitIn(t, repo, "log", "--format=%s"))
		for _, s := range []string{"the worker committing on its own", "the worker committing again"} {
			if slices.Contains(subjects, s) {
				t.Fatalf("%q survived: %v", s, subjects)
			}
		}
		// Kalfa's commit sits directly on the pre-attempt tip and carries both
		// commits' work.
		taskCommit := gitIn(t, repo, "log", "--format=%H", "--grep=^T1:", "-1")
		if parent := gitIn(t, repo, "rev-parse", taskCommit+"~1"); parent != before {
			t.Fatalf("task commit's parent = %s, want %s", parent, before)
		}
		files := lines(gitIn(t, repo, "show", "--name-only", "--format=", taskCommit))
		if !slices.Contains(files, "d1.txt") || !slices.Contains(files, "d2.txt") {
			t.Fatalf("task commit files = %v", files)
		}
	})
}

func TestRunnerTheBlockedReportMatchesReality(t *testing.T) {
	t.Parallel()
	t.Run("does not send you to an empty stash when nothing was stashed", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := harness(t, repo,
			map[string]any{
				"gates":  []any{gate("fails", "exit 1")},
				"policy": policy("max_attempts", 1, "stash_failed_work", false),
			},
			[]any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")))

		h.run(t)
		blocked := readText(t, filepath.Join(repo, "BLOCKED.md"))
		if strings.Contains(blocked, "the work is in the stash") {
			t.Fatalf("BLOCKED.md points at a stash:\n%s", blocked)
		}
		if !strings.Contains(blocked, "nothing was stashed") {
			t.Fatalf("BLOCKED.md does not say nothing was stashed:\n%s", blocked)
		}
	})

	t.Run("points at the stash when there really is one", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := harness(t, repo,
			map[string]any{"gates": []any{gate("fails", "exit 1")}, "policy": policy("max_attempts", 1)},
			[]any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")))

		h.run(t)
		if blocked := readText(t, filepath.Join(repo, "BLOCKED.md")); !strings.Contains(blocked, "the work is in the stash") {
			t.Fatalf("BLOCKED.md does not point at the stash:\n%s", blocked)
		}
	})
}

func TestRunnerDecisionRecordsSurviveABlock(t *testing.T) {
	t.Parallel()
	// A builder that reasons in writing and then fails its gate anyway.
	arguesAndFails := func(t *testing.T, repo string) func(string) types.AgentRun {
		return func(string) types.AgentRun {
			writeFile(t, filepath.Join(repo, "docs", "adr", "0001-use-exact-arithmetic.md"),
				"# 0001. Use exact arithmetic\n\n- **Status:** accepted\n\n## Context\nThe suite cannot be satisfied as specified.\n")
			writeFile(t, filepath.Join(repo, "a.txt"), "attempted\n")
			return okRun()
		}
	}
	failing := gate("check", `node -e "process.exit(1)"`)
	cfg := map[string]any{"gates": []any{failing}, "policy": policy("max_attempts", 1)}

	t.Run("counts what a blocked task recorded, before the stash takes it away", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := harness(t, repo, cfg, []any{task("T1", "first")}, newStub(arguesAndFails(t, repo)))

		if summary := h.run(t); summary.Counts[state.TaskBlocked] != 1 {
			t.Fatalf("counts = %v", summary.Counts)
		}
		if n := h.store.Task("T1").AdrsWritten; n == nil || *n != 1 {
			t.Fatalf("adrsWritten = %v", n)
		}
	})

	t.Run("tells the reader the records are in the stash, not in their tree", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := harness(t, repo, cfg, []any{task("T1", "first")}, newStub(arguesAndFails(t, repo)))
		h.run(t)

		blocked := readText(t, filepath.Join(repo, "BLOCKED.md"))
		if !strings.Contains(blocked, "DECISIONS RECORDED: 1") || !strings.Contains(blocked, "In the stash below") {
			t.Fatalf("BLOCKED.md:\n%s", blocked)
		}
		// And the records really are gone from the tree, which is why it says so.
		if exists(filepath.Join(repo, "docs", "adr", "0001-use-exact-arithmetic.md")) {
			t.Fatal("the record is still in the tree")
		}
	})

	t.Run("says nothing when a blocked task recorded nothing", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := harness(t, repo, cfg, []any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")))
		h.run(t)

		if n := h.store.Task("T1").AdrsWritten; n != nil {
			t.Fatalf("adrsWritten = %v", *n)
		}
		if blocked := readText(t, filepath.Join(repo, "BLOCKED.md")); strings.Contains(blocked, "DECISIONS RECORDED") {
			t.Fatalf("BLOCKED.md:\n%s", blocked)
		}
	})
}

// journalKeys reads the journal and returns, per event type, the key
// sequence of its first occurrence.
func journalKeys(t *testing.T, repo string) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, line := range lines(readText(t, filepath.Join(repo, ".kalfa", "journal.jsonl"))) {
		if line == "" {
			continue
		}
		v, err := jsstr.Parse([]byte(line))
		if err != nil {
			t.Fatalf("journal line %q: %v", line, err)
		}
		obj := v.(*jsstr.Object)
		typ, _ := obj.Get("type")
		if _, seen := out[typ.(string)]; !seen {
			out[typ.(string)] = obj.Keys()
		}
	}
	return out
}

func firstEvent(t *testing.T, repo, typ string) *jsstr.Object {
	t.Helper()
	for _, line := range lines(readText(t, filepath.Join(repo, ".kalfa", "journal.jsonl"))) {
		if line == "" {
			continue
		}
		v, err := jsstr.Parse([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		obj := v.(*jsstr.Object)
		if got, _ := obj.Get("type"); got == typ {
			return obj
		}
	}
	t.Fatalf("no %s event", typ)
	return nil
}

// Go-only: the journal events the runner writes have the keys of the
// TypeScript object literals, in their order, with undefined fields left out.
func TestRunnerJournalKeyOrder(t *testing.T) {
	t.Parallel()
	repo := newRunnerRepo(t)
	attempt := 0
	builder := newStub(func(string) types.AgentRun {
		attempt++
		switch attempt {
		case 1: // T1: work the gate rejects
			writeFile(t, filepath.Join(repo, "a.txt"), "x\n")
		case 2: // T1: the worker commits its own work, and the gate passes
			writeFile(t, filepath.Join(repo, ".git", "kalfa-flag"), "")
			writeFile(t, filepath.Join(repo, "b.txt"), "y\n")
			gitIn(t, repo, "add", "--all")
			gitIn(t, repo, "commit", "-q", "-m", "worker commit")
		default: // T2: always fails its gate
			writeFile(t, filepath.Join(repo, "c.txt"), "z\n")
		}
		return okRun()
	})
	h := harness(t, repo,
		map[string]any{
			"gates":  []any{flagGate("check", ".git/kalfa-flag"), gate("never", "exit 1")},
			"policy": policy("max_attempts", 2),
		},
		[]any{
			task("T1", "first", "gates", []any{"check"}),
			task("T2", "second", "gates", []any{"never"}),
			task("T3", "third", "deps", []any{"T2"}),
		},
		builder)
	h.run(t)

	head := []string{"at", "runId", "type"}
	want := map[string][]string{
		"run_start":            {"total", "branch", "baseCommit", "goal", "order"},
		"task_start":           {"taskId", "title"},
		"attempt_start":        {"taskId", "attempt", "headBefore"},
		"phase":                {"taskId", "attempt", "phase"},
		"command_finished":     {"taskId", "attempt", "phase", "name", "ok", "durationMs"},
		"agent_done":           {"taskId", "attempt", "phase", "ok", "costUsd", "durationMs", "toolCalls", "toolEventsSupported", "summary"},
		"gates_done":           {"taskId", "attempt", "phase", "results"},
		"retry_decision":       {"taskId", "attempt", "evidence", "feedback"},
		"worker_commit_undone": {"taskId", "attempt", "headBefore"},
		"task_done":            {"taskId", "attempt", "commit"},
		"task_blocked":         {"taskId", "attempt", "reason", "adrsWritten", "stashRef", "evidence"},
		"task_skipped":         {"taskId", "reason"},
		"run_end":              {"counts", "costUsd"},
	}
	got := journalKeys(t, repo)
	for typ, keys := range want {
		if !reflect.DeepEqual(got[typ], append(append([]string{}, head...), keys...)) {
			t.Errorf("%s keys = %v, want %v", typ, got[typ], append(head, keys...))
		}
	}

	results, _ := firstEvent(t, repo, "gates_done").Get("results")
	first := results.([]any)[0].(*jsstr.Object)
	if keys := first.Keys(); !reflect.DeepEqual(keys, []string{"name", "ok", "exitCode", "command", "durationMs"}) {
		t.Errorf("gates_done result keys = %v", keys)
	}
	feedback, _ := firstEvent(t, repo, "retry_decision").Get("feedback")
	if keys := feedback.([]any)[0].(*jsstr.Object).Keys(); !reflect.DeepEqual(keys, []string{"kind", "source", "detail"}) {
		t.Errorf("retry_decision feedback keys = %v", keys)
	}
	counts, _ := firstEvent(t, repo, "run_end").Get("counts")
	if keys := counts.(*jsstr.Object).Keys(); !reflect.DeepEqual(keys, []string{"pending", "running", "done", "blocked", "skipped"}) {
		t.Errorf("run_end counts keys = %v", keys)
	}
	if reason, _ := firstEvent(t, repo, "task_skipped").Get("reason"); reason != "dependencies not satisfied: T2" {
		t.Errorf("task_skipped reason = %v", reason)
	}
}

// Go-only: parallel lanes are not ported yet, and a run in a worktree that
// would use them says so instead of running one task at a time silently.
func TestRunnerRefusesParallelLanes(t *testing.T) {
	t.Parallel()
	repo := newRunnerRepo(t)
	wt := filepath.Join(t.TempDir(), "wt")
	gitIn(t, repo, "worktree", "add", "-q", "-b", "kalfa/testrun", wt)
	cfg := mustConfig(t, map[string]any{"isolation": map[string]any{"mode": "worktree"}, "policy": policy("parallel", 2)})
	p, issues := plan.ParsePlan(map[string]any{"version": 1, "goal": "test", "tasks": []any{task("T1", "first")}})
	if len(issues) > 0 {
		t.Fatalf("plan: %s", validation.FormatValidationErrors(issues))
	}
	store, err := state.NewStateStore(repo, "testrun", "plan.json", "", state.StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	j, err := journal.New(repo, "testrun", "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := New(Options{
		Cwd: repo, WorkDir: wt, Config: cfg, Plan: p, PlanPath: "plan.json", RunID: "testrun",
		Store: store, Journal: j, MakeInvoker: func(string) agents.Invoker { return newStub(ok) },
	})
	if _, err := r.Run(context.Background()); err != errParallel {
		t.Fatalf("Run: %v, want %v", err, errParallel)
	}
}
