package runner

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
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

// repoTemplate is a seed repository built once per test binary and copied
// into every test that needs one, instead of running git init, four git
// config calls and a commit per test (ADR 0299). A copy is a repository of
// its own: the tests that share a template never see each other's changes.
type repoTemplate struct {
	once  sync.Once
	dir   string
	err   error
	files map[string]string
}

var (
	// runnerTemplate is newRunnerRepo's repository: seed.txt, committed.
	runnerTemplate = &repoTemplate{files: map[string]string{"seed.txt": "seed\n"}}
	// worktreeTemplate is newWorktreeFixture's: seed.txt and a .gitignore.
	worktreeTemplate = &repoTemplate{files: map[string]string{"seed.txt": "seed\n", ".gitignore": "node_modules/\n"}}
	// providerTemplate is newProviderRepo's: one empty commit.
	providerTemplate = &repoTemplate{}
)

// build makes the template with the commands initRepo and the fixtures ran
// per test: git init, the test identity, no signing, no CRLF conversion,
// no automatic maintenance, and one commit named "seed" of the template's files (an empty one when it
// has none).
func (tpl *repoTemplate) build() error {
	dir, err := os.MkdirTemp("", "kalfa-runner-template-")
	if err != nil {
		return err
	}
	tpl.dir = dir
	commit := []string{"commit", "-q", "-m", "seed"}
	if len(tpl.files) == 0 {
		commit = []string{"commit", "-q", "--allow-empty", "-m", "seed"}
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
		{"config", "commit.gpgsign", "false"},
		{"config", "core.autocrlf", "false"},
		// No test is about git's housekeeping, and every commit the runner
		// makes would otherwise start a `git maintenance run --auto`.
		{"config", "maintenance.auto", "false"},
	} {
		if err := gitStep(dir, args...); err != nil {
			return err
		}
	}
	for name, content := range tpl.files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			return err
		}
	}
	if len(tpl.files) > 0 {
		if err := gitStep(dir, "add", "."); err != nil {
			return err
		}
	}
	return gitStep(dir, commit...)
}

func gitStep(dir string, args ...string) error {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return nil
}

// copyTo copies the template into dst, which may already exist, and
// refreshes the copy's index: the copied files carry new timestamps, and a
// stale stat cache would make git look at every file again on its first
// read, or report it as changed to a command that does not refresh.
func (tpl *repoTemplate) copyTo(t *testing.T, dst string) {
	t.Helper()
	tpl.once.Do(func() { tpl.err = tpl.build() })
	if tpl.err != nil {
		t.Fatal(tpl.err)
	}
	if err := copyTree(tpl.dir, dst); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dst, "update-index", "-q", "--refresh")
}

// copyTree copies the directory tree at src into dst.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		// A background git (maintenance after the template's commits) can
		// create and remove a *.lock while the walk runs: a file that
		// vanished, and any lock, is not part of the template.
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".lock") {
			return nil
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		info, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, info.Mode().Perm())
	})
}

// removeRepoTemplates deletes the templates this binary built.
func removeRepoTemplates() {
	for _, tpl := range []*repoTemplate{runnerTemplate, worktreeTemplate, providerTemplate} {
		if tpl.dir != "" {
			_ = os.RemoveAll(tpl.dir)
		}
	}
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
	worktreeTemplate.copyTo(t, repo)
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
