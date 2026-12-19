package queue

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/auto"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/process"
	"github.com/singoesdeep/kalfa/internal/runner"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

// Fixtures shared by the queue tests. stub is stubPlanner of
// tests/queue-plan-goal.test.ts: an Invoker that replies with replies in
// turn, repeating the last, each run costing 0.05, and records the prompts
// it was given and the agents it was made from. len(prompts) is the invoke
// count.
type stub struct {
	replies         []string
	providerFailure *types.ProviderFailure
	prompts         []string
	agents          []config.Agent
}

var _ agents.Invoker = (*stub)(nil)

func stubPlanner(replies []string, providerFailure *types.ProviderFailure) *stub {
	return &stub{replies: replies, providerFailure: providerFailure}
}

func (s *stub) Provider() string { return "claude" }
func (s *stub) Label() string    { return "stub" }

func (s *stub) Invoke(_ context.Context, prompt string, _ agents.InvokeOptions) (types.AgentRun, error) {
	text := s.replies[min(len(s.prompts), len(s.replies)-1)]
	s.prompts = append(s.prompts, prompt)
	known := true
	run := types.AgentRun{Text: text, Ok: s.providerFailure == nil, CostUsd: 0.05, CostKnown: &known, DurationMs: 10}
	if s.providerFailure != nil {
		failure := *s.providerFailure
		message := failure.Message
		run.ProviderFailure = &failure
		run.Error = &message
	}
	return run, nil
}

// make is the stub's makePlanner: it records the agent and returns the stub.
func (s *stub) make(agent config.Agent) agents.Invoker {
	s.agents = append(s.agents, agent)
	return s
}

const validPlan = `{"version":1,"goal":"do the thing","tasks":[{"id":"T1","title":"first","details":"d","deps":[],"files":[],"acceptance":["a"]}]}`

// parsedValidPlan is JSON.parse(validPlan) as the plan the planner returns.
func parsedValidPlan(t *testing.T) plan.Plan {
	t.Helper()
	var raw any
	if err := json.Unmarshal([]byte(validPlan), &raw); err != nil {
		t.Fatal(err)
	}
	p, issues := plan.ParsePlan(raw)
	if len(issues) > 0 {
		t.Fatalf("validPlan does not parse: %v", issues)
	}
	return p
}

// testConfig is the test file's ConfigSchema.parse(...): a claude builder,
// a codex planner with model p-model, and no review.
func testConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg, issues := config.Parse(map[string]any{
		"agents": map[string]any{
			"builder": map[string]any{"provider": "claude"},
			"planner": map[string]any{"provider": "codex", "model": "p-model"},
		},
		"policy": map[string]any{"review": false},
	})
	if len(issues) > 0 {
		t.Fatalf("config does not parse: %v", issues)
	}
	return &cfg
}

// goal is the test file's goal(extra): G1, "Add kalfa gc", running, with an
// optional spec.
func goal(spec *string) plan.Goal {
	return plan.Goal{ID: "G1", Goal: "Add kalfa gc", Status: "running", Spec: spec}
}

func ref[T any](v T) *T { return &v }

// closeTo is toBeCloseTo (and expect.closeTo) with its default precision of
// 2 digits.
func closeTo(t *testing.T, got, want float64) {
	t.Helper()
	if math.Abs(got-want) >= 0.005 {
		t.Fatalf("costUsd = %v, want close to %v", got, want)
	}
}

// dirLink makes link a directory link to target, as symlinkSync(target,
// link, 'junction') does: a junction on Windows, where a symbolic link needs
// privileges, and a symbolic link elsewhere. The link is removed (not what
// it leads to) when the test ends, before the temp directories go.
func dirLink(t *testing.T, target, link string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Fatalf("cannot create a junction: %v %s", err, out)
		}
	} else if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(link) })
}

// listTree is readdirSync(dir, { recursive: true }): every entry below dir,
// relative to it, sorted.
func listTree(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(path string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == dir {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		out = append(out, rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

// The fixtures of tests/queue-engine.test.ts (lines 1-127), shared with the
// ported tests/queue-report.test.ts, which repeats most of them.

// notifyInboxEnv, when set, makes the test binary act as the notify hook of
// tests/queue-report.test.ts: it reads the payload from stdin and appends it,
// plus the KALFA_EVENT it saw as "env", as one JSON line to the file the
// variable names. One line per invocation, so a test can count them.
const notifyInboxEnv = "KALFA_QUEUE_TEST_NOTIFY_INBOX"

// testBinary is os.Args[0] made absolute, so the hook started in another
// working directory still finds it.
var testBinary string

func TestMain(m *testing.M) {
	// The runs these tests start, in this process or in a kalfa binary that
	// inherits this environment, take no machine-wide gate slot: they would
	// wait on each other and on every real Kalfa run of this user (ADR 0331).
	_ = os.Setenv(process.InGateSlotEnv, "test")
	abs, err := filepath.Abs(os.Args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	testBinary = abs
	// Dispatched before m.Run, so the hook never runs the suite.
	if inbox := os.Getenv(notifyInboxEnv); inbox != "" {
		os.Exit(runNotifyHook(inbox))
	}
	code := m.Run()
	removeQueueTemplates()
	os.Exit(code)
}

func runNotifyHook(inbox string) int {
	data, err := io.ReadAll(os.Stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	payload["env"] = os.Getenv("KALFA_EVENT")
	line, err := json.Marshal(payload)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	f, err := os.OpenFile(inbox, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer f.Close()
	if _, err := f.Write(append(line, '\n')); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

// engineConfig is the test files' ConfigSchema.parse(...): claude builder
// and reviewer, worktree isolation, review with blocker as the blocking
// severity, plus the notify block when notifyBlock is not nil.
func engineConfig(t *testing.T, notifyBlock map[string]any) config.Config {
	t.Helper()
	raw := map[string]any{
		"agents": map[string]any{
			"builder": map[string]any{"provider": "claude"}, "reviewer": map[string]any{"provider": "claude"},
		},
		"isolation": map[string]any{"mode": "worktree"},
		"policy":    map[string]any{"review": true, "blocking_severity": "blocker"},
	}
	if notifyBlock != nil {
		raw["notify"] = notifyBlock
	}
	cfg, issues := config.Parse(raw)
	if len(issues) > 0 {
		t.Fatalf("config does not parse: %v", issues)
	}
	return cfg
}

// agentResult is agentResult(text, costUsd).
func agentResult(text string, costUsd float64) types.AgentRun {
	known := true
	return types.AgentRun{Text: text, CostUsd: costUsd, Ok: true, CostKnown: &known, DurationMs: 1}
}

// chainStub is stub(invoke) of the queue tests: an invoker whose every call
// runs invoke.
type chainStub struct {
	mu     sync.Mutex
	invoke func(prompt string, opts agents.InvokeOptions) types.AgentRun
}

func (s *chainStub) Provider() string { return "claude" }
func (s *chainStub) Label() string    { return "stub" }

func (s *chainStub) Invoke(_ context.Context, prompt string, opts agents.InvokeOptions) (types.AgentRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.invoke(prompt, opts), nil
}

// queueFixture is the beforeEach of the queue engine and report tests: a
// repository at <root>/repo with one commit holding seed.txt and a
// kalfa.queue.json of pending goals, so the default worktree root, a sibling
// of the repository, lands inside root.
type queueFixture struct {
	t          *testing.T
	root       string
	cwd        string
	head       string
	branch     string
	queueBytes []byte
	cfg        config.Config
	output     strings.Builder

	mu    sync.Mutex
	built int
	// beforeBuild is called by the stub builder before each build, so a
	// test can interrupt mid-chain.
	beforeBuild func()
	// failNextBuild makes the next build a fatal provider failure, once.
	failNextBuild bool
	// failBuilds makes every build fail, so its task blocks.
	failBuilds bool
	// chains are the options of every chain runChain started.
	chains []auto.Options
	// plannedOn is where each goal was planned: the commit its planning
	// worktree had checked out.
	plannedOn map[string]string
}

func newQueueFixture(t *testing.T, cfg config.Config, goals ...string) *queueFixture {
	t.Helper()
	root := t.TempDir()
	// The checkout's own path, so comparisons with the paths git and
	// realpath report hold on Windows too (8.3 names in TEMP).
	if real, err := runner.RealPath(root); err == nil {
		root = real
	}
	f := &queueFixture{t: t, root: root, cwd: filepath.Join(root, "repo"), cfg: cfg, plannedOn: map[string]string{}}
	// A copy of the repository the template built once for these goals:
	// git init, the test identity, and one commit of seed.txt and
	// kalfa.queue.json.
	tpl := queueTemplateFor(t, goals)
	if err := copyTree(tpl.dir, f.cwd); err != nil {
		t.Fatal(err)
	}
	f.head = tpl.head
	f.branch = tpl.branch
	f.queueBytes = tpl.queueBytes
	return f
}

// Template repositories, one per list of goals, each built once per test
// binary and copied per fixture, so a fixture costs a directory copy
// instead of nine git commands. TestMain removes them.
type queueTemplate struct {
	once       sync.Once
	dir        string
	head       string
	branch     string
	queueBytes []byte
	err        error
}

var (
	queueTemplatesMu sync.Mutex
	queueTemplates   = map[string]*queueTemplate{}
)

func queueTemplateFor(t *testing.T, goals []string) *queueTemplate {
	t.Helper()
	key := strings.Join(goals, "\n")
	queueTemplatesMu.Lock()
	tpl, ok := queueTemplates[key]
	if !ok {
		tpl = &queueTemplate{}
		queueTemplates[key] = tpl
	}
	queueTemplatesMu.Unlock()
	tpl.once.Do(func() { tpl.err = tpl.build(goals) })
	if tpl.err != nil {
		t.Fatal(tpl.err)
	}
	return tpl
}

// build makes the repository newQueueFixture used to make in every test:
// git init, the test identity, no signing, no CRLF conversion, and one
// commit holding seed.txt and a kalfa.queue.json of pending goals.
func (tpl *queueTemplate) build(goals []string) (err error) {
	dir, err := os.MkdirTemp("", "kalfa-queue-template-")
	if err != nil {
		return err
	}
	if real, rerr := runner.RealPath(dir); rerr == nil {
		dir = real
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	step := func(args ...string) (string, error) {
		out, err := gitIn(dir, args...)
		if err != nil {
			return "", fmt.Errorf("git %s: %v", strings.Join(args, " "), err)
		}
		return out, nil
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
		{"config", "commit.gpgsign", "false"},
		{"config", "core.autocrlf", "false"},
	} {
		if _, err := step(args...); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "seed.txt"), []byte("seed\n"), 0o644); err != nil {
		return err
	}
	var entries []string
	for i, text := range goals {
		entries = append(entries, "    {\n      \"id\": \"G"+strconv.Itoa(i+1)+"\",\n      \"goal\": \""+text+
			"\",\n      \"status\": \"pending\"\n    }")
	}
	queueBytes := []byte("{\n  \"version\": 1,\n  \"goals\": [\n" + strings.Join(entries, ",\n") + "\n  ]\n}\n")
	if err := os.WriteFile(filepath.Join(dir, "kalfa.queue.json"), queueBytes, 0o644); err != nil {
		return err
	}
	if _, err := step("add", "."); err != nil {
		return err
	}
	if _, err := step("commit", "-qm", "seed"); err != nil {
		return err
	}
	if tpl.head, err = step("rev-parse", "HEAD"); err != nil {
		return err
	}
	if tpl.branch, err = step("branch", "--show-current"); err != nil {
		return err
	}
	tpl.dir = dir
	tpl.queueBytes = queueBytes
	return nil
}

// removeQueueTemplates is TestMain's cleanup of the template repositories.
func removeQueueTemplates() {
	queueTemplatesMu.Lock()
	defer queueTemplatesMu.Unlock()
	for _, tpl := range queueTemplates {
		if tpl.dir != "" {
			_ = os.RemoveAll(tpl.dir)
		}
	}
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

func (f *queueFixture) writeFile(path, content string) {
	f.t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// gitIn runs git in dir: its trimmed output and its error.
func gitIn(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

func (f *queueFixture) git(args ...string) string {
	f.t.Helper()
	out, err := gitIn(f.cwd, args...)
	if err != nil {
		f.t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
	return out
}

func (f *queueFixture) isAncestor(ancestor, descendant string) bool {
	_, err := gitIn(f.cwd, "merge-base", "--is-ancestor", ancestor, descendant)
	return err == nil
}

// runChain is the tests' runChain: a real autopilot chain whose builder
// writes one file and whose reviewer finds nothing, so it converges at
// round 0.
func (f *queueFixture) runChain(ctx context.Context, opts auto.Options) (auto.AutoSummary, error) {
	f.mu.Lock()
	f.chains = append(f.chains, opts)
	f.mu.Unlock()
	opts.Write = func(string) {}
	opts.Run = func(ctx context.Context, run runner.Options) (runner.RunSummary, error) {
		run.MakeInvoker = func(role string) agents.Invoker {
			if role == "reviewer" {
				return &chainStub{invoke: func(string, agents.InvokeOptions) types.AgentRun {
					return agentResult(`{"findings":[]}`, 0)
				}}
			}
			return &chainStub{invoke: func(_ string, invocation agents.InvokeOptions) types.AgentRun {
				f.mu.Lock()
				before := f.beforeBuild
				if f.failNextBuild {
					f.failNextBuild = false
					f.mu.Unlock()
					known := true
					return types.AgentRun{Text: "Failed to authenticate: expired login", CostKnown: &known, DurationMs: 1,
						ProviderFailure: &types.ProviderFailure{Kind: types.ProviderFatal, Message: "Failed to authenticate: expired login"}}
				}
				if f.failBuilds {
					f.mu.Unlock()
					known, message := true, "the build failed"
					return types.AgentRun{Text: message, Error: &message, CostKnown: &known, DurationMs: 1}
				}
				f.built++
				n := f.built
				f.mu.Unlock()
				if before != nil {
					before()
				}
				path := filepath.Join(invocation.Cwd, "built-"+strconv.Itoa(n)+".txt")
				if err := os.WriteFile(path, []byte(run.Plan.Goal+"\n"), 0o644); err != nil {
					f.t.Error(err)
				}
				return agentResult("done", 0.01)
			}}
		}
		return runner.New(run).Run(ctx)
	}
	return auto.RunAutopilot(ctx, opts)
}

// planned is planned(opts): a one-task plan for the goal, costing 0.5.
func planned(t *testing.T, opts PlanGoalOptions) GoalPlanOutcome {
	t.Helper()
	p, issues := plan.ParsePlan(map[string]any{
		"version": json.Number("1"), "goal": opts.Goal.Goal,
		"tasks": []any{map[string]any{"id": "T1", "title": "Build " + opts.Goal.ID}},
	})
	if len(issues) > 0 {
		t.Fatalf("plan does not parse: %v", issues)
	}
	return GoalPlanOutcome{Kind: OutcomePlanned, Plan: &p, CostUsd: 0.5, Attempts: 1}
}

// planner is planner(outcomes): it records where each goal was planned and
// returns its outcome, planned by default.
func (f *queueFixture) planner(outcomes map[string]func(PlanGoalOptions) GoalPlanOutcome) func(context.Context, PlanGoalOptions) (GoalPlanOutcome, error) {
	return func(_ context.Context, opts PlanGoalOptions) (GoalPlanOutcome, error) {
		head, err := gitIn(opts.Cwd, "rev-parse", "HEAD")
		if err != nil {
			f.t.Error(err)
		}
		f.mu.Lock()
		f.plannedOn[opts.Goal.ID] = head
		f.mu.Unlock()
		if outcome, ok := outcomes[opts.Goal.ID]; ok {
			return outcome(opts), nil
		}
		return planned(f.t, opts), nil
	}
}

// queue is queue(overrides): RunQueue with the fixture's config, runChain,
// the default planner and output capture, then the overrides.
func (f *queueFixture) queue(ctx context.Context, override func(*QueueOptions)) (QueueSummary, error) {
	opts := QueueOptions{
		Cwd: f.cwd, Config: f.cfg, RunChain: f.runChain, PlanGoal: f.planner(nil),
		Write: func(text string) { f.output.WriteString(text) },
	}
	if override != nil {
		override(&opts)
	}
	return RunQueue(ctx, opts)
}

// state is readQueues(cwd)[0].
func (f *queueFixture) state() state.QueueState {
	f.t.Helper()
	queues, err := state.ReadQueues(f.cwd)
	if err != nil {
		f.t.Fatal(err)
	}
	if len(queues) == 0 {
		f.t.Fatal("no queue state")
	}
	return queues[0]
}

func (f *queueFixture) goal(id string) plan.Goal {
	f.t.Helper()
	for _, g := range f.state().Goals {
		if g.ID == id {
			return g
		}
	}
	f.t.Fatalf("no goal %s", id)
	return plan.Goal{}
}

// chainOf is the saved chain of goal id.
func (f *queueFixture) chainOf(id string) state.ChainState {
	f.t.Helper()
	g := f.goal(id)
	chains, err := state.ReadChains(f.cwd, state.StateDir)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, chain := range chains {
		if g.ChainID != nil && chain.ChainID == *g.ChainID {
			return chain
		}
	}
	f.t.Fatalf("no chain for goal %s", id)
	return state.ChainState{}
}

func (f *queueFixture) planWorktreeExists(queueID, goalID string) bool {
	_, err := os.Lstat(filepath.Join(f.root, ".kalfa-worktrees", "repo", queueID+"-"+goalID+"-plan"))
	return err == nil
}

func (f *queueFixture) expectCheckoutUntouched() {
	f.t.Helper()
	if got := f.git("rev-parse", "HEAD"); got != f.head {
		f.t.Errorf("HEAD = %s, want %s", got, f.head)
	}
	if got := f.git("branch", "--show-current"); got != f.branch {
		f.t.Errorf("branch = %s, want %s", got, f.branch)
	}
	data, err := os.ReadFile(filepath.Join(f.cwd, "kalfa.queue.json"))
	if err != nil {
		f.t.Fatal(err)
	}
	if !bytes.Equal(data, f.queueBytes) {
		f.t.Errorf("kalfa.queue.json changed:\n%s", data)
	}
	if got := f.git("status", "--porcelain"); got != "" {
		f.t.Errorf("git status --porcelain = %q, want empty", got)
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
