package runner

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/singoesdeep/kalfa/internal/adr"
	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/prompts"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// Tasks that make a product instead of code, through the real Runner and real
// git, with every agent and every CLI probe stubbed.

// agentStep is one invocation of a productAgent; n counts from 1.
type agentStep func(n int, prompt string, opts agents.InvokeOptions) types.AgentRun

// productAgent is a stub that keeps the prompts and options it was given.
type productAgent struct {
	label string
	// provider is claude when empty.
	provider string
	step     agentStep
	mu       sync.Mutex
	prompts  []string
	opts     []agents.InvokeOptions
}

func (a *productAgent) Provider() string {
	if a.provider == "" {
		return "claude"
	}
	return a.provider
}
func (a *productAgent) Label() string { return a.label }
func (a *productAgent) Invoke(_ context.Context, prompt string, opts agents.InvokeOptions) (types.AgentRun, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.prompts = append(a.prompts, prompt)
	a.opts = append(a.opts, opts)
	return a.step(len(a.prompts), prompt, opts), nil
}

func (a *productAgent) calls() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.prompts)
}

// puts writes files, given as path and content in turn, into the working
// directory of the call.
func puts(t *testing.T, files ...string) agentStep {
	return func(_ int, _ string, opts agents.InvokeOptions) types.AgentRun {
		for i := 0; i+1 < len(files); i += 2 {
			writeFile(t, filepath.Join(opts.Cwd, filepath.FromSlash(files[i])), files[i+1])
		}
		return okRun()
	}
}

// inTurn runs one step per invocation, the last one repeating.
func inTurn(steps ...agentStep) agentStep {
	return func(n int, prompt string, opts agents.InvokeOptions) types.AgentRun {
		return steps[min(n, len(steps))-1](n, prompt, opts)
	}
}

// says is a reviewer's verdict on the only criterion of a task.
func says(verdict, saw string, files ...string) agentStep {
	return func(int, string, agents.InvokeOptions) types.AgentRun {
		text, _ := json.Marshal(map[string]any{
			"criteria": []any{map[string]any{"criterion": 1, "verdict": verdict, "saw": saw, "files": files}},
			"findings": []any{},
		})
		run := okRun()
		run.Text, run.CostUsd = string(text), 0.02
		return run
	}
}

// probeStub stands in for the CLIs: both work, and codex draws and sees.
type probeStub struct {
	// help is what `codex --help` prints; empty makes it fail.
	help  string
	mu    sync.Mutex
	calls []string
}

func (p *probeStub) probe(_ context.Context, binary string, args ...string) (string, error) {
	command := strings.Join(append([]string{binary}, args...), " ")
	p.mu.Lock()
	p.calls = append(p.calls, command)
	p.mu.Unlock()
	switch command {
	case "claude --version", "codex --version":
		return "1.2.3\n", nil
	case "codex exec --help":
		return "  -i, --image <FILE>...\n", nil
	case "codex features list":
		return "image_generation  stable  true\n", nil
	}
	if command == "codex --help" && p.help != "" {
		return p.help, nil
	}
	return "", errors.New("unexpected probe " + command)
}

type productSetup struct {
	tasks []any
	// Over the default: builder claude, reviewer codex.
	agents map[string]any
	gates  []any
	policy []any
	// By the role the runner asks for.
	stubs map[string]*productAgent
}

type productHarness struct {
	repo    string
	runner  *Runner
	store   *state.StateStore
	journal *journal.Journal
	probe   *probeStub
}

func newProductHarness(t *testing.T, repo string, s productSetup) productHarness {
	t.Helper()
	over := withReviewer(map[string]any{"policy": policy(append([]any{"review", true, "replan", false}, s.policy...)...)})
	if s.agents != nil {
		over["agents"] = s.agents
	}
	if s.gates != nil {
		over["gates"] = s.gates
	}
	p, issues := plan.ParsePlan(map[string]any{"version": 1, "goal": "test", "tasks": s.tasks})
	if len(issues) > 0 {
		t.Fatalf("plan: %s", validation.FormatValidationErrors(issues))
	}
	store, err := state.NewStateStore(repo, "testrun", "plan.json", "", state.StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	j, err := journal.New(repo, "testrun", "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	artifacts, err := state.NewArtifactStore(repo, "testrun", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	probe := &probeStub{}
	r := New(Options{
		Cwd: repo, Config: mustConfig(t, over), Plan: p, PlanPath: "plan.json", RunID: "testrun",
		Store: store, Journal: j, Artifacts: artifacts, CapabilityProbe: probe.probe,
		MakeInvoker: func(role string) agents.Invoker {
			if stub := s.stubs[role]; stub != nil {
				return stub
			}
			return &productAgent{label: role, step: func(int, string, agents.InvokeOptions) types.AgentRun {
				t.Errorf("the %s was invoked", role)
				return types.AgentRun{}
			}}
		},
	})
	return productHarness{repo: repo, runner: r, store: store, journal: j, probe: probe}
}

func (h productHarness) run(t *testing.T) RunSummary {
	t.Helper()
	summary, err := h.runner.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return summary
}

func (h productHarness) expect(t *testing.T, id string, status state.TaskStatus, attempts int) *state.TaskRecord {
	t.Helper()
	rec := h.store.Task(id)
	if rec.Status != status || len(rec.Attempts) != attempts {
		t.Fatalf("%s = %q after %d attempt(s) (reason %q), want %q after %d", id, rec.Status, len(rec.Attempts),
			deref(rec.Reason), status, attempts)
	}
	return rec
}

// committed is every path any commit of the run's branch touches.
func committed(t *testing.T, repo string) []string {
	t.Helper()
	return lines(gitIn(t, repo, "log", "--name-only", "--format="))
}

func commitFiles(t *testing.T, dir string, rec *state.TaskRecord) []string {
	t.Helper()
	if rec.Commit == nil {
		t.Fatalf("%s has no commit", rec.ID)
	}
	return lines(gitIn(t, dir, "show", "--name-only", "--format=", *rec.Commit))
}

func expectContains(t *testing.T, what, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Fatalf("%s lacks %q:\n%s", what, w, got)
		}
	}
}

func documentTask(kv ...any) map[string]any {
	return task("T1", "handbook", append([]any{"kind", "document", "output", "docs/ops.md",
		"criteria", []any{"a newcomer can follow it"}}, kv...)...)
}

func assetTask(id, title string) map[string]any {
	return task(id, title, "kind", "asset", "output", "img/icon.png", "size", "64x32", "criteria", []any{"it reads as a hammer"})
}

// drawing has an artist that can make images and a reviewer that can see.
func drawing() map[string]any {
	return map[string]any{
		"builder":  map[string]any{"provider": "claude", "model": "b"},
		"reviewer": map[string]any{"provider": "claude", "model": "r"},
		"artist":   map[string]any{"provider": "codex"},
	}
}

func TestProductDocumentIsReviewedAndLands(t *testing.T) {
	t.Parallel()
	repo := newRunnerRepo(t)
	builder := &productAgent{label: "claude:maker", step: puts(t, "docs/ops.md", "# Ops\n\n## Rolling back\n\nDo it.\n")}
	reviewer := &productAgent{label: "codex:judge", step: says("met", "clear steps", "docs/ops.md")}
	h := newProductHarness(t, repo, productSetup{
		tasks: []any{documentTask("headings", []any{"Rolling back"})},
		stubs: map[string]*productAgent{"builder": builder, "reviewer": reviewer},
	})
	h.run(t)

	check := func(rec *state.TaskRecord) {
		t.Helper()
		if deref(rec.Kind) != "document" || deref(rec.Checked) != "reviewed, not tested" ||
			!reflect.DeepEqual(rec.Products, []string{"docs/ops.md"}) || deref(rec.Attempts[0].Producer) != "claude:maker" {
			t.Fatalf("record = %+v", rec)
		}
		want := types.CriterionVerdict{Criterion: "a newcomer can follow it", Verdict: "met", Saw: "clear steps", Files: []string{"docs/ops.md"}}
		if len(rec.Criteria) != 1 || !reflect.DeepEqual(rec.Criteria[0].CriterionVerdict, want) {
			t.Fatalf("criteria = %+v", rec.Criteria)
		}
	}
	rec := h.expect(t, "T1", state.TaskDone, 1)
	check(rec)
	for _, file := range commitFiles(t, repo, rec) {
		if file != "docs/ops.md" && !isBookkeeping(file) {
			t.Errorf("the commit holds %s", file)
		}
	}
	// What a resume reads back.
	again, err := state.NewStateStore(repo, "testrun", "plan.json", "", state.StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	check(again.Task("T1"))

	if strings.Contains(builder.prompts[0], "## Recording decisions") {
		t.Error("the prompt asks for decision records")
	}
	expectContains(t, "the review prompt", reviewer.prompts[0], "a newcomer can follow it", "docs/ops.md")
	routed := false
	for _, e := range h.journal.Read() {
		if e["type"] == "attempt_start" {
			routed = e["producer"] == "claude:maker" && e["producerRole"] == "builder" && e["reviewer"] == "codex:judge"
		}
	}
	if !routed {
		t.Error("the choice of agents is not on the attempt's event")
	}
	for _, name := range []string{"review.request.json", "review.raw.txt", "review.findings.json"} {
		if !existsIn(repo, deref(rec.Attempts[0].ArtifactsDir)+"/"+name) {
			t.Errorf("no artifact %s", name)
		}
	}
	if len(h.probe.calls) == 0 {
		t.Error("nothing was detected")
	}
}

func TestProductStrayFilesFailTheAttempt(t *testing.T) {
	t.Parallel()
	repo := newRunnerRepo(t)
	builder := &productAgent{label: "b", step: inTurn(
		func(n int, prompt string, opts agents.InvokeOptions) types.AgentRun {
			puts(t, "docs/adr/0001-why.md", "# 0001. Why\n", "notes.txt", "x\n")(n, prompt, opts)
			// A file moved into the output is a deletion outside it.
			gitIn(t, opts.Cwd, "mv", "seed.txt", "docs/ops.md")
			return okRun()
		},
		func(n int, prompt string, opts agents.InvokeOptions) types.AgentRun {
			_ = os.Remove(filepath.Join(opts.Cwd, "docs", "adr", "0001-why.md"))
			_ = os.Remove(filepath.Join(opts.Cwd, "notes.txt"))
			return puts(t, "seed.txt", "seed\n", "docs/ops.md", "better\n")(n, prompt, opts)
		})}
	reviewer := &productAgent{label: "r", step: says("met", "fine", "docs/ops.md")}
	h := newProductHarness(t, repo, productSetup{tasks: []any{documentTask()},
		stubs: map[string]*productAgent{"builder": builder, "reviewer": reviewer}})
	h.run(t)
	h.expect(t, "T1", state.TaskDone, 2)
	expectContains(t, "the retry prompt", builder.prompts[1], "- docs/adr/0001-why.md", "- notes.txt", "- seed.txt")
	if reviewer.calls() != 1 {
		t.Errorf("reviews = %d, want 1", reviewer.calls())
	}
	for _, file := range committed(t, repo) {
		if file == "notes.txt" || file == "docs/adr/0001-why.md" {
			t.Errorf("%s was committed", file)
		}
	}
}

func TestProductAbandonedWorkIsInNoCommit(t *testing.T) {
	t.Parallel()
	repo := newRunnerRepo(t)
	h := newProductHarness(t, repo, productSetup{tasks: []any{documentTask()},
		policy: []any{"max_attempts", 1, "stash_failed_work", false},
		stubs:  map[string]*productAgent{"builder": {label: "b", step: puts(t, "docs/ops.md", "x\n", "notes.txt", "x\n")}}})
	h.run(t)
	h.expect(t, "T1", state.TaskBlocked, 1)
	for _, file := range committed(t, repo) {
		if file == "notes.txt" || file == "docs/ops.md" {
			t.Errorf("%s was committed", file)
		}
	}
}

func link(t *testing.T, target, name string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", name, target).CombinedOutput(); err != nil {
			t.Fatalf("mklink: %v %s", err, out)
		}
		return
	}
	if err := os.Symlink(target, name); err != nil {
		t.Fatal(err)
	}
}

func TestProductChecks(t *testing.T) {
	t.Parallel()
	outside := t.TempDir()
	document := documentTask("headings", []any{"Limits"})
	design := task("T1", "page", "kind", "design", "output", "web", "criteria", []any{"three panes"})
	for name, c := range map[string]struct {
		task  map[string]any
		step  agentStep
		gates []any
		want  string
	}{
		"nothing made":  {document, puts(t), nil, "The product is missing"},
		"empty file":    {document, puts(t, "docs/ops.md", ""), nil, "no file with anything in it"},
		"ignored":       {document, puts(t, "docs/ops.md", "# Limits\n", ".git/info/exclude", "docs/\n.kalfa/\n"), nil, "git ignores these files"},
		"directory":     {document, puts(t, "docs/ops.md/a.md", "# Limits\n"), nil, "is a directory"},
		"heading":       {document, puts(t, "docs/ops.md", "Limits\n\n```\n# Limits\n```\n"), nil, "lacks these headings"},
		"no screenshot": {design, puts(t, "web/index.html", "<p>\n"), nil, "There is no screenshot to look at"},
		"gate writes": {document, puts(t, "docs/ops.md", "Limits\n===\n"), []any{helperGate("g", "emit", "junk.bin")},
			"appeared while the gates ran"},
		"linked output": {document, func(_ int, _ string, opts agents.InvokeOptions) types.AgentRun {
			_ = os.RemoveAll(filepath.Join(opts.Cwd, "docs"))
			link(t, outside, filepath.Join(opts.Cwd, "docs"))
			writeFile(t, filepath.Join(outside, "ops.md"), "# Limits\n")
			return okRun()
		}, nil, "symbolic link"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo := newRunnerRepo(t)
			h := newProductHarness(t, repo, productSetup{tasks: []any{c.task}, gates: c.gates, policy: []any{"max_attempts", 1},
				stubs: map[string]*productAgent{"builder": {label: "b", step: c.step}}})
			// The checks alone: a link may be more than git can stash.
			r := h.runner
			r.ctx = context.Background()
			ctx := newTaskContext(repo)
			tk := r.plan.Tasks[0]
			if name != "linked output" {
				h.run(t)
				h.expect(t, "T1", state.TaskBlocked, 1)
				expectContains(t, "BLOCKED.md", readText(t, filepath.Join(repo, "BLOCKED.md")), c.want)
				return
			}
			p, refusal, err := r.startProduct(tk, ctx)
			if err != nil || refusal != "" || p.refusesOutput(repo, 1) != "" {
				t.Fatalf("startProduct: %q, %v", refusal, err)
			}
			c.step(1, "", agents.InvokeOptions{Cwd: repo})
			problem, err := r.checkProduct(ctx, p, false, nil)
			if err != nil {
				t.Fatal(err)
			}
			expectContains(t, "the problem", problem, c.want)
			expectContains(t, "the refusal", p.refusesOutput(repo, 1), c.want)
			if p.refusesOutput(repo, 2) != "" {
				t.Error("the agent may not repair its own link")
			}
		})
	}
}

func TestProductImages(t *testing.T) {
	t.Parallel()
	t.Run("a reviewer that cannot see blocks the task before anything is made", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		writeFile(t, filepath.Join(repo, "img", "icon.png"), helperOutput)
		blind := drawing()
		blind["builder"].(map[string]any)["capabilities"] = []any{}
		blind["reviewer"].(map[string]any)["capabilities"] = []any{}
		h := newProductHarness(t, repo, productSetup{tasks: []any{assetTask("T1", "icon"), task("T2", "code")}, agents: blind,
			stubs: map[string]*productAgent{
				"builder":  {label: "b", step: puts(t, "a.txt", "x\n")},
				"reviewer": {label: "r", step: func(int, string, agents.InvokeOptions) types.AgentRun { return cleanReview() }},
			}})
		h.run(t)
		rec := h.expect(t, "T1", state.TaskBlocked, 0)
		expectContains(t, "reason", deref(rec.Reason), "reviewer cannot see images")
		// The run goes on.
		h.expect(t, "T2", state.TaskDone, 1)
	})

	t.Run("the review itself refuses images its reviewer cannot see", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := newProductHarness(t, repo, productSetup{tasks: []any{assetTask("T1", "icon")}, agents: drawing()})
		h.runner.ctx = context.Background()
		h.runner.providerWait = h.runner.newProviderWait(h.runner.ctx)
		ctx := newTaskContext(repo)
		p, refusal, err := h.runner.startProduct(h.runner.plan.Tasks[0], ctx)
		if err != nil || refusal != "" {
			t.Fatalf("%q, %v", refusal, err)
		}
		writeFile(t, filepath.Join(repo, "img", "icon.png"), helperOutput)
		if problem, err := h.runner.checkProduct(ctx, p, true, nil); err != nil || problem != "" {
			t.Fatalf("%q, %v", problem, err)
		}
		p.choice.ReviewerSees = false
		evidence := []string{}
		rv, err := h.runner.invokeReview(reviewCall{ctx: ctx, task: p.task, attempt: 1, reviewer: p.reviewer, product: p, evidence: &evidence})
		if err != nil {
			t.Fatal(err)
		}
		_, block, err := h.runner.judgeProduct(ctx, p.task, 1, p, rv, nil, func(state.AttemptOutcome, attemptExtra) error { return nil })
		if err != nil || block != "reviewer cannot see images" {
			t.Fatalf("block = %q, %v", block, err)
		}
	})

	t.Run("a design is judged by the screenshot a gate declared", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		reviewer := &productAgent{label: "r"}
		reviewer.step = func(n int, prompt string, opts agents.InvokeOptions) types.AgentRun {
			if len(opts.Images) != 1 || !filepath.IsAbs(opts.Images[0]) || !exists(opts.Images[0]) {
				t.Errorf("images = %v", opts.Images)
				return types.AgentRun{}
			}
			return says("met", "three panes", filepath.ToSlash(opts.Images[0]))(n, prompt, opts)
		}
		h := newProductHarness(t, repo, productSetup{
			tasks: []any{task("T1", "page", "kind", "design", "output", "web/", "criteria", []any{"three panes"})},
			gates: []any{outputsGate("shot", []any{"shots/*.png"}, "emit", "shots/a.png")},
			stubs: map[string]*productAgent{"builder": {label: "b", step: puts(t, "web/index.html", "<p>\n")}, "reviewer": reviewer},
		})
		h.run(t)
		rec := h.expect(t, "T1", state.TaskDone, 1)
		if !reflect.DeepEqual(rec.Products, []string{"web/index.html"}) {
			t.Errorf("products = %v", rec.Products)
		}
	})

	t.Run("gate screenshots are named and come before the product's own files", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		reviewer := &productAgent{label: "r", step: says("met", "three panes", "web/logo.png")}
		h := newProductHarness(t, repo, productSetup{
			tasks: []any{task("T1", "page", "kind", "design", "output", "web/", "criteria", []any{"three panes"})},
			gates: []any{outputsGate("screens", []any{"shots/*"}, "emit", "shots/review.png", "shots/log.txt")},
			stubs: map[string]*productAgent{
				"builder":  {label: "b", step: puts(t, "web/index.html", "<p>\n", "web/logo.png", helperOutput)},
				"reviewer": reviewer,
			},
		})
		h.run(t)
		rec := h.expect(t, "T1", state.TaskDone, 1)
		if !reflect.DeepEqual(rec.Products, []string{"web/index.html", "web/logo.png"}) {
			t.Errorf("products = %v", rec.Products)
		}
		images := reviewer.opts[0].Images
		if len(images) != 2 || filepath.Base(images[0]) != "review.png" || filepath.Base(images[1]) != "logo.png" {
			t.Fatalf("images = %v", images)
		}
		shot := filepath.ToSlash(images[0])
		expectContains(t, "the review prompt", reviewer.prompts[0],
			"- `"+shot+"` (image; screenshot of page \"review\", from gate \"screens\")\n- `web/index.html`\n- `web/logo.png` (image)\n")
		if n := strings.Count(reviewer.prompts[0], shot); n != 1 {
			t.Errorf("the screenshot is listed %d times", n)
		}
		if strings.Contains(reviewer.prompts[0], "log.txt") {
			t.Error("the reviewer was given an output that is no image")
		}
	})

	t.Run("a gate output that is gone is not given, and without an image the attempt fails", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := newProductHarness(t, repo, productSetup{
			tasks: []any{task("T1", "page", "kind", "design", "output", "web/", "criteria", []any{"three panes"})}})
		h.runner.ctx = context.Background()
		ctx := newTaskContext(repo)
		p, refusal, err := h.runner.startProduct(h.runner.plan.Tasks[0], ctx)
		if err != nil || refusal != "" {
			t.Fatalf("%q, %v", refusal, err)
		}
		writeFile(t, filepath.Join(repo, "web", "index.html"), "<p>\n")
		writeFile(t, filepath.Join(repo, ".kalfa", "shots", "here.png"), helperOutput)
		results := []types.GateResult{{Name: "screens", Outputs: []string{".kalfa/shots/gone.png", ".kalfa/shots/here.png"}}}
		if problem, err := h.runner.checkProduct(ctx, p, true, results); err != nil || problem != "" {
			t.Fatalf("%q, %v", problem, err)
		}
		here := filepath.Join(repo, ".kalfa", "shots", "here.png")
		if !reflect.DeepEqual(p.reviewed, []string{here, "web/index.html"}) ||
			!reflect.DeepEqual(p.screenshots, []prompts.Screenshot{{Gate: "screens", Page: "here", Path: filepath.ToSlash(here)}}) {
			t.Errorf("reviewed %q, screenshots %+v", p.reviewed, p.screenshots)
		}
		results[0].Outputs = results[0].Outputs[:1]
		problem, err := h.runner.checkProduct(ctx, p, true, results)
		if err != nil || !strings.Contains(problem, "There is no screenshot to look at") {
			t.Errorf("%q, %v", problem, err)
		}
	})
}

func TestProductVerdicts(t *testing.T) {
	t.Parallel()
	t.Run("cannot tell blocks at once", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := newProductHarness(t, repo, productSetup{tasks: []any{documentTask()}, policy: []any{"max_attempts", 3},
			stubs: map[string]*productAgent{
				"builder":  {label: "b", step: puts(t, "docs/ops.md", "x\n")},
				"reviewer": {label: "r", step: says("cannot tell", "half of it is in a language I cannot read", "docs/ops.md")},
			}})
		h.run(t)
		rec := h.expect(t, "T1", state.TaskBlocked, 1)
		expectContains(t, "reason", deref(rec.Reason), "cannot tell", "half of it is in a language")
		if rec.Checked != nil || rec.Products != nil || len(rec.Criteria) != 1 {
			t.Errorf("record = %+v", rec)
		}
	})
	t.Run("not met is retried with what the reviewer saw", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		builder := &productAgent{label: "b", step: inTurn(puts(t, "docs/ops.md", "x\n"), puts(t, "docs/ops.md", "y\n"))}
		h := newProductHarness(t, repo, productSetup{tasks: []any{documentTask()},
			stubs: map[string]*productAgent{"builder": builder,
				"reviewer": {label: "r", step: inTurn(says("not met", "step 3 names no command", "docs/ops.md"), says("met", "ok", "docs/ops.md"))},
			}})
		h.run(t)
		rec := h.expect(t, "T1", state.TaskDone, 2)
		expectContains(t, "the retry prompt", builder.prompts[1], "step 3 names no command")
		if rec.Criteria[0].Verdict != "met" {
			t.Errorf("criteria = %+v", rec.Criteria)
		}
	})
}

// Every way a build task may land without a review that passed.
func TestProductNeverLandsUnreviewed(t *testing.T) {
	t.Parallel()
	notMet := says("not met", "it is not", "docs/ops.md")
	overBudget := func(int, string, agents.InvokeOptions) types.AgentRun {
		message := "stopped at its budget"
		return types.AgentRun{CostUsd: 3, CostKnown: boolPtr(true), BudgetExceeded: boolPtr(true), Error: &message}
	}
	// Each review finds something new, as a review that does not converge.
	churning := func(n int, prompt string, opts agents.InvokeOptions) types.AgentRun {
		text, _ := json.Marshal(map[string]any{
			"criteria": []any{map[string]any{"criterion": 1, "verdict": "met", "saw": "ok", "files": []any{"docs/ops.md"}}},
			"findings": []any{map[string]any{"severity": "major", "summary": strings.Repeat("new", n) + " problem", "claim": "other"}},
		})
		run := okRun()
		run.Text = string(text)
		return run
	}
	onlyBuilder := map[string]any{"builder": map[string]any{"provider": "claude"}}
	for name, c := range map[string]struct {
		agents            map[string]any
		policy            []any
		review            agentStep
		attempts, reviews int
		reason            string
	}{
		"the review cannot be afforded":    {nil, []any{"max_run_cost_usd", 0.01}, notMet, 1, 0, "run cost ceiling"},
		"the review stops at its budget":   {nil, []any{"max_task_cost_usd", 10}, overBudget, 1, 1, "stopped at its budget"},
		"on_review_churn is land":          {nil, []any{"max_attempts", 3, "on_review_churn", "land"}, churning, 3, 3, "no attempt passed"},
		"a second opinion would clear it":  {nil, []any{"max_attempts", 1, "review_second_opinion", true}, inTurn(notMet, says("met", "ok", "docs/ops.md")), 1, 1, "no attempt passed"},
		"policy.review is false":           {nil, []any{"max_attempts", 1, "review", false}, notMet, 1, 1, "no attempt passed"},
		"there is no reviewer":             {onlyBuilder, []any{"review", false}, notMet, 0, 0, "no reviewer is configured"},
		"the reviewer changes the product": {nil, []any{"max_attempts", 1}, nil, 1, 1, "no attempt passed"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo := newRunnerRepo(t)
			reviewer := &productAgent{label: "r", step: c.review}
			if c.review == nil {
				reviewer.step = func(n int, prompt string, opts agents.InvokeOptions) types.AgentRun {
					puts(t, "docs/ops.md", "rewritten\n")(n, prompt, opts)
					return says("met", "ok", "docs/ops.md")(n, prompt, opts)
				}
			}
			h := newProductHarness(t, repo, productSetup{tasks: []any{documentTask()}, agents: c.agents, policy: c.policy,
				gates: []any{helperGate("ok", "pass")},
				stubs: map[string]*productAgent{"reviewer": reviewer, "builder": {label: "b", step: func(n int, prompt string, opts agents.InvokeOptions) types.AgentRun {
					return puts(t, "docs/ops.md", strings.Repeat("x\n", n))(n, prompt, opts)
				}}}})
			h.run(t)
			rec := h.expect(t, "T1", state.TaskBlocked, c.attempts)
			expectContains(t, "reason", deref(rec.Reason), c.reason)
			if reviewer.calls() != c.reviews {
				t.Errorf("reviews = %d, want %d", reviewer.calls(), c.reviews)
			}
			if slices.Contains(committed(t, repo), "docs/ops.md") {
				t.Error("the product was committed")
			}
			if rec.Checked != nil {
				t.Errorf("checked = %q", *rec.Checked)
			}
		})
	}
}

func TestProductIsRequiredReadingForItsDependents(t *testing.T) {
	t.Parallel()
	repo := newRunnerRepo(t)
	builder := &productAgent{label: "b", step: func(n int, prompt string, opts agents.InvokeOptions) types.AgentRun {
		return puts(t, "code"+strings.Repeat("x", n)+".txt", "x\n")(n, prompt, opts)
	}}
	reviewer := &productAgent{label: "r", step: func(n int, prompt string, opts agents.InvokeOptions) types.AgentRun {
		if strings.Contains(prompt, "The criteria to judge") {
			return says("met", "a hammer", "img/icon.png")(n, prompt, opts)
		}
		return cleanReview()
	}}
	artist := &productAgent{label: "codex:draw", step: puts(t, "img/icon.png", helperOutput)}
	h := newProductHarness(t, repo, productSetup{agents: drawing(),
		tasks: []any{assetTask("T1", "icon"), task("T2", "use it", "deps", []any{"T1"}), task("T3", "other", "deps", []any{"T2"})},
		stubs: map[string]*productAgent{"builder": builder, "reviewer": reviewer, "artist": artist}})
	h.run(t)
	rec := h.expect(t, "T1", state.TaskDone, 1)
	h.expect(t, "T2", state.TaskDone, 1)
	h.expect(t, "T3", state.TaskDone, 1)
	if deref(rec.Attempts[0].Producer) != "codex:draw" {
		t.Errorf("producer = %q", deref(rec.Attempts[0].Producer))
	}
	if o := artist.opts[0]; o.OutputDir != filepath.Join(repo, "img") || o.Width != 64 || o.Height != 32 {
		t.Errorf("output dir %q, size %dx%d", o.OutputDir, o.Width, o.Height)
	}
	expectContains(t, "T2's prompt", builder.prompts[0], "## Required reading", "`img/icon.png` (image)")
	plain := prompts.TaskPrompt(h.runner.plan.Tasks[2], []string{},
		[]prompts.TaskRef{{ID: "T1", Title: "icon"}, {ID: "T2", Title: "use it"}}, adr.AdrInstructions(1, "T3"))
	if builder.prompts[1] != plain {
		t.Errorf("T3's prompt changed:\n%s", builder.prompts[1])
	}
	// A build task's record and attempts say nothing about products.
	if b := h.store.Task("T2"); b.Kind != nil || b.Checked != nil || b.Criteria != nil || b.Products != nil || b.Attempts[0].Producer != nil {
		t.Errorf("T2 = %+v", b)
	}
	if n := len(slices.DeleteFunc(slices.Clone(h.probe.calls), func(c string) bool { return c != "claude --version" })); n != 1 {
		t.Errorf("detected %d times, want once", n)
	}
}

func TestProductDetectionIsNotNeededForBuildTasks(t *testing.T) {
	t.Parallel()
	repo := newRunnerRepo(t)
	h := newProductHarness(t, repo, productSetup{tasks: []any{task("T1", "code")}, policy: []any{"review", false},
		stubs: map[string]*productAgent{"builder": {label: "b", step: puts(t, "a.txt", "x\n")}}})
	h.run(t)
	h.expect(t, "T1", state.TaskDone, 1)
	if len(h.probe.calls) != 0 {
		t.Errorf("probed %v", h.probe.calls)
	}
	for _, e := range h.journal.Read() {
		if _, ok := e["producer"]; ok {
			t.Errorf("event %v names a producer", e)
		}
	}
}

func TestProductInAParallelLane(t *testing.T) {
	t.Parallel()
	meet := newBarrier(2)
	together := func(step agentStep) agentStep {
		return func(n int, prompt string, opts agents.InvokeOptions) types.AgentRun {
			if !meet.arrive() {
				t.Error("the lanes did not overlap")
			}
			return step(n, prompt, opts)
		}
	}
	reviewer := &productAgent{label: "r", step: says("met", "a hammer", "img/icon.png")}
	p := parSetup(t, newWorktreeFixture(t), parOptions{
		tasks:    []any{assetTask("T1", "icon"), task("T2", "code")},
		config:   map[string]any{"agents": drawing()},
		builder:  &productAgent{label: "b", step: together(puts(t, "b.txt", "x\n"))},
		reviewer: reviewer,
	})
	artist := &productAgent{label: "codex:draw", step: together(puts(t, "img/icon.png", helperOutput))}
	make := p.runner.opts.MakeInvoker
	p.runner.opts.MakeInvoker = func(role string) agents.Invoker {
		if role == "artist" {
			return artist
		}
		return make(role)
	}
	p.runner.opts.CapabilityProbe = (&probeStub{}).probe
	p.run(t, nil)

	rec := p.store.Task("T1")
	if rec.Status != state.TaskDone || deref(rec.Checked) != state.CheckedByReview {
		t.Fatalf("T1 = %+v (%s)", rec, deref(rec.Reason))
	}
	if files := commitFiles(t, p.ws.WorkDir, rec); !reflect.DeepEqual(files, []string{"img/icon.png"}) {
		t.Errorf("the commit holds %v", files)
	}
	if dir := artist.opts[0].OutputDir; dir != filepath.Join(artist.opts[0].Cwd, "img") {
		t.Errorf("output dir %q is not in the lane", dir)
	}
}

func TestMakerOutputDir(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "v1.2", "a.png"), "x")
	for output, want := range map[string]string{
		"img/icon.png": "img", "icon.png": "", "img/set/": "img/set", "img/set": "img/set", "v1.2": "v1.2", "new.d/": "new.d",
	} {
		if got := (maker{output: output}).outputDir(dir); got != filepath.Join(dir, filepath.FromSlash(want)) {
			t.Errorf("%s: %s, want %s", output, got, want)
		}
	}
	if got := (maker{}).outputDir(dir); got != "" {
		t.Errorf("a build task got %q", got)
	}
}

func TestMissingHeadings(t *testing.T) {
	t.Parallel()
	text := "\ufeff# One #\r\n\r\nTwo\r\n---\r\n~~~\r\n# Three\r\n```\r\n# Four\r\n~~~\r\n### `Five` C#\r\n#Six\r\n"
	got := missingHeadings(text, []string{"One", "## Two", "Three", "Four", "`Five` C#", "Six", "one"})
	if want := []string{"Three", "Four", "Six", "one"}; !reflect.DeepEqual(got, want) {
		t.Errorf("missing = %q, want %q", got, want)
	}
}

// Without a commit per task the earlier tasks' work is still pending when a
// product is made; it is not the product task's.
func TestProductWithoutACommitPerTask(t *testing.T) {
	t.Parallel()
	repo := newRunnerRepo(t)
	reviewer := &productAgent{label: "r", step: says("met", "ok", "docs/ops.md")}
	doc := documentTask("deps", []any{"T0"})
	h := newProductHarness(t, repo, productSetup{tasks: []any{task("T0", "code", "review", false), doc},
		policy: []any{"commit_per_task", false},
		stubs: map[string]*productAgent{"reviewer": reviewer, "builder": {label: "b", step: inTurn(
			puts(t, "a.txt", "x\n"),
			puts(t, "docs/ops.md", "x\n", "a.txt", "changed\n"),
			puts(t, "docs/ops.md", "x\n", "a.txt", "x\n"))}}})
	h.run(t)
	h.expect(t, "T0", state.TaskDone, 1)
	rec := h.expect(t, "T1", state.TaskDone, 2)
	if rec.Commit != nil || !reflect.DeepEqual(rec.Products, []string{"docs/ops.md"}) {
		t.Errorf("record = %+v", rec)
	}
}

func designTask(kv ...any) map[string]any {
	return task("T1", "page", append([]any{"kind", "design", "output", "web/", "criteria", []any{"three panes"}}, kv...)...)
}

// The builder is asked to run the screenshot gate itself, so what that leaves
// is not a stray file (docs/VISUAL.md V3, ADR 0365).
func TestProductBuilderScreenshotsAreNotStray(t *testing.T) {
	t.Parallel()
	for name, commits := range map[string]bool{"left in the tree": false, "committed by the builder": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo := newRunnerRepo(t)
			writeFile(t, filepath.Join(repo, "shots", "base.png"), "baseline")
			gitIn(t, repo, "add", ".")
			gitIn(t, repo, "commit", "-q", "-m", "baseline")
			builder := &productAgent{label: "b", step: func(n int, prompt string, opts agents.InvokeOptions) types.AgentRun {
				puts(t, "web/index.html", "<p>\n", "web/own.png", helperOutput, "shots/a.png", "mine")(n, prompt, opts)
				if commits {
					gitIn(t, opts.Cwd, "add", ".")
					gitIn(t, opts.Cwd, "commit", "-q", "-m", "mine")
				}
				return okRun()
			}}
			h := newProductHarness(t, repo, productSetup{
				tasks: []any{designTask()},
				// The second glob covers the product itself.
				gates: []any{outputsGate("shot", []any{"shots/*.png"}, "emit", "shots/b.png"),
					map[string]any{"name": "own", "run": "exit 0", "outputs": []any{"web/*.png"}, "required": false}},
				stubs: map[string]*productAgent{"builder": builder,
					"reviewer": {label: "r", step: says("met", "three panes", "web/index.html")}},
			})
			checked := false
			h.runner.opts.OnEvent = func(e Event) {
				// The first phase after the builder, before any gate.
				if phase, _ := e.Get("phase"); e.Type == "phase" && phase == string(state.PhaseCollectingDiff) {
					checked = true
					if existsIn(repo, "shots/a.png") || !existsIn(repo, "web/own.png") {
						t.Error("before the gates: want shots/a.png gone and web/own.png kept")
					}
				}
			}
			h.run(t)
			h.expect(t, "T1", state.TaskDone, 1)
			if !checked {
				t.Error("the tree was never looked at before the gates")
			}
			expectContains(t, "the prompt", builder.prompts[0], "## Look at your own work", "Gate `shot`:")
			if !existsIn(repo, "shots/base.png") {
				t.Error("the committed image was deleted")
			}
			if slices.Contains(committed(t, repo), "shots/a.png") {
				t.Error("the builder's screenshot was committed")
			}
		})
	}
}

// liveGate is a gate whose server must not be started by these tests: their
// builders fail, so no gate runs.
func liveGate(name string, outputs ...any) map[string]any {
	return map[string]any{"name": name, "run": "snap-" + name + " {port}", "outputs": outputs,
		"serve": map[string]any{"run": "dev-" + name + " {port}", "ready_url": "http://127.0.0.1:{port}/" + name}}
}

// portBook hands out ports from 4001 and keeps count of the held ones. After
// limit ports it has none.
type portBook struct {
	mu          sync.Mutex
	taken, held int
	limit       int
}

func (b *portBook) hold() (int, func(), error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.taken == b.limit {
		return 0, nil, errors.New("no port")
	}
	b.taken++
	b.held++
	return 4000 + b.taken, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.held--
	}, nil
}

func (b *portBook) expect(t *testing.T, when string, held int) {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.held != held {
		t.Errorf("%s: %d port(s) held, want %d", when, b.held, held)
	}
}

func TestBuilderPromptSaysHowToTakeScreenshots(t *testing.T) {
	t.Parallel()
	gates := []any{liveGate("one", "shots/*.png"), liveGate("two", "dist/**", "shots/**/*.webp"), liveGate("dist", "dist/**")}
	// prompts runs a task whose builder fails twice and returns both prompts.
	prompts := func(t *testing.T, book *portBook, during int, tk map[string]any) []string {
		t.Helper()
		builder := &productAgent{label: "b", step: func(int, string, agents.InvokeOptions) types.AgentRun {
			book.expect(t, "while the builder runs", during)
			return failedRun("gave up")("")
		}}
		h := newProductHarness(t, newRunnerRepo(t), productSetup{tasks: []any{tk}, gates: gates,
			policy: []any{"max_attempts", 2},
			stubs:  map[string]*productAgent{"builder": builder}})
		h.runner.holdPort = book.hold
		h.runner.opts.OnEvent = func(e Event) {
			if e.Type == "agent_done" {
				book.expect(t, "after the builder", 0)
			}
		}
		h.run(t)
		h.expect(t, "T1", state.TaskBlocked, 2)
		return builder.prompts
	}

	for name, tk := range map[string]map[string]any{
		"build":  task("T1", "code", "gates", []any{"one", "two"}),
		"design": designTask("gates", []any{"one", "two"}),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := prompts(t, &portBook{limit: 4}, 2, tk)
			for i, ports := range [][2]string{{"4001", "4002"}, {"4003", "4004"}} {
				expectContains(t, "the prompt", got[i], "## Look at your own work",
					"`dev-one "+ports[0]+"`", "`snap-one "+ports[0]+"`", "`http://127.0.0.1:"+ports[0]+"/one`",
					"`dev-two "+ports[1]+"`", "`snap-two "+ports[1]+"`", "PORT and KALFA_PORT to "+ports[1],
					"Open the images", "Fix what looks wrong")
				if strings.Contains(got[i], "{port}") {
					t.Errorf("attempt %d: {port} is left in the prompt:\n%s", i+1, got[i])
				}
			}
		})
	}

	t.Run("no section for a task without the gate", func(t *testing.T) {
		t.Parallel()
		for i, p := range prompts(t, &portBook{limit: 4}, 0, task("T1", "code", "gates", []any{"dist"})) {
			if strings.Contains(p, "Look at your own work") || !strings.Contains(p, "`snap-dist {port}`") {
				t.Errorf("attempt %d:\n%s", i+1, p)
			}
		}
	})

	t.Run("no section when a port cannot be had", func(t *testing.T) {
		t.Parallel()
		book := &portBook{limit: 1}
		for i, p := range prompts(t, book, 0, task("T1", "code", "gates", []any{"one", "two"})) {
			if strings.Contains(p, "Look at your own work") || !strings.Contains(p, "`snap-one {port}`") {
				t.Errorf("attempt %d:\n%s", i+1, p)
			}
		}
	})
}

// commandAgent is a productAgent whose provider is a command.
type commandAgent struct{ *productAgent }

func (commandAgent) Provider() string { return "command" }

func TestBuilderScreenshotsAreNotForACommand(t *testing.T) {
	t.Parallel()
	h := newProductHarness(t, newRunnerRepo(t), productSetup{tasks: []any{task("T1", "code")},
		gates: []any{liveGate("one", "shots/*.png")},
		stubs: map[string]*productAgent{"builder": {label: "b"}, "reviewer": {label: "r"}}})
	book := &portBook{limit: 1}
	h.runner.holdPort = book.hold
	commands, shots, release := h.runner.builderScreenshots(maker{invoker: commandAgent{&productAgent{}}},
		h.runner.opts.Config.Gates, []string{"snap-one {port}"})
	release()
	if len(shots) != 0 || !reflect.DeepEqual(commands, []string{"snap-one {port}"}) || book.taken != 0 {
		t.Errorf("commands %v, shots %v, ports taken %d", commands, shots, book.taken)
	}
}

// pausingAgent is a builder whose provider has stopped.
type pausingAgent struct {
	*productAgent
	during func()
}

func (a pausingAgent) Invoke(context.Context, string, agents.InvokeOptions) (types.AgentRun, error) {
	a.during()
	return types.AgentRun{}, &agents.ProviderPaused{Message: "usage limit"}
}

func TestBuilderPortIsReleasedOnAnError(t *testing.T) {
	t.Parallel()
	h := newProductHarness(t, newRunnerRepo(t), productSetup{tasks: []any{task("T1", "code")},
		gates: []any{liveGate("one", "shots/*.png")},
		stubs: map[string]*productAgent{"builder": {label: "b"}, "reviewer": {label: "r"}}})
	book, invoked := &portBook{limit: 1}, false
	h.runner.holdPort = book.hold
	h.runner.builder = pausingAgent{&productAgent{label: "b"}, func() {
		invoked = true
		book.expect(t, "while the builder runs", 1)
	}}
	h.run(t)
	h.expect(t, "T1", state.TaskPending, 0)
	if !invoked {
		t.Error("the builder was never invoked")
	}
	book.expect(t, "after the pause", 0)
}
