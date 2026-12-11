package runner

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// This file ports the rest of describe('replanning after a block'), and
// describe('resuming a replanned run') and describe('replanning inside a
// worktree') of tests/replan.test.ts.

func TestReplanningLimits(t *testing.T) {
	t.Parallel()
	t.Run("honours max_replans: a rewritten task that blocks again is not replanned past the limit", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		revision := map[string]any{
			"tasks": []any{
				map[string]any{"id": "T1b", "title": "base, retried"},
				map[string]any{"id": "T2", "title": "next", "deps": []any{"T1b"}},
			},
			"changes": []any{
				map[string]any{"kind": "rewrite", "task": "T1", "into": []any{"T1b"}, "why": "try it smaller"},
				map[string]any{"kind": "remove_dep", "task": "T2", "dep": "T1", "why": "now needs the rewrite instead"},
				map[string]any{"kind": "edit", "task": "T2", "why": "depends on T1b"},
			},
		}
		builder := newScripted("stub", writesFile(t, repo, "bad.txt"))
		planner := newScripted("planner", answerWith(t, revision))
		h := setupReplan(t, repo, replanSetup{
			// Raised, so the run is stopped by max_replans and not by the block limit.
			policy:  map[string]any{"max_replans": 1, "abort_after_consecutive_blocks": 10},
			tasks:   []any{task("T1", "base"), task("T2", "next", "deps", []any{"T1"})},
			builder: builder,
			planner: planner,
		})

		summary := h.run(t)

		if n := len(planner.seen()); n != 1 {
			t.Fatalf("planner prompts = %d, want 1", n)
		}
		if s := status(t, h.store, "T1"); s != state.TaskBlocked {
			t.Fatalf("T1 = %s", s)
		}
		if s := status(t, h.store, "T1b"); s != state.TaskBlocked {
			t.Fatalf("T1b = %s", s)
		}
		if s := status(t, h.store, "T2"); s != state.TaskSkipped {
			t.Fatalf("T2 = %s", s)
		}
		if n := summary.Counts[state.TaskBlocked]; n != 2 {
			t.Fatalf("blocked = %d, want 2", n)
		}
		skipped := eventsOf(h.journal, "replan_skipped")
		if len(skipped) != 1 {
			t.Fatalf("replan_skipped events = %d, want 1", len(skipped))
		}
		if reason, _ := skipped[0]["reason"].(string); !strings.Contains(reason, "max_replans") {
			t.Fatalf("reason = %v", skipped[0]["reason"])
		}
		if blocked := readText(t, filepath.Join(repo, "BLOCKED.md")); !strings.Contains(blocked, "Not replanned after T1b") {
			t.Fatalf("BLOCKED.md lacks the skip:\n%s", blocked)
		}
	})

	t.Run("does not reset the consecutive-block count: a replanned task blocking again counts", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		revision := map[string]any{
			"tasks":   []any{map[string]any{"id": "T1b", "title": "base, retried"}},
			"changes": []any{map[string]any{"kind": "rewrite", "task": "T1", "into": []any{"T1b"}, "why": "try it smaller"}},
		}
		builder := newScripted("stub", writesFile(t, repo, "bad.txt"))
		planner := newScripted("planner", answerWith(t, revision))
		h := setupReplan(t, repo, replanSetup{
			policy:  map[string]any{"abort_after_consecutive_blocks": 2},
			tasks:   []any{task("T1", "base")},
			builder: builder,
			planner: planner,
		})

		summary := h.run(t)

		// toContain in the TypeScript; the whole text is the same.
		if summary.StoppedEarly != "2 consecutive tasks blocked — stopping rather than burning budget" {
			t.Fatalf("stoppedEarly = %q", summary.StoppedEarly)
		}
	})

	t.Run("skips replanning once the cost ceiling is reached", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		builder := newScripted("stub", writesFile(t, repo, "bad.txt"))
		planner := newScripted("planner", answerWith(t, goodRevision()))
		h := setupReplan(t, repo, replanSetup{
			policy:  map[string]any{"max_run_cost_usd": 0.005},
			tasks:   three(),
			builder: builder,
			planner: planner,
		})

		h.run(t)

		if n := len(planner.seen()); n != 0 {
			t.Fatalf("planner prompts = %d, want 0", n)
		}
		skipped := eventsOf(h.journal, "replan_skipped")
		if len(skipped) == 0 {
			t.Fatal("no replan_skipped event")
		}
		if reason, _ := skipped[0]["reason"].(string); !strings.Contains(reason, "cost ceiling") {
			t.Fatalf("reason = %v", skipped[0]["reason"])
		}
	})

	t.Run("does nothing new when replanning is turned off", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		builder := newScripted("stub", writesFile(t, repo, "a.txt"), writesFile(t, repo, "bad.txt"))
		planner := newScripted("planner", answerWith(t, goodRevision()))
		h := setupReplan(t, repo, replanSetup{
			policy:  map[string]any{"replan": false},
			tasks:   three(),
			builder: builder,
			planner: planner,
		})

		h.run(t)

		if n := len(planner.seen()); n != 0 {
			t.Fatalf("planner prompts = %d, want 0", n)
		}
		if s := status(t, h.store, "T3"); s != state.TaskSkipped {
			t.Fatalf("T3 = %s", s)
		}
		if n := len(h.store.Run().Replans); n != 0 {
			t.Fatalf("replans = %d, want 0", n)
		}
	})

	t.Run("replans with commit_per_task off, where the board is legitimately uncommitted", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		builder := newScripted("stub", writesFile(t, repo, "a.txt"), writesFile(t, repo, "bad.txt"),
			writesFile(t, repo, "b.txt"), writesFile(t, repo, "c.txt"))
		planner := newScripted("planner", answerWith(t, goodRevision()))
		h := setupReplan(t, repo, replanSetup{
			policy:  map[string]any{"commit_per_task": false},
			tasks:   three(),
			builder: builder,
			planner: planner,
		})

		h.run(t)

		replans := h.store.Run().Replans
		if len(replans) == 0 || replans[0].Outcome != "revised" {
			t.Fatalf("replans = %+v", replans)
		}
		if s := status(t, h.store, "T3"); s != state.TaskDone {
			t.Fatalf("T3 = %s", s)
		}
		if _, err := os.Stat(filepath.Join(repo, "TASKS.md")); err != nil {
			t.Fatal(err)
		}
		if list := gitIn(t, repo, "stash", "list"); strings.Contains(list, "replan") {
			t.Fatalf("stash list = %q", list)
		}
	})

	t.Run("fails the replan, and says why, when the planner writes to the repository", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		builder := newScripted("stub", writesFile(t, repo, "a.txt"), writesFile(t, repo, "bad.txt"))
		answer := answerWith(t, goodRevision())
		planner := newScripted("stub", func() types.AgentRun {
			writeFile(t, filepath.Join(repo, "sneaky.txt"), "x\n")
			return answer()
		})
		h := setupReplan(t, repo, replanSetup{tasks: three(), builder: builder, planner: planner})

		h.run(t)

		replans := h.store.Run().Replans
		if len(replans) == 0 || replans[0].Outcome != "failed" {
			t.Fatalf("replans = %+v", replans)
		}
		if e := replans[0].Error; e == nil || !strings.Contains(*e, "changed the repository") {
			t.Fatalf("error = %v", e)
		}
		if s := status(t, h.store, "T3"); s != state.TaskSkipped {
			t.Fatalf("T3 = %s", s)
		}
		if files := gitIn(t, repo, "ls-files"); strings.Contains(files, "sneaky.txt") {
			t.Fatalf("sneaky.txt is tracked:\n%s", files)
		}
	})

	t.Run("fails the replan when the planner swaps two status lines for one path that spells both", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		// A path with a line break in it, committed and marked skip-worktree so
		// it never needs to exist on disk (Windows refuses such a file name).
		// protectNTFS off is what lets a Windows git hold it in the index at all.
		gitIn(t, repo, "config", "core.protectNTFS", "false")
		writeFile(t, filepath.Join(repo, "one"), "one\n")
		writeFile(t, filepath.Join(repo, "two"), "two\n")
		gitIn(t, repo, "add", "one", "two")
		// Content no other file has, so git never pairs its deletion as a rename.
		hash := exec.Command("git", "hash-object", "-w", "--stdin")
		hash.Dir = repo
		hash.Stdin = strings.NewReader("a path with a line break\n")
		out, err := hash.Output()
		if err != nil {
			t.Fatalf("git hash-object: %v", err)
		}
		blob := strings.TrimSpace(string(out))
		tricky := "one\nD  two"
		gitIn(t, repo, "update-index", "--add", "--cacheinfo", "100644,"+blob+","+tricky)
		gitIn(t, repo, "commit", "-q", "-m", "tricky path")
		gitIn(t, repo, "update-index", "--skip-worktree", tricky)

		// T2 deletes `one` and `two`, then blocks. With commit_per_task and the
		// stash off its work stays staged: `D  one` and `D  two`.
		bad := writesFile(t, repo, "bad.txt")
		builder := newScripted("stub", writesFile(t, repo, "a.txt"), func() types.AgentRun {
			if err := os.Remove(filepath.Join(repo, "one")); err != nil {
				t.Error(err)
			}
			if err := os.Remove(filepath.Join(repo, "two")); err != nil {
				t.Error(err)
			}
			return bad()
		})
		// The planner puts `one` and `two` back and stages the deletion of the
		// one path whose status line, `D  one\nD  two`, reads character for
		// character as the two lines it removed.
		answer := answerWith(t, goodRevision())
		planner := newScripted("stub", func() types.AgentRun {
			st := exec.Command("git", "status", "--porcelain", "-z")
			st.Dir = repo
			raw, err := st.Output()
			if err != nil {
				t.Errorf("git status: %v", err)
			}
			entries := strings.Split(string(raw), "\x00")
			if !slices.Contains(entries, "D  one") || !slices.Contains(entries, "D  two") {
				t.Errorf("status entries = %q", entries)
			}
			gitIn(t, repo, "reset", "-q", "HEAD", "--", "one", "two")
			gitIn(t, repo, "checkout", "HEAD", "--", "one", "two")
			gitIn(t, repo, "update-index", "--force-remove", tricky)
			return answer()
		})
		h := setupReplan(t, repo, replanSetup{
			policy:  map[string]any{"commit_per_task": false, "stash_failed_work": false},
			tasks:   three(),
			builder: builder,
			planner: planner,
		})

		h.run(t)

		if n := len(planner.seen()); n != 1 {
			t.Fatalf("planner prompts = %d, want 1", n)
		}
		replans := h.store.Run().Replans
		if len(replans) == 0 || replans[0].Outcome != "failed" {
			t.Fatalf("replans = %+v", replans)
		}
		if e := replans[0].Error; e == nil || !strings.Contains(*e, "changed the repository") {
			t.Fatalf("error = %v", e)
		}
		if s := status(t, h.store, "T3"); s != state.TaskSkipped {
			t.Fatalf("T3 = %s", s)
		}
	})

	t.Run("counts planner spend in the run total", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		builder := newScripted("stub", writesFile(t, repo, "a.txt"), writesFile(t, repo, "bad.txt"),
			writesFile(t, repo, "b.txt"), writesFile(t, repo, "c.txt"))
		planner := newScripted("planner", answerWith(t, goodRevision()))
		h := setupReplan(t, repo, replanSetup{tasks: three(), builder: builder, planner: planner})

		summary := h.run(t)

		// Four builder calls and one planner call, at a cent each.
		if !closeTo(summary.CostUsd, 0.05, 2) {
			t.Fatalf("costUsd = %v, want 0.05", summary.CostUsd)
		}
		replans := h.store.Run().Replans
		if len(replans) == 0 || !closeTo(replans[0].CostUsd, 0.01, 2) {
			t.Fatalf("replans = %+v", replans)
		}
	})
}

func TestResumingAReplannedRun(t *testing.T) {
	t.Parallel()
	t.Run("loads the revised plan from state rather than the plan it was started with", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		original, issues := plan.ParsePlan(map[string]any{"version": 1, "goal": "test", "tasks": three()})
		if len(issues) > 0 {
			t.Fatalf("plan: %s", validation.FormatValidationErrors(issues))
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		// First invocation: T1 lands, T2 blocks, the planner revises — and the
		// operator presses Ctrl-C while it does.
		first := newScripted("stub", writesFile(t, repo, "a.txt"), writesFile(t, repo, "bad.txt"))
		answer := answerWith(t, goodRevision())
		planner := newScripted("stub", func() types.AgentRun {
			cancel()
			return answer()
		})
		one := setupReplan(t, repo, replanSetup{tasks: three(), builder: first, planner: planner})
		stopped, err := one.runner.Run(ctx)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if stopped.StoppedEarly != "aborted by user" {
			t.Fatalf("stoppedEarly = %q", stopped.StoppedEarly)
		}
		if _, ok := one.store.Run().Tasks.Get("T2b"); ok {
			t.Fatal("T2b has a record after the first invocation")
		}

		// Second invocation, same run id, handed the ORIGINAL plan as main.ts
		// would if the plan file had been put back.
		second := newScripted("stub", writesFile(t, repo, "b.txt"), writesFile(t, repo, "c.txt"))
		two := setupReplan(t, repo, replanSetup{tasks: three(), plan: &original, builder: second})
		summary := two.run(t)

		prompts := second.seen()
		if len(prompts) != 2 {
			t.Fatalf("builder prompts = %d, want 2", len(prompts))
		}
		if !strings.Contains(prompts[0], "T2b") {
			t.Fatalf("first prompt lacks T2b:\n%s", prompts[0])
		}
		if s := status(t, two.store, "T2"); s != state.TaskBlocked {
			t.Fatalf("T2 = %s", s)
		}
		if n := len(two.store.Task("T2").Attempts); n != 1 {
			t.Fatalf("T2 attempts = %d, want 1", n)
		}
		if s := status(t, two.store, "T2b"); s != state.TaskDone {
			t.Fatalf("T2b = %s", s)
		}
		if s := status(t, two.store, "T3"); s != state.TaskDone {
			t.Fatalf("T3 = %s", s)
		}
		if n := summary.Counts[state.TaskDone]; n != 3 {
			t.Fatalf("done = %d, want 3", n)
		}
		resumed := eventsOf(two.journal, "plan_resumed")
		if len(resumed) != 1 {
			t.Fatalf("plan_resumed events = %d, want 1", len(resumed))
		}
		// The event's fields, in the TypeScript's key order: the original plan
		// was handed in, so the plan file is ignored.
		line := lastLineWith(t, two.journal.Path(), `"plan_resumed"`)
		if !strings.Contains(line, `"revision":1,"path":".kalfa/runs/testrun/plan.rev-1.json","planFileIgnored":true`) {
			t.Fatalf("plan_resumed = %s", line)
		}
	})

	t.Run("refuses to resume when the active revision is missing, rather than run the original", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		builder := newScripted("stub", writesFile(t, repo, "a.txt"), writesFile(t, repo, "bad.txt"),
			writesFile(t, repo, "b.txt"), writesFile(t, repo, "c.txt"))
		planner := newScripted("planner", answerWith(t, goodRevision()))
		one := setupReplan(t, repo, replanSetup{tasks: three(), builder: builder, planner: planner})
		one.run(t)
		calls := len(builder.seen())

		if err := os.Remove(filepath.Join(repo, ".kalfa", "runs", "testrun", "plan.rev-1.json")); err != nil {
			t.Fatal(err)
		}
		two := setupReplan(t, repo, replanSetup{tasks: three(), builder: builder})
		_, err := two.runner.Run(context.Background())
		if err == nil || !regexp.MustCompile(`active plan .* is missing`).MatchString(err.Error()) {
			t.Fatalf("err = %v", err)
		}
		if n := len(builder.seen()); n != calls {
			t.Fatalf("the builder was invoked %d more times", n-calls)
		}
	})
}

// lastLineWith is the last line of the journal at path containing needle.
func lastLineWith(t *testing.T, path, needle string) string {
	t.Helper()
	found := ""
	for _, l := range lines(readText(t, path)) {
		if strings.Contains(l, needle) {
			found = l
		}
	}
	if found == "" {
		t.Fatalf("no journal line contains %s", needle)
	}
	return found
}

func TestReplanningInsideAWorktree(t *testing.T) {
	t.Parallel()
	t.Run("writes the revised plan on the run branch, and the revision into the main checkout state", func(t *testing.T) {
		t.Parallel()
		f := newWorktreeFixture(t)
		repo := f.repo
		p, issues := plan.ParsePlan(map[string]any{"version": 1, "goal": "test", "tasks": three()})
		if len(issues) > 0 {
			t.Fatalf("plan: %s", validation.FormatValidationErrors(issues))
		}
		writeFile(t, filepath.Join(repo, "kalfa.plan.json"), jsonIndent(t, p))
		gitIn(t, repo, "add", ".")
		gitIn(t, repo, "commit", "-q", "-m", "plan")
		userPlanBefore := readText(t, filepath.Join(repo, "kalfa.plan.json"))

		ws := f.prepare(t, "testrun", "")
		wt := ws.WorkDir
		t.Cleanup(func() {
			cmd := exec.Command("git", "worktree", "remove", "--force", wt)
			cmd.Dir = repo
			_ = cmd.Run()
		})

		builder := newScripted("stub", writesFile(t, wt, "t1.txt"), writesFile(t, wt, "bad.txt"),
			writesFile(t, wt, "t2b.txt"), writesFile(t, wt, "t3.txt"))
		planner := newScripted("stub", answerWith(t, goodRevision()))

		cfg := mustConfig(t, map[string]any{
			"gates":  []any{noBad},
			"policy": map[string]any{"review": false, "max_attempts": 1},
		})
		store, err := state.NewStateStore(repo, "testrun", "kalfa.plan.json", "", state.StoreOptions{})
		if err != nil {
			t.Fatal(err)
		}
		j, err := journal.New(repo, "testrun", "", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		runner := New(Options{
			Cwd:         repo,
			WorkDir:     wt,
			Config:      cfg,
			Plan:        p,
			PlanPath:    filepath.Join(repo, "kalfa.plan.json"),
			RunID:       "testrun",
			Store:       store,
			Journal:     j,
			MakeInvoker: func(string) agents.Invoker { return builder },
			MakePlanner: func() agents.Invoker { return planner },
		})

		if _, err := runner.Run(context.Background()); err != nil {
			t.Fatalf("Run: %v", err)
		}

		// The user's checkout is untouched...
		if got := readText(t, filepath.Join(repo, "kalfa.plan.json")); got != userPlanBefore {
			t.Fatalf("the user's plan changed:\n%s", got)
		}
		if _, err := os.Stat(filepath.Join(repo, "BLOCKED.md")); err == nil {
			t.Fatal("BLOCKED.md was written in the user's checkout")
		}
		// ...the run branch carries the revised plan and the block report...
		var onBranch struct {
			Tasks []struct {
				ID string `json:"id"`
			} `json:"tasks"`
		}
		if err := json.Unmarshal([]byte(readText(t, filepath.Join(wt, "kalfa.plan.json"))), &onBranch); err != nil {
			t.Fatal(err)
		}
		ids := []string{}
		for _, task := range onBranch.Tasks {
			ids = append(ids, task.ID)
		}
		if !slices.Contains(ids, "T2b") {
			t.Fatalf("plan on the run branch = %v", ids)
		}
		if blocked := readText(t, filepath.Join(wt, "BLOCKED.md")); !strings.Contains(blocked, "Replanned after T2") {
			t.Fatalf("BLOCKED.md on the run branch:\n%s", blocked)
		}
		// ...and the revision is run state, in the main checkout.
		active := store.Run().ActivePlan
		if active == nil {
			t.Fatal("no activePlan")
		}
		if _, err := os.Stat(filepath.Join(repo, active.Path)); err != nil {
			t.Fatal(err)
		}
		if !store.IsDone("T2b") {
			t.Fatalf("T2b = %s", status(t, store, "T2b"))
		}
		if !store.IsDone("T3") {
			t.Fatalf("T3 = %s", status(t, store, "T3"))
		}
	})
}

// jsonIndent is `${JSON.stringify(v, null, 2)}\n`.
func jsonIndent(t *testing.T, v any) string {
	t.Helper()
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return string(b) + "\n"
}
