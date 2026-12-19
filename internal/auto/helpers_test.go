package auto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/process"
	"github.com/singoesdeep/kalfa/internal/runner"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// The fixtures of tests/auto.test.ts, lines 22-102.

// fixture is the beforeEach of tests/auto.test.ts: a repository at
// <root>/repo with one commit holding seed.txt and a one-task plan, so the
// default worktree root, a sibling of the repository, lands inside root.
type fixture struct {
	t          *testing.T
	root       string
	cwd        string
	head       string
	baseBranch string
	// onBuild, when set, is called on every builder invocation of the
	// stub options() builds; the resume tests count them.
	onBuild func()
	// buildFailure, when set, is asked first on every builder invocation;
	// a non-nil run is returned in place of the build.
	buildFailure func(prompt string) *types.AgentRun
	// reviewOverride, when set, answers every reviewer invocation it
	// returns a run for.
	reviewOverride func() *types.AgentRun
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	// The checkout's own path, so comparisons with the paths git and
	// realpath report hold on Windows too (8.3 names in TEMP).
	if real, err := runner.RealPath(root); err == nil {
		root = real
	}
	f := &fixture{t: t, root: root, cwd: filepath.Join(root, "repo")}
	if err := seedTemplate.copyTo(f.cwd); err != nil {
		t.Fatal(err)
	}
	// The copied files carry new timestamps: refresh the index so no git
	// command, plumbing included, sees them as changed.
	f.git("update-index", "-q", "--refresh")
	f.head = seedTemplate.head
	f.baseBranch = seedTemplate.baseBranch
	return f
}

// seedTemplate is the repository newFixture used to build per test with git
// init, four git config calls and a commit. It is built once per test binary
// and copied into each fixture (ADR 0300).
var seedTemplate repoTemplate

type repoTemplate struct {
	once             sync.Once
	err              error
	dir              string
	head, baseBranch string
}

// copyTo copies the template, building it on first use, into dst.
func (tpl *repoTemplate) copyTo(dst string) error {
	tpl.once.Do(func() { tpl.err = tpl.build() })
	if tpl.err != nil {
		return tpl.err
	}
	return copyTree(tpl.dir, dst)
}

// build makes the template with the commands newFixture ran per test: git
// init, the test identity, no signing, no CRLF conversion, then seed.txt
// and writePlan("T1")'s plan committed as "seed". It also turns off git's
// automatic maintenance, which every commit the runner makes would
// otherwise start as a child process; no test here is about housekeeping.
func (tpl *repoTemplate) build() error {
	dir, err := os.MkdirTemp("", "kalfa-auto-template-")
	if err != nil {
		return err
	}
	tpl.dir = dir
	plan, err := json.Marshal(map[string]any{
		"version": 1, "goal": "Build the seed",
		"tasks": []any{map[string]any{"id": "T1", "title": "Build T1"}},
	})
	if err != nil {
		return err
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
		{"config", "commit.gpgsign", "false"},
		{"config", "core.autocrlf", "false"},
		{"config", "maintenance.auto", "false"},
	} {
		if _, err := gitStep(dir, args...); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "seed.txt"), []byte("seed\n"), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "kalfa.plan.json"), plan, 0o644); err != nil {
		return err
	}
	for _, args := range [][]string{{"add", "."}, {"commit", "-qm", "seed"}} {
		if _, err := gitStep(dir, args...); err != nil {
			return err
		}
	}
	if tpl.head, err = gitStep(dir, "rev-parse", "HEAD"); err != nil {
		return err
	}
	tpl.baseBranch, err = gitStep(dir, "branch", "--show-current")
	return err
}

// gitStep runs git in dir: its trimmed output, or an error carrying git's
// output.
func gitStep(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out)), nil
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

func TestMain(m *testing.M) {
	// The runs these tests start, in this process or in a kalfa binary that
	// inherits this environment, take no machine-wide gate slot: they would
	// wait on each other and on every real Kalfa run of this user (ADR 0331).
	_ = os.Setenv(process.InGateSlotEnv, "test")
	code := m.Run()
	if seedTemplate.dir != "" {
		_ = os.RemoveAll(seedTemplate.dir)
	}
	os.Exit(code)
}

// gitResult runs git in the checkout: its trimmed output and its error.
func (f *fixture) gitResult(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = f.cwd
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

func (f *fixture) git(args ...string) string {
	f.t.Helper()
	out, err := f.gitResult(args...)
	if err != nil {
		f.t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
	return out
}

func (f *fixture) writeFile(path, content string) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) read(path string) string {
	f.t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(data)
}

func (f *fixture) report(result AutoSummary) string {
	f.t.Helper()
	return f.read(result.ReportPath)
}

// chain is readChains(cwd)[0].
func (f *fixture) chain() state.ChainState {
	f.t.Helper()
	chains, err := state.ReadChains(f.cwd, state.StateDir)
	if err != nil {
		f.t.Fatal(err)
	}
	if len(chains) == 0 {
		f.t.Fatal("no chain")
	}
	return chains[0]
}

func (f *fixture) writePlan(tasks ...string) {
	f.t.Helper()
	list := []any{}
	for _, id := range tasks {
		list = append(list, map[string]any{"id": id, "title": "Build " + id})
	}
	text, err := json.Marshal(map[string]any{"version": 1, "goal": "Build the seed", "tasks": list})
	if err != nil {
		f.t.Fatal(err)
	}
	f.writeFile(filepath.Join(f.cwd, "kalfa.plan.json"), string(text))
}

// finding is a ReviewFinding as the reviewer stub reports it.
type finding struct {
	Severity string `json:"severity"`
	Summary  string `json:"summary"`
	File     string `json:"file"`
	Line     int    `json:"line"`
}

var (
	major = finding{Severity: "major", Summary: "Handle the initial finding", File: "tests/seed.test.ts", Line: 1}
	minor = finding{Severity: "minor", Summary: "Polish the name", File: "src/ui/widget.ts", Line: 2}
)

// stubInvoker is stub() of the TypeScript tests: an invoker whose every
// call runs invoke.
type stubInvoker struct {
	mu     sync.Mutex
	invoke func(prompt string, opts agents.InvokeOptions) types.AgentRun
}

func stub(invoke func(prompt string, opts agents.InvokeOptions) types.AgentRun) *stubInvoker {
	return &stubInvoker{invoke: invoke}
}

func (s *stubInvoker) Provider() string { return "claude" }
func (s *stubInvoker) Label() string    { return "stub" }

func (s *stubInvoker) Invoke(_ context.Context, prompt string, opts agents.InvokeOptions) (types.AgentRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.invoke(prompt, opts), nil
}

func boolPtr(b bool) *bool { return &b }

func agentResult(text string, costUsd float64) types.AgentRun {
	return types.AgentRun{Text: text, CostUsd: costUsd, Ok: true, CostKnown: boolPtr(true), DurationMs: 1}
}

func reviewText(t *testing.T, findings []finding) string {
	if findings == nil {
		findings = []finding{}
	}
	text, err := json.Marshal(map[string]any{"findings": findings})
	if err != nil {
		t.Error(err)
	}
	return string(text)
}

// overrides are the config sections options() spreads.
type overrides struct {
	autopilot map[string]any
	policy    map[string]any
	notify    map[string]any
	isolation map[string]any
	gates     []any
}

// mustParseConfig is ConfigSchema.parse(raw).
func mustParseConfig(t *testing.T, raw map[string]any) config.Config {
	t.Helper()
	cfg, issues := config.Parse(raw)
	if len(issues) > 0 {
		t.Fatalf("config: %s", validation.FormatValidationErrors(issues))
	}
	return cfg
}

// options is options() of tests/auto.test.ts: reviews decides what the
// reviewer reports for each run (nil is the default: [major] for round zero
// and nothing after), and the builder writes tests/seed.test.ts and, with
// shouldFix, fixes every open ledger entry its prompt names.
func (f *fixture) options(
	reviews func(run runner.Options) []finding, over overrides, shouldFix bool,
	onInvoker func(role string, run runner.Options),
) Options {
	t := f.t
	if reviews == nil {
		reviews = func(run runner.Options) []finding {
			if run.Plan.ParentRunID != "" {
				return nil
			}
			return []finding{major}
		}
	}
	raw := map[string]any{}
	if over.autopilot != nil {
		raw["autopilot"] = over.autopilot
	}
	if over.notify != nil {
		raw["notify"] = over.notify
	}
	if over.gates != nil {
		raw["gates"] = over.gates
	}
	raw["agents"] = map[string]any{
		"builder": map[string]any{"provider": "claude"}, "reviewer": map[string]any{"provider": "claude"},
	}
	isolation := map[string]any{"mode": "worktree"}
	for k, v := range over.isolation {
		isolation[k] = v
	}
	raw["isolation"] = isolation
	policy := map[string]any{"review": true, "blocking_severity": "blocker"}
	for k, v := range over.policy {
		policy[k] = v
	}
	raw["policy"] = policy
	cfg := mustParseConfig(t, raw)

	var mu sync.Mutex
	built := 0
	return Options{
		Cwd: f.cwd, Config: cfg, Write: func(string) {},
		Run: func(ctx context.Context, run runner.Options) (runner.RunSummary, error) {
			run.MakeInvoker = func(role string) agents.Invoker {
				if onInvoker != nil {
					onInvoker(role, run)
				}
				if role == "reviewer" {
					return stub(func(string, agents.InvokeOptions) types.AgentRun {
						if f.reviewOverride != nil {
							if over := f.reviewOverride(); over != nil {
								return *over
							}
						}
						return agentResult(reviewText(t, reviews(run)), 0)
					})
				}
				return stub(func(prompt string, invocation agents.InvokeOptions) types.AgentRun {
					if f.buildFailure != nil {
						if failed := f.buildFailure(prompt); failed != nil {
							return *failed
						}
					}
					if f.onBuild != nil {
						f.onBuild()
					}
					mu.Lock()
					built++
					n := built
					mu.Unlock()
					file := filepath.Join(invocation.Cwd, "tests", "seed.test.ts")
					if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
						t.Error(err)
					}
					if err := os.WriteFile(file, []byte("// build "+strconv.Itoa(n)+"\n"), 0o644); err != nil {
						t.Error(err)
					}
					ledger, err := plan.ReadLedger(invocation.Cwd)
					if err != nil {
						t.Error(err)
						return agentResult("done", 0.01)
					}
					fixes := 0
					if shouldFix {
						for i := range ledger.Findings {
							entry := &ledger.Findings[i]
							if entry.Status == plan.FindingOpen && strings.Contains(prompt, entry.ID) {
								entry.Status = plan.FindingFixed
								test := "tests/seed.test.ts"
								entry.Test = &test
								fixes++
							}
						}
					}
					if fixes > 0 {
						if err := plan.WriteLedger(invocation.Cwd, ledger); err != nil {
							t.Error(err)
						}
					}
					return agentResult("done", 0.01)
				})
			}
			return runner.New(run).Run(ctx)
		},
	}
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

// journalEvents is new Journal(cwd, runId).read(): every run shares the
// journal file of cwd's state directory.
func journalEvents(t *testing.T, cwd, runID string) []map[string]any {
	t.Helper()
	j, err := journal.New(cwd, runID, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return j.Read()
}

// hasEvent is toContainEqual(expect.objectContaining(want)) over decoded
// events, with match deciding the fields want cannot spell.
func hasEvent(events []map[string]any, want map[string]any, match func(map[string]any) bool) bool {
outer:
	for _, event := range events {
		for k, v := range want {
			if event[k] != v {
				continue outer
			}
		}
		if match == nil || match(event) {
			return true
		}
	}
	return false
}
