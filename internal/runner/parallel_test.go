package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/adr"
	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/process"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// tests/parallel.test.ts: parallel lanes against real git, with every agent
// stubbed, through the real Runner. The stubs wait on each other, so the
// concurrency is real: a test that says two tasks overlapped proves it with
// a barrier both had to reach.
//
// Cases of the TypeScript file that live elsewhere in Go: the lane host's
// own (Mutex, runShare, waves) in lanes_test.go and internal/plan, the
// board in internal/board, doctor in internal/doctor, the config checks in
// internal/config, the renderer in internal/cli and validateRevision in
// internal/planning. The `watchRun` half of the abort case needs
// internal/cli, which imports this package, so it is not here.

// helperArg makes the test binary a gate command (see TestMain): portable
// across sh and cmd.exe, unlike the TypeScript's `node -e`.
const helperArg = "kalfa-runner-helper"

// helperOutput is not valid UTF-8, as an image is not.
const helperOutput = "\x89PNG\r\n\x1a\n\xff\xfe\x00"

// serveSecret is what the stub server prints for the redactor to mask, in two
// parts so that no scanner takes this file for a leak.
const serveSecret = "ghp_" + "abcdefghijklmnopqrstuvwxyz"

// runHelper is the test binary as a gate, in the gate's working directory:
//
//	absent <file>     exit 1 when file exists
//	combo             exit 1 when a.txt exists and b.txt reads "bad"
//	probe <dir>       hold <dir>/lock for 300ms; a lock already held leaves
//	                  an overlap-* file in dir
//	linkadr <target>  replace docs/adr with a junction (a symbolic link off
//	                  Windows) to target
//	emit <file>...    write helperOutput to each file
//	serve <port>      print serveSecret and PORT, then answer on 127.0.0.1
//	crash             print 60 numbered lines and exit 3
//	get <url>         exit 0 when url answers 200
//	pass              exit 0
func runHelper(args []string) int {
	if len(args) == 0 {
		return 2
	}
	switch args[0] {
	case "absent":
		if _, err := os.Stat(args[1]); err == nil {
			return 1
		}
		return 0
	case "combo":
		b, err := os.ReadFile("b.txt")
		if _, aerr := os.Stat("a.txt"); aerr == nil && err == nil && strings.TrimSpace(string(b)) == "bad" {
			return 1
		}
		return 0
	case "probe":
		lock := filepath.Join(args[1], "lock")
		f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o666)
		if err != nil {
			_ = os.WriteFile(filepath.Join(args[1], "overlap-"+strconv.Itoa(os.Getpid())), nil, 0o666)
			time.Sleep(300 * time.Millisecond)
			return 0
		}
		_ = f.Close()
		time.Sleep(300 * time.Millisecond)
		_ = os.Remove(lock)
		return 0
	case "emit":
		for _, file := range args[1:] {
			if os.MkdirAll(filepath.Dir(file), 0o777) != nil || os.WriteFile(file, []byte(helperOutput), 0o666) != nil {
				return 1
			}
		}
		return 0
	case "serve":
		l, err := net.Listen("tcp", "127.0.0.1:"+args[1])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Println("token " + serveSecret)
		fmt.Fprintln(os.Stderr, "serving PORT="+os.Getenv("PORT"))
		_ = http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
		return 1
	case "crash":
		for i := 1; i <= 60; i++ {
			fmt.Printf("server-line-%02d\n", i)
		}
		return 3
	case "get":
		res, err := http.Get(args[1])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return 1
		}
		return 0
	case "pass":
		return 0
	case "linkadr":
		link := filepath.Join("docs", "adr")
		if err := os.RemoveAll(link); err != nil {
			return 1
		}
		if runtime.GOOS == "windows" {
			if exec.Command("cmd", "/c", "mklink", "/J", link, args[1]).Run() != nil {
				return 1
			}
			return 0
		}
		if os.Symlink(args[1], link) != nil {
			return 1
		}
		return 0
	}
	return 2
}

// helperGate is a gate running runHelper with args.
func helperGate(name string, args ...string) map[string]any {
	return gate(name, helperCommand(args...))
}

// helperCommand is the shell command that runs runHelper with args.
func helperCommand(args ...string) string {
	quoted := []string{`"` + testBinary + `"`, helperArg}
	for _, a := range args {
		quoted = append(quoted, `"`+a+`"`)
	}
	return strings.Join(quoted, " ")
}

// serveGate is a gate that requests the server started by serverArgs.
func serveGate(name string, serverArgs ...string) map[string]any {
	const url = "http://127.0.0.1:{port}/"
	g := helperGate(name, "get", url)
	g["serve"] = map[string]any{"run": helperCommand(serverArgs...), "ready_url": url, "ready_timeout_ms": 60000}
	return g
}

// outputsGate is helperGate declaring outputs.
func outputsGate(name string, outputs []any, args ...string) map[string]any {
	g := helperGate(name, args...)
	g["outputs"] = outputs
	return g
}

// parCall is one builder invocation.
type parCall struct {
	taskID       string
	attempt      int
	cwd          string
	prompt       string
	maxBudgetUsd *float64
}

type parStep func(ctx context.Context, call parCall) types.AgentRun

// parBuilder is a builder scripted per task and attempt, writing into
// whatever worktree it is handed. Past a task's last step, the last repeats.
type parBuilder struct {
	t        *testing.T
	script   map[string][]parStep
	mu       sync.Mutex
	attempts map[string]int
	calls    []parCall
}

var taskHeading = regexp.MustCompile(`# Task ([^:\s]+):`)

func newParBuilder(t *testing.T, script map[string][]parStep) *parBuilder {
	return &parBuilder{t: t, script: script, attempts: map[string]int{}}
}

func (b *parBuilder) Provider() string { return "claude" }
func (b *parBuilder) Label() string    { return "stub" }
func (b *parBuilder) Invoke(ctx context.Context, prompt string, opts agents.InvokeOptions) (types.AgentRun, error) {
	id := "?"
	if m := taskHeading.FindStringSubmatch(prompt); m != nil {
		id = m[1]
	}
	b.mu.Lock()
	b.attempts[id]++
	call := parCall{taskID: id, attempt: b.attempts[id], cwd: opts.Cwd, prompt: prompt, maxBudgetUsd: opts.MaxBudgetUsd}
	b.calls = append(b.calls, call)
	steps := b.script[id]
	b.mu.Unlock()
	// Let other lanes interleave even when a step does not wait on anything.
	time.Sleep(10 * time.Millisecond)
	if len(steps) == 0 {
		return types.AgentRun{Ok: false, Error: strPtr("no script for " + id)}, nil
	}
	return steps[min(call.attempt, len(steps))-1](ctx, call), nil
}

func (b *parBuilder) allCalls() []parCall {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]parCall{}, b.calls...)
}

func strPtr(s string) *string { return &s }

func okCost(cost float64) types.AgentRun {
	run := okRun()
	run.CostUsd = cost
	return run
}

// writeStep writes file (content "x\n" when empty) into the call's worktree.
func writeStep(t *testing.T, file, content string) parStep {
	return func(_ context.Context, call parCall) types.AgentRun {
		if content == "" {
			content = "x\n"
		}
		writeFile(t, filepath.Join(call.cwd, filepath.FromSlash(file)), content)
		return okRun()
	}
}

// barrier releases when n parties have arrived, or reports false after a
// timeout: it never hangs a test.
type barrier struct {
	mu      sync.Mutex
	n       int
	arrived int
	all     chan struct{}
}

func newBarrier(n int) *barrier { return &barrier{n: n, all: make(chan struct{})} }

func (b *barrier) arrive() bool {
	b.mu.Lock()
	b.arrived++
	if b.arrived == b.n {
		close(b.all)
	}
	b.mu.Unlock()
	select {
	case <-b.all:
		return true
	case <-time.After(8 * time.Second):
		return false
	}
}

// signal fires once; wait gives up after a timeout.
type signal struct {
	once sync.Once
	ch   chan struct{}
}

func newSignal() *signal { return &signal{ch: make(chan struct{})} }
func (s *signal) fire()  { s.once.Do(func() { close(s.ch) }) }
func (s *signal) wait() {
	select {
	case <-s.ch:
	case <-time.After(15 * time.Second):
	}
}

// laneEvents is the runner's events, with listeners: eventLog of artifacts_test.go cannot be listened to.
type laneEvents struct {
	mu        sync.Mutex
	events    []Event
	listeners []func(Event)
}

func (l *laneEvents) on(fn func(Event)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.listeners = append(l.listeners, fn)
}

func (l *laneEvents) add(e Event) {
	l.mu.Lock()
	l.events = append(l.events, e)
	listeners := append([]func(Event){}, l.listeners...)
	l.mu.Unlock()
	for _, fn := range listeners {
		fn(e)
	}
}

func (l *laneEvents) all() []Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]Event{}, l.events...)
}

func eventStr(e Event, key string) string {
	v, _ := e.Get(key)
	s, _ := v.(string)
	return s
}

// doneSignal fires when taskID's task_done is emitted.
func (l *laneEvents) doneSignal(taskID string) *signal {
	s := newSignal()
	l.on(func(e Event) {
		if e.Type == "task_done" && eventStr(e, "taskId") == taskID {
			s.fire()
		}
	})
	return s
}

type parOptions struct {
	tasks        []any
	builder      agents.Invoker
	reviewer     agents.Invoker
	planner      agents.Invoker
	config       map[string]any
	policy       []any
	recordedPath string
	probe        process.Probe
	events       *laneEvents
}

type parRun struct {
	f       worktreeFixture
	ws      Workspace
	runner  *Runner
	store   *state.StateStore
	journal *journal.Journal
	events  *laneEvents
}

// parSetup is setup of tests/parallel.test.ts: run id run1, policy
// {review: false, parallel: 2, max_attempts: 2, replan: false} under the
// case's own, gates [] unless the case sets them.
func parSetup(t *testing.T, f worktreeFixture, o parOptions) parRun {
	t.Helper()
	const runID = "run1"
	pol := policy(append([]any{"parallel", 2, "max_attempts", 2, "replan", false}, o.policy...)...)
	over := map[string]any{"policy": pol}
	for k, v := range o.config {
		over[k] = v
	}
	cfg := mustConfig(t, over)
	ws, err := PrepareWorktree(PrepareOptions{
		Repo: f.repo, RunID: runID, Policy: cfg.Policy, Isolation: cfg.Isolation, RecordedPath: o.recordedPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	p, issues := plan.ParsePlan(map[string]any{"version": 1, "goal": "test", "tasks": o.tasks})
	if len(issues) > 0 {
		t.Fatalf("plan: %s", validation.FormatValidationErrors(issues))
	}
	planFile := filepath.Join(f.repo, "kalfa.plan.json")
	if !exists(planFile) {
		data, err := json.MarshalIndent(map[string]any{"version": 1, "goal": "test", "tasks": o.tasks}, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, planFile, string(data)+"\n")
	}
	store, err := state.NewStateStore(f.repo, runID, "kalfa.plan.json", "", state.StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	j, err := journal.New(f.repo, runID, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	artifacts, err := state.NewArtifactStore(f.repo, runID, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	events := o.events
	if events == nil {
		events = &laneEvents{}
	}
	opts := Options{
		Cwd: f.repo, WorkDir: ws.WorkDir, Config: cfg, Plan: p, PlanPath: "kalfa.plan.json", RunID: runID,
		Store: store, Journal: j, Artifacts: artifacts, OnEvent: events.add,
		MakeInvoker: func(role string) agents.Invoker {
			if role != "builder" {
				return o.reviewer
			}
			return o.builder
		},
	}
	if o.planner != nil {
		opts.MakePlanner = func() agents.Invoker { return o.planner }
	}
	if o.probe != nil {
		opts.MachineProbe = o.probe
		opts.MachineSampleInterval = 20 * time.Millisecond
		opts.LoadRecheckInterval = 10 * time.Millisecond
		opts.LoadWatchInterval = 10 * time.Millisecond
	}
	return parRun{f: f, ws: ws, runner: New(opts), store: store, journal: j, events: events}
}

func (p parRun) run(t *testing.T, ctx context.Context) RunSummary {
	t.Helper()
	if ctx == nil {
		ctx = context.Background()
	}
	summary, err := p.runner.Run(ctx)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return summary
}

// journalEvents is the run's journal, parsed.
func (p parRun) journalEvents(t *testing.T) []map[string]any {
	t.Helper()
	out := []map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(readText(t, filepath.Join(p.f.repo, ".kalfa", "journal.jsonl"))), "\n") {
		var ev map[string]any
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatal(err)
		}
		out = append(out, ev)
	}
	return out
}

func (p parRun) journalOf(t *testing.T, typ string) []map[string]any {
	out := []map[string]any{}
	for _, ev := range p.journalEvents(t) {
		if ev["type"] == typ {
			out = append(out, ev)
		}
	}
	return out
}

func (p parRun) subjects(t *testing.T) []string {
	return lines(gitIn(t, p.ws.WorkDir, "log", "--format=%s", "HEAD"))
}

func countPrefix(items []string, prefix string) int {
	n := 0
	for _, s := range items {
		if strings.HasPrefix(s, prefix) {
			n++
		}
	}
	return n
}

func laneTasks() []any { return []any{task("T1", "one"), task("T2", "two")} }

// describe('parallel: independent tasks run at once').
func TestParallelIndependentTasks(t *testing.T) {
	t.Parallel()

	t.Run("overlaps two independent tasks and lands each as its own commit, linearly", func(t *testing.T) {
		t.Parallel()
		meet := newBarrier(2)
		var mu sync.Mutex
		met := []bool{}
		step := func(file string) parStep {
			return func(_ context.Context, call parCall) types.AgentRun {
				arrived := meet.arrive()
				mu.Lock()
				met = append(met, arrived)
				mu.Unlock()
				writeFile(t, filepath.Join(call.cwd, file), call.taskID+"\n")
				return okRun()
			}
		}
		b := newParBuilder(t, map[string][]parStep{"T1": {step("a.txt")}, "T2": {step("b.txt")}})
		p := parSetup(t, newWorktreeFixture(t), parOptions{tasks: laneTasks(), builder: b})
		summary := p.run(t, nil)

		// Both builders were inside Invoke at the same moment.
		if !reflect.DeepEqual(met, []bool{true, true}) {
			t.Fatalf("met = %v", met)
		}
		if summary.Counts[state.TaskDone] != 2 {
			t.Fatalf("counts = %v", summary.Counts)
		}
		// Each in its own worktree, beside the run worktree, never inside it.
		dirs := map[string]bool{}
		for _, c := range b.allCalls() {
			dirs[c.cwd] = true
			if !strings.HasPrefix(c.cwd, TasksRootFor(p.ws.WorkDir)) {
				t.Fatalf("lane %s is not under the tasks root", c.cwd)
			}
			if strings.HasPrefix(c.cwd, p.ws.WorkDir+string(filepath.Separator)) {
				t.Fatalf("lane %s is inside the run worktree", c.cwd)
			}
		}
		if len(dirs) != 2 {
			t.Fatalf("lane dirs = %v", dirs)
		}
		// One commit per task on the run branch, no merges.
		log := p.subjects(t)
		if countPrefix(log, "T1:") != 1 || countPrefix(log, "T2:") != 1 {
			t.Fatalf("log = %q", log)
		}
		if merges := gitIn(t, p.ws.WorkDir, "log", "--merges", "--oneline"); merges != "" {
			t.Fatalf("merges = %q", merges)
		}
		expectText(t, filepath.Join(p.ws.WorkDir, "a.txt"), "T1\n")
		expectText(t, filepath.Join(p.ws.WorkDir, "b.txt"), "T2\n")
		// The task commits hold the work and nothing of Kalfa's.
		for _, id := range []string{"T1", "T2"} {
			commit := p.store.Task(id).Commit
			if commit == nil {
				t.Fatalf("%s has no commit", id)
			}
			for _, f := range lines(gitIn(t, p.ws.WorkDir, "show", "--name-only", "--format=", *commit)) {
				if f != "a.txt" && f != "b.txt" {
					t.Fatalf("%s commit holds %q", id, f)
				}
			}
		}
		// Lanes are cleaned up; the run worktree is clean.
		expectFile(t, TasksRootFor(p.ws.WorkDir), false)
		if st := gitIn(t, p.ws.WorkDir, "status", "--porcelain"); st != "" {
			t.Fatalf("status = %q", st)
		}
		if br := gitIn(t, p.ws.WorkDir, "branch", "--list", "kalfa/run1--*"); br != "" {
			t.Fatalf("lane branches left: %q", br)
		}
		if par := p.store.Run().Parallel; par == nil || *par != 2 {
			t.Fatalf("parallel = %v", par)
		}
	})

	t.Run("runs isolation.setup in every task worktree, with its output kept per task", func(t *testing.T) {
		t.Parallel()
		// The fixture's .gitignore already has node_modules/.
		f := newWorktreeFixture(t)
		install := "mkdir -p node_modules && pwd > node_modules/marker"
		if runtime.GOOS == "windows" {
			install = `mkdir node_modules && cd > node_modules\marker`
		}
		var mu sync.Mutex
		saw := map[string]string{}
		step := func(_ context.Context, call parCall) types.AgentRun {
			marker := readText(t, filepath.Join(call.cwd, "node_modules", "marker"))
			mu.Lock()
			saw[call.taskID] = marker
			mu.Unlock()
			writeFile(t, filepath.Join(call.cwd, call.taskID+".txt"), "x\n")
			return okRun()
		}
		b := newParBuilder(t, map[string][]parStep{"T1": {step}, "T2": {step}})
		p := parSetup(t, f, parOptions{tasks: laneTasks(), builder: b,
			config: map[string]any{"isolation": map[string]any{"setup": []any{install}}}})
		if s := p.run(t, nil); s.Counts[state.TaskDone] != 2 {
			t.Fatalf("counts = %v", s.Counts)
		}
		// Each lane installed into itself — not a copy or a link of another's.
		if !strings.Contains(saw["T1"], "T1-1") || !strings.Contains(saw["T2"], "T2-1") {
			t.Fatalf("markers = %q", saw)
		}
		ids := []string{}
		for _, ev := range p.journalOf(t, "setup_finished") {
			if id, ok := ev["taskId"].(string); ok {
				ids = append(ids, id)
			}
		}
		slices.Sort(ids)
		if !reflect.DeepEqual(ids, []string{"T1", "T2"}) {
			t.Fatalf("setup_finished tasks = %v", ids)
		}
		expectFile(t, filepath.Join(f.repo, ".kalfa", "runs", "run1", "artifacts", "T1", "1", "setup", "setup-1.stdout.log"), true)
	})

	t.Run("never runs more than `parallel` at once", func(t *testing.T) {
		t.Parallel()
		var mu sync.Mutex
		now, peak := 0, 0
		step := func(_ context.Context, call parCall) types.AgentRun {
			mu.Lock()
			now++
			peak = max(peak, now)
			mu.Unlock()
			// Stays in the builder until another lane joins it, or long
			// enough that one could have: cutting a lane takes git far longer
			// than the TypeScript's 60ms on Windows.
			for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
				mu.Lock()
				joined := now >= 2
				mu.Unlock()
				if joined {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			time.Sleep(60 * time.Millisecond)
			writeFile(t, filepath.Join(call.cwd, call.taskID+".txt"), "x\n")
			mu.Lock()
			now--
			mu.Unlock()
			return okRun()
		}
		script := map[string][]parStep{}
		tasks := []any{}
		for _, id := range []string{"T1", "T2", "T3", "T4"} {
			script[id] = []parStep{step}
			tasks = append(tasks, task(id, id))
		}
		p := parSetup(t, newWorktreeFixture(t), parOptions{tasks: tasks, builder: newParBuilder(t, script)})
		if s := p.run(t, nil); s.Counts[state.TaskDone] != 4 {
			t.Fatalf("counts = %v", s.Counts)
		}
		if peak != 2 {
			t.Fatalf("peak = %d, want 2", peak)
		}
	})

	t.Run("a dependent task waits until its dependency has landed", func(t *testing.T) {
		t.Parallel()
		b := newParBuilder(t, map[string][]parStep{
			"T1": {func(ctx context.Context, call parCall) types.AgentRun {
				time.Sleep(80 * time.Millisecond)
				return writeStep(t, "a.txt", "")(ctx, call)
			}},
			"T2": {writeStep(t, "b.txt", "")},
			"T3": {func(ctx context.Context, call parCall) types.AgentRun {
				// Built on T1's landed work, not beside it.
				if !exists(filepath.Join(call.cwd, "a.txt")) {
					t.Errorf("T3's worktree has no a.txt")
				}
				return writeStep(t, "c.txt", "")(ctx, call)
			}},
		})
		p := parSetup(t, newWorktreeFixture(t), parOptions{builder: b,
			tasks: []any{task("T1", "base"), task("T2", "unrelated"), task("T3", "needs T1", "deps", []any{"T1"})}})
		p.run(t, nil)

		t1Done, t3Start := -1, -1
		for i, e := range p.events.all() {
			if e.Type == "task_done" && eventStr(e, "taskId") == "T1" && t1Done < 0 {
				t1Done = i
			}
			if v, ok := e.Get("task"); e.Type == "task_start" && ok && v.(plan.Task).ID == "T3" {
				t3Start = i
			}
		}
		if t1Done < 0 || t3Start <= t1Done {
			t.Fatalf("T1 done at %d, T3 started at %d", t1Done, t3Start)
		}
		if countPrefix(p.subjects(t), "T3:") != 1 {
			t.Fatalf("T3 did not land: %q", p.subjects(t))
		}
	})
}

// describe('parallel: landing').
func TestParallelLanding(t *testing.T) {
	t.Parallel()

	t.Run("a conflict with work that landed meanwhile fails the attempt and retries on the new tip", func(t *testing.T) {
		t.Parallel()
		events := &laneEvents{}
		t1Done := events.doneSignal("T1")
		t2Started := newSignal()
		b := newParBuilder(t, map[string][]parStep{
			"T1": {func(ctx context.Context, call parCall) types.AgentRun {
				t2Started.wait() // T2 is cut before T1 lands
				return writeStep(t, "shared.txt", "from T1\n")(ctx, call)
			}},
			"T2": {
				func(ctx context.Context, call parCall) types.AgentRun {
					t2Started.fire()
					t1Done.wait()
					return writeStep(t, "shared.txt", "from T2\n")(ctx, call)
				},
				func(ctx context.Context, call parCall) types.AgentRun {
					// The fresh worktree already has T1's version.
					if got := readText(t, filepath.Join(call.cwd, "shared.txt")); got != "from T1\n" {
						t.Errorf("shared.txt in the new cut = %q", got)
					}
					return writeStep(t, "shared.txt", "from T1\nand T2\n")(ctx, call)
				},
			},
		})
		p := parSetup(t, newWorktreeFixture(t), parOptions{tasks: laneTasks(), builder: b, events: events})
		summary := p.run(t, nil)

		if summary.Counts[state.TaskDone] != 2 {
			t.Fatalf("counts = %v", summary.Counts)
		}
		t2 := p.store.Task("T2")
		if len(t2.Attempts) != 2 || !strPtrIs(t2.Attempts[0].Landing, "conflict") || t2.Attempts[0].Outcome != state.OutcomeGateFailed {
			t.Fatalf("T2 attempts = %+v", t2.Attempts)
		}
		// The retry was told whose work it collided with, and where.
		var first, retry parCall
		for _, c := range b.allCalls() {
			if c.taskID == "T2" && c.attempt == 1 {
				first = c
			}
			if c.taskID == "T2" && c.attempt == 2 {
				retry = c
			}
		}
		if !strings.Contains(retry.prompt, "conflicts with T1") || !strings.Contains(retry.prompt, "shared.txt") {
			t.Fatalf("retry prompt:\n%s", retry.prompt)
		}
		// A fresh worktree, not the conflicted one.
		if retry.cwd == first.cwd {
			t.Fatalf("retry ran in the conflicted worktree %s", retry.cwd)
		}
		expectText(t, filepath.Join(p.ws.WorkDir, "shared.txt"), "from T1\nand T2\n")
		if merges := gitIn(t, p.ws.WorkDir, "log", "--merges", "--oneline"); merges != "" {
			t.Fatalf("merges = %q", merges)
		}
		if len(p.journalOf(t, "landing_conflict")) != 1 {
			t.Fatal("no landing_conflict in the journal")
		}
	})

	t.Run("gates that fail on the combined tree revert the landing — never reset — and retry", func(t *testing.T) {
		t.Parallel()
		events := &laneEvents{}
		t1Done := events.doneSignal("T1")
		t2Started := newSignal()
		b := newParBuilder(t, map[string][]parStep{
			"T1": {func(ctx context.Context, call parCall) types.AgentRun {
				t2Started.wait()
				return writeStep(t, "a.txt", "")(ctx, call)
			}},
			"T2": {
				func(ctx context.Context, call parCall) types.AgentRun {
					t2Started.fire()
					t1Done.wait()
					return writeStep(t, "b.txt", "bad\n")(ctx, call)
				},
				writeStep(t, "b.txt", "good\n"),
			},
		})
		// Fails only when T1's a.txt is there AND T2 wrote a bad b.txt: each
		// change passes alone, the combination does not.
		p := parSetup(t, newWorktreeFixture(t), parOptions{tasks: laneTasks(), builder: b, events: events,
			config: map[string]any{"gates": []any{helperGate("combo", "combo")}}})
		summary := p.run(t, nil)

		if summary.Counts[state.TaskDone] != 2 {
			t.Fatalf("counts = %v", summary.Counts)
		}
		t2 := p.store.Task("T2")
		if len(t2.Attempts) != 2 || !strPtrIs(t2.Attempts[0].Landing, "reverted") || t2.Attempts[1].Outcome != state.OutcomePassed {
			t.Fatalf("T2 attempts = %+v", t2.Attempts)
		}
		log := p.subjects(t)
		// Both the bad landing and its revert are in history, then the good
		// one.
		if countPrefix(log, "T2:") != 2 || countPrefix(log, "kalfa: revert T2") != 1 {
			t.Fatalf("log = %q", log)
		}
		// History was only ever added to: T1's commit is still an ancestor.
		gitIn(t, p.ws.WorkDir, "merge-base", "--is-ancestor", *p.store.Task("T1").Commit, "HEAD")
		expectText(t, filepath.Join(p.ws.WorkDir, "b.txt"), "good\n")
		reverted := false
		for _, e := range p.events.all() {
			if e.Type == "landing_failed" && eventStr(e, "kind") == "reverted" {
				reverted = true
			}
		}
		if !reverted {
			t.Fatal("no landing_failed reverted event")
		}
		// The gate output did not ride into a bookkeeping commit.
		if st := gitIn(t, p.ws.WorkDir, "status", "--porcelain"); st != "" {
			t.Fatalf("status = %q", st)
		}
	})

	t.Run("a task that landed alone does not re-run its gates; one rebased over another does", func(t *testing.T) {
		t.Parallel()
		events := &laneEvents{}
		t1Done := events.doneSignal("T1")
		t2Started := newSignal()
		b := newParBuilder(t, map[string][]parStep{
			"T1": {func(ctx context.Context, call parCall) types.AgentRun {
				t2Started.wait()
				return writeStep(t, "a.txt", "")(ctx, call)
			}},
			"T2": {func(ctx context.Context, call parCall) types.AgentRun {
				t2Started.fire()
				t1Done.wait()
				return writeStep(t, "b.txt", "")(ctx, call)
			}},
		})
		p := parSetup(t, newWorktreeFixture(t), parOptions{tasks: laneTasks(), builder: b, events: events,
			config: map[string]any{"gates": []any{gate("ok", "exit 0")}}})
		p.run(t, nil)

		landed := map[string]Event{}
		for _, e := range p.events.all() {
			if e.Type == "landed" {
				landed[eventStr(e, "taskId")] = e
			}
		}
		check := func(id string, over []string, rerun bool) {
			e, ok := landed[id]
			if !ok {
				t.Fatalf("%s never landed", id)
			}
			gotOver, _ := e.Get("over")
			gotRerun, _ := e.Get("gatesRerun")
			if !reflect.DeepEqual(gotOver, over) || gotRerun != rerun {
				t.Fatalf("%s landed over %v, gatesRerun %v", id, gotOver, gotRerun)
			}
		}
		check("T1", []string{}, false)
		check("T2", []string{"T1"}, true)
		if len(p.journalOf(t, "landing_gates")) != 1 {
			t.Fatal("landing_gates is not journalled once")
		}
	})
}

// The gates rerun at a landing keep their outputs apart from the attempt's.
func TestParallelLandingGateOutputs(t *testing.T) {
	t.Parallel()
	events := &laneEvents{}
	t1Done := events.doneSignal("T1")
	t2Started := newSignal()
	b := newParBuilder(t, map[string][]parStep{
		"T1": {func(ctx context.Context, call parCall) types.AgentRun {
			t2Started.wait()
			return writeStep(t, "a.txt", "")(ctx, call)
		}},
		"T2": {func(ctx context.Context, call parCall) types.AgentRun {
			t2Started.fire()
			t1Done.wait()
			return writeStep(t, "b.txt", "")(ctx, call)
		}},
	})
	shots := outputsGate("web/shots", []any{".kalfa-shots/*.png"}, "emit", ".kalfa-shots/a.png", ".kalfa-shots/b.png")
	shots["max_output_files"] = 1
	p := parSetup(t, newWorktreeFixture(t), parOptions{tasks: laneTasks(), builder: b, events: events,
		config: map[string]any{"gates": []any{shots}}})
	if s := p.run(t, nil); s.Counts[state.TaskDone] != 2 {
		t.Fatalf("counts = %v", s.Counts)
	}

	dir := ".kalfa/runs/run1/artifacts/T2/1"
	landed := dir + "/landing-gates/web/shots/outputs/.kalfa-shots/a.png"
	for _, path := range []string{dir + "/gates/web/shots/outputs/.kalfa-shots/a.png", landed} {
		expectText(t, filepath.Join(p.f.repo, filepath.FromSlash(path)), helperOutput)
	}
	journalled := p.journalOf(t, "landing_gates")
	if len(journalled) != 1 {
		t.Fatalf("landing_gates = %v", journalled)
	}
	result := journalled[0]["results"].([]any)[0].(map[string]any)
	if !reflect.DeepEqual(result["outputs"], []any{landed}) ||
		!reflect.DeepEqual(result["skippedOutputs"], []any{".kalfa-shots/b.png"}) {
		t.Fatalf("result = %v", result)
	}
	if evidence := readDecision(t, p.f.repo, dir).Evidence; !slices.Contains(evidence, landed) {
		t.Fatalf("evidence = %q", evidence)
	}
	if files := gitIn(t, p.ws.WorkDir, "log", "--name-only", "--format="); strings.Contains(files, ".png") {
		t.Fatalf("history holds an output: %q", files)
	}
	expectFile(t, filepath.Join(p.ws.WorkDir, ".kalfa-shots"), false)
}

// The gates rerun at a landing keep their server's log apart from the
// attempt's.
func TestParallelLandingServeLog(t *testing.T) {
	t.Parallel()
	events := &laneEvents{}
	t1Done := events.doneSignal("T1")
	t2Started := newSignal()
	b := newParBuilder(t, map[string][]parStep{
		"T1": {func(ctx context.Context, call parCall) types.AgentRun {
			t2Started.wait()
			return writeStep(t, "a.txt", "")(ctx, call)
		}},
		"T2": {func(ctx context.Context, call parCall) types.AgentRun {
			t2Started.fire()
			t1Done.wait()
			return writeStep(t, "b.txt", "")(ctx, call)
		}},
	})
	p := parSetup(t, newWorktreeFixture(t), parOptions{tasks: laneTasks(), builder: b, events: events,
		config: map[string]any{"gates": []any{serveGate("web/smoke", "serve", "{port}")}}})
	if s := p.run(t, nil); s.Counts[state.TaskDone] != 2 {
		t.Fatalf("counts = %v", s.Counts)
	}

	dir := ".kalfa/runs/run1/artifacts/T2/1"
	evidence := readDecision(t, p.f.repo, dir).Evidence
	for _, folder := range []string{"gates", "landing-gates"} {
		path := dir + "/" + folder + "/web/smoke/serve.log"
		if n := strings.Count(readText(t, filepath.Join(p.f.repo, filepath.FromSlash(path))), "serving PORT="); n != 1 {
			t.Errorf("%s holds %d server starts, want 1", path, n)
		}
		if !slices.Contains(evidence, path) {
			t.Errorf("evidence = %q, want %s in it", evidence, path)
		}
	}
}

// describe('parallel: blocked work and bookkeeping').
func TestParallelBlockedWork(t *testing.T) {
	t.Parallel()

	t.Run("commits a blocked task's work to a -blocked branch, not the stash, and the run continues", func(t *testing.T) {
		t.Parallel()
		b := newParBuilder(t, map[string][]parStep{"T1": {writeStep(t, "bad.txt", "")}, "T2": {writeStep(t, "good.txt", "")}})
		p := parSetup(t, newWorktreeFixture(t), parOptions{
			tasks: []any{task("T1", "fails"), task("T2", "fine")}, builder: b, policy: []any{"max_attempts", 1},
			config: map[string]any{"gates": []any{helperGate("no-bad", "absent", "bad.txt")}},
		})
		summary := p.run(t, nil)

		if summary.Counts[state.TaskBlocked] != 1 || summary.Counts[state.TaskDone] != 1 {
			t.Fatalf("counts = %v", summary.Counts)
		}
		t1 := p.store.Task("T1")
		if !strPtrIs(t1.BlockedBranch, "kalfa/run1--T1-blocked") || t1.StashRef != nil {
			t.Fatalf("T1 blockedBranch = %v, stashRef = %v", t1.BlockedBranch, t1.StashRef)
		}
		if stash := gitIn(t, p.f.repo, "stash", "list"); stash != "" {
			t.Fatalf("stash = %q", stash)
		}
		if got := gitIn(t, p.ws.WorkDir, "show", "kalfa/run1--T1-blocked:bad.txt"); got != "x" {
			t.Fatalf("parked bad.txt = %q", got)
		}
		expectFile(t, filepath.Join(p.ws.WorkDir, "bad.txt"), false)
		blocked := readText(t, filepath.Join(p.ws.WorkDir, "BLOCKED.md"))
		if !strings.Contains(blocked, "kalfa/run1--T1-blocked") ||
			!strings.Contains(blocked, "git cherry-pick kalfa/run1..kalfa/run1--T1-blocked") {
			t.Fatalf("BLOCKED.md:\n%s", blocked)
		}
		if board := readText(t, filepath.Join(p.ws.WorkDir, "TASKS.md")); !strings.Contains(board, "kalfa/run1--T1-blocked") {
			t.Fatalf("TASKS.md:\n%s", board)
		}
		if st := gitIn(t, p.ws.WorkDir, "status", "--porcelain"); st != "" {
			t.Fatalf("status = %q", st)
		}
	})

	t.Run("skips a dependent of a blocked task, as one at a time does", func(t *testing.T) {
		t.Parallel()
		b := newParBuilder(t, map[string][]parStep{"T1": {writeStep(t, "bad.txt", "")}, "T2": {writeStep(t, "good.txt", "")}})
		p := parSetup(t, newWorktreeFixture(t), parOptions{
			tasks:   []any{task("T1", "fails"), task("T2", "needs T1", "deps", []any{"T1"})},
			builder: b, policy: []any{"max_attempts", 1},
			config: map[string]any{"gates": []any{helperGate("no-bad", "absent", "bad.txt")}},
		})
		p.run(t, nil)
		if st := p.store.Task("T2").Status; st != state.TaskSkipped {
			t.Fatalf("T2 = %s", st)
		}
	})

	t.Run("never removes a file through a linked ADR directory when a lane lands", func(t *testing.T) {
		t.Parallel()
		// The user's own ADR index, outside the lane. A gate (it runs after the
		// lane's index refresh) swaps the lane's untracked docs/adr for a link to it.
		userAdr := filepath.Join(t.TempDir(), "user-adr")
		userIndex := filepath.Join(userAdr, "README.md")
		writeFile(t, userIndex, "the user's index\n")
		b := newParBuilder(t, map[string][]parStep{"T1": {writeStep(t, "one.txt", "")}})
		p := parSetup(t, newWorktreeFixture(t), parOptions{
			tasks: []any{task("T1", "one")}, builder: b, policy: []any{"max_attempts", 1},
			config: map[string]any{"gates": []any{helperGate("link-adr", "linkadr", userAdr)}},
		})

		_, err := p.runner.Run(context.Background())

		if got := readText(t, userIndex); got != "the user's index\n" {
			t.Fatalf("user's index = %q", got)
		}
		if err == nil || !strings.Contains(err.Error(), "generated path contains a symbolic link") {
			t.Fatalf("Run: %v, want a symbolic link error", err)
		}
	})

	t.Run("gives two tasks that both wrote ADR 0001 different numbers", func(t *testing.T) {
		t.Parallel()
		meet := newBarrier(2)
		record := func(title string) parStep {
			return func(_ context.Context, call parCall) types.AgentRun {
				meet.arrive()
				writeFile(t, filepath.Join(call.cwd, "docs", "adr", "0001-choice.md"),
					"# 0001. "+title+"\n\n- **Status:** accepted\n- **Task:** "+call.taskID+"\n\n## Context\nsee 0001\n")
				writeFile(t, filepath.Join(call.cwd, call.taskID+".txt"), "x\n")
				return okRun()
			}
		}
		// Same file name in both: an add/add conflict, unless renumbered first.
		b := newParBuilder(t, map[string][]parStep{"T1": {record("Use A")}, "T2": {record("Use B")}})
		p := parSetup(t, newWorktreeFixture(t), parOptions{tasks: laneTasks(), builder: b})
		if s := p.run(t, nil); s.Counts[state.TaskDone] != 2 {
			t.Fatalf("counts = %v", s.Counts)
		}
		adrs, err := adr.ReadAdrs(p.ws.WorkDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(adrs) != 2 || adrs[0].Number != 1 || adrs[1].Number != 2 {
			t.Fatalf("adrs = %+v", adrs)
		}
		text := readText(t, filepath.Join(p.ws.WorkDir, "docs", "adr", adrs[1].File))
		if !strings.HasPrefix(text, "# 0002. ") || !strings.Contains(text, "see 0002") {
			t.Fatalf("second record:\n%s", text)
		}
		// The index lists both, and no attempt was lost to a conflict.
		index := readText(t, filepath.Join(p.ws.WorkDir, "docs", "adr", "README.md"))
		if !strings.Contains(index, "0001") || !strings.Contains(index, "0002") {
			t.Fatalf("index:\n%s", index)
		}
		for _, id := range []string{"T1", "T2"} {
			if n := len(p.store.Task(id).Attempts); n != 1 {
				t.Fatalf("%s attempts = %d", id, n)
			}
		}
		if w := p.store.Task("T1").AdrsWritten; w == nil || *w != 1 {
			t.Fatalf("T1 adrsWritten = %v", w)
		}
		if len(p.journalOf(t, "adrs_renumbered")) == 0 {
			t.Fatal("no adrs_renumbered in the journal")
		}
	})
}

// describe('parallel: ADR renumbering with several records in one lane').
func TestParallelAdrRenumbering(t *testing.T) {
	t.Parallel()
	record := func(t *testing.T, cwd, file, body string) {
		writeFile(t, filepath.Join(cwd, "docs", "adr", file), body)
	}

	t.Run("renumbers every record a lane wrote, and its cross-references, without chaining", func(t *testing.T) {
		t.Parallel()
		events := &laneEvents{}
		t1Done := events.doneSignal("T1")
		t2Started := newSignal()
		b := newParBuilder(t, map[string][]parStep{
			"T1": {func(ctx context.Context, call parCall) types.AgentRun {
				t2Started.wait()
				record(t, call.cwd, "0001-a.md", "# 0001. A\n\n- **Status:** accepted\n- **Task:** T1\n")
				return writeStep(t, "t1.txt", "")(ctx, call)
			}},
			"T2": {func(ctx context.Context, call parCall) types.AgentRun {
				t2Started.fire()
				t1Done.wait()
				// Told 0001 for its first decision and 0002 for its second.
				record(t, call.cwd, "0001-b.md", "# 0001. B\n\n- **Status:** accepted\n- **Task:** T2\n\nsee 0002\n")
				record(t, call.cwd, "0002-c.md", "# 0002. C\n\n- **Status:** accepted\n- **Task:** T2\n\nrefines 0001\n")
				return writeStep(t, "t2.txt", "")(ctx, call)
			}},
		})
		p := parSetup(t, newWorktreeFixture(t), parOptions{tasks: laneTasks(), builder: b, events: events})
		if s := p.run(t, nil); s.Counts[state.TaskDone] != 2 {
			t.Fatalf("counts = %v", s.Counts)
		}
		if files := adrFiles(t, p.ws.WorkDir); !reflect.DeepEqual(files, []string{"0001-a.md", "0002-b.md", "0003-c.md"}) {
			t.Fatalf("records = %v", files)
		}
		read := func(file string) string { return readText(t, filepath.Join(p.ws.WorkDir, "docs", "adr", file)) }
		if !strings.HasPrefix(read("0001-a.md"), "# 0001. A") || !strings.HasPrefix(read("0002-b.md"), "# 0002. B") ||
			!strings.Contains(read("0002-b.md"), "see 0003") || !strings.HasPrefix(read("0003-c.md"), "# 0003. C") ||
			!strings.Contains(read("0003-c.md"), "refines 0002") {
			t.Fatalf("records:\n%s\n%s\n%s", read("0001-a.md"), read("0002-b.md"), read("0003-c.md"))
		}
	})

	t.Run("rewrites the lane's references to a renumbered record and records the map", func(t *testing.T) {
		t.Parallel()
		events := &laneEvents{}
		t1Done := events.doneSignal("T1")
		t2Started := newSignal()
		b := newParBuilder(t, map[string][]parStep{
			"T1": {func(ctx context.Context, call parCall) types.AgentRun {
				t2Started.wait()
				record(t, call.cwd, "0001-a.md", "# 0001. A\n\n- **Status:** accepted\n- **Task:** T1\n")
				// T1's own citation of its 0001: on the run branch, not T2's to
				// touch.
				return writeStep(t, "t1.md", "Chose A, see ADR 0001.\n")(ctx, call)
			}},
			"T2": {func(ctx context.Context, call parCall) types.AgentRun {
				t2Started.fire()
				t1Done.wait()
				record(t, call.cwd, "0001-b.md", "# 0001. B\n\n- **Status:** accepted\n- **Task:** T2\n")
				writeStep(t, "src/b.ts", "// Retries are capped (ADR 0001).\nexport const CODE = \"0001\";\n")(ctx, call)
				return writeStep(t, "docs/b.md", "Why: [the choice](adr/0001-b.md).\n")(ctx, call)
			}},
		})
		p := parSetup(t, newWorktreeFixture(t), parOptions{tasks: laneTasks(), builder: b, events: events})
		if s := p.run(t, nil); s.Counts[state.TaskDone] != 2 {
			t.Fatalf("counts = %v", s.Counts)
		}
		if files := adrFiles(t, p.ws.WorkDir); !reflect.DeepEqual(files, []string{"0001-a.md", "0002-b.md"}) {
			t.Fatalf("records = %v", files)
		}
		expectText(t, filepath.Join(p.ws.WorkDir, "src", "b.ts"), "// Retries are capped (ADR 0002).\nexport const CODE = \"0001\";\n")
		expectText(t, filepath.Join(p.ws.WorkDir, "docs", "b.md"), "Why: [the choice](adr/0002-b.md).\n")
		expectText(t, filepath.Join(p.ws.WorkDir, "t1.md"), "Chose A, see ADR 0001.\n")

		events2 := p.journalOf(t, "adrs_renumbered")
		if len(events2) != 1 {
			t.Fatalf("adrs_renumbered = %v", events2)
		}
		ev := events2[0]
		wantMap := []any{map[string]any{"from": "0001-b.md", "to": "0002-b.md"}}
		if ev["taskId"] != "T2" || !reflect.DeepEqual(ev["renumbered"], wantMap) ||
			!reflect.DeepEqual(ev["rewritten"], []any{"docs/b.md", "src/b.ts"}) {
			t.Fatalf("adrs_renumbered = %v", ev)
		}
		decisionOf := func(id string) map[string]any {
			var d map[string]any
			if err := json.Unmarshal([]byte(readText(t, filepath.Join(p.f.repo, ".kalfa", "runs", "run1", "artifacts", id, "1", "decision.json"))), &d); err != nil {
				t.Fatal(err)
			}
			return d
		}
		d := decisionOf("T2")
		if d["outcome"] != "passed" || !reflect.DeepEqual(d["adrsRenumbered"], wantMap) {
			t.Fatalf("T2 decision = %v", d)
		}
		if _, ok := decisionOf("T1")["adrsRenumbered"]; ok {
			t.Fatal("T1's decision has adrsRenumbered")
		}
	})
}

// describe('parallel: cost').
func TestParallelCost(t *testing.T) {
	t.Parallel()
	for _, cap := range []string{"max_run_cost_usd", "max_chain_cost_usd"} {
		t.Run("splits what is left of the "+cap+" budget between the tasks running at once", func(t *testing.T) {
			t.Parallel()
			meet := newBarrier(2)
			step := func(_ context.Context, call parCall) types.AgentRun {
				meet.arrive()
				writeFile(t, filepath.Join(call.cwd, call.taskID+".txt"), "x\n")
				return okCost(1)
			}
			b := newParBuilder(t, map[string][]parStep{"T1": {step}, "T2": {step}})
			p := parSetup(t, newWorktreeFixture(t), parOptions{tasks: laneTasks(), builder: b, policy: []any{cap, 10}})
			p.run(t, nil)

			calls := b.allCalls()
			if len(calls) != 2 {
				t.Fatalf("calls = %d", len(calls))
			}
			// Neither may spend the whole remainder; together they cannot
			// exceed it.
			sum := 0.0
			for _, c := range calls {
				if c.maxBudgetUsd == nil || *c.maxBudgetUsd > 5+1e-9 {
					t.Fatalf("%s budget = %v", c.taskID, c.maxBudgetUsd)
				}
				sum += *c.maxBudgetUsd
			}
			if sum > 10+1e-9 {
				t.Fatalf("budgets sum to %v", sum)
			}
		})
	}
}

// describe('parallel: replanning while another task runs').
func TestParallelReplanWhileAnotherTaskRuns(t *testing.T) {
	t.Parallel()
	revised := newSignal()
	var mu sync.Mutex
	plannerPrompts := []string{}
	revision, err := json.Marshal(map[string]any{
		"summary": "T1 rewritten; T3 builds on T2 instead",
		"tasks": []any{
			map[string]any{"id": "T1b", "title": "possible", "details": "narrower"},
			map[string]any{"id": "T3", "title": "after", "deps": []any{"T2"}},
		},
		"changes": []any{
			map[string]any{"kind": "rewrite", "task": "T1", "into": []any{"T1b"}, "why": "impossible as written"},
			map[string]any{"kind": "remove_dep", "task": "T3", "dep": "T1", "why": "never needed it"},
			map[string]any{"kind": "edit", "task": "T3", "why": "depends on T2 now"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	planner := &funcInvoker{label: "planner", fn: func(prompt string) types.AgentRun {
		mu.Lock()
		plannerPrompts = append(plannerPrompts, prompt)
		mu.Unlock()
		run := okRun()
		run.Text = string(revision)
		return run
	}}
	var t2Calls []parCall
	b := newParBuilder(t, map[string][]parStep{
		"T1": {writeStep(t, "bad.txt", "")},
		"T2": {func(ctx context.Context, call parCall) types.AgentRun {
			mu.Lock()
			t2Calls = append(t2Calls, call)
			mu.Unlock()
			revised.wait() // still running while the planner works
			return writeStep(t, "two.txt", "")(ctx, call)
		}},
		"T1b": {writeStep(t, "one.txt", "")},
		"T3": {func(ctx context.Context, call parCall) types.AgentRun {
			if !exists(filepath.Join(call.cwd, "two.txt")) {
				t.Errorf("T3's worktree has no two.txt")
			}
			return writeStep(t, "three.txt", "")(ctx, call)
		}},
	})
	events := &laneEvents{}
	events.on(func(e Event) {
		if e.Type == "plan_revised" {
			revised.fire()
		}
	})
	p := parSetup(t, newWorktreeFixture(t), parOptions{
		tasks:   []any{task("T1", "impossible"), task("T2", "slow and fine"), task("T3", "after", "deps", []any{"T1"})},
		builder: b, planner: planner, events: events, policy: []any{"max_attempts", 1, "replan", true},
		config: map[string]any{"gates": []any{helperGate("no-bad", "absent", "bad.txt")}},
	})
	summary := p.run(t, nil)

	if len(plannerPrompts) != 1 || !regexp.MustCompile(`Running now, in parallel[^\n]*\nT2`).MatchString(plannerPrompts[0]) {
		t.Fatalf("planner prompts = %q", plannerPrompts)
	}
	if replans := p.store.Run().Replans; len(replans) == 0 || replans[0].Outcome != "revised" {
		t.Fatalf("replans = %+v", replans)
	}
	// The running task was left alone: one call, landed.
	if len(t2Calls) != 1 {
		t.Fatalf("T2 calls = %d", len(t2Calls))
	}
	for _, id := range []string{"T2", "T1b", "T3"} {
		if st := p.store.Task(id).Status; st != state.TaskDone {
			t.Fatalf("%s = %s", id, st)
		}
	}
	if summary.Counts[state.TaskBlocked] != 1 {
		t.Fatalf("counts = %v", summary.Counts)
	}
	if countPrefix(p.subjects(t), "kalfa: replan after T1") == 0 {
		t.Fatalf("log = %q", p.subjects(t))
	}
}

// funcInvoker is an invoker answering every prompt with fn.
type funcInvoker struct {
	label string
	fn    func(prompt string) types.AgentRun
}

func (f *funcInvoker) Provider() string { return "claude" }
func (f *funcInvoker) Label() string    { return f.label }
func (f *funcInvoker) Invoke(_ context.Context, prompt string, _ agents.InvokeOptions) (types.AgentRun, error) {
	return f.fn(prompt), nil
}

// describe('parallel: abort and resume').
func TestParallelAbortAndResume(t *testing.T) {
	t.Parallel()
	f := newWorktreeFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	meet := newBarrier(2)
	first := parSetup(t, f, parOptions{tasks: laneTasks(), builder: newParBuilder(t, map[string][]parStep{
		"T1": {func(ctx context.Context, call parCall) types.AgentRun {
			writeFile(t, filepath.Join(call.cwd, "half-done.txt"), "wip\n")
			meet.arrive()
			cancel()
			time.Sleep(20 * time.Millisecond)
			return types.AgentRun{Ok: false, CostKnown: boolPtr(true), Error: strPtr(fmt.Sprintf("aborted (%v)", ctx.Err() != nil))}
		}},
		"T2": {func(context.Context, parCall) types.AgentRun {
			meet.arrive()
			time.Sleep(20 * time.Millisecond)
			return types.AgentRun{Ok: false, CostKnown: boolPtr(true), Error: strPtr("aborted")}
		}},
	})})

	stopped := first.run(t, ctx)
	if stopped.StoppedEarly != "aborted by user" {
		t.Fatalf("stoppedEarly = %q", stopped.StoppedEarly)
	}
	worktrees := []string{}
	for _, id := range []string{"T1", "T2"} {
		rec := first.store.Task(id)
		if rec.Status != state.TaskRunning || rec.Worktree == nil {
			t.Fatalf("%s = %s, worktree %v", id, rec.Status, rec.Worktree)
		}
		expectFile(t, *rec.Worktree, true)
		worktrees = append(worktrees, *rec.Worktree)
	}
	// Not blocked, not parked, not replanned: interrupted.
	if first.store.Task("T1").BlockedBranch != nil {
		t.Fatal("T1 was parked as blocked")
	}
	if n := len(first.journalOf(t, "task_interrupted")); n != 2 {
		t.Fatalf("task_interrupted = %d", n)
	}
	for _, ev := range first.journalOf(t, "task_interrupted") {
		if !slices.Contains(worktrees, ev["worktree"].(string)) {
			t.Fatalf("task_interrupted = %v", ev)
		}
	}
	// And nothing reports that as a clean finish.
	if stopped.Counts[state.TaskRunning] != 2 {
		t.Fatalf("counts = %v", stopped.Counts)
	}
	if board := readText(t, filepath.Join(first.ws.WorkDir, "TASKS.md")); !strings.Contains(board, "kalfa run --run-id run1") {
		t.Fatalf("TASKS.md:\n%s", board)
	}

	b := newParBuilder(t, map[string][]parStep{
		"T1": {func(ctx context.Context, call parCall) types.AgentRun {
			// A fresh cut from the tip, not the interrupted lane.
			if exists(filepath.Join(call.cwd, "half-done.txt")) {
				t.Errorf("the restarted T1 sees half-done.txt")
			}
			return writeStep(t, "a.txt", "")(ctx, call)
		}},
		"T2": {writeStep(t, "b.txt", "")},
	})
	second := parSetup(t, f, parOptions{tasks: laneTasks(), builder: b, recordedPath: first.ws.WorkDir})
	summary := second.run(t, nil)

	if summary.Counts[state.TaskDone] != 2 {
		t.Fatalf("counts = %v", summary.Counts)
	}
	restarted := []string{}
	for _, ev := range second.journalOf(t, "task_restarted") {
		restarted = append(restarted, ev["taskId"].(string))
	}
	slices.Sort(restarted)
	if !reflect.DeepEqual(restarted, []string{"T1", "T2"}) {
		t.Fatalf("task_restarted = %v", restarted)
	}
	called := []string{}
	for _, c := range b.allCalls() {
		called = append(called, c.taskID)
	}
	slices.Sort(called)
	if !reflect.DeepEqual(called, []string{"T1", "T2"}) {
		t.Fatalf("calls = %v", called)
	}
	// The half-done work is kept on a branch, not on the run branch.
	if got := gitIn(t, second.ws.WorkDir, "show", "kalfa/run1--T1-interrupted:half-done.txt"); got != "wip" {
		t.Fatalf("parked half-done.txt = %q", got)
	}
	expectFile(t, filepath.Join(second.ws.WorkDir, "half-done.txt"), false)
}

// describe('parallel: configuration and display'): a resumed in-place run
// runs one at a time, whatever the config says, and the journal says so.
func TestParallelInPlaceRunsOneAtATime(t *testing.T) {
	t.Parallel()
	repo := newRunnerRepo(t)
	h := harness(t, repo, map[string]any{"policy": policy("parallel", 3)}, []any{task("T1", "a"), task("T2", "b")},
		newStub(writes(t, repo, "a.txt", "a\n"), writes(t, repo, "b.txt", "b\n")))
	if s := h.run(t); s.Counts[state.TaskDone] != 2 {
		t.Fatalf("counts = %v", s.Counts)
	}
	if firstEvent(t, repo, "parallel_unavailable") == nil {
		t.Fatal("no parallel_unavailable in the journal")
	}
	if h.store.Run().Parallel != nil {
		t.Fatalf("parallel recorded for an in-place run: %v", *h.store.Run().Parallel)
	}
}

// Go-only, the contract of ADR 0313 through the real Runner: two lanes
// share the run's one pool of gate slots, so with gate_slots 1 their heavy
// gates never overlap, and the lane that waited says so in the journal.
func TestParallelGateSlotsSerialiseHeavyGates(t *testing.T) {
	t.Parallel()
	probeDir := t.TempDir()
	meet := newBarrier(2)
	step := func(_ context.Context, call parCall) types.AgentRun {
		// Both builders finish together, so both lanes want the gate at once.
		meet.arrive()
		writeFile(t, filepath.Join(call.cwd, call.taskID+".txt"), "x\n")
		return okRun()
	}
	b := newParBuilder(t, map[string][]parStep{"T1": {step}, "T2": {step}})
	p := parSetup(t, newWorktreeFixture(t), parOptions{tasks: laneTasks(), builder: b, policy: []any{"gate_slots", 1},
		config: map[string]any{"gates": []any{helperGate("heavy", "probe", probeDir)}}})
	if s := p.run(t, nil); s.Counts[state.TaskDone] != 2 {
		t.Fatalf("counts = %v", s.Counts)
	}
	entries, err := os.ReadDir(probeDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "overlap-") {
			t.Fatalf("two heavy gates ran at once: %s", e.Name())
		}
	}
	if len(p.journalOf(t, "gate_slot_wait")) == 0 {
		t.Fatal("no lane waited for the gate slot")
	}
	acquired := p.journalOf(t, "gate_slot_acquired")
	if len(acquired) == 0 || acquired[0]["acquired"] != true {
		t.Fatalf("gate_slot_acquired = %v", acquired)
	}
	for _, ev := range p.journalOf(t, "command_started") {
		if ev["phase"] == "gate" && ev["name"] == "heavy" {
			return
		}
	}
	t.Fatal("no heavy gate started")
}

// Go-only, ADR 0314 through the real Runner: with free memory below the
// floor, the first lane starts at once and the second waits, journalled,
// until memory recovers. The run samples the machine into machine.json.
func TestParallelSecondLaneWaitsForMemory(t *testing.T) {
	t.Parallel()
	probe := &fakeProbe{load: lowMemory}
	var p parRun
	freed := newSignal()
	step := func(_ context.Context, call parCall) types.AgentRun {
		// The admitted lane gets here first: it holds until the other lane's
		// wait is in the journal, then frees the memory. The held lane gets
		// here only after that.
		select {
		case <-freed.ch:
		default:
			deadline := time.Now().Add(15 * time.Second)
			for {
				waits, _ := journal.LoadWaits(filepath.Join(p.f.repo, ".kalfa", "journal.jsonl"), "run1")
				if len(waits) > 0 {
					break
				}
				if time.Now().After(deadline) {
					return types.AgentRun{Ok: false, CostKnown: boolPtr(true), Error: strPtr("no lane waited for memory")}
				}
				time.Sleep(5 * time.Millisecond)
			}
			probe.set(roomy)
			freed.fire()
		}
		writeFile(t, filepath.Join(call.cwd, call.taskID+".txt"), "x\n")
		return okRun()
	}
	b := newParBuilder(t, map[string][]parStep{"T1": {step}, "T2": {step}})
	p = parSetup(t, newWorktreeFixture(t), parOptions{tasks: laneTasks(), builder: b, probe: probe})
	if s := p.run(t, nil); s.Counts[state.TaskDone] != 2 {
		t.Fatalf("counts = %v", s.Counts)
	}

	waits := p.journalOf(t, "load_wait")
	if len(waits) != 1 || waits[0]["kind"] != "lane" || waits[0]["reason"] != "free memory 900 MB is below 4000 MB" {
		t.Fatalf("load_wait = %v", waits)
	}
	admitted := p.journalOf(t, "load_admitted")
	if len(admitted) != 1 || admitted[0]["admitted"] != true || admitted[0]["taskId"] != waits[0]["taskId"] {
		t.Fatalf("load_admitted = %v", admitted)
	}
	// The held lane started its builder only after it was admitted.
	calls := b.allCalls()
	if len(calls) != 2 || calls[1].taskID != waits[0]["taskId"] {
		t.Fatalf("calls = %v, held %v", calls, waits[0]["taskId"])
	}
	var report machineReport
	if err := json.Unmarshal([]byte(readText(t, filepath.Join(p.f.repo, ".kalfa", "runs", "run1", "artifacts", "machine.json"))), &report); err != nil {
		t.Fatal(err)
	}
	if report.RunID != "run1" || len(report.Samples) == 0 || report.Peak == nil {
		t.Fatalf("machine.json = %+v", report)
	}
}

// Go-only, ADR 0328: in a lane, work whose gates passed and whose review
// stopped at its budget lands on the run branch, reported as unreviewed.
func TestParallelUnreviewedWorkLands(t *testing.T) {
	t.Parallel()
	b := newParBuilder(t, map[string][]parStep{"T1": {func(ctx context.Context, call parCall) types.AgentRun {
		writeStep(t, "work.txt", "")(ctx, call)
		return okCost(7)
	}}})
	message := "codex killed: estimated cost passed the budget"
	reviewer := &funcInvoker{label: "reviewer", fn: func(string) types.AgentRun {
		return types.AgentRun{Ok: false, CostUsd: 3, CostKnown: boolPtr(true), DurationMs: 1,
			BudgetExceeded: boolPtr(true), Error: &message}
	}}
	p := parSetup(t, newWorktreeFixture(t), parOptions{tasks: []any{task("T1", "only")}, builder: b, reviewer: reviewer,
		policy: []any{"review", true, "max_task_cost_usd", 10, "max_attempts", 1},
		config: map[string]any{
			"gates":  []any{gate("ok", "exit 0")},
			"agents": map[string]any{"builder": map[string]any{"provider": "claude"}, "reviewer": map[string]any{"provider": "codex"}},
		}})
	p.run(t, nil)

	rec := p.store.Task("T1")
	if rec.Status != state.TaskDone || rec.Commit == nil {
		t.Fatalf("T1 = %s, commit %v", rec.Status, rec.Commit)
	}
	if len(rec.Attempts) != 1 || !strPtrIs(rec.Attempts[0].StoppedBy, "review_budget") || rec.Attempts[0].Outcome != state.OutcomePassed {
		t.Fatalf("attempts = %+v", rec.Attempts)
	}
	// On the run branch, not left behind in the discarded lane.
	expectFile(t, filepath.Join(p.ws.WorkDir, "work.txt"), true)
	unaffordable := p.journalOf(t, "review_unaffordable")
	if len(unaffordable) != 1 || !strings.HasPrefix(unaffordable[0]["reason"].(string), "landed unreviewed: the review reached its budget") {
		t.Fatalf("review_unaffordable = %v", unaffordable)
	}
	if len(p.journalOf(t, "task_landed")) != 1 {
		t.Fatal("no task_landed")
	}
}
