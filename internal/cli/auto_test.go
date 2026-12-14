package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/runner"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

// The port of tests/auto-cli.test.ts: `kalfa auto` through cli.Run, in a
// real git repository with worktree isolation. The TypeScript stubs
// AgentInvoker.prototype.invoke; the port stubs through newRunInvoker, the
// seam that hands every run's runner.Options.MakeInvoker a stub (ADR 0264).

const autoPlanGoal = "Build through the CLI"

var autoPlan = `{"version":1,"goal":"` + autoPlanGoal + `","tasks":[{"id":"T1","title":"Build the seed"}]}`

// autoMajor is the TypeScript's major finding.
var autoMajor = map[string]any{"severity": "major", "summary": "Return a result", "file": "work.txt", "line": 1}

const providerMessage = "Failed to authenticate: expired login"

type autoFixture struct {
	t         *testing.T
	root, cwd string
	stdout    syncBuffer
	stderr    syncBuffer
}

// autoConfig is config(policy, autopilot) of the TypeScript, spread with
// extra, as kalfa.yaml text (JSON is YAML).
func autoConfig(t *testing.T, policy, autopilot, extra map[string]any) string {
	t.Helper()
	text, err := autoConfigText(policy, autopilot, extra)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

func autoConfigText(policy, autopilot, extra map[string]any) (string, error) {
	pol := map[string]any{"review": true, "blocking_severity": "blocker"}
	for k, v := range policy {
		pol[k] = v
	}
	if autopilot == nil {
		autopilot = map[string]any{}
	}
	cfg := map[string]any{
		"agents": map[string]any{
			"builder":  map[string]any{"provider": "claude", "model": "builder-stub"},
			"reviewer": map[string]any{"provider": "claude", "model": "reviewer-stub"},
		},
		"isolation": map[string]any{"mode": "worktree"},
		"policy":    pol,
		"autopilot": autopilot,
	}
	for k, v := range extra {
		cfg[k] = v
	}
	text, err := json.Marshal(cfg)
	if err != nil {
		return "", err
	}
	return string(text) + "\n", nil
}

// newAutoFixture is the TypeScript's beforeEach: a copy of the seeded
// template repository, so a fixture costs a directory copy instead of five
// git commands. The test that owns the fixture's subtests must have called
// routeRunInvokers.
func newAutoFixture(t *testing.T) *autoFixture {
	t.Helper()
	if newRunInvoker == nil {
		t.Fatal("newAutoFixture needs routeRunInvokers in its top-level test")
	}
	root := realTempDir(t)
	cwd := filepath.Join(root, "repo")
	if err := copyTree(autoTemplateRepo(t), cwd); err != nil {
		t.Fatal(err)
	}
	f := &autoFixture{t: t, root: root, cwd: cwd}
	t.Cleanup(func() { autoStubs.Delete(stubKey(cwd)) })
	return f
}

// Template repositories, built once per test binary and copied per test,
// so a fixture costs a directory copy instead of a run of git commands.
// TestMain removes them.
var (
	initTemplate testTemplate // git init and the test identity, no commit
	autoTemplate testTemplate // initTemplate plus the committed auto seed
)

type testTemplate struct {
	once sync.Once
	dir  string
	err  error
}

func (tt *testTemplate) get(t *testing.T, build func() (string, error)) string {
	t.Helper()
	tt.once.Do(func() { tt.dir, tt.err = build() })
	if tt.err != nil {
		t.Fatal(tt.err)
	}
	return tt.dir
}

func (tt *testTemplate) remove() {
	if tt.dir != "" {
		_ = os.RemoveAll(tt.dir)
	}
}

// removeTestTemplates is TestMain's cleanup of the template repositories.
func removeTestTemplates() {
	initTemplate.remove()
	autoTemplate.remove()
}

// initTemplateRepo is a repository after what runRepo and newAutoFixture
// did first: git init, the test identity, no signing, no CRLF conversion.
func initTemplateRepo(t *testing.T) string {
	t.Helper()
	return initTemplate.get(t, func() (string, error) {
		dir, err := templateDir()
		if err != nil {
			return "", err
		}
		for _, args := range [][]string{
			{"init", "-q"},
			{"config", "user.email", "test@example.com"},
			{"config", "user.name", "Test"},
			{"config", "commit.gpgsign", "false"},
			{"config", "core.autocrlf", "false"},
		} {
			if err := gitStep(dir, args...); err != nil {
				_ = os.RemoveAll(dir)
				return "", err
			}
		}
		return dir, nil
	})
}

// autoTemplateRepo is newAutoFixture's seed: initTemplateRepo with a
// committed kalfa.plan.json and kalfa.yaml.
func autoTemplateRepo(t *testing.T) string {
	t.Helper()
	initDir := initTemplateRepo(t)
	return autoTemplate.get(t, func() (string, error) {
		dir, err := templateDir()
		if err != nil {
			return "", err
		}
		config, err := autoConfigText(nil, nil, nil)
		if err == nil {
			err = copyTree(initDir, dir)
		}
		steps := []func() error{
			func() error { return os.WriteFile(filepath.Join(dir, "kalfa.plan.json"), []byte(autoPlan), 0o644) },
			func() error { return os.WriteFile(filepath.Join(dir, "kalfa.yaml"), []byte(config), 0o644) },
			func() error { return gitStep(dir, "add", ".") },
			func() error { return gitStep(dir, "commit", "-qm", "seed") },
		}
		for _, step := range steps {
			if err != nil {
				break
			}
			err = step()
		}
		if err != nil {
			_ = os.RemoveAll(dir)
			return "", err
		}
		return dir, nil
	})
}

// templateDir is a new directory outside any test's TempDir, its links
// resolved as realTempDir resolves them.
func templateDir() (string, error) {
	dir, err := os.MkdirTemp("", "kalfa-cli-template-")
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(dir)
}

// gitStep is gitIn for code that has no *testing.T.
func gitStep(dir string, args ...string) error {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git %s: %v %s", strings.Join(args, " "), err, out)
	}
	return nil
}

// copyTree copies the regular files and directories under src to dst.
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

func (f *autoFixture) git(args ...string) string { return gitIn(f.t, f.cwd, args...) }

// cli is the TypeScript's cli(): the exit code of one command.
func (f *autoFixture) cli(args ...string) int {
	return Run(context.Background(), args, Env{
		Cwd: f.cwd, Stdin: strings.NewReader(""), Stdout: &f.stdout, Stderr: &f.stderr,
		NotifySignals: func(chan<- os.Signal) func() { return func() {} },
	})
}

// background runs a command and delivers its exit code.
func (f *autoFixture) background(args ...string) <-chan int {
	done := make(chan int, 1)
	go func() { done <- f.cli(args...) }()
	return done
}

func (f *autoFixture) chains() []state.ChainState {
	f.t.Helper()
	chains, err := state.ReadChains(f.cwd, state.StateDir)
	if err != nil {
		f.t.Fatal(err)
	}
	return chains
}

func (f *autoFixture) chain() state.ChainState {
	f.t.Helper()
	chains := f.chains()
	if len(chains) == 0 {
		f.t.Fatal("no chain was saved")
	}
	return chains[0]
}

func endReason(chain state.ChainState) string {
	if chain.EndReason == nil {
		return "undefined"
	}
	return string(*chain.EndReason)
}

// autoInvoker is a stubbed AgentInvoker.
type autoInvoker struct {
	role   string
	invoke func(ctx context.Context, role string, opts agents.InvokeOptions) types.AgentRun
}

func (a autoInvoker) Provider() string { return "claude" }
func (a autoInvoker) Label() string    { return "claude:" + a.role + "-stub" }
func (a autoInvoker) Invoke(ctx context.Context, _ string, opts agents.InvokeOptions) (types.AgentRun, error) {
	return a.invoke(ctx, a.role, opts), nil
}

// invokeFunc is what a stubbed agent does.
type invokeFunc func(ctx context.Context, role string, opts agents.InvokeOptions) types.AgentRun

// autoStubs holds each fixture's stub, keyed by its checkout (stubKey), so
// subtests that run in parallel each keep their own agents behind the one
// package-level newRunInvoker seam.
var autoStubs sync.Map

// stubKey is a checkout path in the form autoStubs is keyed by.
func stubKey(cwd string) string {
	key := filepath.Clean(cwd)
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	return key
}

// routeRunInvokers points newRunInvoker at the fixtures' stubs for the
// duration of t. It writes a package variable, so t must be a sequential
// top-level test that calls it before starting any subtest: its subtests
// may then run in parallel, since they only read the variable, and no other
// top-level test runs until they have all finished.
func routeRunInvokers(t *testing.T) {
	newRunInvoker = func(role string, run runner.Options) agents.Invoker {
		v, ok := autoStubs.Load(stubKey(run.Cwd))
		if !ok {
			panic("no stubbed agents for the run in " + run.Cwd)
		}
		return autoInvoker{role: role, invoke: v.(invokeFunc)}
	}
	t.Cleanup(func() { newRunInvoker = nil })
}

// stubAgents is vi.spyOn(AgentInvoker.prototype, 'invoke').mockImplementation,
// for the runs in this fixture's checkout.
func (f *autoFixture) stubAgents(invoke invokeFunc) {
	autoStubs.Store(stubKey(f.cwd), invoke)
}

// stopOnCost is a builder that writes a file and spends 0.01 a build, which a
// max_run_cost_usd of 0.01 stops at, and a reviewer that finds nothing.
func stopOnCost(t *testing.T) func(context.Context, string, agents.InvokeOptions) types.AgentRun {
	return func(_ context.Context, role string, opts agents.InvokeOptions) types.AgentRun {
		if role == "reviewer" {
			return reviewRun(t, nil)
		}
		if err := os.WriteFile(filepath.Join(opts.Cwd, "work.txt"), []byte("build\n"), 0o644); err != nil {
			t.Error(err)
		}
		return success()
	}
}

func success() types.AgentRun {
	known := true
	return types.AgentRun{Text: "done", Ok: true, CostUsd: 0.01, CostKnown: &known, DurationMs: 1}
}

func reviewRun(t *testing.T, findings []map[string]any) types.AgentRun {
	if findings == nil {
		findings = []map[string]any{}
	}
	text, err := json.Marshal(map[string]any{"findings": findings})
	if err != nil {
		t.Error(err)
	}
	run := success()
	run.CostUsd = 0
	run.Text = string(text)
	return run
}

// fakeAgents is the TypeScript's fakeAgents: the reviewer reports findings,
// the builder writes work.txt.
func (f *autoFixture) fakeAgents(findings []map[string]any) {
	t := f.t
	var mu sync.Mutex
	builds := 0
	f.stubAgents(func(_ context.Context, role string, opts agents.InvokeOptions) types.AgentRun {
		if role == "reviewer" {
			return reviewRun(t, findings)
		}
		mu.Lock()
		builds++
		n := builds
		mu.Unlock()
		if err := os.WriteFile(filepath.Join(opts.Cwd, "work.txt"), []byte("build "+strconv.Itoa(n)+"\n"), 0o644); err != nil {
			t.Error(err)
		}
		return success()
	})
}

func providerFailure() types.AgentRun {
	run := success()
	run.Text, run.Ok, run.CostUsd = providerMessage, false, 0
	run.ProviderFailure = &types.ProviderFailure{Kind: types.ProviderFatal, Message: providerMessage}
	return run
}

// blockingAgents is the stop cases' stub: every invocation waits for the
// run to be aborted, then reports an interruption. started is closed once
// an agent is waiting.
func (f *autoFixture) blockingAgents() (started <-chan struct{}) {
	ch := make(chan struct{})
	var once sync.Once
	f.stubAgents(func(ctx context.Context, _ string, _ agents.InvokeOptions) types.AgentRun {
		if ctx.Err() == nil {
			once.Do(func() { close(ch) })
			<-ctx.Done()
		}
		run := success()
		run.Ok, run.CostUsd, run.Text = false, 0, "interrupted"
		return run
	})
	return ch
}

// waitStarted is Promise.race([started, running]).
func waitStarted(t *testing.T, started <-chan struct{}, running <-chan int) {
	t.Helper()
	select {
	case <-started:
	case code := <-running:
		t.Fatalf("auto ended with %d before an agent started", code)
	case <-time.After(60 * time.Second):
		t.Fatal("no agent started")
	}
}

func waitCode(t *testing.T, running <-chan int) int {
	t.Helper()
	select {
	case code := <-running:
		return code
	case <-time.After(120 * time.Second):
		t.Fatal("the command did not end")
		return -1
	}
}

// until is the TypeScript's until(): checks 25ms apart. The TypeScript
// gives up after 400 (10s); with TestAutoCLI's subtests running in parallel
// a whole auto run can take longer than that, so the port allows 2400 (60s).
// The bound only decides how long a failing test waits.
func until(t *testing.T, condition func() bool) {
	t.Helper()
	for i := 0; i < 2400 && !condition(); i++ {
		time.Sleep(25 * time.Millisecond)
	}
	if !condition() {
		t.Fatal("condition never held")
	}
}

func chainEvents(t *testing.T, cwd, chainID string) []map[string]any {
	t.Helper()
	j, err := journal.New(cwd, chainID, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return j.Read()
}

func hasEventOf(events []map[string]any, typ, reason string) bool {
	for _, e := range events {
		if e["type"] == typ && e["reason"] == reason {
			return true
		}
	}
	return false
}

// TestAutoCLI stays sequential itself: routeRunInvokers writes the
// package's newRunInvoker. Its subtests run in parallel; each has its own
// repository, stub and output buffers, and none writes the environment or
// the working directory.
func TestAutoCLI(t *testing.T) {
	routeRunInvokers(t)
	t.Run("lists every flag in auto help", func(t *testing.T) {
		t.Parallel()
		f := newAutoFixture(t)
		if code := f.cli("auto", "--help"); code != 0 {
			t.Fatalf("exit %d", code)
		}
		for _, flag := range []string{"-c, --config", "-p, --plan", "--resume", "--max-rounds", "--fix-severity", "--max-cost", "-v, --verbose", "--jsonl", "--queue", "--max-goals"} {
			mustContain(t, f.stdout.String(), flag)
		}
	})

	t.Run("refuses %j", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			args []string
			want string
		}{
			{[]string{"auto", "--queue", "--plan", "other.json"}, "cannot be used with"},
			{[]string{"auto", "--queue", "--max-goals", "0"}, "is invalid. expected a positive integer"},
			{[]string{"auto", "--queue", "--resume", "--max-goals", "2"}, "cannot be used with"},
		} {
			t.Run(strings.Join(c.args, " "), func(t *testing.T) {
				t.Parallel()
				f := newAutoFixture(t)
				if code := f.cli(c.args...); code == 0 {
					t.Fatal("exit 0")
				}
				mustContain(t, f.stderr.String(), c.want)
				if len(f.chains()) != 0 {
					t.Error("a chain was started")
				}
			})
		}
	})

	t.Run("refuses --max-goals without --queue", func(t *testing.T) {
		t.Parallel()
		f := newAutoFixture(t)
		if code := f.cli("auto", "--max-goals", "2"); code != 1 {
			t.Errorf("exit %d", code)
		}
		mustContain(t, f.stderr.String(), "--max-goals needs --queue")
		if len(f.chains()) != 0 {
			t.Error("a chain was started")
		}
	})

	t.Run("runs a queue through the CLI: the hand-made plan first, then ends with no pending goals", func(t *testing.T) {
		t.Parallel()
		f := newAutoFixture(t)
		f.fakeAgents(nil)
		head := f.git("rev-parse", "HEAD")
		if code := f.cli("auto", "--queue"); code != 0 {
			t.Fatalf("exit %d\n%s\n%s", code, f.stdout.String(), f.stderr.String())
		}
		chain := f.chain()
		if got := endReason(chain); got != "converged" {
			t.Errorf("endReason %s", got)
		}
		stdout := f.stdout.String()
		mustContain(t, stdout, "round 0 · run "+chain.ChainID+" · from "+head)
		mustContain(t, stdout, "queue: no pending goals")
		if got := f.git("rev-parse", "HEAD"); got != head {
			t.Errorf("HEAD moved to %s", got)
		}
	})

	t.Run("exits for %s through the CLI and writes the report", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			reason    string
			exit      int
			findings  []map[string]any
			autopilot map[string]any
			policy    map[string]any
		}{
			{"converged", 0, nil, nil, nil},
			{"max_rounds", 0, []map[string]any{autoMajor}, map[string]any{"max_rounds": 0}, nil},
			{"stalled", 0, []map[string]any{autoMajor}, map[string]any{"stall_rounds": 1}, nil},
			{"cost", 0, []map[string]any{autoMajor}, map[string]any{"max_cost_usd": 0.01}, nil},
			{"run_stopped", 1, nil, nil, map[string]any{"max_run_cost_usd": 0.01}},
			{"followup_failed", 1, []map[string]any{autoMajor}, nil, nil},
		} {
			t.Run(c.reason, func(t *testing.T) {
				t.Parallel()
				f := newAutoFixture(t)
				writeFile(t, filepath.Join(f.cwd, "kalfa.yaml"), autoConfig(t, c.policy, c.autopilot, nil))
				if c.reason == "followup_failed" {
					writeFile(t, filepath.Join(f.cwd, "kalfa.findings.json"), "{malformed")
					f.git("add", "kalfa.findings.json")
					f.git("commit", "-qm", "malformed ledger")
				}
				f.fakeAgents(c.findings)
				if code := f.cli("auto"); code != c.exit {
					t.Errorf("exit %d, want %d\n%s\n%s", code, c.exit, f.stdout.String(), f.stderr.String())
				}
				chain := f.chain()
				if got := endReason(chain); got != c.reason {
					t.Fatalf("endReason %s, want %s", got, c.reason)
				}
				report := filepath.Join(f.cwd, ".kalfa", "auto", chain.ChainID, "REPORT.md")
				mustContain(t, readFile(t, report), "## Rounds")
				stdout := f.stdout.String()
				mustContain(t, stdout, "round 0 · run "+chain.ChainID+" · from "+chain.BaseCommit)
				mustContain(t, stdout, "kalfa run "+chain.ChainID+"\n"+autoPlanGoal)
				if !strings.HasSuffix(strings.TrimRight(stdout, " \t\r\n"), "Autopilot report: "+report) {
					t.Errorf("stdout does not end with the report line:\n%s", stdout)
				}
				if c.reason == "stalled" {
					mustContain(t, stdout, "round 1 · run "+chain.Runs[1].RunID+" · from "+chain.Runs[0].Branch)
				}
			})
		}
	})

	t.Run("persists CLI overrides and keeps prose off JSONL stdout", func(t *testing.T) {
		t.Parallel()
		f := newAutoFixture(t)
		f.fakeAgents([]map[string]any{autoMajor})
		writeFile(t, filepath.Join(f.cwd, "custom.yaml"), autoConfig(t, nil,
			map[string]any{"max_rounds": 4, "fix_severity": "minor", "max_cost_usd": 10}, nil))
		writeFile(t, filepath.Join(f.cwd, "custom.json"), strings.Replace(autoPlan, autoPlanGoal, "Use the alternate plan", 1))
		if code := f.cli("auto", "-c", "custom.yaml", "-p", "custom.json", "--max-rounds", "0",
			"--fix-severity", "major", "--max-cost", "2.5", "-v", "--jsonl"); code != 0 {
			t.Fatalf("exit %d\n%s", code, f.stderr.String())
		}
		chain := f.chain()
		if chain.PlanPath != filepath.Join(f.cwd, "custom.json") || endReason(chain) != "max_rounds" {
			t.Errorf("planPath %s, endReason %s", chain.PlanPath, endReason(chain))
		}
		s := chain.Settings
		if s.MaxRounds != 0 || s.FixSeverity != "major" || s.MaxCostUsd == nil || *s.MaxCostUsd != 2.5 {
			t.Errorf("settings %+v", s)
		}
		var events []map[string]any
		for _, line := range strings.Split(strings.TrimSpace(f.stdout.String()), "\n") {
			var event map[string]any
			if err := json.Unmarshal([]byte(line), &event); err != nil {
				t.Fatalf("not JSON on stdout: %q", line)
			}
			events = append(events, event)
			// A chain event is the journal line as written, keys in order
			// (ADR 0263).
			if typ, _ := event["type"].(string); strings.HasPrefix(typ, "auto_") {
				mustContain(t, readFile(t, filepath.Join(f.cwd, ".kalfa", "journal.jsonl")), line+"\n")
			}
		}
		seen := map[any]bool{}
		for _, e := range events {
			seen[e["type"]] = true
		}
		for _, want := range []string{"auto_start", "auto_round", "task_start", "auto_end"} {
			if !seen[want] {
				t.Errorf("no %s event on stdout", want)
			}
		}
		if last := events[len(events)-1]; last["type"] != "auto_end" || last["reason"] != "max_rounds" {
			t.Errorf("last event %v", last)
		}
		mustContain(t, f.stderr.String(), "round 0 ·")
		mustContain(t, f.stderr.String(), "Autopilot report: ")
		if code := f.cli("auto", "--resume", "-c", "custom.yaml"); code != 1 {
			t.Errorf("resume exit %d", code)
		}
		mustContain(t, f.stderr.String(), "already ended (max_rounds)")
	})

	t.Run("keeps the chain journal valid when a redaction pattern matches a whole serialized field", func(t *testing.T) {
		t.Parallel()
		f := newAutoFixture(t)
		writeFile(t, filepath.Join(f.cwd, "kalfa.yaml"), autoConfig(t, nil, nil,
			map[string]any{"observability": map[string]any{"redact_patterns": []string{`"max_rounds":\d+`}}}))
		f.fakeAgents(nil)
		if code := f.cli("auto"); code != 0 {
			t.Fatalf("exit %d\n%s", code, f.stderr.String())
		}
		mustNotContain(t, f.stderr.String(), "kalfa: ")
		chain := f.chain()
		if endReason(chain) != "converged" {
			t.Fatalf("endReason %s", endReason(chain))
		}
		events := chainEvents(t, f.cwd, chain.ChainID)
		var start map[string]any
		for _, e := range events {
			if e["type"] == "auto_start" {
				start = e
				break
			}
		}
		if start == nil {
			t.Fatal("no auto_start")
		}
		settings, _ := start["settings"].(map[string]any)
		if start["chainId"] != chain.ChainID || settings["max_rounds"] != "[redacted]" {
			t.Errorf("auto_start %v", start)
		}
		text, _ := json.Marshal(start)
		if regexp.MustCompile(`"max_rounds":\d`).Match(text) {
			t.Errorf("auto_start not redacted: %s", text)
		}
		if !hasEventOf(events, "auto_end", "converged") {
			t.Error("no auto_end converged")
		}
	})

	t.Run("reports a provider failure through auto and status watch", func(t *testing.T) {
		t.Parallel()
		f := newAutoFixture(t)
		f.stubAgents(func(context.Context, string, agents.InvokeOptions) types.AgentRun { return providerFailure() })
		if code := f.cli("auto"); code != 1 {
			t.Errorf("exit %d", code)
		}
		chain := f.chain()
		// Resumable: the stop is the chain's lastStop, not its end (ADR 0316).
		if endReason(chain) != "undefined" || chain.LastStop == nil || *chain.LastStop != "provider_unavailable" {
			t.Fatalf("endReason %s, lastStop %v", endReason(chain), chain.LastStop)
		}
		j, err := journal.New(f.cwd, chain.ChainID, "", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := j.Event("provider_wait", journal.Field{Key: "provider", Value: "claude"},
			journal.Field{Key: "message", Value: "overloaded"}, journal.Field{Key: "waitMs", Value: 1000}); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 6; i++ {
			if err := j.Event("phase", journal.Field{Key: "phase", Value: "gate"}); err != nil {
				t.Fatal(err)
			}
		}
		// The journal without its auto_end line, which comes back once watch
		// has read the backlog.
		var kept []string
		end := ""
		for _, line := range strings.SplitAfter(readFile(t, j.Path()), "\n") {
			var event map[string]any
			if json.Unmarshal([]byte(line), &event) == nil && event["type"] == "auto_end" {
				if event["reason"] != "provider_unavailable" {
					t.Errorf("auto_end %v", event)
				}
				end = line
				continue
			}
			kept = append(kept, line)
		}
		if end == "" {
			t.Fatal("no auto_end")
		}
		writeFile(t, j.Path(), strings.Join(kept, ""))
		lock, err := state.AcquireLock(f.cwd, state.AcquireOptions{Command: "kalfa auto", RunID: chain.ChainID})
		if err != nil {
			t.Fatal(err)
		}
		watched := ""
		code, err := watchRun(watchOptions{
			Cwd: f.cwd, TTY: false, JSON: false, Write: func(line string) { watched += line },
			// Finish after watch reads the backlog, while it checks the owner's liveness.
			IsAlive: func(int) bool {
				file, err := os.OpenFile(j.Path(), os.O_APPEND|os.O_WRONLY, 0o644)
				if err != nil {
					t.Error(err)
					return false
				}
				_, _ = file.WriteString(end)
				_ = file.Close()
				lock.Release()
				return false
			},
		})
		if err != nil || code != 2 {
			t.Errorf("watch %d %v\n%s", code, err, watched)
		}
		mustContain(t, watched, "provider unavailable: claude: "+providerMessage)
		mustContain(t, watched, "provider wait: claude: overloaded — 1s")
		mustContain(t, watched, "ended · provider_unavailable")
	})

	t.Run("stops through the CLI, records an interruption and resumes the same chain", func(t *testing.T) {
		t.Parallel()
		f := newAutoFixture(t)
		started := f.blockingAgents()
		running := f.background("auto", "--max-rounds", "0")
		waitStarted(t, started, running)
		if code := f.cli("stop"); code != 0 {
			t.Errorf("stop exit %d\n%s", code, f.stdout.String())
		}
		if code := waitCode(t, running); code != 130 {
			t.Errorf("auto exit %d", code)
		}
		chain := f.chain()
		if chain.Phase != "run" || chain.LastStop == nil || *chain.LastStop != "interrupted" || chain.EndReason != nil {
			t.Errorf("chain phase %s, lastStop %v, endReason %s", chain.Phase, chain.LastStop, endReason(chain))
		}
		if !hasEventOf(chainEvents(t, f.cwd, chain.ChainID), "auto_end", "interrupted") {
			t.Error("no auto_end interrupted")
		}
		if report := readFile(t, filepath.Join(f.cwd, ".kalfa", "auto", chain.ChainID, "REPORT.md")); !strings.HasPrefix(report, "# interrupted") {
			t.Errorf("report:\n%s", report)
		}
		mustContain(t, f.stdout.String(), "resume with: kalfa auto --resume")

		f.fakeAgents([]map[string]any{autoMajor})
		if code := f.cli("auto", "--resume"); code != 0 {
			t.Fatalf("resume exit %d\n%s", code, f.stderr.String())
		}
		chains := f.chains()
		if len(chains) != 1 || chains[0].ChainID != chain.ChainID || endReason(chains[0]) != "max_rounds" || chains[0].Settings.MaxRounds != 0 {
			t.Errorf("chains %+v", chains)
		}
	})

	t.Run("prints a resume line through the CLI, and no end line before the round, when resuming with %s", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			name    string
			crashed bool
			reason  string
		}{
			{"an explicit lastStop", false, "interrupted"},
			{"no lastStop and the round running", true, "the previous invocation exited before recording a stop"},
		} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				f := newAutoFixture(t)
				started := f.blockingAgents()
				running := f.background("auto", "--max-rounds", "0")
				waitStarted(t, started, running)
				if code := f.cli("stop"); code != 0 {
					t.Errorf("stop exit %d", code)
				}
				if code := waitCode(t, running); code != 130 {
					t.Errorf("auto exit %d", code)
				}
				chain := f.chain()
				if chain.Phase != "run" || chain.LastStop == nil || *chain.LastStop != "interrupted" {
					t.Fatalf("chain phase %s, lastStop %v", chain.Phase, chain.LastStop)
				}
				if c.crashed {
					// Simulate a process that died mid-round before recording its stop.
					chainFile := filepath.Join(f.cwd, ".kalfa", "auto", chain.ChainID+".json")
					var saved map[string]any
					if err := json.Unmarshal([]byte(readFile(t, chainFile)), &saved); err != nil {
						t.Fatal(err)
					}
					delete(saved, "lastStop")
					saved["runs"].([]any)[0].(map[string]any)["status"] = "running"
					text, _ := json.Marshal(saved)
					writeFile(t, chainFile, string(text))
				}

				f.fakeAgents(nil)
				offset := len(f.stdout.String())
				if code := f.cli("auto", "--resume"); code != 0 {
					t.Fatalf("resume exit %d\n%s", code, f.stderr.String())
				}
				lines := strings.Split(f.stdout.String()[offset:], "\n")
				resumeLine := "resuming chain " + chain.ChainID + " at round 0 (run), last stopped: " + c.reason
				resumeAt, count := -1, 0
				for i, line := range lines {
					if line == resumeLine {
						count++
						if resumeAt < 0 {
							resumeAt = i
						}
					}
				}
				if count != 1 {
					t.Fatalf("%d resume lines in:\n%s", count, strings.Join(lines, "\n"))
				}
				roundStart := -1
				for i, line := range lines {
					if strings.HasPrefix(line, "round 0 · run ") {
						roundStart = i
						break
					}
				}
				if roundStart <= resumeAt {
					t.Errorf("round start %d is not after the resume line %d", roundStart, resumeAt)
				}
				var ended []string
				for i, line := range lines {
					if strings.Contains(line, "ended ·") {
						if i < roundStart {
							t.Errorf("end line before the round: %q", line)
						}
						ended = append(ended, line)
					}
				}
				want := "autopilot " + chain.ChainID + " ended · converged · " + chain.Runs[0].Branch
				if len(ended) != 1 || ended[0] != want {
					t.Errorf("end lines %q, want [%q]", ended, want)
				}
			})
		}
	})

	stopRequested := func(cwd string) func() bool {
		return func() bool {
			entries, _ := os.ReadDir(filepath.Join(cwd, ".kalfa"))
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), "auto-stop-") {
					return true
				}
			}
			return false
		}
	}

	t.Run("does not report a stop as an interruption when autopilot ends during its terminal notification", func(t *testing.T) {
		t.Parallel()
		f := newAutoFixture(t)
		release := filepath.Join(f.root, "release")
		hook := filepath.Join(f.root, exeName("notify-block"))
		installBinary(t, hook)
		writeFile(t, filepath.Join(f.cwd, "kalfa.yaml"), autoConfig(t, nil, nil, map[string]any{
			"notify": map[string]any{"command": `"` + hook + `" "` + release + `"`, "on": []string{}, "timeout_ms": 20000},
		}))
		f.git("commit", "-qam", "notify hook")
		f.fakeAgents(nil)
		running := f.background("auto", "--max-rounds", "3")
		defer func() {
			if t.Failed() {
				t.Logf("stdout:\n%s\nstderr:\n%s", f.stdout.String(), f.stderr.String())
				data, _ := os.ReadFile(filepath.Join(f.cwd, ".kalfa", "journal.jsonl"))
				t.Logf("journal:\n%s", data)
				if chains, _ := state.ReadChains(f.cwd, state.StateDir); len(chains) > 0 {
					report, _ := os.ReadFile(filepath.Join(f.cwd, ".kalfa", "auto", chains[0].ChainID, "REPORT.md"))
					t.Logf("report:\n%s", report)
				}
			}
			writeFile(t, release, "")
			<-running
		}()
		// The TypeScript polls readChains. On Windows a Go read of the chain
		// file can hold it open while autopilot renames its next save over
		// it, failing that save; the journal is append-only, and autopilot
		// journals auto_end only after saving the chain's end reason.
		until(t, func() bool {
			data, _ := os.ReadFile(filepath.Join(f.cwd, ".kalfa", "journal.jsonl"))
			return strings.Contains(string(data), `"type":"auto_end"`) &&
				strings.Contains(string(data), `"reason":"converged"`)
		})
		before := len(f.stdout.String())
		stopping := f.background("stop")
		until(t, stopRequested(f.cwd))
		writeFile(t, release, "")
		autoCode := waitCode(t, running)
		running = closedCode(autoCode)
		if code := waitCode(t, stopping); code != 1 {
			t.Errorf("stop exit %d", code)
		}
		if autoCode != 0 {
			t.Errorf("auto exit %d", autoCode)
		}
		stopOutput := f.stdout.String()[before:]
		mustContain(t, stopOutput, "released its lock without recording an interruption")
		mustNotContain(t, stopOutput, "resume with: kalfa auto --resume")
		if got := endReason(f.chain()); got != "converged" {
			t.Errorf("endReason %s", got)
		}
	})

	t.Run("does not report a stop as an interruption when the interruption checkpoint cannot be written", func(t *testing.T) {
		t.Parallel()
		f := newAutoFixture(t)
		started := f.blockingAgents()
		// The failed checkpoint write ends `kalfa auto` itself with an error.
		running := f.background("auto", "--max-rounds", "0")
		waitStarted(t, started, running)
		chain := f.chain()
		report := filepath.Join(f.cwd, ".kalfa", "auto", chain.ChainID, "REPORT.md")
		if err := os.RemoveAll(report); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(report, 0o755); err != nil {
			t.Fatal(err)
		}
		before := len(f.stdout.String())
		if code := f.cli("stop"); code != 1 {
			t.Errorf("stop exit %d", code)
		}
		waitCode(t, running)
		stopOutput := f.stdout.String()[before:]
		mustContain(t, stopOutput, "released its lock without recording an interruption")
		mustNotContain(t, stopOutput, "resume with: kalfa auto --resume")
		if last := f.chain().LastStop; last != nil {
			t.Errorf("lastStop %q", *last)
		}
	})

	t.Run("adds status metadata only when the latest run belongs to a chain", func(t *testing.T) {
		t.Parallel()
		f := newAutoFixture(t)
		f.fakeAgents(nil)
		if code := f.cli("auto", "--max-rounds", "3"); code != 0 {
			t.Fatalf("exit %d\n%s", code, f.stderr.String())
		}
		chain := f.chain()
		if code := f.cli("status", "--json"); code != 0 {
			t.Fatalf("status exit %d", code)
		}
		stdout := f.stdout.String()
		var status map[string]any
		if err := json.Unmarshal([]byte(stdout[strings.LastIndex(stdout, "\n{")+1:]), &status); err != nil {
			t.Fatal(err)
		}
		want := map[string]any{"chainId": chain.ChainID, "round": 0.0, "maxRounds": 3.0, "phase": "ended", "endReason": "converged"}
		if got, _ := json.Marshal(status["autopilot"]); string(got) != string(mustJSON(t, want)) {
			t.Errorf("autopilot %s", got)
		}

		if code := f.cli("run", "--run-id", "20000101-000000"); code != 0 {
			t.Fatalf("run exit %d\n%s\n%s", code, f.stdout.String(), f.stderr.String())
		}
		prose := ""
		if code, err := showStatus(statusOptions{Cwd: f.cwd, JSON: false, PlanPath: "kalfa.plan.json", Write: func(line string) { prose += line }}); err != nil || code != 0 {
			t.Errorf("status %d %v", code, err)
		}
		if regexp.MustCompile(`(?m)^autopilot `).MatchString(prose) {
			t.Errorf("standalone run status has autopilot lines:\n%s", prose)
		}
		standalone := ""
		if code, err := showStatus(statusOptions{Cwd: f.cwd, JSON: true, PlanPath: "kalfa.plan.json", Write: func(line string) { standalone += line }}); err != nil || code != 0 {
			t.Errorf("status %d %v", code, err)
		}
		var parsed map[string]any
		if err := json.Unmarshal([]byte(standalone), &parsed); err != nil {
			t.Fatal(err)
		}
		if _, ok := parsed["autopilot"]; ok {
			t.Error("standalone run status has autopilot metadata")
		}
	})

	t.Run("resumes a stopped follow-up round with kalfa run from the plan recovered as the guide says", func(t *testing.T) {
		t.Parallel()
		f := newAutoFixture(t)
		// One blocked task stops round 1's run, which ends the chain run_stopped
		// and removes its worktree; a provider stop would leave the chain
		// resumable instead (ADR 0316).
		writeFile(t, filepath.Join(f.cwd, "kalfa.yaml"), autoConfig(t, map[string]any{"max_attempts": 1, "abort_after_consecutive_blocks": 1}, nil, map[string]any{
			"isolation": map[string]any{"mode": "worktree", "keep": false},
		}))
		f.git("commit", "-qam", "remove finished worktrees")
		var mu sync.Mutex
		builds := 0
		f.stubAgents(func(_ context.Context, role string, opts agents.InvokeOptions) types.AgentRun {
			mu.Lock()
			defer mu.Unlock()
			if role == "reviewer" {
				if builds == 1 {
					return reviewRun(t, []map[string]any{autoMajor})
				}
				return reviewRun(t, nil)
			}
			builds++
			if builds == 2 {
				known := true
				return types.AgentRun{Text: "could not build", Ok: false, CostKnown: &known, DurationMs: 1}
			}
			if err := os.WriteFile(filepath.Join(opts.Cwd, "work.txt"), []byte("build "+strconv.Itoa(builds)+"\n"), 0o644); err != nil {
				t.Error(err)
			}
			return success()
		})
		if code := f.cli("auto"); code != 1 {
			t.Errorf("exit %d", code)
		}
		chain := f.chain()
		if endReason(chain) != "run_stopped" || len(chain.Runs) < 2 {
			t.Fatalf("endReason %s, %d rounds", endReason(chain), len(chain.Runs))
		}
		round := chain.Runs[1]
		if round.ParentRunID == nil || *round.ParentRunID != chain.ChainID {
			t.Errorf("parentRunId %v", round.ParentRunID)
		}
		// With isolation.keep: false the clean worktree is gone, plan and all.
		if pathExists(round.Worktree) {
			t.Error("the worktree was kept")
		}
		if code := f.cli("run", "--run-id", round.RunID, "--plan", filepath.Join(round.Worktree, "kalfa.plan.json")); code != 1 {
			t.Errorf("run from the removed worktree exited %d", code)
		}

		// The documented recovery: the round's starting commit holds its plan.
		readme := strings.Join(strings.Fields(readFile(t, filepath.Join("..", "..", "docs", "GUIDE.md"))), " ")
		mustContain(t, readme, "git show <baseCommit>:kalfa.plan.json > .kalfa/round-plan.json")
		mustContain(t, readme, "kalfa run --run-id <id> --plan .kalfa/round-plan.json")
		status := ""
		if code, err := showStatus(statusOptions{Cwd: f.cwd, JSON: true, PlanPath: "kalfa.plan.json", Write: func(line string) { status += line }}); err != nil || code != 0 {
			t.Fatalf("status %d %v", code, err)
		}
		var parsed struct {
			RunID      string `json:"runId"`
			BaseCommit string `json:"baseCommit"`
		}
		if err := json.Unmarshal([]byte(status), &parsed); err != nil {
			t.Fatal(err)
		}
		if parsed.RunID != round.RunID || parsed.BaseCommit != round.StartPoint {
			t.Errorf("status %s %s, want %s %s", parsed.RunID, parsed.BaseCommit, round.RunID, round.StartPoint)
		}
		writeFile(t, filepath.Join(f.cwd, ".kalfa", "round-plan.json"), f.git("show", parsed.BaseCommit+":kalfa.plan.json"))

		if code := f.cli("run", "--run-id", parsed.RunID, "--plan", ".kalfa/round-plan.json"); code == 1 {
			t.Fatalf("run exit 1\n%s", f.stderr.String())
		}
		var resumed struct {
			RunID      string                    `json:"runId"`
			FinishedAt *string                   `json:"finishedAt"`
			Tasks      map[string]map[string]any `json:"tasks"`
		}
		if err := json.Unmarshal([]byte(readFile(t, filepath.Join(f.cwd, ".kalfa", "state.json"))), &resumed); err != nil {
			t.Fatal(err)
		}
		if resumed.RunID != round.RunID || resumed.FinishedAt == nil {
			t.Errorf("state %s finishedAt %v", resumed.RunID, resumed.FinishedAt)
		}
		var statuses []string
		for _, task := range resumed.Tasks {
			statuses = append(statuses, fmt.Sprint(task["status"]))
		}
		if strings.Join(statuses, ",") != "done" {
			t.Errorf("task statuses %v", statuses)
		}
	})

	t.Run("resumes a provider-stopped follow-up round with kalfa auto --resume, as the guide says", func(t *testing.T) {
		t.Parallel()
		f := newAutoFixture(t)
		writeFile(t, filepath.Join(f.cwd, "kalfa.yaml"), autoConfig(t, nil, nil, map[string]any{
			"isolation": map[string]any{"mode": "worktree", "keep": false},
		}))
		f.git("commit", "-qam", "remove finished worktrees")
		var mu sync.Mutex
		builds := 0
		f.stubAgents(func(_ context.Context, role string, opts agents.InvokeOptions) types.AgentRun {
			mu.Lock()
			defer mu.Unlock()
			if role == "reviewer" {
				if builds == 1 {
					return reviewRun(t, []map[string]any{autoMajor})
				}
				return reviewRun(t, nil)
			}
			builds++
			if builds == 2 {
				run := providerFailure()
				run.CostUsd = 0
				return run
			}
			if err := os.WriteFile(filepath.Join(opts.Cwd, "work.txt"), []byte("build "+strconv.Itoa(builds)+"\n"), 0o644); err != nil {
				t.Error(err)
			}
			return success()
		})
		if code := f.cli("auto"); code != 1 {
			t.Errorf("exit %d", code)
		}
		chain := f.chain()
		if endReason(chain) != "undefined" || chain.LastStop == nil || *chain.LastStop != "provider_unavailable" || len(chain.Runs) < 2 {
			t.Fatalf("endReason %s, lastStop %v, %d rounds", endReason(chain), chain.LastStop, len(chain.Runs))
		}
		round := chain.Runs[1]
		if round.ParentRunID == nil || *round.ParentRunID != chain.ChainID {
			t.Errorf("parentRunId %v", round.ParentRunID)
		}
		// The round's worktree stays for the resume, even with isolation.keep: false.
		if !pathExists(round.Worktree) {
			t.Error("the worktree was removed")
		}

		// The documented recovery (ADR 0316).
		readme := strings.Join(strings.Fields(readFile(t, filepath.Join("..", "..", "docs", "GUIDE.md"))), " ")
		mustContain(t, readme, "A chain stopped `provider_unavailable` resumes the same way")
		status := ""
		if code, err := showStatus(statusOptions{Cwd: f.cwd, PlanPath: "kalfa.plan.json", Write: func(line string) { status += line }}); err != nil || code != 0 {
			t.Fatalf("status %d %v", code, err)
		}
		mustContain(t, status, "kalfa auto --resume")

		if code := f.cli("auto", "--resume"); code != 0 {
			t.Fatalf("resume exit %d\n%s", code, f.stderr.String())
		}
		// The loop went on to a real end: this builder never fixes the finding.
		resumedChain := f.chain()
		if !resumedChain.Ended() || endReason(resumedChain) == "provider_unavailable" || resumedChain.LastStop != nil {
			t.Fatalf("endReason %s, lastStop %v", endReason(resumedChain), resumedChain.LastStop)
		}
		record := state.ReadAncestorState(f.cwd, round.RunID, "")
		if record == nil || record.FinishedAt == nil || record.StoppedEarly != nil {
			t.Fatalf("round record %+v", record)
		}
		if record.Tasks.Len() == 0 {
			t.Error("the round has no tasks")
		}
		for _, task := range record.Tasks.Values() {
			if task.Status != state.TaskDone {
				t.Errorf("task %s is %s", task.ID, task.Status)
			}
		}
	})

	t.Run("gives the run preflight warnings on stderr in JSONL mode", func(t *testing.T) {
		t.Parallel()
		f := newAutoFixture(t)
		writeFile(t, filepath.Join(f.cwd, "docs", "SPEC.md"), "# Spec\n")
		writeFile(t, filepath.Join(f.cwd, "package-lock.json"), "{}\n")
		f.git("add", ".")
		f.git("commit", "-qm", "spec and lockfile")
		writeFile(t, filepath.Join(f.cwd, "docs", "SPEC.md"), "# Spec\n\nAn edit the agents never see.\n")
		f.fakeAgents(nil)
		if code := f.cli("auto", "--jsonl"); code != 0 {
			t.Fatalf("exit %d\n%s", code, f.stderr.String())
		}
		stderr := f.stderr.String()
		mustContain(t, stderr, "warning: uncommitted changes in your checkout are NOT part of this run")
		mustContain(t, stderr, "The agents will not see docs/SPEC.md.")
		mustContain(t, stderr, "warning: isolation.setup is empty, but this project has a lockfile.")
		mustContain(t, stderr, `setup: ["npm ci"]`)
		if strings.Count(stderr, "isolation.setup is empty") != 1 {
			t.Errorf("the setup warning is not printed once:\n%s", stderr)
		}
		for _, line := range strings.Split(strings.TrimSpace(f.stdout.String()), "\n") {
			if !json.Valid([]byte(line)) {
				t.Errorf("not JSON on stdout: %q", line)
			}
		}
		mustNotContain(t, f.stdout.String(), "warning:")
	})

	t.Run("points a stopped round at the branch once autopilot removes its worktree", func(t *testing.T) {
		t.Parallel()
		f := newAutoFixture(t)
		// A run cost ceiling stops the run, and that stop ends the chain; a
		// provider stop no longer does (ADR 0316).
		writeFile(t, filepath.Join(f.cwd, "kalfa.yaml"), autoConfig(t, map[string]any{"max_run_cost_usd": 0.01}, nil, map[string]any{
			"isolation": map[string]any{"mode": "worktree", "keep": false},
		}))
		f.git("commit", "-qam", "remove finished worktrees")
		f.stubAgents(stopOnCost(t))
		if code := f.cli("auto"); code != 1 {
			t.Errorf("exit %d", code)
		}
		chain := f.chain()
		if endReason(chain) != "run_stopped" {
			t.Fatalf("endReason %s", endReason(chain))
		}
		round := chain.Runs[0]
		if pathExists(round.Worktree) {
			t.Error("the worktree was kept")
		}
		stdout := f.stdout.String()
		mustContain(t, stdout, "read git show "+round.Branch+":docs/adr/README.md for what it decided instead of asking")
		reads := 0
		for _, line := range strings.Split(stdout, "\n") {
			if strings.HasPrefix(line, "read ") {
				reads++
				if !strings.HasPrefix(line, "read git show "+round.Branch+":") {
					t.Errorf("read line not on the branch: %q", line)
				}
			}
		}
		if reads == 0 {
			t.Error("no read lines")
		}
		// Autopilot removes the worktree before the command returns, so the
		// round summary must not send operators into it.
		mustNotContain(t, stdout, `cd "`+round.Worktree+`"`)
		mustContain(t, stdout, "worktree  "+round.Worktree+"  (removed — the branch still has everything)")
	})

	t.Run("points a stopped round at its worktree when cleanup keeps it", func(t *testing.T) {
		t.Parallel()
		f := newAutoFixture(t)
		// Leaves uncommitted work in the final worktree just before
		// autopilot's cleanup, so `git worktree remove` refuses and the
		// worktree stays.
		hook := filepath.Join(f.root, exeName("notify-dirty"))
		installBinary(t, hook)
		writeFile(t, filepath.Join(f.cwd, "kalfa.yaml"), autoConfig(t, map[string]any{"max_run_cost_usd": 0.01}, nil, map[string]any{
			"isolation": map[string]any{"mode": "worktree", "keep": false},
			"notify":    map[string]any{"command": `"` + hook + `"`, "on": []string{}},
		}))
		f.git("commit", "-qam", "remove finished worktrees")
		f.stubAgents(stopOnCost(t))
		if code := f.cli("auto"); code != 1 {
			t.Errorf("exit %d", code)
		}
		chain := f.chain()
		if endReason(chain) != "run_stopped" {
			t.Fatalf("endReason %s", endReason(chain))
		}
		round := chain.Runs[0]
		if !pathExists(filepath.Join(round.Worktree, "uncommitted.txt")) {
			t.Error("the hook left no uncommitted file")
		}
		stdout := f.stdout.String()
		mustContain(t, stdout, "kalfa: kept the worktree at "+round.Worktree)
		mustNotContain(t, stdout, "(removed — the branch still has everything)")
		mustContain(t, stdout, "worktree  "+round.Worktree+"\n")
		mustContain(t, stdout, `cd "`+round.Worktree+`"`)
		mustContain(t, stdout, "read "+filepath.Join(round.Worktree, "docs/adr/README.md")+" for what it decided instead of asking")
		mustNotContain(t, stdout, "git show "+round.Branch+":")
		// The location lines follow the cleanup that decided them.
		if kept, at := strings.Index(stdout, "kalfa: kept the worktree"), strings.Index(stdout, "worktree  "+round.Worktree); kept < 0 || kept >= at {
			t.Errorf("the kept line (%d) does not come before the location (%d)", kept, at)
		}
	})
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	text, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// closedCode is a channel that already holds code.
func closedCode(code int) <-chan int {
	ch := make(chan int, 1)
	ch <- code
	return ch
}

// The first relayed signal stops autopilot after the current step: the
// stopping line through the prose writer, then the interrupted exit 130.
//
// Sequential: routeRunInvokers writes the package's newRunInvoker.
func TestAutoSignal(t *testing.T) {
	routeRunInvokers(t)
	f := newAutoFixture(t)
	started := f.blockingAgents()
	relay := make(chan chan<- os.Signal, 1)
	done := make(chan int, 1)
	go func() {
		done <- Run(context.Background(), []string{"auto", "--max-rounds", "0"}, Env{
			Cwd: f.cwd, Stdin: strings.NewReader(""), Stdout: &f.stdout, Stderr: &f.stderr,
			NotifySignals: func(c chan<- os.Signal) func() {
				relay <- c
				return func() {}
			},
		})
	}()
	waitStarted(t, started, done)
	(<-relay) <- os.Interrupt
	if code := waitCode(t, done); code != 130 {
		t.Errorf("exit %d\n%s\n%s", code, f.stdout.String(), f.stderr.String())
	}
	mustContain(t, f.stdout.String(), "\nstopping autopilot after the current step\n")
	chain := f.chain()
	if chain.LastStop == nil || *chain.LastStop != "interrupted" {
		t.Errorf("lastStop %v", chain.LastStop)
	}
}

// TestAutoExitCodeMaps pins EXIT_CODE and QUEUE_EXIT_CODE of auto.ts: every
// chain end reason and every queue reason, and nothing else.
func TestAutoExitCodeMaps(t *testing.T) {
	chain := map[state.EndReason]int{
		state.EndConverged:           0,
		state.EndMaxRounds:           0,
		state.EndStalled:             0,
		state.EndCost:                0,
		state.EndFollowupFailed:      1,
		state.EndProviderUnavailable: 1,
		state.EndRunStopped:          1,
		state.EndInterrupted:         130,
	}
	if len(autoExitCode) != len(chain) {
		t.Errorf("autoExitCode has %d reasons, want %d", len(autoExitCode), len(chain))
	}
	for reason, want := range chain {
		if got, ok := autoExitCode[reason]; !ok || got != want {
			t.Errorf("autoExitCode[%s] = %d (present %v), want %d", reason, got, ok, want)
		}
	}
	queued := map[string]int{
		"no_pending":           0,
		"max_goals":            0,
		"cost":                 0,
		"blocked":              1,
		"provider_unavailable": 1,
		"interrupted":          130,
	}
	if len(queueExitCode) != len(queued) {
		t.Errorf("queueExitCode has %d reasons, want %d", len(queueExitCode), len(queued))
	}
	for reason, want := range queued {
		if got, ok := queueExitCode[reason]; !ok || got != want {
			t.Errorf("queueExitCode[%s] = %d (present %v), want %d", reason, got, ok, want)
		}
	}
	// exitWith is process.exitCode: 0 is success, anything else an ExitError.
	if err := exitWith(0); err != nil {
		t.Errorf("exitWith(0) = %v, want nil", err)
	}
	for _, code := range []int{1, 130} {
		var exit *ExitError
		if err := exitWith(code); !errors.As(err, &exit) || exit.Code != code {
			t.Errorf("exitWith(%d) = %v, want ExitError{%d}", code, err, code)
		}
	}
}
