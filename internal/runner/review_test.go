package runner

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// This file ports the review describes of tests/runner.test.ts and the
// reviewer cases of tests/artifacts.test.ts: the review step, with the
// reviewer stubbed and git real.

// funcAgent is an invoker whose answer is a function of the prompt and the
// options it was invoked with.
type funcAgent struct {
	label    string
	provider string
	mu       sync.Mutex
	fn       func(prompt string, opts agents.InvokeOptions) types.AgentRun
}

func (a *funcAgent) Provider() string { return a.provider }
func (a *funcAgent) Label() string    { return a.label }

func (a *funcAgent) Invoke(_ context.Context, prompt string, opts agents.InvokeOptions) (types.AgentRun, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.fn(prompt, opts), nil
}

// reviewerStub is stubAgent for a reviewer: a script per invocation, the
// last step repeating.
func reviewerStub(script ...func(string) types.AgentRun) *stubAgent {
	s := newStub(script...)
	return s
}

type reviewHarnessResult struct {
	runner  *Runner
	store   *state.StateStore
	journal *journal.Journal
	events  *eventLog
}

func (h reviewHarnessResult) run(t *testing.T) RunSummary {
	t.Helper()
	summary, err := h.runner.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return summary
}

// reviewHarness is the harness of tests/runner.test.ts with a reviewer, and,
// with withArtifacts, the harness of tests/artifacts.test.ts.
func reviewHarness(t *testing.T, repo string, configOver map[string]any, tasks []any,
	builder, reviewer agents.Invoker, withArtifacts bool) reviewHarnessResult {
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
	var artifacts *state.ArtifactStore
	if withArtifacts {
		if artifacts, err = state.NewArtifactStore(repo, "testrun", nil, ""); err != nil {
			t.Fatal(err)
		}
	}
	events := &eventLog{}
	r := New(Options{
		Cwd:       repo,
		Config:    cfg,
		Plan:      p,
		PlanPath:  "plan.json",
		RunID:     "testrun",
		Store:     store,
		Journal:   j,
		Artifacts: artifacts,
		OnEvent:   events.add,
		MakeInvoker: func(role string) agents.Invoker {
			if role == "builder" {
				return builder
			}
			if reviewer == nil {
				t.Fatalf("unexpected invoker role %q", role)
			}
			return reviewer
		},
	})
	return reviewHarnessResult{runner: r, store: store, journal: j, events: events}
}

// withReviewer is the config both describes start from: a codex reviewer.
func withReviewer(over map[string]any) map[string]any {
	out := map[string]any{
		"agents": map[string]any{
			"builder":  map[string]any{"provider": "claude"},
			"reviewer": map[string]any{"provider": "codex"},
		},
	}
	for k, v := range over {
		out[k] = v
	}
	return out
}

// reviewJSON is a reviewer answering with these findings.
func reviewJSON(t *testing.T, cost float64, findings ...map[string]any) types.AgentRun {
	t.Helper()
	if findings == nil {
		findings = []map[string]any{}
	}
	text, err := json.Marshal(map[string]any{"findings": findings})
	if err != nil {
		t.Fatal(err)
	}
	return types.AgentRun{Text: string(text), Ok: true, CostUsd: cost, CostKnown: boolPtr(true), DurationMs: 3}
}

func finding(severity, summary string, kv ...string) map[string]any {
	f := map[string]any{"severity": severity, "summary": summary}
	for i := 0; i+1 < len(kv); i += 2 {
		f[kv[i]] = kv[i+1]
	}
	return f
}

func TestRunnerTheReviewGate(t *testing.T) {
	t.Parallel()
	t.Run("retries when the reviewer reports a blocking finding, then commits when clean", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := reviewHarness(t, repo,
			withReviewer(map[string]any{"policy": policy("review", true, "blocking_severity", "major", "max_attempts", 3)}),
			[]any{task("T1", "first")},
			newStub(writes(t, repo, "a.txt", "x\n"), writes(t, repo, "a.txt", "fixed\n")),
			reviewerStub(
				func(string) types.AgentRun { return reviewJSON(t, 0.002, finding("major", "race condition")) },
				func(string) types.AgentRun { return reviewJSON(t, 0.002) },
			), false)

		summary := h.run(t)
		if summary.Counts[state.TaskDone] != 1 {
			t.Fatalf("counts = %v", summary.Counts)
		}
		got := outcomes(h.store.Task("T1"))
		if len(got) != 2 || got[0] != state.OutcomeReviewFailed || got[1] != state.OutcomePassed {
			t.Fatalf("outcomes = %v", got)
		}
		if s := readText(t, filepath.Join(repo, "a.txt")); s != "fixed\n" {
			t.Fatalf("a.txt = %q", s)
		}
	})

	t.Run("ignores findings below the blocking threshold", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := reviewHarness(t, repo,
			withReviewer(map[string]any{"policy": policy("review", true, "blocking_severity", "major")}),
			[]any{task("T1", "first")},
			newStub(writes(t, repo, "a.txt", "x\n")),
			reviewerStub(func(string) types.AgentRun { return reviewJSON(t, 0.002, finding("minor", "naming")) }), false)

		if summary := h.run(t); summary.Counts[state.TaskDone] != 1 {
			t.Fatalf("counts = %v", summary.Counts)
		}
	})

	t.Run("blocks rather than passes when the reviewer output cannot be parsed", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := reviewHarness(t, repo,
			withReviewer(map[string]any{"policy": policy("review", true)}),
			[]any{task("T1", "first")},
			newStub(writes(t, repo, "a.txt", "x\n")),
			reviewerStub(func(string) types.AgentRun {
				return types.AgentRun{Text: "lgtm!", Ok: true, CostUsd: 0, CostKnown: boolPtr(true), DurationMs: 1}
			}), false)

		summary := h.run(t)
		if summary.Counts[state.TaskDone] != 0 {
			t.Fatalf("counts = %v", summary.Counts)
		}
		if reason := h.store.Task("T1").Reason; reason == nil || !strings.Contains(*reason, "reviewer") {
			t.Fatalf("reason = %v", reason)
		}
	})
}

// The one check on the reviewer: a blocking finding is a claim about a diff,
// and some of those claims the diff itself can settle.
func TestRunnerAReviewerClaimGitCanRefute(t *testing.T) {
	t.Parallel()
	fabricated := func(kv ...string) map[string]any {
		f := map[string]any{
			"severity": "blocker",
			"summary":  "the test file was weakened to make the gate pass",
			"file":     "src/a.test.ts",
			"claim":    "file_changed",
		}
		for i := 0; i+1 < len(kv); i += 2 {
			f[kv[i]] = kv[i+1]
		}
		return f
	}
	answering := func(f map[string]any) *stubAgent {
		return reviewerStub(func(string) types.AgentRun { return reviewJSON(t, 0.002, f) })
	}

	t.Run("does not let a blocker about an untouched file cost the task anything", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := reviewHarness(t, repo,
			withReviewer(map[string]any{"policy": policy("review", true, "blocking_severity", "major", "max_attempts", 3)}),
			[]any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")), answering(fabricated()), false)

		summary := h.run(t)
		if summary.Counts[state.TaskDone] != 1 {
			t.Fatalf("counts = %v", summary.Counts)
		}
		// One attempt: the finding never reached the blocking decision.
		if got := outcomes(h.store.Task("T1")); !reflect.DeepEqual(got, []state.AttemptOutcome{state.OutcomePassed}) {
			t.Fatalf("outcomes = %v", got)
		}
		// Go-only: the discard is announced.
		if _, ok := h.events.find("claims_discarded", nil); !ok {
			t.Fatal("no claims_discarded event")
		}
	})

	t.Run("says so on the board, since a task that passed would otherwise never mention it", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := reviewHarness(t, repo,
			withReviewer(map[string]any{"policy": policy("review", true, "max_attempts", 1)}),
			[]any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")), answering(fabricated()), false)

		h.run(t)
		discarded := h.store.Task("T1").DiscardedFindings
		if len(discarded) == 0 || !strings.Contains(discarded[0], "src/a.test.ts") {
			t.Fatalf("discardedFindings = %v", discarded)
		}
		board := readText(t, filepath.Join(repo, "TASKS.md"))
		for _, want := range []string{"Review findings the diff did not support", "src/a.test.ts"} {
			if !strings.Contains(board, want) {
				t.Fatalf("TASKS.md lacks %q:\n%s", want, board)
			}
		}
	})

	t.Run("still blocks on a claim the diff supports", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := reviewHarness(t, repo,
			withReviewer(map[string]any{"policy": policy("review", true, "max_attempts", 1, "review_second_opinion", false)}),
			[]any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")),
			answering(fabricated("file", "a.txt", "summary", "this really is in the diff")), false)

		if summary := h.run(t); summary.Counts[state.TaskBlocked] != 1 {
			t.Fatalf("counts = %v", summary.Counts)
		}
	})

	// The check is narrow on purpose: it can refute "you changed X", and
	// nothing else. A finding about a change that is missing names a file
	// outside the diff by definition, and must survive.
	t.Run("still blocks on a finding the reviewer did not claim was a change", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := reviewHarness(t, repo,
			withReviewer(map[string]any{"policy": policy("review", true, "max_attempts", 1, "review_second_opinion", false)}),
			[]any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")),
			answering(finding("blocker", "the caller in src/other.ts was never updated", "file", "src/other.ts", "claim", "other")), false)

		if summary := h.run(t); summary.Counts[state.TaskBlocked] != 1 {
			t.Fatalf("counts = %v", summary.Counts)
		}
	})

	t.Run("can be turned off, leaving the reviewer the last word", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := reviewHarness(t, repo,
			withReviewer(map[string]any{"policy": policy("review", true, "max_attempts", 1,
				"review_second_opinion", false, "verify_review_claims", false)}),
			[]any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")), answering(fabricated()), false)

		if summary := h.run(t); summary.Counts[state.TaskBlocked] != 1 {
			t.Fatalf("counts = %v", summary.Counts)
		}
	})
}

func TestRunnerAReviewThatDoesNotConverge(t *testing.T) {
	t.Parallel()
	blocks := func(summary string) func(string) types.AgentRun {
		return func(string) types.AgentRun {
			run := reviewJSON(t, 0, finding("major", summary))
			run.DurationMs = 1
			return run
		}
	}
	// The second read is a separate safeguard; off, so each attempt is one
	// review.
	config := func(extra ...any) map[string]any {
		kv := append([]any{"review", true, "blocking_severity", "major", "max_attempts", 3, "review_second_opinion", false}, extra...)
		return withReviewer(map[string]any{"policy": policy(kv...)})
	}
	builder := func(t *testing.T, repo string) *stubAgent {
		return newStub(writes(t, repo, "a.txt", "1\n"), writes(t, repo, "a.txt", "2\n"), writes(t, repo, "a.txt", "3\n"))
	}
	newFindings := []string{
		"quoted paths with tabs are not unescaped",
		"binary file headers lose the rename",
		"mode-only changes are reported as edits",
	}
	reviewing := func(messages []string) *stubAgent {
		script := []func(string) types.AgentRun{}
		for _, m := range messages {
			script = append(script, blocks(m))
		}
		return reviewerStub(script...)
	}

	t.Run("says so, and suggests blocking only on blockers, when every attempt blocked on something new", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := reviewHarness(t, repo, config(), []any{task("T1", "first")}, builder(t, repo), reviewing(newFindings), false)

		summary := h.run(t)
		if summary.Counts[state.TaskBlocked] != 1 {
			t.Fatalf("counts = %v", summary.Counts)
		}
		if reason := h.store.Task("T1").Reason; reason == nil || !strings.Contains(*reason, "reviewer not converging") {
			t.Fatalf("reason = %v", reason)
		}
		report := readText(t, filepath.Join(repo, "BLOCKED.md"))
		for _, want := range []string{"REVIEW NOT CONVERGING", "blocking_severity: blocker"} {
			if !strings.Contains(report, want) {
				t.Fatalf("BLOCKED.md lacks %q:\n%s", want, report)
			}
		}
	})

	for _, churn := range []string{"block", "land"} {
		t.Run("blocks when the same finding comes back with "+churn, func(t *testing.T) {
			t.Parallel()
			repo := newRunnerRepo(t)
			h := reviewHarness(t, repo, config("on_review_churn", churn), []any{task("T1", "first")}, builder(t, repo),
				reviewing([]string{
					"quoted paths with tabs are not unescaped",
					"binary file headers lose the rename",
					"quoted paths containing tabs are still not unescaped",
				}), false)

			h.run(t)
			if reason := h.store.Task("T1").Reason; reason == nil || !strings.Contains(*reason, "no attempt passed verification") {
				t.Fatalf("reason = %v", reason)
			}
			if report := readText(t, filepath.Join(repo, "BLOCKED.md")); strings.Contains(report, "REVIEW NOT CONVERGING") {
				t.Fatalf("BLOCKED.md:\n%s", report)
			}
		})
	}

	t.Run("keeps parsed reviews for followup when general artifacts are disabled", func(t *testing.T) {
		t.Parallel()
		messages := []string{"Handle missing keys", "Preserve escaped values", "Report expired sessions"}
		repo := newRunnerRepo(t)
		h := reviewHarness(t, repo, config("on_review_churn", "land"), []any{task("T1", "first")}, builder(t, repo),
			reviewing(messages), false)

		if summary := h.run(t); summary.Counts[state.TaskDone] != 1 {
			t.Fatalf("counts = %v", summary.Counts)
		}
		if n := len(h.store.Task("T1").Attempts); n != 3 {
			t.Fatalf("attempts = %d", n)
		}
		// followup() is G4; these two assertions wait for it:
		//   expect(followup({ cwd: repo, write: () => undefined })).toBe(0);
		//   expect(readLedger(repo).findings.map((entry) => entry.message)).toEqual(messages);
		// What followup reads is asserted instead: one parsed review per
		// attempt, kept although general artifacts are off.
		for i, message := range messages {
			path := filepath.Join(repo, ".kalfa", "runs", "testrun", "artifacts", "T1", string(rune('1'+i)), "review.findings.json")
			if text := readText(t, path); !strings.Contains(text, message) {
				t.Fatalf("%s lacks %q:\n%s", path, message, text)
			}
		}
		landed := h.store.Task("T1").LandedOverReview
		if landed == nil || landed.Attempts != 3 || len(landed.Findings) != 3 ||
			landed.EvidenceDir != ".kalfa/runs/testrun/artifacts/T1" {
			t.Fatalf("landedOverReview = %+v", landed)
		}
	})

	t.Run("refuses to land over review when tasks are not committed", func(t *testing.T) {
		t.Parallel()
		_, issues := parseConfig(config("on_review_churn", "land", "commit_per_task", false))
		if !strings.Contains(validation.FormatValidationErrors(issues), "on_review_churn: land needs policy.commit_per_task: true") {
			t.Fatalf("issues = %v", issues)
		}
	})

	t.Run("creates no run directory through a linked .kalfa/runs when general artifacts are disabled", func(t *testing.T) {
		t.Parallel()
		outside := t.TempDir()
		repo := newRunnerRepo(t)
		h := reviewHarness(t, repo, config("on_review_churn", "land"), []any{task("T1", "first")}, builder(t, repo),
			reviewing([]string{"Handle missing keys", "Preserve escaped values", "Report expired sessions"}), false)
		link := filepath.Join(repo, ".kalfa", "runs")
		if err := os.MkdirAll(filepath.Join(repo, ".kalfa"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(link); err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS == "windows" {
			if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, outside).CombinedOutput(); err != nil {
				t.Fatalf("mklink /J: %v %s", err, out)
			}
		} else if err := os.Symlink(outside, link); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(link) })

		_, err := h.runner.Run(context.Background())
		if err == nil || !strings.Contains(err.Error(), "symbolic link") {
			t.Fatalf("Run error = %v", err)
		}
		if status := h.store.Task("T1").Status; status == state.TaskDone {
			t.Fatalf("status = %s", status)
		}
		entries, err := os.ReadDir(outside)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("outside = %v", entries)
		}
	})

	for _, required := range []bool{true, false} {
		name := "true"
		if !required {
			name = "false"
		}
		t.Run("blocks under land after an earlier gate fails with required="+name, func(t *testing.T) {
			t.Parallel()
			repo := newRunnerRepo(t)
			over := config("on_review_churn", "land")
			over["gates"] = []any{map[string]any{
				"name": "check", "required": required,
				"run": `node -e "process.exit(Number(require('fs').readFileSync('a.txt','utf8'))===1?1:0)"`,
			}}
			h := reviewHarness(t, repo, over, []any{task("T1", "first")}, builder(t, repo), reviewing(newFindings), false)

			if summary := h.run(t); summary.Counts[state.TaskBlocked] != 1 {
				t.Fatalf("counts = %v", summary.Counts)
			}
			attempts := h.store.Task("T1").Attempts
			if len(attempts) == 0 || len(attempts[0].Gates) == 0 || attempts[0].Gates[0].Ok {
				t.Fatalf("attempts = %+v", attempts)
			}
			if landed := h.store.Task("T1").LandedOverReview; landed != nil {
				t.Fatalf("landedOverReview = %+v", landed)
			}
		})
	}
}

func TestRunnerTheReviewerGetsItsProjectInstructions(t *testing.T) {
	t.Parallel()
	reviewerSeeing := func(seen *[]string) *funcAgent {
		return &funcAgent{label: "reviewer", provider: "codex", fn: func(_ string, opts agents.InvokeOptions) types.AgentRun {
			*seen = append(*seen, opts.SystemPrompt)
			return types.AgentRun{Text: `{"findings":[]}`, Ok: true, CostUsd: 0, CostKnown: boolPtr(true), DurationMs: 1}
		}}
	}

	t.Run("passes agents.reviewer.system_prompt_append to the reviewer", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		seen := []string{}
		h := reviewHarness(t, repo,
			map[string]any{
				"agents": map[string]any{
					"builder":  map[string]any{"provider": "claude"},
					"reviewer": map[string]any{"provider": "codex", "system_prompt_append": "Only block on data loss."},
				},
				"policy": policy("review", true),
			},
			[]any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")), reviewerSeeing(&seen), false)

		h.run(t)
		if len(seen) != 1 {
			t.Fatalf("seen = %q", seen)
		}
		if !strings.Contains(seen[0], "Only block on data loss.") {
			t.Fatalf("system prompt = %q", seen[0])
		}
		// The builder's autonomy contract is not the reviewer's to follow.
		if strings.Contains(seen[0], "NO HUMAN IS AVAILABLE") {
			t.Fatalf("system prompt = %q", seen[0])
		}
	})

	t.Run("sends no system prompt when the project configured none", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		seen := []string{}
		h := reviewHarness(t, repo, withReviewer(map[string]any{"policy": policy("review", true)}),
			[]any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")), reviewerSeeing(&seen), false)

		h.run(t)
		// "" is the TypeScript's undefined (ReviewOptions.SystemPrompt).
		if !reflect.DeepEqual(seen, []string{""}) {
			t.Fatalf("seen = %q", seen)
		}
	})
}

func TestRunnerSecondOpinionBeforeDiscardingWork(t *testing.T) {
	t.Parallel()
	blocks := func(string) types.AgentRun {
		return types.AgentRun{Text: `{"findings":[{"severity":"blocker","summary":"invented problem"}]}`, Ok: true,
			CostUsd: 0, CostKnown: boolPtr(false), DurationMs: 1}
	}
	clean := func(string) types.AgentRun {
		return types.AgentRun{Text: `{"findings":[]}`, Ok: true, CostUsd: 0, CostKnown: boolPtr(false), DurationMs: 1}
	}
	setup := func(t *testing.T, repo string, maxAttempts int, script ...func(string) types.AgentRun) reviewHarnessResult {
		return reviewHarness(t, repo,
			withReviewer(map[string]any{
				"gates":  []any{gate("check", "exit 0")},
				"policy": policy("review", true, "max_attempts", maxAttempts),
			}),
			[]any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")), reviewerStub(script...), false)
	}

	t.Run("commits the work when the reviewer withdraws its finding on the second read", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := setup(t, repo, 1, blocks, clean)
		summary := h.run(t)

		if summary.Counts[state.TaskDone] != 1 {
			t.Fatalf("counts = %v", summary.Counts)
		}
		if got := outcomes(h.store.Task("T1")); !reflect.DeepEqual(got, []state.AttemptOutcome{state.OutcomePassed}) {
			t.Fatalf("outcomes = %v", got)
		}
		if s := readText(t, filepath.Join(repo, "a.txt")); s != "x\n" {
			t.Fatalf("a.txt = %q", s)
		}
	})

	t.Run("still blocks when the second read confirms the finding", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := setup(t, repo, 1, blocks, blocks)
		summary := h.run(t)

		if summary.Counts[state.TaskBlocked] != 1 {
			t.Fatalf("counts = %v", summary.Counts)
		}
		if got := outcomes(h.store.Task("T1")); !reflect.DeepEqual(got, []state.AttemptOutcome{state.OutcomeReviewFailed}) {
			t.Fatalf("outcomes = %v", got)
		}
	})

	t.Run("does not overturn a block on an unreadable second read — that is not evidence", func(t *testing.T) {
		t.Parallel()
		unreadable := func(string) types.AgentRun {
			return types.AgentRun{Text: "lgtm I guess", Ok: true, CostUsd: 0, CostKnown: boolPtr(false), DurationMs: 1}
		}
		repo := newRunnerRepo(t)
		h := setup(t, repo, 1, blocks, unreadable)
		if summary := h.run(t); summary.Counts[state.TaskBlocked] != 1 {
			t.Fatalf("counts = %v", summary.Counts)
		}
		if reason := h.store.Task("T1").Reason; reason == nil || *reason == "" {
			t.Fatalf("reason = %v", reason)
		}
	})

	t.Run("does not spend a second review on a non-final attempt, where a retry is cheaper", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		reviews := 0
		counting := &funcAgent{label: "stub", provider: "codex", fn: func(prompt string, _ agents.InvokeOptions) types.AgentRun {
			reviews++
			if reviews == 1 {
				return blocks(prompt)
			}
			return clean(prompt)
		}}
		h := reviewHarness(t, repo,
			withReviewer(map[string]any{
				"gates":  []any{gate("check", "exit 0")},
				"policy": policy("review", true, "max_attempts", 3),
			}),
			[]any{task("T1", "first")},
			newStub(writes(t, repo, "a.txt", "x\n"), writes(t, repo, "a.txt", "second\n")), counting, false)

		h.run(t)
		// Attempt 1 blocked and simply retried; no confirming read was spent.
		if reviews != 2 {
			t.Fatalf("reviews = %d", reviews)
		}
	})

	t.Run("can be turned off", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := reviewHarness(t, repo,
			withReviewer(map[string]any{
				"gates":  []any{gate("check", "exit 0")},
				"policy": policy("review", true, "max_attempts", 1, "review_second_opinion", false),
			}),
			[]any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")), reviewerStub(blocks, clean), false)
		if summary := h.run(t); summary.Counts[state.TaskBlocked] != 1 {
			t.Fatalf("counts = %v", summary.Counts)
		}
	})

	// Go-only: the second read keeps its own artifacts beside the first's.
	t.Run("keeps the second read's response beside the first", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := reviewHarness(t, repo,
			withReviewer(map[string]any{
				"gates":  []any{gate("check", "exit 0")},
				"policy": policy("review", true, "max_attempts", 1),
			}),
			[]any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")), reviewerStub(blocks, clean), true)
		h.run(t)
		dir := ".kalfa/runs/testrun/artifacts/T1/1/"
		for _, name := range []string{"review.findings.json", "review.second.findings.json", "review.second.raw.txt"} {
			if !existsIn(repo, dir+name) {
				t.Fatalf("%s is missing", name)
			}
		}
	})
}

func TestRunnerATaskThatRewritesTestsNeverDoesItQuietly(t *testing.T) {
	t.Parallel()
	seeing := func(seen *string) *funcAgent {
		return &funcAgent{label: "stub", provider: "codex", fn: func(prompt string, _ agents.InvokeOptions) types.AgentRun {
			*seen = prompt
			return types.AgentRun{Text: `{"findings":[]}`, Ok: true, CostUsd: 0, CostKnown: boolPtr(false), DurationMs: 1}
		}}
	}

	t.Run("flags the protected file, records it, and tells the reviewer to verify", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		var promptSeen string
		h := reviewHarness(t, repo, withReviewer(map[string]any{"policy": policy("review", true, "max_attempts", 1)}),
			[]any{task("T1", "first")}, newStub(writes(t, repo, "thing.test.js", "weakened assertion\n")), seeing(&promptSeen), false)

		h.run(t)

		if got := h.store.Task("T1").ProtectedPaths; !reflect.DeepEqual(got, []string{"thing.test.js"}) {
			t.Fatalf("protectedPaths = %v", got)
		}
		for _, want := range []string{"This diff modifies protected files", "thing.test.js", "verify the justification independently"} {
			if !strings.Contains(promptSeen, want) {
				t.Fatalf("review prompt lacks %q", want)
			}
		}
		// Go-only: the event a live observer sees.
		touched, ok := h.events.find("protected_touched", nil)
		if !ok {
			t.Fatal("no protected_touched event")
		}
		if files, _ := touched.Get("files"); !reflect.DeepEqual(files, []string{"thing.test.js"}) {
			t.Fatalf("protected_touched files = %v", files)
		}
		// And it survives into the morning report rather than only the prompt.
		if board := readText(t, filepath.Join(repo, "TASKS.md")); !strings.Contains(board, "Tests and checks were modified") {
			t.Fatalf("TASKS.md:\n%s", board)
		}
	})

	t.Run("says nothing when only source files changed", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		var promptSeen string
		h := reviewHarness(t, repo, withReviewer(map[string]any{"policy": policy("review", true, "max_attempts", 1)}),
			[]any{task("T1", "first")}, newStub(writes(t, repo, "src.js", "x\n")), seeing(&promptSeen), false)

		h.run(t)

		if got := h.store.Task("T1").ProtectedPaths; got != nil {
			t.Fatalf("protectedPaths = %v", got)
		}
		if promptSeen == "" || strings.Contains(promptSeen, "This diff modifies protected files") {
			t.Fatalf("review prompt = %q", promptSeen)
		}
		if _, ok := h.events.find("protected_touched", nil); ok {
			t.Fatal("protected_touched emitted")
		}
		if board := readText(t, filepath.Join(repo, "TASKS.md")); strings.Contains(board, "Tests and checks were modified") {
			t.Fatalf("TASKS.md:\n%s", board)
		}
	})
}

// The reviewer cases of describe('runner: failure handling'), and the
// reviewer-driven forms of the three cases ADR 0212 drove without one.
func TestRunnerFailureHandlingWithAReviewer(t *testing.T) {
	t.Parallel()
	t.Run("records the dispute in BLOCKED.md so a human can adjudicate", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := reviewHarness(t, repo,
			withReviewer(map[string]any{
				"gates":  []any{gate("check", "exit 0")},
				"policy": policy("review", true, "max_attempts", 1),
			}),
			[]any{task("T1", "first")},
			newStub(func(string) types.AgentRun {
				writeFile(t, filepath.Join(repo, "a.txt"), "x\n")
				return types.AgentRun{Text: "I disagree: the file was never touched.", Ok: true, CostUsd: 0,
					CostKnown: boolPtr(true), DurationMs: 1}
			}),
			reviewerStub(func(string) types.AgentRun {
				run := reviewJSON(t, 0, finding("blocker", "check.mjs was modified"))
				run.DurationMs = 1
				return run
			}), false)

		h.run(t)
		blocked := readText(t, filepath.Join(repo, "BLOCKED.md"))
		// Gates green + review blocked is the shape of a disputed finding, and
		// the worker's answer is the other half of the argument.
		for _, want := range []string{"GATES: all passed", "check.mjs was modified", "I disagree", "git stash apply"} {
			if !strings.Contains(blocked, want) {
				t.Fatalf("BLOCKED.md lacks %q:\n%s", want, blocked)
			}
		}
	})

	t.Run("does not punish a retry for leaving an earlier attempt's correct work alone", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := reviewHarness(t, repo,
			withReviewer(map[string]any{"policy": policy("review", true, "max_attempts", 2)}),
			[]any{task("T1", "first")},
			newStub(writes(t, repo, "a.txt", "the correct fix\n"), ok), // attempt 2 changes nothing on purpose
			reviewerStub(
				func(string) types.AgentRun { return reviewJSON(t, 0, finding("major", "wrong")) },
				func(string) types.AgentRun { return reviewJSON(t, 0) },
			), false)

		summary := h.run(t)
		if summary.Counts[state.TaskDone] != 1 {
			t.Fatalf("counts = %v", summary.Counts)
		}
		if got := outcomes(h.store.Task("T1")); len(got) != 2 || got[1] != state.OutcomePassed {
			t.Fatalf("outcomes = %v", got)
		}
		if s := readText(t, filepath.Join(repo, "a.txt")); s != "the correct fix\n" {
			t.Fatalf("a.txt = %q", s)
		}
	})

	t.Run("flags the run total as incomplete when an agent cannot report its cost", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := reviewHarness(t, repo, withReviewer(map[string]any{"policy": policy("review", true)}),
			[]any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")),
			reviewerStub(func(string) types.AgentRun {
				return types.AgentRun{Text: `{"findings":[]}`, Ok: true, CostUsd: 0, CostKnown: boolPtr(false), DurationMs: 1}
			}), false)
		h.run(t)
		if v := h.store.Run().CostIncomplete; v == nil || !*v {
			t.Fatalf("costIncomplete = %v", v)
		}
	})

	t.Run("lets the gates and the reviewer see work that was committed away", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		var diffSeen string
		reviewer := &funcAgent{label: "stub", provider: "codex", fn: func(prompt string, _ agents.InvokeOptions) types.AgentRun {
			diffSeen = prompt
			return types.AgentRun{Text: `{"findings":[]}`, Ok: true, CostUsd: 0, CostKnown: boolPtr(true), DurationMs: 1}
		}}
		h := reviewHarness(t, repo, withReviewer(map[string]any{"policy": policy("review", true, "max_attempts", 1)}),
			[]any{task("T1", "first")},
			newStub(func(string) types.AgentRun {
				writeFile(t, filepath.Join(repo, "b.txt"), "work\n")
				gitIn(t, repo, "add", "--all")
				gitIn(t, repo, "commit", "-q", "-m", "the worker committing on its own")
				return okRun()
			}), reviewer, false)

		h.run(t)
		if !strings.Contains(diffSeen, "b.txt") {
			t.Fatalf("the reviewer saw %q", diffSeen)
		}
	})
}

// From tests/artifacts.test.ts, describe('per-attempt artifacts').
func TestArtifactsPerAttemptReviewer(t *testing.T) {
	t.Parallel()
	dir := ".kalfa/runs/testrun/artifacts/T1/1"

	t.Run("keeps the reviewer's complete response, not just the count", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		reviewer := reviewerStub(func(string) types.AgentRun {
			run := okRun()
			run.Text = `{"findings":[{"severity":"blocker","summary":"the test file was modified","file":"a.test.ts","line":3,"suggestion":null}]}`
			run.ToolEventsSupported = true
			return run
		})
		reviewer.label = "codex"
		h := reviewHarness(t, repo,
			withReviewer(map[string]any{"policy": policy("review", true, "max_attempts", 1, "review_second_opinion", false)}),
			[]any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")), reviewer, true)
		h.run(t)

		for _, name := range []string{"review.raw.txt", "review.request.json"} {
			if !existsIn(repo, dir+"/"+name) {
				t.Fatalf("%s is missing", name)
			}
		}
		var saved struct {
			Findings []struct {
				Summary string `json:"summary"`
			} `json:"findings"`
		}
		if err := json.Unmarshal([]byte(readText(t, filepath.Join(repo, dir, "review.findings.json"))), &saved); err != nil {
			t.Fatal(err)
		}
		if len(saved.Findings) == 0 || saved.Findings[0].Summary != "the test file was modified" {
			t.Fatalf("saved = %+v", saved)
		}

		done, ok := h.events.find("review_done", nil)
		if !ok {
			t.Fatal("no review_done event")
		}
		if path, _ := done.Get("findingsPath"); path != dir+"/review.findings.json" {
			t.Fatalf("findingsPath = %v", path)
		}
	})

	t.Run("keeps the reviewer's raw text even when it could not be parsed", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		reviewer := reviewerStub(func(string) types.AgentRun {
			run := okRun()
			run.Text = "I could not read the diff, sorry"
			return run
		})
		reviewer.label = "codex"
		h := reviewHarness(t, repo, withReviewer(map[string]any{"policy": policy("review", true, "max_attempts", 1)}),
			[]any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")), reviewer, true)
		h.run(t)

		if raw := readText(t, filepath.Join(repo, dir, "review.raw.txt")); !strings.Contains(raw, "I could not read the diff") {
			t.Fatalf("review.raw.txt = %q", raw)
		}
		// Go-only: BLOCKED.md cites the raw text among the evidence.
		if blocked := readText(t, filepath.Join(repo, "BLOCKED.md")); !strings.Contains(blocked, dir+"/review.raw.txt") {
			t.Fatalf("BLOCKED.md:\n%s", blocked)
		}
	})
}

func TestArtifactsTheReviewerIsAsVisibleAsTheBuilder(t *testing.T) {
	t.Parallel()
	// A reviewer that prints as it goes, the way a real CLI does.
	talkingReviewer := func(text string, chatter []string, note string) *funcAgent {
		return &funcAgent{label: "codex", provider: "codex", fn: func(_ string, opts agents.InvokeOptions) types.AgentRun {
			for _, line := range chatter {
				if opts.OnOutput != nil {
					opts.OnOutput("stdout", line+"\n")
				}
			}
			run := okRun()
			run.Text = text
			run.ToolEventsSupported = false
			if note != "" {
				run.Note = &note
			}
			return run
		}}
	}
	config := withReviewer(map[string]any{"policy": policy("review", true, "max_attempts", 1, "review_second_opinion", false)})

	t.Run("streams the reviewer's output to disk while it arrives", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := reviewHarness(t, repo, config, []any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")),
			talkingReviewer(`{"findings":[]}`, []string{"reading the diff", "checking the tests"}, ""), true)
		h.run(t)

		log := readText(t, filepath.Join(repo, ".kalfa", "runs", "testrun", "artifacts", "T1", "1", "review.stdout.log"))
		for _, want := range []string{"reading the diff", "checking the tests"} {
			if !strings.Contains(log, want) {
				t.Fatalf("review.stdout.log lacks %q:\n%s", want, log)
			}
		}
	})

	t.Run("reports a review that only arrived because Kalfa went and took it", func(t *testing.T) {
		t.Parallel()
		note := "codex produced its answer but did not exit; killed after 1000ms"
		repo := newRunnerRepo(t)
		h := reviewHarness(t, repo, config, []any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")),
			talkingReviewer(`{"findings":[]}`, nil, note), true)
		h.run(t)

		// The task passes on the salvaged review — and the salvage is on the
		// record.
		emitted, ok := h.events.find("agent_note", nil)
		if !ok {
			t.Fatal("no agent_note event")
		}
		if got, _ := emitted.Get("note"); got != note {
			t.Fatalf("note = %v", got)
		}
		firstEvent(t, repo, "agent_note")
	})
}
