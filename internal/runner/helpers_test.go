package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// gitIn runs git in dir for test setup and fails the test on error.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// initRepo makes dir a repository with test identity and no signing.
func initRepo(t *testing.T, dir string) {
	t.Helper()
	gitIn(t, "", "init", "-q", dir)
	gitIn(t, dir, "config", "user.email", "test@example.com")
	gitIn(t, dir, "config", "user.name", "Test")
	gitIn(t, dir, "config", "commit.gpgsign", "false")
	gitIn(t, dir, "config", "core.autocrlf", "false")
}

// worktreeFixture is the beforeEach of tests/worktree.test.ts: the
// repository one level down inside the temp directory, so the default
// worktree root — a sibling of the repository — lands inside the temp
// directory too. Both directory names contain a space, because Windows
// users' paths do.
type worktreeFixture struct {
	base, repo, userBranch string
}

func newWorktreeFixture(t *testing.T) worktreeFixture {
	t.Helper()
	base := filepath.Join(t.TempDir(), "kalfa wt")
	repo := filepath.Join(base, "my repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	initRepo(t, repo)
	writeFile(t, filepath.Join(repo, "seed.txt"), "seed\n")
	writeFile(t, filepath.Join(repo, ".gitignore"), "node_modules/\n")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-q", "-m", "seed")
	return worktreeFixture{base: base, repo: repo, userBranch: gitIn(t, repo, "rev-parse", "--abbrev-ref", "HEAD")}
}

// parseConfig is ConfigSchema.parse over the worktree tests' base config.
func parseConfig(over map[string]any) (config.Config, []validation.Issue) {
	raw := map[string]any{
		"agents": map[string]any{"builder": map[string]any{"provider": "claude"}},
		"gates":  []any{},
		"policy": map[string]any{"review": false},
	}
	for k, v := range over {
		raw[k] = v
	}
	return config.Parse(raw)
}

func mustConfig(t *testing.T, over map[string]any) config.Config {
	t.Helper()
	c, issues := parseConfig(over)
	if len(issues) > 0 {
		t.Fatalf("config: %s", validation.FormatValidationErrors(issues))
	}
	return c
}

// prepare is the prepareWorktree half of setupRun in tests/worktree.test.ts.
func (f worktreeFixture) prepare(t *testing.T, runID, recordedPath string) Workspace {
	t.Helper()
	cfg := mustConfig(t, nil)
	ws, err := PrepareWorktree(PrepareOptions{
		Repo: f.repo, RunID: runID, Policy: cfg.Policy, Isolation: cfg.Isolation, RecordedPath: recordedPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	return ws
}
