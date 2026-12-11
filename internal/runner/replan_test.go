package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/planning"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// This file ports part of describe('replanning after a block') of
// tests/replan.test.ts: against a real git repository with every agent
// stubbed — the planner included. Nothing here calls a real CLI.

// scripted is the scripted() agent of tests/replan.test.ts: it also
// remembers what it was asked. Past the end of its script, the last step
// repeats.
type scripted struct {
	label   string
	mu      sync.Mutex
	script  []func() types.AgentRun
	prompts []string
}

func newScripted(label string, script ...func() types.AgentRun) *scripted {
	return &scripted{label: label, script: script}
}

func (s *scripted) Provider() string { return "claude" }
func (s *scripted) Label() string    { return s.label }

func (s *scripted) Invoke(_ context.Context, prompt string, _ agents.InvokeOptions) (types.AgentRun, error) {
	s.mu.Lock()
	s.prompts = append(s.prompts, prompt)
	step := s.script[min(len(s.prompts)-1, len(s.script)-1)]
	s.mu.Unlock()
	return step(), nil
}

func (s *scripted) seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.prompts)
}

func okWith(text string) types.AgentRun {
	return types.AgentRun{Text: text, Ok: true, CostUsd: 0.01, CostKnown: boolPtr(true), DurationMs: 5}
}

// writesFile is writes() of tests/replan.test.ts.
func writesFile(t *testing.T, repo, name string) func() types.AgentRun {
	return func() types.AgentRun {
		writeFile(t, filepath.Join(repo, name), "x\n")
		return okWith("done")
	}
}

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

func answerWith(t *testing.T, payload any) func() types.AgentRun {
	text := jsonOf(t, payload)
	return func() types.AgentRun { return okWith(text) }
}

// noBad fails while bad.txt exists in the tree. Cross-platform: node is on
// PATH.
var noBad = map[string]any{
	"name": "no-bad",
	"run":  `node -e "process.exit(require('fs').existsSync('bad.txt') ? 1 : 0)"`,
}

type replanSetup struct {
	policy        map[string]any
	tasks         []any
	builder       agents.Invoker
	planner       agents.Invoker
	providerClock agents.ProviderClock
	// The plan to run instead of one parsed from tasks.
	plan *plan.Plan
}

type replanRun struct {
	runner  *Runner
	store   *state.StateStore
	journal *journal.Journal
}

func (h replanRun) run(t *testing.T) RunSummary {
	t.Helper()
	summary, err := h.runner.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return summary
}

// setupReplan is setup() of tests/replan.test.ts.
func setupReplan(t *testing.T, repo string, opts replanSetup) replanRun {
	t.Helper()
	pol := map[string]any{"review": false, "max_attempts": 1}
	for k, v := range opts.policy {
		pol[k] = v
	}
	cfg := mustConfig(t, map[string]any{"gates": []any{noBad}, "policy": pol})
	p, issues := plan.ParsePlan(map[string]any{"version": 1, "goal": "test", "tasks": opts.tasks})
	if len(issues) > 0 {
		t.Fatalf("plan: %s", validation.FormatValidationErrors(issues))
	}
	if opts.plan != nil {
		p = *opts.plan
	}
	planFile := filepath.Join(repo, "kalfa.plan.json")
	if _, err := os.Stat(planFile); err != nil {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(p); err != nil {
			t.Fatal(err)
		}
		writeFile(t, planFile, buf.String())
		gitIn(t, repo, "add", ".")
		gitIn(t, repo, "commit", "-q", "-m", "plan")
	}
	store, err := state.NewStateStore(repo, "testrun", "kalfa.plan.json", "", state.StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	j, err := journal.New(repo, "testrun", "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ro := Options{
		Cwd:           repo,
		Config:        cfg,
		Plan:          p,
		PlanPath:      "kalfa.plan.json",
		RunID:         "testrun",
		Store:         store,
		Journal:       j,
		ProviderClock: opts.providerClock,
		MakeInvoker:   func(string) agents.Invoker { return opts.builder },
	}
	if opts.planner != nil {
		ro.MakePlanner = func() agents.Invoker { return opts.planner }
	}
	return replanRun{runner: New(ro), store: store, journal: j}
}

// three is THREE of tests/replan.test.ts.
func three() []any {
	return []any{
		task("T1", "base"),
		task("T2", "the impossible one", "deps", []any{"T1"}),
		task("T3", "docs", "deps", []any{"T2"}),
	}
}

// goodRevision is GOOD_REVISION: a valid revision of three() after T2
// blocks.
func goodRevision() map[string]any {
	return map[string]any{
		"summary": "T2 demanded the impossible; rewritten narrower, and docs never needed it.",
		"tasks": []any{
			map[string]any{"id": "T2b", "title": "the possible one", "details": "narrower", "deps": []any{"T1"}},
			map[string]any{"id": "T3", "title": "docs", "deps": []any{}},
		},
		"changes": []any{
			map[string]any{"kind": "rewrite", "task": "T2", "into": []any{"T2b"}, "why": "the acceptance criterion could not be met"},
			map[string]any{"kind": "remove_dep", "task": "T3", "dep": "T2", "why": "docs do not import T2 code"},
			map[string]any{"kind": "edit", "task": "T3", "why": "dependency removed"},
		},
	}
}

func eventsOf(j *journal.Journal, typ string) []map[string]any {
	out := []map[string]any{}
	for _, e := range j.Read() {
		if e["type"] == typ {
			out = append(out, e)
		}
	}
	return out
}

func status(t *testing.T, store *state.StateStore, id string) state.TaskStatus {
	t.Helper()
	return store.Task(id).Status
}

func TestReplanningAfterABlock(t *testing.T) {
	t.Parallel()
	t.Run("rewrites the blocked task, runs it, and runs the dependents instead of skipping them", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		writeFile(t, filepath.Join(repo, "docs", "SPEC.md"),
			"# Spec\n\n## Behaviour\n\nstuff\n\n## Non-goals\n\n- no caching layer\n\n## Later\n\nx\n")
		builder := newScripted("stub", writesFile(t, repo, "a.txt"), writesFile(t, repo, "bad.txt"),
			writesFile(t, repo, "b.txt"), writesFile(t, repo, "c.txt"))
		planner := newScripted("planner", answerWith(t, goodRevision()))
		h := setupReplan(t, repo, replanSetup{tasks: three(), builder: builder, planner: planner})

		summary := h.run(t)

		if summary.Counts[state.TaskDone] != 3 || summary.Counts[state.TaskBlocked] != 1 || summary.Counts[state.TaskSkipped] != 0 {
			t.Fatalf("counts = %v", summary.Counts)
		}
		if s := status(t, h.store, "T2"); s != state.TaskBlocked {
			t.Fatalf("T2 = %s", s)
		}
		if s := status(t, h.store, "T2b"); s != state.TaskDone {
			t.Fatalf("T2b = %s", s)
		}
		if c := h.store.Task("T2b").Commit; c == nil || *c == "" {
			t.Fatal("T2b has no commit")
		}
		if s := status(t, h.store, "T3"); s != state.TaskDone {
			t.Fatalf("T3 = %s", s)
		}
		if s := gitIn(t, repo, "status", "--porcelain"); s != "" {
			t.Fatalf("tree is not clean: %q", s)
		}

		// What the planner was told.
		prompts := planner.seen()
		if len(prompts) == 0 {
			t.Fatal("the planner was never asked")
		}
		prompt := prompts[0]
		t1Commit := h.store.Task("T1").Commit
		if t1Commit == nil {
			t.Fatal("T1 has no commit")
		}
		for _, want := range []string{"T1: base", (*t1Commit)[:8], `"id": "T2"`, "GATES: failed", "no caching layer"} {
			if !strings.Contains(prompt, want) {
				t.Fatalf("prompt lacks %q:\n%s", want, prompt)
			}
		}
		if strings.Contains(prompt, "## Later") {
			t.Fatalf("prompt contains ## Later:\n%s", prompt)
		}

		// The plan file on the run branch is the revision, committed on its own.
		if !strings.Contains(gitIn(t, repo, "log", "--format=%s"), "kalfa: replan after T2") {
			t.Fatal("no replan commit")
		}
		var committed struct {
			Tasks []struct {
				ID string `json:"id"`
			} `json:"tasks"`
		}
		if err := json.Unmarshal([]byte(gitIn(t, repo, "show", "HEAD:kalfa.plan.json")), &committed); err != nil {
			t.Fatal(err)
		}
		gotIDs := []string{}
		for _, task := range committed.Tasks {
			gotIDs = append(gotIDs, task.ID)
		}
		if !slices.Equal(gotIDs, []string{"T1", "T2b", "T3"}) {
			t.Fatalf("committed plan tasks = %v", gotIDs)
		}

		// Versioned in the run's state directory, original included.
		runDir := filepath.Join(repo, ".kalfa", "runs", "testrun")
		if _, err := os.Stat(filepath.Join(runDir, "plan.rev-0.json")); err != nil {
			t.Fatal(err)
		}
		rev := planning.RevisionPaths(runDir, 1)
		if _, err := os.Stat(rev.Plan); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(readText(t, rev.Rationale), "docs do not import T2 code") {
			t.Fatal("rationale lacks the change's reason")
		}
		revisedPlan, err := planning.LoadRevision(repo, rev.Plan)
		if err != nil {
			t.Fatal(err)
		}
		if len(revisedPlan.Tasks) != 3 {
			t.Fatalf("revision has %d tasks", len(revisedPlan.Tasks))
		}
		ap := h.store.Run().ActivePlan
		if ap == nil || ap.Path != ".kalfa/runs/testrun/plan.rev-1.json" || ap.Revision != 1 {
			t.Fatalf("activePlan = %+v", ap)
		}

		// Never silent: journal, BLOCKED.md, board.
		revised := eventsOf(h.journal, "plan_revised")
		if len(revised) != 1 {
			t.Fatalf("plan_revised events = %d", len(revised))
		}
		if changes, _ := revised[0]["changes"].([]any); len(changes) != 3 {
			t.Fatalf("changes = %v", revised[0]["changes"])
		}
		blocked := readText(t, filepath.Join(repo, "BLOCKED.md"))
		for _, want := range []string{"Replanned after T2 (revision 1)", "the acceptance criterion could not be met"} {
			if !strings.Contains(blocked, want) {
				t.Fatalf("BLOCKED.md lacks %q:\n%s", want, blocked)
			}
		}
		board := readText(t, filepath.Join(repo, "TASKS.md"))
		for _, want := range []string{"## Plan revised", "docs do not import T2 code"} {
			if !strings.Contains(board, want) {
				t.Fatalf("TASKS.md lacks %q:\n%s", want, board)
			}
		}
		if !regexp.MustCompile(`T2: the impossible one \| blocked, replanned \(rev 1\)`).MatchString(board) {
			t.Fatalf("TASKS.md does not mark T2 replanned:\n%s", board)
		}
	})

	t.Run("feeds validation errors back and falls back to skipping after three invalid revisions", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		bad := answerWith(t, map[string]any{
			"tasks":   []any{map[string]any{"id": "T2", "title": "same id again"}},
			"changes": []any{},
		})
		builder := newScripted("stub", writesFile(t, repo, "a.txt"), writesFile(t, repo, "bad.txt"))
		planner := newScripted("planner", bad, bad, bad, answerWith(t, goodRevision()))
		h := setupReplan(t, repo, replanSetup{tasks: three(), builder: builder, planner: planner})

		summary := h.run(t)

		prompts := planner.seen()
		if len(prompts) != 3 {
			t.Fatalf("planner prompts = %d, want 3", len(prompts))
		}
		if !strings.Contains(prompts[1], "previous revision was rejected") {
			t.Fatalf("second prompt lacks the rejection:\n%s", prompts[1])
		}
		if !strings.Contains(prompts[1], `"T2" is the task that blocked`) {
			t.Fatalf("second prompt lacks the error:\n%s", prompts[1])
		}
		if summary.Counts[state.TaskSkipped] != 1 {
			t.Fatalf("counts = %v", summary.Counts)
		}
		if s := status(t, h.store, "T3"); s != state.TaskSkipped {
			t.Fatalf("T3 = %s", s)
		}

		replans := h.store.Run().Replans
		if len(replans) != 1 {
			t.Fatalf("replans = %d", len(replans))
		}
		if replans[0].Outcome != "failed" || replans[0].Tries != 3 {
			t.Fatalf("replan = %+v", replans[0])
		}
		if h.store.Run().ActivePlan != nil {
			t.Fatalf("activePlan = %+v", h.store.Run().ActivePlan)
		}
		if n := len(eventsOf(h.journal, "replan_failed")); n != 1 {
			t.Fatalf("replan_failed events = %d", n)
		}
		if !strings.Contains(readText(t, filepath.Join(repo, "BLOCKED.md")), "Replanning after T2 failed") {
			t.Fatal("BLOCKED.md does not say the replan failed")
		}
		if !strings.Contains(readText(t, filepath.Join(repo, "TASKS.md")), "Replanning after T2 failed") {
			t.Fatal("TASKS.md does not say the replan failed")
		}
		// The plan file is untouched.
		if slices.Contains(lines(gitIn(t, repo, "log", "--format=%s")), "kalfa: replan after T2") {
			t.Fatal("a replan commit was made")
		}
		var committed struct {
			Tasks []struct {
				ID string `json:"id"`
			} `json:"tasks"`
		}
		if err := json.Unmarshal([]byte(gitIn(t, repo, "show", "HEAD:kalfa.plan.json")), &committed); err != nil {
			t.Fatal(err)
		}
		gotIDs := []string{}
		for _, task := range committed.Tasks {
			gotIDs = append(gotIDs, task.ID)
		}
		if !slices.Equal(gotIDs, []string{"T1", "T2", "T3"}) {
			t.Fatalf("committed plan tasks = %v", gotIDs)
		}
	})

	t.Run("waits out a transient planner provider failure and replans, through the runner", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		limited := func() types.AgentRun {
			msg := "rate limited"
			return types.AgentRun{
				Text:            "",
				Ok:              false,
				Error:           &msg,
				ProviderFailure: &types.ProviderFailure{Kind: types.ProviderTransient, Message: "rate limited"},
				CostUsd:         0,
				CostKnown:       boolPtr(true),
				DurationMs:      1,
			}
		}
		start, err := time.Parse(time.RFC3339, "2026-01-01T00:00:00Z")
		if err != nil {
			t.Fatal(err)
		}
		var mu sync.Mutex
		now := start.UnixMilli()
		slept := []int64{}
		clock := agents.ProviderClock{
			Now: func() int64 {
				mu.Lock()
				defer mu.Unlock()
				return now
			},
			Sleep: func(_ context.Context, ms int64) error {
				mu.Lock()
				defer mu.Unlock()
				slept = append(slept, ms)
				now += ms
				return nil
			},
		}
		builder := newScripted("stub", writesFile(t, repo, "a.txt"), writesFile(t, repo, "bad.txt"),
			writesFile(t, repo, "b.txt"), writesFile(t, repo, "c.txt"))
		planner := newScripted("planner", limited, answerWith(t, goodRevision()))
		h := setupReplan(t, repo, replanSetup{tasks: three(), builder: builder, planner: planner, providerClock: clock})

		summary := h.run(t)

		if n := len(planner.seen()); n != 2 {
			t.Fatalf("planner prompts = %d, want 2", n)
		}
		mu.Lock()
		sleeps := len(slept)
		mu.Unlock()
		if sleeps != 1 {
			t.Fatalf("sleeps = %d, want 1", sleeps)
		}
		if n := len(eventsOf(h.journal, "provider_wait")); n != 1 {
			t.Fatalf("provider_wait events = %d", n)
		}
		if n := len(eventsOf(h.journal, "replan_skipped")); n != 0 {
			t.Fatalf("replan_skipped events = %d", n)
		}
		if summary.StoppedEarly != "" {
			t.Fatalf("stoppedEarly = %q", summary.StoppedEarly)
		}
		replans := h.store.Run().Replans
		if len(replans) == 0 || replans[0].Outcome != "revised" {
			t.Fatalf("replans = %+v", replans)
		}
		if !h.store.IsDone("T2b") || !h.store.IsDone("T3") {
			t.Fatalf("T2b = %s, T3 = %s", status(t, h.store, "T2b"), status(t, h.store, "T3"))
		}
	})

	t.Run("rejects a revision that changes a done task, and accepts the corrected one", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		touches := goodRevision()
		touches["tasks"] = append([]any{map[string]any{"id": "T1", "title": "base, but different"}},
			goodRevision()["tasks"].([]any)...)
		builder := newScripted("stub", writesFile(t, repo, "a.txt"), writesFile(t, repo, "bad.txt"),
			writesFile(t, repo, "b.txt"), writesFile(t, repo, "c.txt"))
		planner := newScripted("planner", answerWith(t, touches), answerWith(t, goodRevision()))
		h := setupReplan(t, repo, replanSetup{tasks: three(), builder: builder, planner: planner})

		h.run(t)

		prompts := planner.seen()
		if len(prompts) != 2 {
			t.Fatalf("planner prompts = %d, want 2", len(prompts))
		}
		if !strings.Contains(prompts[1], `"T1" is done and cannot be changed`) {
			t.Fatalf("second prompt lacks the error:\n%s", prompts[1])
		}
		if n := len(h.store.Task("T1").Attempts); n != 1 {
			t.Fatalf("T1 attempts = %d, want 1", n)
		}
		if s := status(t, h.store, "T2b"); s != state.TaskDone {
			t.Fatalf("T2b = %s", s)
		}
	})
}

// With MakeInvoker set and no MakePlanner, a block never reaches a planner —
// least of all a real CLI — and the dependents are skipped as before.
func TestReplanWithoutAPlannerSkipsTheDependents(t *testing.T) {
	t.Parallel()
	repo := newRunnerRepo(t)
	builder := newScripted("stub", writesFile(t, repo, "a.txt"), writesFile(t, repo, "bad.txt"))
	h := setupReplan(t, repo, replanSetup{tasks: three(), builder: builder})

	summary := h.run(t)

	if summary.Counts[state.TaskDone] != 1 || summary.Counts[state.TaskBlocked] != 1 || summary.Counts[state.TaskSkipped] != 1 {
		t.Fatalf("counts = %v", summary.Counts)
	}
	if s := status(t, h.store, "T3"); s != state.TaskSkipped {
		t.Fatalf("T3 = %s", s)
	}
	skipped := eventsOf(h.journal, "replan_skipped")
	if len(skipped) != 1 || skipped[0]["reason"] != "no planner available" {
		t.Fatalf("replan_skipped = %v", skipped)
	}
	if n := len(eventsOf(h.journal, "replan_start")); n != 0 {
		t.Fatalf("replan_start events = %d", n)
	}
	if len(h.store.Run().Replans) != 0 {
		t.Fatalf("replans = %+v", h.store.Run().Replans)
	}
}
