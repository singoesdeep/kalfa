package auto

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/followup"
	"github.com/singoesdeep/kalfa/internal/gc"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/runner"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

// Ported from tests/auto.test.ts, lines 103-552 and 1242 to the end. Lines
// 561-1240 (resume, and the writes refused through linked directories) are
// in resume_test.go.

func run(t *testing.T, opts Options) AutoSummary {
	t.Helper()
	result, err := RunAutopilot(context.Background(), opts)
	if err != nil {
		t.Fatalf("RunAutopilot: %v", err)
	}
	return result
}

func wantReason(t *testing.T, result AutoSummary, reason state.EndReason, rounds int) {
	t.Helper()
	if result.Reason != reason || result.Rounds != rounds {
		t.Fatalf("result = {reason %s, rounds %d}, want {reason %s, rounds %d} (detail %v)",
			result.Reason, result.Rounds, reason, rounds, optText(result.Detail))
	}
}

func wantContains(t *testing.T, text, want string) {
	t.Helper()
	if !strings.Contains(text, want) {
		t.Fatalf("%q does not contain %q", text, want)
	}
}

func intPtr(n int) *int { return &n }

func TestInterruptedStop(t *testing.T) {
	t.Parallel()
	for reason, want := range map[string]bool{
		"Interrupted by signal": true, "aborted by user": true, "ABORTED BY USER, twice": true,
		"interrupted": true, "blocked": false, "interruptedly": false, "": false,
		// JavaScript's i flag without u does not fold these to ASCII.
		"ſomething": false, "aborted by uſer": false,
	} {
		if got := InterruptedStop(reason); got != want {
			t.Errorf("InterruptedStop(%q) = %v, want %v", reason, got, want)
		}
	}
}

func TestAutopilotRequirements(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	opts := f.options(nil, overrides{}, true, nil)
	opts.Config = mustParseConfig(t, map[string]any{
		"agents": map[string]any{"builder": map[string]any{"provider": "claude"}}, "policy": map[string]any{"review": false},
		"isolation": map[string]any{"mode": "none"},
	})
	_, err := RunAutopilot(context.Background(), opts)
	if err == nil || err.Error() != "autopilot requires worktree isolation and commits on separate run branches" {
		t.Fatalf("err = %v", err)
	}
}

// describe('autopilot')
func TestAutopilot(t *testing.T) {
	t.Parallel()

	t.Run("reloads kalfa.yaml before each round", func(t *testing.T) {
		t.Parallel()
		writeConfig := func(f *fixture, model, autopilot string) {
			f.writeFile(filepath.Join(f.cwd, "kalfa.yaml"), strings.Join([]string{
				"agents:", "  builder:", "    provider: claude", "    model: " + model, "  reviewer:", "    provider: claude",
				"isolation:", "  mode: worktree", "policy:", "  review: true", "  blocking_severity: blocker", autopilot, "",
			}, "\n"))
		}
		type reloadingResult struct {
			opts     Options
			builders func() []string
			output   func() []string
		}
		// A chain on the checkout's kalfa.yaml whose first round ends by calling afterFirstRound.
		reloading := func(
			f *fixture, afterFirstRound func(), settings *Settings,
			reviews func(runner.Options) []finding, shouldFix bool,
		) reloadingResult {
			var mu sync.Mutex
			builders := []string{}
			output := []string{}
			base := f.options(reviews, overrides{}, shouldFix, func(role string, run runner.Options) {
				if role == "builder" {
					mu.Lock()
					builders = append(builders, optText(run.Config.Agents.Builder.Model))
					mu.Unlock()
				}
			})
			cfg, _, err := config.LoadConfig(f.cwd, "kalfa.yaml")
			if err != nil {
				f.t.Fatal(err)
			}
			opts := base
			opts.Config = cfg
			opts.ConfigPath = "kalfa.yaml"
			opts.Settings = settings
			opts.Write = func(text string) {
				mu.Lock()
				output = append(output, text)
				mu.Unlock()
			}
			opts.Run = func(ctx context.Context, run runner.Options) (runner.RunSummary, error) {
				summary, err := base.Run(ctx, run)
				if run.Plan.ParentRunID == "" {
					afterFirstRound()
				}
				return summary, err
			}
			get := func(list *[]string) func() []string {
				return func() []string {
					mu.Lock()
					defer mu.Unlock()
					return slices.Clone(*list)
				}
			}
			return reloadingResult{opts: opts, builders: get(&builders), output: get(&output)}
		}

		t.Run("uses a builder edited between rounds in the next round", func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			writeConfig(f, "first-model", "")
			r := reloading(f, func() { writeConfig(f, "second-model", "") }, &Settings{}, nil, true)
			result := run(t, r.opts)

			wantReason(t, result, state.EndConverged, 1)
			// Round 0 builds T1 with the model the chain started with; round 1 builds its follow-up with the edited one.
			if got := r.builders(); !reflect.DeepEqual(got, []string{"first-model", "second-model"}) {
				t.Fatalf("builders = %q", got)
			}
		})

		t.Run("keeps the previous configuration when kalfa.yaml no longer loads, says so and journals it", func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			writeConfig(f, "first-model", "")
			r := reloading(f, func() { f.writeFile(filepath.Join(f.cwd, "kalfa.yaml"), "agents: [\n") }, &Settings{}, nil, true)
			result := run(t, r.opts)

			wantReason(t, result, state.EndConverged, 1)
			if got := r.builders(); !reflect.DeepEqual(got, []string{"first-model", "first-model"}) {
				t.Fatalf("builders = %q", got)
			}
			path := filepath.Join(f.cwd, "kalfa.yaml")
			problem := ""
			if _, _, err := config.LoadConfig(f.cwd, "kalfa.yaml"); err != nil {
				problem = err.Error()
			}
			wantContains(t, problem, "is not valid YAML")
			output := r.output()
			want := "kalfa.yaml no longer loads: " + problem + "; keeping the configuration the chain started with\n"
			if !slices.Contains(output, want) {
				t.Fatalf("output %q does not contain %q", output, want)
			}
			second := f.chain().Runs[1]
			if !hasEvent(journalEvents(t, f.cwd, second.RunID), map[string]any{
				"type": "config_reload_failed", "runId": second.RunID, "path": path, "problem": problem,
			}, nil) {
				t.Fatal("no config_reload_failed event")
			}
			n := 0
			for _, line := range output {
				if strings.HasPrefix(line, "kalfa.yaml no longer loads:") {
					n++
				}
			}
			if n != 1 {
				t.Fatalf("%d reload failures printed, want 1", n)
			}
		})

		t.Run("keeps the command-line autopilot settings over an edited autopilot section", func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			writeConfig(f, "first-model", "autopilot:\n  max_rounds: 1\n  fix_severity: major\n  max_cost_usd: 100\n")
			edited := "autopilot:\n  max_rounds: 6\n  fix_severity: blocker\n  max_cost_usd: 0.0001\n"
			severity, cost := "major", 100.0
			r := reloading(f,
				func() { writeConfig(f, "second-model", edited) },
				&Settings{MaxRounds: intPtr(1), FixSeverity: &severity, MaxCostUsd: &cost, MaxCostUsdSet: true},
				func(runner.Options) []finding { return []finding{major} }, false,
			)
			result := run(t, r.opts)

			// The edit was reloaded (the builder changed), but max_rounds, fix_severity and
			// max_cost_usd from the command line still decided how the chain ended.
			if builders := r.builders(); len(builders) == 0 || builders[len(builders)-1] != "second-model" {
				t.Fatalf("builders = %q", builders)
			}
			wantReason(t, result, state.EndMaxRounds, 1)
			settings := f.chain().Settings
			if settings.MaxRounds != 1 || settings.FixSeverity != "major" || settings.MaxCostUsd == nil || *settings.MaxCostUsd != 100 {
				t.Fatalf("settings = %+v", settings)
			}
		})
	})

	t.Run("loads the documented defaults from a config without autopilot", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.writeFile(filepath.Join(f.cwd, "kalfa.yaml"), "agents:\n  builder:\n    provider: claude\npolicy:\n  review: false\n")
		cfg, _, err := config.LoadConfig(f.cwd, "")
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Policy.OnReviewChurn != "block" {
			t.Fatalf("on_review_churn = %q", cfg.Policy.OnReviewChurn)
		}
		if !reflect.DeepEqual(cfg.Autopilot, config.Autopilot{FixSeverity: "major", MaxRounds: 6, StallRounds: 2}) {
			t.Fatalf("autopilot = %+v", cfg.Autopilot)
		}
	})

	// it.each([1, 2])('lands review churn and follows up below the severity threshold with parallel=%s')
	t.Run("lands review churn and follows up below the severity threshold with parallel=1", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.writeFile(filepath.Join(f.cwd, "kalfa.plan.json"), `{"version":1,"goal":"Build the seed","tasks":[`+
			`{"id":"T1","title":"Build T1"},{"id":"T2","title":"Build T2","deps":["T1"],"review":false}]}`)
		f.git("commit", "-qam", "add dependent task")
		messages := []string{"Handle missing keys", "Preserve escaped values", "Report expired sessions"}
		var mu sync.Mutex
		review := 0
		result := run(t, f.options(
			func(run runner.Options) []finding {
				if run.Plan.ParentRunID != "" {
					return nil
				}
				mu.Lock()
				defer mu.Unlock()
				next := major
				next.Summary = messages[review]
				review++
				return []finding{next}
			},
			overrides{
				policy: map[string]any{
					"parallel": 1, "blocking_severity": "major", "on_review_churn": "land", "max_attempts": 3,
					"review_second_opinion": false,
				},
				autopilot: map[string]any{"fix_severity": "blocker"},
				gates:     []any{map[string]any{"name": "built", "run": `node -e "require('fs').readFileSync('tests/seed.test.ts')"`}},
			}, true, nil,
		))

		wantReason(t, result, state.EndConverged, 1)
		first := f.chain().Runs[0]
		wantContains(t, f.git("log", "--format=%s", first.Branch), "T2: Build T2")
		taskCommit := f.git("log", "--format=%H", "--grep=^T1: Build T1$", first.Branch)
		if got := f.git("show", taskCommit+":tests/seed.test.ts"); got != "// build 3" {
			t.Fatalf("seed test = %q", got)
		}
		board := f.git("show", first.Branch+":TASKS.md")
		wantContains(t, board, "done, landed over review (3 blocking)")
		wantContains(t, board, "## Landed over review")
		wantContains(t, board, ".kalfa/runs/"+first.RunID+"/artifacts/T1/")
		for _, message := range messages {
			wantContains(t, board, message)
		}
		if !hasEvent(journalEvents(t, f.cwd, first.RunID), map[string]any{
			"type": "task_landed_over_review", "runId": first.RunID, "taskId": "T1", "attempts": 3.0,
		}, func(event map[string]any) bool { _, ok := event["findings"].([]any); return ok }) {
			t.Fatal("no task_landed_over_review event")
		}

		var ledger struct {
			Findings []map[string]any `json:"findings"`
		}
		if err := json.Unmarshal([]byte(f.git("show", first.Branch+":kalfa.findings.json")), &ledger); err != nil {
			t.Fatal(err)
		}
		if len(ledger.Findings) != len(messages) {
			t.Fatalf("findings = %v", ledger.Findings)
		}
		ids := map[any]bool{}
		for i, entry := range ledger.Findings {
			want := map[string]any{"task": "T1", "message": messages[i], "status": "open", "severity": "major", "landedOverReview": true}
			for k, v := range want {
				if entry[k] != v {
					t.Fatalf("finding %d = %v, want %v", i, entry, want)
				}
			}
			ids[entry["id"]] = true
		}
		if len(ids) != 3 {
			t.Fatalf("ids = %v", ids)
		}

		// Standalone followup can also read the first round after its state has been archived.
		code, err := followup.Followup(followup.FollowupOptions{Cwd: f.cwd, RunID: first.RunID, Force: true, Write: func(string) {}})
		if err != nil || code != 0 {
			t.Fatalf("followup = %d, %v", code, err)
		}
		var local struct {
			Findings []map[string]any `json:"findings"`
		}
		if err := json.Unmarshal([]byte(f.read(filepath.Join(f.cwd, "kalfa.findings.json"))), &local); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(local.Findings, ledger.Findings) {
			t.Fatalf("local ledger = %v, want %v", local.Findings, ledger.Findings)
		}
	})

	// 'lands review churn and follows up below the severity threshold with parallel=2'
	// is not ported yet. It was held back while the Go runner had no parallel
	// lanes; now that it has them, this autopilot-level case is still to port.

	t.Run("refuses an isolation directory redirected inside the checkout before starting a chain", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		alias := filepath.Join(f.root, "isolated")
		missing := "new-worktrees"
		junction(t, f.cwd, alias)
		before := f.git("status", "--porcelain")

		_, err := RunAutopilot(context.Background(), f.options(
			func(runner.Options) []finding { return nil },
			overrides{isolation: map[string]any{"dir": filepath.Join(alias, missing)}}, true, nil,
		))
		if err == nil {
			t.Fatal("RunAutopilot did not fail")
		}
		wantContains(t, err.Error(), "autopilot requires an isolation.dir outside the user checkout")

		if exists(filepath.Join(f.cwd, missing)) {
			t.Fatal("the worktree directory was created")
		}
		if got := f.git("branch", "--list", "kalfa/*"); got != "" {
			t.Fatalf("branches = %q", got)
		}
		if got := f.git("status", "--porcelain"); got != before {
			t.Fatalf("status = %q, want %q", got, before)
		}
	})

	t.Run("startPoint", func(t *testing.T) {
		t.Parallel()
		type sideFixture struct {
			*fixture
			side     string
			planFile string
		}
		newSide := func(t *testing.T) sideFixture {
			f := newFixture(t)
			// A commit on a branch that is never checked out.
			side := f.git("commit-tree", f.git("rev-parse", "HEAD^{tree}"), "-p", f.head, "-m", "side commit")
			f.git("branch", "side", side)
			planFile := filepath.Join(f.root, "plans", "goal.plan.json")
			f.writeFile(planFile, `{"version":1,"goal":"Build from side","tasks":[{"id":"S1","title":"Build S1"}]}`)
			return sideFixture{fixture: f, side: side, planFile: planFile}
		}
		none := func(runner.Options) []finding { return nil }

		t.Run("starts round zero at the given commit without touching the user checkout", func(t *testing.T) {
			t.Parallel()
			f := newSide(t)
			opts := f.options(none, overrides{}, true, nil)
			opts.PlanPath = f.planFile
			opts.StartPoint = &StartPoint{Sha: f.side, BaseBranch: "side"}
			result := run(t, opts)

			chain := f.chain()
			if result.ChainID != chain.ChainID {
				t.Fatalf("chainId = %s, want %s", result.ChainID, chain.ChainID)
			}
			wantReason(t, result, state.EndConverged, 0)
			first := chain.Runs[0]
			if result.FinalBranch == nil || *result.FinalBranch != first.Branch {
				t.Fatalf("finalBranch = %v", result.FinalBranch)
			}
			if first.StartPoint != f.side {
				t.Fatalf("startPoint = %s", first.StartPoint)
			}
			if _, err := f.gitResult("merge-base", "--is-ancestor", f.side, first.Branch); err != nil {
				t.Fatal("side is not an ancestor of the run branch")
			}
			wantContains(t, f.git("log", "--format=%s", first.Branch), "S1: Build S1")
			if f.git("rev-parse", "HEAD") != f.head || f.git("branch", "--show-current") != f.baseBranch {
				t.Fatal("the user checkout moved")
			}
			if chain.BaseCommit != f.side || optText(chain.BaseBranch) != "side" || chain.PlanPath != f.planFile ||
				chain.Plan == nil || chain.Plan.Goal != "Build from side" {
				t.Fatalf("chain = %+v", chain)
			}
		})

		t.Run("records an explicit baseBranch of HEAD verbatim in the saved chain", func(t *testing.T) {
			t.Parallel()
			f := newSide(t)
			opts := f.options(none, overrides{}, true, nil)
			opts.PlanPath = f.planFile
			opts.StartPoint = &StartPoint{Sha: f.side, BaseBranch: "HEAD"}
			result := run(t, opts)

			if result.Reason != state.EndConverged {
				t.Fatalf("reason = %s", result.Reason)
			}
			chain := f.chain()
			if chain.BaseCommit != f.side || chain.BaseBranch == nil || *chain.BaseBranch != "HEAD" {
				t.Fatalf("chain = %+v", chain)
			}
		})

		// it.each([...])('throws for an unresolvable start point %s before creating a branch or worktree')
		for _, c := range []struct{ sha, title string }{
			{"0123456789abcdef0123456789abcdef01234567", "throws for an unresolvable start point 0123456789abcdef0123456789abcdef01234567 before creating a branch or worktree"},
			{"no-such-ref", "throws for an unresolvable start point no-such-ref before creating a branch or worktree"},
			{"--all", "throws for an unresolvable start point --all before creating a branch or worktree"},
		} {
			sha := c.sha
			t.Run(c.title, func(t *testing.T) {
				t.Parallel()
				f := newSide(t)
				branches := f.git("branch", "--list")
				worktrees := f.git("worktree", "list", "--porcelain")

				opts := f.options(none, overrides{}, true, nil)
				opts.PlanPath = f.planFile
				opts.StartPoint = &StartPoint{Sha: sha, BaseBranch: "side"}
				_, err := RunAutopilot(context.Background(), opts)
				want := "autopilot start point " + jsstr.Encode(sha) + " does not resolve to a commit"
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Fatalf("err = %v, want %q", err, want)
				}

				if f.git("branch", "--list") != branches {
					t.Fatal("branches changed")
				}
				if f.git("worktree", "list", "--porcelain") != worktrees {
					t.Fatal("worktrees changed")
				}
				if chains, err := state.ReadChains(f.cwd, state.StateDir); err != nil || len(chains) != 0 {
					t.Fatalf("chains = %v, %v", chains, err)
				}
				if f.git("rev-parse", "HEAD") != f.head {
					t.Fatal("HEAD moved")
				}
			})
		}

		t.Run("ignores startPoint on resume", func(t *testing.T) {
			t.Parallel()
			f := newSide(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			base := f.options(none, overrides{}, true, nil)
			opts := base
			opts.Run = func(runCtx context.Context, run runner.Options) (runner.RunSummary, error) {
				cancel()
				// controller.abort() aborts the run's signal synchronously in
				// the TypeScript; the watch follows ctx on another goroutine.
				<-runCtx.Done()
				return base.Run(runCtx, run)
			}
			first, err := RunAutopilot(ctx, opts)
			if err != nil {
				t.Fatal(err)
			}
			if first.Reason != state.EndInterrupted {
				t.Fatalf("first reason = %s", first.Reason)
			}
			resume := f.options(none, overrides{}, true, nil)
			resume.Resume = true
			resume.StartPoint = &StartPoint{Sha: f.side, BaseBranch: "side"}
			result := run(t, resume)

			if result.Reason != state.EndConverged {
				t.Fatalf("reason = %s (detail %s)", result.Reason, optText(result.Detail))
			}
			chain := f.chain()
			if chain.BaseCommit != f.head || optText(chain.BaseBranch) != f.baseBranch {
				t.Fatalf("chain = %+v", chain)
			}
			if chain.Runs[0].StartPoint != f.head {
				t.Fatalf("startPoint = %s", chain.Runs[0].StartPoint)
			}
			if _, err := f.gitResult("merge-base", "--is-ancestor", f.side, chain.Runs[0].Branch); err == nil {
				t.Fatal("side is an ancestor of the run branch")
			}
		})
	})

	t.Run("checks the destination again before creating a worktree", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		alias := filepath.Join(f.root, "isolated")
		missing := "new-worktrees"
		opts := f.options(func(runner.Options) []finding { return nil },
			overrides{isolation: map[string]any{"dir": filepath.Join(alias, missing)}}, true, nil)
		opts.Write = func(line string) {
			if strings.HasPrefix(line, "round 0 ") {
				junction(t, f.cwd, alias)
			}
		}
		result := run(t, opts)

		if result.Reason != state.EndInterrupted || optText(result.Detail) != "autopilot requires a worktree outside the user checkout" {
			t.Fatalf("result = %s, %q", result.Reason, optText(result.Detail))
		}
		if exists(filepath.Join(f.cwd, missing)) {
			t.Fatal("the worktree directory was created")
		}
		if got := f.git("branch", "--list", "kalfa/*"); got != "" {
			t.Fatalf("branches = %q", got)
		}
		if got := f.git("status", "--porcelain"); got != "" {
			t.Fatalf("status = %q", got)
		}
	})

	// it.each(['TASKS.md', 'BLOCKED.md', 'docs/adr'])('refuses a linked bookkeeping path introduced after startup at %s')
	for _, c := range []struct{ path, title string }{
		{"TASKS.md", "refuses a linked bookkeeping path introduced after startup at TASKS.md"},
		{"BLOCKED.md", "refuses a linked bookkeeping path introduced after startup at BLOCKED.md"},
		{"docs/adr", "refuses a linked bookkeeping path introduced after startup at docs/adr"},
	} {
		path := c.path
		t.Run(c.title, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			name := path
			if path == "docs/adr" {
				name = "README.md"
			}
			target := filepath.Join(f.cwd, name)
			f.writeFile(target, "user content\n")
			before := f.git("status", "--porcelain")
			blocker := major
			blocker.Severity = "blocker"
			opts := f.options(func(runner.Options) []finding { return []finding{blocker} },
				overrides{policy: map[string]any{"max_attempts": 1, "stash_failed_work": false}}, true, nil)
			opts.OnEvent = func(event runner.Event) {
				if event.Type != "run_start" {
					return
				}
				workDir, _ := event.Get("workDir")
				output := filepath.Join(workDir.(string), filepath.FromSlash(path))
				if err := os.RemoveAll(output); err != nil {
					t.Error(err)
				}
				if path == "docs/adr" {
					junction(t, f.cwd, output)
				} else if err := os.Link(target, output); err != nil {
					t.Error(err)
				}
			}
			result := run(t, opts)

			if got := f.read(target); got != "user content\n" {
				t.Fatalf("target = %q", got)
			}
			if got := f.git("status", "--porcelain"); got != before {
				t.Fatalf("status = %q, want %q", got, before)
			}
			if f.git("rev-parse", "HEAD") != f.head || f.git("branch", "--show-current") != f.baseBranch {
				t.Fatal("the user checkout moved")
			}
			if result.Reason != state.EndInterrupted {
				t.Fatalf("reason = %s (detail %s)", result.Reason, optText(result.Detail))
			}
			wantContains(t, optText(result.Detail), "generated path")
			if !strings.HasPrefix(f.report(result), "# interrupted") {
				t.Fatalf("report = %q", f.report(result))
			}
		})
	}

	// 'refuses a parallel lane directory redirected into the checkout' is not
	// ported yet: it runs with policy.parallel 2 and was held back while the
	// Go runner had no parallel lanes. The refusal itself is covered at the
	// runner level by TestCheckLanePath (internal/runner/lanes_test.go); this
	// autopilot-level case is still to port.

	// it.each([false, true])('commits replans inside the active worktree (follow-up round: %s)')
	for _, followupRound := range []bool{false, true} {
		title := "commits replans inside the active worktree (follow-up round: false)"
		if followupRound {
			title = "commits replans inside the active worktree (follow-up round: true)"
		}
		t.Run(title, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			externalPlan := filepath.Join(f.root, "external-plan.json")
			original := f.read(filepath.Join(f.cwd, "kalfa.plan.json"))
			f.writeFile(externalPlan, original)
			opts := f.options(func(runner.Options) []finding { return []finding{major} },
				overrides{policy: map[string]any{"max_attempts": 1}}, true, nil)
			base := opts.Run
			if followupRound {
				opts.PlanPath = "kalfa.plan.json"
			} else {
				opts.PlanPath = externalPlan
			}
			opts.Run = func(ctx context.Context, run runner.Options) (runner.RunSummary, error) {
				if (run.Plan.ParentRunID != "") != followupRound {
					return base(ctx, run)
				}
				blocked := run.Plan.Tasks[0].ID
				built := false
				run.MakeInvoker = func(role string) agents.Invoker {
					if role == "reviewer" {
						return stub(func(string, agents.InvokeOptions) types.AgentRun { return agentResult(`{"findings":[]}`, 0.01) })
					}
					return stub(func(_ string, invocation agents.InvokeOptions) types.AgentRun {
						if !built {
							built = true
							failed := agentResult("could not finish", 0.01)
							failed.Ok = false
							return failed
						}
						f.writeFile(filepath.Join(invocation.Cwd, "revised.txt"), "implemented\n")
						if followupRound {
							ledger, err := plan.ReadLedger(invocation.Cwd)
							if err != nil {
								t.Error(err)
							}
							for i := range ledger.Findings {
								ledger.Findings[i].Status = plan.FindingFixed
								test := "tests/seed.test.ts"
								ledger.Findings[i].Test = &test
							}
							if err := plan.WriteLedger(invocation.Cwd, ledger); err != nil {
								t.Error(err)
							}
						}
						return agentResult("done", 0.01)
					})
				}
				revision, err := json.Marshal(map[string]any{
					"tasks":   []any{map[string]any{"id": "Replacement", "title": "Complete the revised task"}},
					"changes": []any{map[string]any{"kind": "rewrite", "task": blocked, "into": []any{"Replacement"}, "why": "smaller scope"}},
				})
				if err != nil {
					t.Fatal(err)
				}
				run.MakePlanner = func() agents.Invoker {
					return stub(func(string, agents.InvokeOptions) types.AgentRun { return agentResult(string(revision), 0.01) })
				}
				return runner.New(run).Run(ctx)
			}
			result := run(t, opts)

			chain := f.chain()
			round := chain.Runs[len(chain.Runs)-1]
			filename := "external-plan.json"
			if followupRound {
				filename = "kalfa.plan.json"
			}
			var revised struct {
				Tasks []struct {
					ID string `json:"id"`
				} `json:"tasks"`
			}
			if err := json.Unmarshal([]byte(f.git("show", round.Branch+":"+filename)), &revised); err != nil {
				t.Fatal(err)
			}
			if len(revised.Tasks) != 1 || revised.Tasks[0].ID != "Replacement" {
				t.Fatalf("revised tasks = %+v", revised.Tasks)
			}
			record, err := state.ReadRunRecord(f.cwd, state.StateDir)
			if err != nil || record == nil {
				t.Fatalf("record = %v, %v", record, err)
			}
			if task, ok := record.Tasks.Get("Replacement"); !ok || task.Status != state.TaskDone {
				t.Fatalf("Replacement = %+v", task)
			}
			if f.read(filepath.Join(f.cwd, "kalfa.plan.json")) != original || f.read(externalPlan) != original {
				t.Fatal("a plan outside the worktree changed")
			}
			if got := f.git("status", "--porcelain"); got != "" {
				t.Fatalf("status = %q", got)
			}
			want := 0
			if followupRound {
				want = 1
			}
			if result.Rounds != want {
				t.Fatalf("rounds = %d, want %d (reason %s, detail %s)", result.Rounds, want, result.Reason, optText(result.Detail))
			}
		})
	}

	t.Run("stacks two real run branches, reports the work, and leaves the user checkout alone", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		inbox := filepath.Join(f.root, "inbox.jsonl")
		hook := filepath.Join(f.root, "notify.cjs")
		f.writeFile(hook, "const fs = require('node:fs'); fs.appendFileSync("+jsstr.Encode(inbox)+
			", JSON.stringify(JSON.parse(fs.readFileSync(0, 'utf8'))) + '\\n');")
		opts := f.options(nil, overrides{
			notify: map[string]any{"command": `node "` + hook + `"`}, isolation: map[string]any{"keep": false},
		}, true, nil)
		f.writeFile(filepath.Join(f.cwd, "seed.txt"), "user edit\n")
		f.writeFile(filepath.Join(f.cwd, "local.txt"), "untracked user file\n")
		before := f.git("status", "--porcelain")
		result := run(t, opts)
		chain := f.chain()
		first, second := chain.Runs[0], chain.Runs[1]
		if result.Reason != state.EndConverged {
			t.Fatalf("reason = %s (detail %s)", result.Reason, optText(result.Detail))
		}
		if result.Rounds != 1 {
			t.Fatalf("rounds = %d", result.Rounds)
		}
		report := f.report(result)
		if !regexp.MustCompile(`^# converged`).MatchString(strings.Split(report, "\n")[0]) {
			t.Fatalf("report = %q", report)
		}
		wantContains(t, report, "tests/seed.test.ts")
		wantContains(t, report, "git diff "+f.head+"..."+second.Branch)
		if got := f.git("log", "-1", "--format=%s", first.Branch); got != "kalfa: follow up review findings of run "+first.RunID {
			t.Fatalf("follow-up commit = %q", got)
		}
		if f.git("rev-parse", first.Branch) != second.StartPoint {
			t.Fatal("round 1 does not start at round 0's tip")
		}
		if f.git("merge-base", first.Branch, second.Branch) != second.StartPoint {
			t.Fatal("round 1 is not stacked on round 0")
		}
		files := strings.Split(f.git("diff-tree", "--no-commit-id", "--name-only", "-r", first.Branch), "\n")
		if !reflect.DeepEqual(files, []string{"docs/review/findings-" + first.RunID + ".md", "kalfa.findings.json", "kalfa.plan.json"}) {
			t.Fatalf("follow-up files = %q", files)
		}
		record, err := state.ReadRunRecord(f.cwd, state.StateDir)
		if err != nil || record == nil || optText(record.ParentRunID) != first.RunID {
			t.Fatalf("record = %+v, %v", record, err)
		}
		if second.Fixed != 1 {
			t.Fatalf("fixed = %d", second.Fixed)
		}
		if exists(first.Worktree) || exists(second.Worktree) {
			t.Fatal("a worktree was kept")
		}
		if f.git("rev-parse", "HEAD") != f.head || f.git("branch", "--show-current") != f.baseBranch {
			t.Fatal("the user checkout moved")
		}
		if got := f.git("status", "--porcelain"); got != before {
			t.Fatalf("status = %q, want %q", got, before)
		}
		if got := f.read(filepath.Join(f.cwd, "seed.txt")); got != "user edit\n" {
			t.Fatalf("seed.txt = %q", got)
		}
		var deliveries []map[string]any
		for _, line := range strings.Split(strings.TrimSpace(f.read(inbox)), "\n") {
			var event map[string]any
			if err := json.Unmarshal([]byte(line), &event); err != nil {
				t.Fatal(err)
			}
			deliveries = append(deliveries, event)
		}
		kinds := []any{}
		for _, event := range deliveries {
			kinds = append(kinds, event["event"])
		}
		if !reflect.DeepEqual(kinds, []any{"completed", "completed", "auto_end"}) {
			t.Fatalf("deliveries = %v", kinds)
		}
		last := deliveries[len(deliveries)-1]
		if last["chainId"] != result.ChainID || last["reason"] != "converged" || last["finalBranch"] != second.Branch {
			t.Fatalf("auto_end delivery = %v", last)
		}
		journal := []map[string]any{}
		for _, event := range journalEvents(t, f.cwd, result.ChainID) {
			if typ, _ := event["type"].(string); strings.HasPrefix(typ, "auto_") {
				journal = append(journal, event)
			}
		}
		types := []any{}
		for _, event := range journal {
			types = append(types, event["type"])
		}
		if !reflect.DeepEqual(types, []any{"auto_start", "auto_round", "auto_followup", "auto_round", "auto_end"}) {
			t.Fatalf("journal = %v", types)
		}
		if !reflect.DeepEqual(journal[2]["open"], map[string]any{"major": 1.0, "minor": 0.0, "blocker": 0.0}) ||
			journal[2]["tasksPlanned"] != 1.0 {
			t.Fatalf("auto_followup = %v", journal[2])
		}
		// The status line (`autopilot <chainId> · round 1 of at most 6 · ended`)
		// comes from showStatus, and the watched lines (`ended · converged`,
		// `autopilot <chainId> started`, `planned 1 follow-up task(s)`,
		// `round 1 · run <runId>`) from watchRun. The CLI half is G5.
		resume := opts
		resume.Resume = true
		_, err = RunAutopilot(context.Background(), resume)
		if err == nil || !regexp.MustCompile(`already ended.*converged`).MatchString(err.Error()) {
			t.Fatalf("resume err = %v", err)
		}
	})

	t.Run("reports sub-threshold findings without starting another run", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		result := run(t, f.options(func(runner.Options) []finding { return []finding{minor} }, overrides{}, true, nil))
		wantReason(t, result, state.EndConverged, 0)
		residual := f.chain().Residual
		if len(residual) != 1 || residual[0].Severity != "minor" {
			t.Fatalf("residual = %+v", residual)
		}
		wantContains(t, f.report(result), "src/ui/widget.ts:2 · Polish the name")
	})

	t.Run("splits a large area with A1 and keeps sub-threshold findings out of the follow-up plan", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		findings := []finding{}
		for index := range 8 {
			findings = append(findings, finding{
				Severity: "major", Summary: "Finding " + string(rune('0'+index)), File: "src/ui/file" + string(rune('0'+index)) + ".ts", Line: 1,
			})
		}
		result := run(t, f.options(func(run runner.Options) []finding {
			if run.Plan.ParentRunID != "" {
				return nil
			}
			return append(slices.Clone(findings), minor)
		}, overrides{policy: map[string]any{"followup_max_findings_per_task": 3}}, true, nil))
		text := f.git("show", f.chain().Runs[0].Branch+":kalfa.plan.json")
		var p struct {
			Tasks []struct {
				Files []string `json:"files"`
			} `json:"tasks"`
		}
		if err := json.Unmarshal([]byte(text), &p); err != nil {
			t.Fatal(err)
		}
		if result.Reason != state.EndConverged {
			t.Fatalf("reason = %s (detail %s)", result.Reason, optText(result.Detail))
		}
		sizes := []int{}
		for _, task := range p.Tasks {
			sizes = append(sizes, len(task.Files))
		}
		if !reflect.DeepEqual(sizes, []int{3, 3, 2}) {
			t.Fatalf("task sizes = %v", sizes)
		}
		if strings.Contains(text, minor.Summary) {
			t.Fatal("the follow-up plan names a sub-threshold finding")
		}
		wantContains(t, f.report(result), minor.Summary)
	})

	// it.each([...])('ends with %s and a report')
	for _, c := range []struct {
		title     string
		reason    state.EndReason
		autopilot map[string]any
		rounds    int
	}{
		{"ends with max_rounds and a report", state.EndMaxRounds, map[string]any{"max_rounds": 1, "stall_rounds": 1, "max_cost_usd": 0.02}, 1},
		{"ends with stalled and a report", state.EndStalled, map[string]any{"stall_rounds": 1}, 1},
		{"ends with cost and a report", state.EndCost, map[string]any{"max_cost_usd": 0.01}, 0},
	} {
		t.Run(c.title, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			result := run(t, f.options(func(runner.Options) []finding { return []finding{major} },
				overrides{autopilot: c.autopilot}, false, nil))
			wantReason(t, result, c.reason, c.rounds)
			if end := f.chain().EndReason; end == nil || *end != c.reason {
				t.Fatalf("endReason = %v", end)
			}
			wantContains(t, f.report(result), major.Summary)
		})
	}

	t.Run("uses the autopilot round cap even after the standalone followup cap", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		result := run(t, f.options(func(run runner.Options) []finding {
			if len(run.Plan.Tasks) > 0 && strings.HasPrefix(run.Plan.Tasks[0].ID, "F2.") {
				return nil
			}
			return []finding{major}
		}, overrides{policy: map[string]any{"max_followup_rounds": 1}}, true, nil))
		wantReason(t, result, state.EndConverged, 2)
	})

	t.Run("reports an early stop by the real runner before inspecting convergence", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		result := run(t, f.options(func(runner.Options) []finding { return nil },
			overrides{policy: map[string]any{"max_run_cost_usd": 0.01}}, true, nil))
		if result.Reason != state.EndRunStopped {
			t.Fatalf("reason = %s (detail %s)", result.Reason, optText(result.Detail))
		}
		if report := f.report(result); !strings.HasPrefix(report, "# run stopped early") {
			t.Fatalf("report = %q", report)
		}
	})

	t.Run("carries blocked tasks into the report and still follows up their findings", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		blocker := major
		blocker.Severity = "blocker"
		result := run(t, f.options(func(run runner.Options) []finding {
			if run.Plan.ParentRunID != "" {
				return nil
			}
			return []finding{blocker}
		}, overrides{policy: map[string]any{"max_attempts": 1, "abort_after_consecutive_blocks": 2}}, true, nil))
		wantReason(t, result, state.EndConverged, 1)
		blocked := f.chain().Runs[0].Blocked
		if len(blocked) != 1 || blocked[0].TaskID != "T1" || blocked[0].Parked == nil {
			t.Fatalf("blocked = %+v", blocked)
		}
		report := f.report(result)
		wantContains(t, report, "## Blocked tasks")
		wantContains(t, report, *blocked[0].Parked)
	})

	t.Run("classifies a provider-unavailable runner result", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		opts := f.options(nil, overrides{}, true, nil)
		base := opts.Run
		opts.Run = func(ctx context.Context, run runner.Options) (runner.RunSummary, error) {
			result, err := base(ctx, run)
			result.StoppedEarly = "provider unavailable: claude: login expired"
			return result, err
		}
		result := run(t, opts)
		if result.Reason != state.EndProviderUnavailable {
			t.Fatalf("reason = %s (detail %s)", result.Reason, optText(result.Detail))
		}
		wantContains(t, f.report(result), "login expired")
	})

	t.Run("reports a follow-up refusal without creating a child branch", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		opts := f.options(nil, overrides{}, true, nil)
		opts.Followup = func(o followup.FollowupOptions) (int, error) {
			o.Write("follow-up refused\n")
			return 1, nil
		}
		result := run(t, opts)
		if result.Reason != state.EndFollowupFailed {
			t.Fatalf("reason = %s (detail %s)", result.Reason, optText(result.Detail))
		}
		if n := len(f.chain().Runs); n != 1 {
			t.Fatalf("runs = %d", n)
		}
		wantContains(t, f.report(result), "follow-up refused")
	})
}

// describe('isolation.gc.auto at chain end')
func TestIsolationGcAutoAtChainEnd(t *testing.T) {
	t.Parallel()

	// An older, finished run fabricated beside the chain: a real worktree on its own branch, and its archived state.
	fabricateRun := func(f *fixture, id string) string {
		worktree := filepath.Join(f.root, ".kalfa-worktrees", "repo", id)
		f.git("worktree", "add", "-q", "-b", "kalfa/"+id, worktree, "HEAD")
		runDir := filepath.Join(f.cwd, ".kalfa", "runs", id)
		text, err := json.Marshal(map[string]any{
			"schemaVersion": state.StateSchemaVersion, "runId": id, "startedAt": "2020-01-01T00:00:00Z",
			"finishedAt": "2020-01-01T01:00:00Z", "planPath": "kalfa.plan.json", "branch": "kalfa/" + id,
			"isolation": "worktree", "worktree": worktree, "tasks": map[string]any{},
		})
		if err != nil {
			f.t.Fatal(err)
		}
		f.writeFile(filepath.Join(runDir, "state.json"), string(text))
		return worktree
	}
	kalfaBranches := func(f *fixture) []string {
		out := []string{}
		for _, b := range strings.Split(f.git("branch", "--list", "kalfa/*", "--format=%(refname:short)"), "\n") {
			if b != "" {
				out = append(out, b)
			}
		}
		return out
	}
	none := func(runner.Options) []finding { return nil }

	t.Run("removes the worktrees of older finished runs once the chain ends, and keeps every branch", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		old := []string{fabricateRun(f, "20200101-000001"), fabricateRun(f, "20200101-000002")}
		var out strings.Builder
		opts := f.options(none, overrides{isolation: map[string]any{"gc": map[string]any{"auto": true, "keep": 0}}}, true, nil)
		opts.Write = func(text string) { out.WriteString(text) }
		result := run(t, opts)

		if result.Reason != state.EndConverged {
			t.Fatalf("reason = %s (detail %s)", result.Reason, optText(result.Detail))
		}
		for _, worktree := range old {
			if exists(worktree) {
				t.Fatalf("%s was kept", worktree)
			}
		}
		// The chain's own run is the current run, which gc never touches.
		chain := f.chain()
		if !exists(chain.Runs[0].Worktree) {
			t.Fatal("the chain's worktree was removed")
		}
		branches := kalfaBranches(f)
		for _, want := range []string{"kalfa/20200101-000001", "kalfa/20200101-000002", chain.Runs[0].Branch} {
			if !slices.Contains(branches, want) {
				t.Fatalf("branches %q lack %q", branches, want)
			}
		}
		if !regexp.MustCompile(`(?m)^gc: removed 2 worktrees, freed \d+(\.\d)? (B|KB|MB)$`).MatchString(out.String()) {
			t.Fatalf("output = %q", out.String())
		}
		// REPORT.md was written before the collection, and gc did not change it.
		if report := f.report(result); !strings.HasPrefix(report, "# converged") {
			t.Fatalf("report = %q", report)
		}
	})

	t.Run("collects nothing when isolation.gc is absent or auto is not set", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		old := fabricateRun(f, "20200101-000001")
		var out strings.Builder
		absentOpts := f.options(none, overrides{}, true, nil)
		absentOpts.Write = func(text string) { out.WriteString(text) }
		absent := run(t, absentOpts)
		if absent.Reason != state.EndConverged {
			t.Fatalf("reason = %s (detail %s)", absent.Reason, optText(absent.Detail))
		}
		if !exists(old) {
			t.Fatal("the old worktree was removed")
		}

		unsetOpts := f.options(none, overrides{isolation: map[string]any{"gc": map[string]any{"keep": 0}}}, true, nil)
		unsetOpts.Write = func(text string) { out.WriteString(text) }
		unset := run(t, unsetOpts)
		if unset.Reason != state.EndConverged {
			t.Fatalf("reason = %s (detail %s)", unset.Reason, optText(unset.Detail))
		}
		if !exists(old) {
			t.Fatal("the old worktree was removed")
		}
		if strings.Contains(out.String(), "gc:") {
			t.Fatalf("output = %q", out.String())
		}
	})

	t.Run("does not collect when the chain is interrupted", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		old := fabricateRun(f, "20200101-000001")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var mu sync.Mutex
		calls := 0
		opts := f.options(nil, overrides{isolation: map[string]any{"gc": map[string]any{"auto": true, "keep": 0}}}, true, nil)
		opts.CollectGarbage = func(cwd string, isolation config.Isolation, o gc.Options) (gc.GcTotals, error) {
			mu.Lock()
			calls++
			mu.Unlock()
			return gc.CollectGarbage(cwd, isolation, o)
		}
		opts.Followup = func(args followup.FollowupOptions) (int, error) {
			code, err := followup.Followup(args)
			cancel()
			return code, err
		}
		paused, err := RunAutopilot(ctx, opts)
		if err != nil {
			t.Fatal(err)
		}
		if paused.Reason != state.EndInterrupted {
			t.Fatalf("reason = %s (detail %s)", paused.Reason, optText(paused.Detail))
		}
		mu.Lock()
		defer mu.Unlock()
		if calls != 0 {
			t.Fatalf("collectGarbage called %d times", calls)
		}
		if !exists(old) {
			t.Fatal("the old worktree was removed")
		}
	})

	t.Run("reports a gc failure as a warning and keeps the chain result", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		var out strings.Builder
		opts := f.options(none, overrides{isolation: map[string]any{"gc": map[string]any{"auto": true}}}, true, nil)
		opts.Write = func(text string) { out.WriteString(text) }
		opts.CollectGarbage = func(string, config.Isolation, gc.Options) (gc.GcTotals, error) {
			return gc.GcTotals{}, errors.New("disk on fire")
		}
		result := run(t, opts)
		if result.Reason != state.EndConverged {
			t.Fatalf("reason = %s (detail %s)", result.Reason, optText(result.Detail))
		}
		wantContains(t, out.String(), "kalfa: warning: gc failed: disk on fire")
		if end := f.chain().EndReason; end == nil || *end != state.EndConverged {
			t.Fatalf("endReason = %v", end)
		}
	})
}
