package gc

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/state"
)

// The fixture of tests/gc.test.ts, lines 1-95: `kalfa gc` against real git
// worktrees in a temp directory. The repository is `<base>/my repo`, the
// worktree root `<base>/wt` (isolation.dir `../wt`). Run ids have the
// autopilot's shape so chain files can name them.

// NOW is the fixed clock of every plan.
var NOW = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

// dead is an isAlive that finds no process alive.
func dead(int) bool { return false }

// gcFixture is one test's temp layout.
type gcFixture struct {
	t      *testing.T
	base   string
	repo   string
	wtRoot string
}

// isolation is the config every case plans with: `isolation.dir: ../wt`.
func (f *gcFixture) isolation() config.Isolation {
	dir := "../wt"
	return config.Isolation{Mode: "worktree", Dir: &dir}
}

// newGcFixture is the beforeEach: a repository with one commit at
// `<base>/my repo`, `.kalfa/` ignored, and an empty `<base>/wt`. The temp
// directory goes with the test, as afterEach removes it.
func newGcFixture(t *testing.T) *gcFixture {
	t.Helper()
	base := filepath.Join(t.TempDir(), "kalfa gc x")
	f := &gcFixture{t: t, base: base, repo: filepath.Join(base, "my repo"), wtRoot: filepath.Join(base, "wt")}
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, base, "init", "-q", f.repo)
	gitIn(t, f.repo, "config", "user.email", "test@example.com")
	gitIn(t, f.repo, "config", "user.name", "Test")
	gitIn(t, f.repo, "config", "commit.gpgsign", "false")
	gitIn(t, f.repo, "config", "core.autocrlf", "false")
	writeFile(t, filepath.Join(f.repo, "seed.txt"), "seed\n")
	writeFile(t, filepath.Join(f.repo, ".gitignore"), ".kalfa/\n")
	gitIn(t, f.repo, "add", ".")
	gitIn(t, f.repo, "commit", "-q", "-m", "seed")
	if err := os.MkdirAll(f.wtRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	return f
}

// gitIn runs git in cwd and returns its trimmed stdout; a failure fails the
// test.
func gitIn(t *testing.T, cwd string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = cwd
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}
	return strings.TrimSpace(string(out))
}

// branches is branch names only: `git branch --list` marks a branch checked
// out in a worktree with `+`, which removal changes.
func (f *gcFixture) branches() string {
	f.t.Helper()
	return gitIn(f.t, f.repo, "branch", "--list", "--format=%(refname:short)")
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

func mkdirAll(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func existsPath(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func readText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, string(data))
}

// junction is symlinkSync(target, link, 'junction'): a junction on Windows,
// a symbolic link elsewhere.
func junction(t *testing.T, target, link string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Fatalf("mklink /J: %v %s", err, out)
		}
		return
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// runOpts are the options of makeRun.
type runOpts struct {
	// ISO time, or "" for an unfinished run.
	finishedAt string
	tasks      []string
	artifacts  bool
	current    bool
	// Fabricate no worktree on disk.
	noWorktree bool
}

// makeRun is a run with a real worktree on `kalfa/<id>`, task worktrees,
// and its state file. It returns the worktree's path.
func (f *gcFixture) makeRun(id string, opts runOpts) string {
	t := f.t
	t.Helper()
	worktree := filepath.Join(f.wtRoot, id)
	if !opts.noWorktree {
		gitIn(t, f.repo, "worktree", "add", "-q", "-b", "kalfa/"+id, worktree, "HEAD")
		for _, task := range opts.tasks {
			gitIn(t, f.repo, "worktree", "add", "-q", "-b", "kalfa/"+id+"--"+task, filepath.Join(worktree+".tasks", task), "HEAD")
		}
	}
	record := map[string]any{
		"schemaVersion": state.StateSchemaVersion,
		"runId":         id,
		"startedAt":     "2026-11-01T00:00:00Z",
		"planPath":      "kalfa.plan.json",
		"branch":        "kalfa/" + id,
		"isolation":     "worktree",
		"worktree":      worktree,
		"tasks":         map[string]any{},
	}
	if opts.finishedAt != "" {
		record["finishedAt"] = opts.finishedAt
	}
	runDir := filepath.Join(f.repo, ".kalfa", "runs", id)
	mkdirAll(t, runDir)
	writeJSON(t, filepath.Join(runDir, "state.json"), record)
	if opts.current {
		writeJSON(t, filepath.Join(f.repo, ".kalfa", "state.json"), record)
	}
	if opts.artifacts {
		writeFile(t, filepath.Join(runDir, "artifacts", "T1", "1", "stdout.txt"), strings.Repeat("x", 500))
	}
	return worktree
}

// candidateIDs is the run ids of plan's candidates, sorted.
func candidateIDs(plan GcPlan) []string {
	ids := []string{}
	for _, c := range plan.Candidates {
		ids = append(ids, c.RunID)
	}
	sort.Strings(ids)
	return ids
}

// day is NOW minus n days, as toISOString writes it.
func day(n float64) string {
	return jsstr.ISOString(NOW.Add(-time.Duration(n * 24 * float64(time.Hour))))
}

func intp(n int) *int { return &n }

func f64p(f float64) *float64 { return &f }
