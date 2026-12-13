package doctor

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func findCheck(report DoctorReport, id string) (Check, bool) {
	for _, c := range report.Checks {
		if c.ID == id {
			return c, true
		}
	}
	return Check{}, false
}

func notFoundProbe(context.Context, string) (ProbeResult, error) {
	return ProbeResult{Found: false}, nil
}

// Ports describe('runDoctor git-clean check and .kalfa/ state') of
// tests/doctor.test.ts.
func TestRunDoctorGitCleanCheckAndKalfaState(t *testing.T) {
	makeRepo := func(t *testing.T) string {
		t.Helper()
		repo := t.TempDir()
		runGit(t, repo, "init", "-q")
		runGit(t, repo, "config", "user.email", "test@example.com")
		runGit(t, repo, "config", "user.name", "Test")
		runGit(t, repo, "config", "commit.gpgsign", "false")
		runGit(t, repo, "config", "core.autocrlf", "false")
		writeTestFile(t, filepath.Join(repo, "docs", "SPEC.md"), "# spec\n")
		writeTestFile(t, filepath.Join(repo, ".kalfa", "old.json"), "{}\n")
		runGit(t, repo, "add", "-f", ".")
		runGit(t, repo, "commit", "-q", "-m", "state committed before the ignore file existed")
		return repo
	}

	gitClean := func(t *testing.T, repo string) Check {
		t.Helper()
		report, err := RunDoctor(context.Background(), DoctorOptions{Cwd: repo, Probe: notFoundProbe})
		if err != nil {
			t.Fatal(err)
		}
		check, ok := findCheck(report, "git-clean")
		if !ok {
			t.Fatal("no git-clean check in the doctor report")
		}
		return check
	}

	t.Run("reports ok when the only change is an unstaged edit to a tracked .kalfa/ file", func(t *testing.T) {
		repo := makeRepo(t)
		// An unstaged edit's status line starts with a space; slicing the
		// path off a trimmed first line read it as "kalfa/old.json" and failed.
		writeTestFile(t, filepath.Join(repo, ".kalfa", "old.json"), "{\"changed\":true}\n")

		check := gitClean(t, repo)

		if check.Status != StatusOK {
			t.Errorf("status = %q, want ok (%+v)", check.Status, check)
		}
		if check.Detail != "clean" {
			t.Errorf("detail = %q, want %q", check.Detail, "clean")
		}
	})

	t.Run("fails on a staged rename of a project file into .kalfa/", func(t *testing.T) {
		repo := makeRepo(t)
		runGit(t, repo, "mv", "docs/SPEC.md", ".kalfa/SPEC.md")

		check := gitClean(t, repo)

		if check.Status != StatusFail {
			t.Errorf("status = %q, want fail (%+v)", check.Status, check)
		}
		if check.Detail != "1 uncommitted change" {
			t.Errorf("detail = %q, want %q", check.Detail, "1 uncommitted change")
		}
		if joined := strings.Join(check.Lines, "\n"); !strings.Contains(joined, "docs/SPEC.md -> .kalfa/SPEC.md") {
			t.Errorf("lines = %q, want them to contain %q", joined, "docs/SPEC.md -> .kalfa/SPEC.md")
		}
	})

	t.Run("fails on a staged rename of a tracked .kalfa/ file out into docs/", func(t *testing.T) {
		repo := makeRepo(t)
		// The formatted line is "R  .kalfa/old.json -> docs/old.json": a
		// filter on the sliced line text sees a path starting with ".kalfa/"
		// and drops a change that puts a new file into the project.
		runGit(t, repo, "mv", ".kalfa/old.json", "docs/old.json")

		check := gitClean(t, repo)

		if check.Status != StatusFail {
			t.Errorf("status = %q, want fail (%+v)", check.Status, check)
		}
		if check.Detail != "1 uncommitted change" {
			t.Errorf("detail = %q, want %q", check.Detail, "1 uncommitted change")
		}
		if joined := strings.Join(check.Lines, "\n"); !strings.Contains(joined, ".kalfa/old.json -> docs/old.json") {
			t.Errorf("lines = %q, want them to contain %q", joined, ".kalfa/old.json -> docs/old.json")
		}
	})
}

// Ports describe('kalfa doctor and the planner') of
// tests/planner-config.test.ts. The config is the YAML the TypeScript
// writes with stringify; only the builder's CLI is on PATH.
func TestKalfaDoctorAndThePlanner(t *testing.T) {
	type planner struct{ provider, model string }

	doctor := func(t *testing.T, p *planner, builder string) (DoctorReport, []string) {
		t.Helper()
		repo := t.TempDir()
		yaml := "agents:\n  builder:\n    provider: " + builder + "\n"
		if p != nil {
			yaml += "  planner:\n    provider: " + p.provider + "\n    model: " + p.model + "\n"
		}
		yaml += "policy:\n  review: false\n"
		writeTestFile(t, filepath.Join(repo, "kalfa.yaml"), yaml)

		var mu sync.Mutex
		var probed []string
		probe := func(_ context.Context, binary string) (ProbeResult, error) {
			mu.Lock()
			probed = append(probed, binary)
			mu.Unlock()
			if binary == builder {
				return ProbeResult{Found: true, Version: "1.0.0"}, nil
			}
			return ProbeResult{Found: false}, nil
		}
		report, err := RunDoctor(context.Background(), DoctorOptions{Cwd: repo, Probe: probe})
		if err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		return report, slices.Clone(probed)
	}

	status := func(report DoctorReport, id string) CheckStatus {
		c, _ := findCheck(report, id)
		return c.Status
	}
	configLines := func(t *testing.T, report DoctorReport) []string {
		t.Helper()
		c, ok := findCheck(report, "config")
		if !ok {
			t.Fatal("no config check in the doctor report")
		}
		return c.Lines
	}

	t.Run("shows a configured codex planner and requires the codex CLI", func(t *testing.T) {
		report, probed := doctor(t, &planner{provider: "codex", model: "gpt-planner"}, "claude")
		if lines := configLines(t, report); !slices.Contains(lines, "planner   codex (gpt-planner)") {
			t.Errorf("config lines = %q, want %q", lines, "planner   codex (gpt-planner)")
		}
		if got := status(report, "cli-codex"); got != StatusFail {
			t.Errorf("cli-codex status = %q, want fail", got)
		}
		if !slices.Contains(probed, "codex") {
			t.Errorf("probed = %q, want codex among them", probed)
		}
	})

	t.Run("shows the default claude planner when none is configured", func(t *testing.T) {
		report, _ := doctor(t, nil, "claude")
		if lines := configLines(t, report); !slices.Contains(lines, "planner   claude (default)") {
			t.Errorf("config lines = %q, want %q", lines, "planner   claude (default)")
		}
		if got := status(report, "cli-codex"); got == StatusFail {
			t.Errorf("cli-codex status = %q, want anything but fail", got)
		}
		if got := status(report, "cli-claude"); got != StatusOK {
			t.Errorf("cli-claude status = %q, want ok", got)
		}
	})

	t.Run("requires the claude CLI for the default planner under a codex builder", func(t *testing.T) {
		report, _ := doctor(t, nil, "codex")
		if lines := configLines(t, report); !slices.Contains(lines, "planner   claude (default)") {
			t.Errorf("config lines = %q, want %q", lines, "planner   claude (default)")
		}
		if got := status(report, "cli-claude"); got != StatusFail {
			t.Errorf("cli-claude status = %q, want fail", got)
		}
		if got := status(report, "cli-codex"); got != StatusOK {
			t.Errorf("cli-codex status = %q, want ok", got)
		}
	})
}

// A gate whose head token resolves nowhere: required by default, so a fail
// with buildGateChecks's detail and remedy from src/doctor/doctor.ts.
func TestRunDoctorUnresolvableGate(t *testing.T) {
	t.Run("fails a required gate whose head token is not on PATH", func(t *testing.T) {
		repo := t.TempDir()
		writeTestFile(t, filepath.Join(repo, "kalfa.yaml"),
			"agents:\n  builder:\n    provider: claude\n"+
				"gates:\n  - name: lint\n    run: kalfa-doctor-no-such-tool --check\n"+
				"policy:\n  review: false\n")

		report, err := RunDoctor(context.Background(), DoctorOptions{Cwd: repo, Probe: notFoundProbe})
		if err != nil {
			t.Fatal(err)
		}
		check, ok := findCheck(report, "gate:lint")
		if !ok {
			t.Fatalf("no gate:lint check in %+v", report.Checks)
		}
		want := Check{
			ID:     "gate:lint",
			Label:  "gate lint",
			Status: StatusFail,
			Detail: "`kalfa-doctor-no-such-tool` is not on PATH",
			Remedy: "install it, or fix the `run` command — an unrunnable required gate fails every attempt, " +
				"and the runner blames the builder for it and burns every retry",
		}
		if check.ID != want.ID || check.Label != want.Label || check.Status != want.Status ||
			check.Detail != want.Detail || check.Remedy != want.Remedy || check.Lines != nil {
			t.Errorf("check = %+v, want %+v", check, want)
		}
		if report.OK {
			t.Error("report.OK = true, want false with a failing required gate")
		}
	})
}

// Ports tests/parallel.test.ts "doctor fails a config with parallel > 1 and
// isolation.mode: none".
func TestRunDoctorParallelNeedsWorktrees(t *testing.T) {
	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	writeTestFile(t, filepath.Join(repo, "kalfa.yaml"),
		"agents:\n  builder:\n    provider: claude\npolicy:\n  review: false\n  parallel: 2\nisolation:\n  mode: none\n")

	report, err := RunDoctor(context.Background(), DoctorOptions{Cwd: repo, Probe: notFoundProbe})
	if err != nil {
		t.Fatal(err)
	}
	if report.OK {
		t.Error("report.OK = true, want false")
	}
	checks, err := json.Marshal(report.Checks)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(checks), "needs isolation.mode: worktree") {
		t.Errorf("checks = %s, want one that says the config needs isolation.mode: worktree", checks)
	}
}
