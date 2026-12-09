package auto

import (
	"context"
	"encoding/json"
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
	if err := os.Mkdir(f.cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	f.git("init", "-q")
	f.git("config", "user.email", "test@example.com")
	f.git("config", "user.name", "Test")
	f.git("config", "commit.gpgsign", "false")
	f.git("config", "core.autocrlf", "false")
	f.writeFile(filepath.Join(f.cwd, "seed.txt"), "seed\n")
	f.writePlan("T1")
	f.git("add", ".")
	f.git("commit", "-qm", "seed")
	f.head = f.git("rev-parse", "HEAD")
	f.baseBranch = f.git("branch", "--show-current")
	return f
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
						return agentResult(reviewText(t, reviews(run)), 0)
					})
				}
				return stub(func(prompt string, invocation agents.InvokeOptions) types.AgentRun {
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
