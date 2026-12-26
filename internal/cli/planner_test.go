package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/planning"
	"github.com/singoesdeep/kalfa/internal/spec"
	"github.com/singoesdeep/kalfa/internal/types"
)

// stubbedPlanner stands in for AgentInvoker.prototype.invoke, as
// tests/planner-config.test.ts's stubPlanner does: every invoker the command
// builds records its agent and the prompts it was given, and answers with
// reply(prompt).
type stubbedPlanner struct {
	mu      sync.Mutex
	seen    []config.Agent
	prompts []string
	reply   func(prompt string) string
}

type stubInvoker struct {
	stub  *stubbedPlanner
	agent config.Agent
}

func (s stubInvoker) Provider() string { return s.agent.Provider }
func (s stubInvoker) Label() string    { return s.agent.Provider }
func (s stubInvoker) Invoke(_ context.Context, prompt string, _ agents.InvokeOptions) (types.AgentRun, error) {
	s.stub.mu.Lock()
	defer s.stub.mu.Unlock()
	// The agent the command built, as the invoker holds it.
	s.stub.seen = append(s.stub.seen, s.agent)
	s.stub.prompts = append(s.stub.prompts, prompt)
	known := true
	return types.AgentRun{Text: s.stub.reply(prompt), Ok: true, CostUsd: 0, CostKnown: &known, DurationMs: 1}, nil
}

// stubPlanner replaces newPlannerInvoker for the rest of the test. It writes
// a package variable, so the tests that call it stay sequential.
func stubPlanner(t *testing.T, reply func(prompt string) string) *stubbedPlanner {
	t.Helper()
	stub := &stubbedPlanner{reply: reply}
	previous := newPlannerInvoker
	newPlannerInvoker = func(agent config.Agent, _ map[string]config.Price) agents.Invoker {
		return stubInvoker{stub: stub, agent: agent}
	}
	t.Cleanup(func() { newPlannerInvoker = previous })
	return stub
}

func always(text string) func(string) string { return func(string) string { return text } }

// plannerRepo is the beforeEach of 'kalfa plan and kalfa spec': a git
// repository with one commit, under a fresh temporary root.
func plannerRepo(t *testing.T) string {
	t.Helper()
	cwd := filepath.Join(realTempDir(t), "repo")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, cwd, "init", "-q")
	gitIn(t, cwd, "config", "user.email", "test@example.com")
	gitIn(t, cwd, "config", "user.name", "Test")
	gitIn(t, cwd, "config", "commit.gpgsign", "false")
	writeFile(t, filepath.Join(cwd, "README.md"), "# repo\n")
	gitIn(t, cwd, "add", ".")
	gitIn(t, cwd, "commit", "-qm", "seed")
	return cwd
}

// plannerConfig writes kalfa.yaml with a claude builder, review off, and
// the planner given as a YAML flow mapping (none when empty).
func plannerConfig(t *testing.T, cwd, planner string) {
	t.Helper()
	text := "agents:\n  builder:\n    provider: claude\n"
	if planner != "" {
		text += "  planner: " + planner + "\n"
	}
	writeFile(t, filepath.Join(cwd, "kalfa.yaml"), text+"policy:\n  review: false\n")
}

// runWithStdin is Run in cwd with stdin given.
func runWithStdin(cwd, stdin string, args ...string) (stdout, stderr string, code int) {
	var out, errOut bytes.Buffer
	code = Run(context.Background(), args, Env{Cwd: cwd, Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &errOut})
	return out.String(), errOut.String(), code
}

const planReply = `{"version":1,"goal":"Add a greeting","tasks":[{"id":"T1","title":"Add the greeting","details":"Write greet() in src/greet.ts."}]}`

const specReply = `{"prd":"# Product Requirements\n\nA greeting for the user.\n\n## Success criteria\n\n- it greets","spec":"# Specification\n\n## Behaviour\n\nIt greets.\n\n## Non-goals\n\n- farewells"}`

// The 'kalfa plan and kalfa spec' describe of tests/planner-config.test.ts.
func TestPlanAndSpecPlannerConfig(t *testing.T) {
	t.Run("plan uses a codex agents.planner, read-only, and writes the plan from its reply", func(t *testing.T) {
		cwd := plannerRepo(t)
		plannerConfig(t, cwd, "{provider: codex, model: gpt-planner, sandbox: workspace-write}")
		stub := stubPlanner(t, always(planReply))
		if _, stderr, code := runIn(t, cwd, "plan", "--no-interview", "Add a greeting"); code != 0 {
			t.Fatalf("exit %d: %s", code, stderr)
		}
		if len(stub.seen) == 0 {
			t.Fatal("the planner was never invoked")
		}
		for _, agent := range stub.seen {
			if agent.Provider != "codex" || agent.Sandbox != "read-only" || agent.Model == nil || *agent.Model != "gpt-planner" {
				t.Errorf("agent %+v", agent)
			}
		}
		var written struct{ Tasks []struct{ ID string } }
		if err := json.Unmarshal([]byte(readFile(t, filepath.Join(cwd, "kalfa.plan.json"))), &written); err != nil {
			t.Fatal(err)
		}
		if len(written.Tasks) == 0 || written.Tasks[0].ID != "T1" {
			t.Errorf("written tasks %+v", written.Tasks)
		}
	})

	t.Run("plan --model overrides the configured planner model", func(t *testing.T) {
		cwd := plannerRepo(t)
		plannerConfig(t, cwd, "{provider: codex, model: gpt-planner}")
		stub := stubPlanner(t, always(planReply))
		if _, stderr, code := runIn(t, cwd, "plan", "--no-interview", "-m", "gpt-flag", "Add a greeting"); code != 0 {
			t.Fatalf("exit %d: %s", code, stderr)
		}
		if len(stub.seen) == 0 {
			t.Fatal("the planner was never invoked")
		}
		for _, agent := range stub.seen {
			if agent.Provider != "codex" || agent.Sandbox != "read-only" || agent.Model == nil || *agent.Model != "gpt-flag" {
				t.Errorf("agent %+v", agent)
			}
		}
	})

	t.Run("plan with an explicitly empty --model drops the configured planner model", func(t *testing.T) {
		cwd := plannerRepo(t)
		plannerConfig(t, cwd, "{provider: codex, model: gpt-planner}")
		stub := stubPlanner(t, always(planReply))
		if _, stderr, code := runIn(t, cwd, "plan", "--no-interview", "-m", "", "Add a greeting"); code != 0 {
			t.Fatalf("exit %d: %s", code, stderr)
		}
		if len(stub.seen) == 0 {
			t.Fatal("the planner was never invoked")
		}
		for _, agent := range stub.seen {
			if agent.Model == nil || *agent.Model != "" {
				t.Errorf("model %v, want empty", agent.Model)
			}
		}
	})

	t.Run("plan uses exactly the default planner without agents.planner", func(t *testing.T) {
		cwd := plannerRepo(t)
		plannerConfig(t, cwd, "")
		stub := stubPlanner(t, always(planReply))
		if _, stderr, code := runIn(t, cwd, "plan", "--no-interview", "-m", "opus-x", "Add a greeting"); code != 0 {
			t.Fatalf("exit %d: %s", code, stderr)
		}
		if len(stub.seen) == 0 {
			t.Fatal("the planner was never invoked")
		}
		for _, agent := range stub.seen {
			if want := planning.PlannerAgent("opus-x"); !reflect.DeepEqual(agent, want) {
				t.Errorf("agent %+v, want %+v", agent, want)
			}
		}
	})

	t.Run("plan uses exactly the default planner with no kalfa.yaml at all", func(t *testing.T) {
		cwd := plannerRepo(t)
		stub := stubPlanner(t, always(planReply))
		if _, stderr, code := runIn(t, cwd, "plan", "--no-interview", "Add a greeting"); code != 0 {
			t.Fatalf("exit %d: %s", code, stderr)
		}
		if len(stub.seen) == 0 {
			t.Fatal("the planner was never invoked")
		}
		for _, agent := range stub.seen {
			if want := planning.PlannerAgent(""); !reflect.DeepEqual(agent, want) {
				t.Errorf("agent %+v, want %+v", agent, want)
			}
		}
		if !exists(filepath.Join(cwd, "kalfa.plan.json")) {
			t.Error("kalfa.plan.json was not written")
		}
	})

	t.Run("plan fails with the config error when kalfa.yaml does not load", func(t *testing.T) {
		cwd := plannerRepo(t)
		writeFile(t, filepath.Join(cwd, "kalfa.yaml"), "agents:\n  planner:\n    provider: nobody\n")
		stub := stubPlanner(t, always(planReply))
		_, stderr, code := runIn(t, cwd, "plan", "--no-interview", "Add a greeting")
		if code != 1 {
			t.Errorf("exit %d, want 1", code)
		}
		if !strings.Contains(stderr, "kalfa.yaml is not valid") {
			t.Errorf("stderr %q", stderr)
		}
		if len(stub.seen) != 0 {
			t.Errorf("the planner was invoked: %+v", stub.seen)
		}
		if exists(filepath.Join(cwd, "kalfa.plan.json")) {
			t.Error("kalfa.plan.json was written")
		}
	})

	t.Run("spec uses a codex agents.planner, read-only", func(t *testing.T) {
		cwd := plannerRepo(t)
		plannerConfig(t, cwd, "{provider: codex, sandbox: danger-full-access}")
		stub := stubPlanner(t, always(specReply))
		if _, stderr, code := runIn(t, cwd, "spec", "--no-interview", "Add a greeting"); code != 0 {
			t.Fatalf("exit %d: %s", code, stderr)
		}
		if len(stub.seen) == 0 {
			t.Fatal("the planner was never invoked")
		}
		for _, agent := range stub.seen {
			if agent.Provider != "codex" || agent.Sandbox != "read-only" {
				t.Errorf("agent %+v", agent)
			}
		}
		if !exists(filepath.Join(cwd, "docs", "SPEC.md")) {
			t.Error("docs/SPEC.md was not written")
		}
	})

	t.Run("spec uses exactly the default planner without agents.planner", func(t *testing.T) {
		cwd := plannerRepo(t)
		plannerConfig(t, cwd, "")
		stub := stubPlanner(t, always(specReply))
		if _, stderr, code := runIn(t, cwd, "spec", "--no-interview", "Add a greeting"); code != 0 {
			t.Fatalf("exit %d: %s", code, stderr)
		}
		if len(stub.seen) == 0 {
			t.Fatal("the planner was never invoked")
		}
		for _, agent := range stub.seen {
			if want := planning.PlannerAgent(""); !reflect.DeepEqual(agent, want) {
				t.Errorf("agent %+v, want %+v", agent, want)
			}
		}
	})
}

func TestPlanCommand(t *testing.T) {
	t.Run("--print-prompt without docs/SPEC.md prints the prompt and invokes nothing", func(t *testing.T) {
		cwd := realTempDir(t)
		stub := stubPlanner(t, always(planReply))
		stdout, stderr, code := runIn(t, cwd, "plan", "--print-prompt", "Add a greeting")
		want := planning.PlanPrompt("Add a greeting", nil, "", "") + "\n"
		if stdout != want || stderr != "" || code != 0 {
			t.Errorf("got %q %q %d, want %q", stdout, stderr, code, want)
		}
		if strings.Contains(stdout, "## The specification") {
			t.Error("a prompt without a spec has a specification block")
		}
		if len(stub.seen) != 0 {
			t.Error("--print-prompt invoked the planner")
		}
	})

	t.Run("--print-prompt with docs/SPEC.md plans from the spec without a goal", func(t *testing.T) {
		cwd := realTempDir(t)
		writeFile(t, filepath.Join(cwd, "docs", "SPEC.md"), "\n# Specification\n\nIt greets.\n\n")
		stub := stubPlanner(t, always(planReply))
		stdout, stderr, code := runIn(t, cwd, "plan", "--print-prompt")
		want := planning.PlanPrompt("See "+spec.SPECPath+" — it is authoritative.", nil, "", "# Specification\n\nIt greets.") + "\n"
		if stdout != want || stderr != "" || code != 0 {
			t.Errorf("got %q %q %d, want %q", stdout, stderr, code, want)
		}
		if !strings.Contains(stdout, "## The specification\nThis is authoritative.") {
			t.Error("the prompt has no specification block")
		}
		if len(stub.seen) != 0 {
			t.Error("--print-prompt invoked the planner")
		}
	})

	t.Run("no goal and no docs/SPEC.md fails with the three-line message", func(t *testing.T) {
		cwd := plannerRepo(t)
		stdout, stderr, code := runIn(t, cwd, "plan")
		want := "kalfa: no goal given and no " + spec.SPECPath + " to plan from.\n" +
			"  write one:  kalfa spec \"<what you want built>\"\n" +
			"  or pass a goal:  kalfa plan \"<goal>\"\n"
		if stdout != "" || stderr != want || code != 1 {
			t.Errorf("got %q %q %d, want stderr %q", stdout, stderr, code, want)
		}
	})

	t.Run("an existing output file without --force fails", func(t *testing.T) {
		cwd := plannerRepo(t)
		writeFile(t, filepath.Join(cwd, "out.json"), "{}\n")
		stub := stubPlanner(t, always(planReply))
		stdout, stderr, code := runIn(t, cwd, "plan", "-o", "out.json", "--no-interview", "g")
		want := "kalfa: out.json already exists — pass --force to overwrite it\n"
		if stdout != "" || stderr != want || code != 1 {
			t.Errorf("got %q %q %d, want stderr %q", stdout, stderr, code, want)
		}
		if len(stub.seen) != 0 || readFile(t, filepath.Join(cwd, "out.json")) != "{}\n" {
			t.Error("the plan was regenerated")
		}
		if _, stderr, code := runIn(t, cwd, "plan", "-o", "out.json", "--no-interview", "--force", "g"); code != 0 {
			t.Errorf("--force: exit %d: %s", code, stderr)
		}
	})

	t.Run("outside a git repository it fails", func(t *testing.T) {
		cwd := realTempDir(t)
		stub := stubPlanner(t, always(planReply))
		stdout, stderr, code := runIn(t, cwd, "plan", "--no-interview", "g")
		want := "kalfa: not a git repository — plan from inside the repo you want built\n"
		if stdout != "" || stderr != want || code != 1 {
			t.Errorf("got %q %q %d, want stderr %q", stdout, stderr, code, want)
		}
		if len(stub.seen) != 0 {
			t.Error("the planner was invoked")
		}
	})

	t.Run("writes the plan and prints the tasks, the dependency advice and the closing paragraph", func(t *testing.T) {
		cwd := plannerRepo(t)
		reply := `{"version":1,"goal":"Chain","tasks":[` +
			`{"id":"T1","title":"First <&>","details":"one"},` +
			`{"id":"T2","title":"Second","details":"two","deps":["T1"]},` +
			`{"id":"T3","title":"Third","details":"three","deps":["T2"],"review":false}]}`
		stubPlanner(t, always(reply))
		stdout, stderr, code := runIn(t, cwd, "plan", "--no-interview", "Chain")
		if code != 0 || stderr != "" {
			t.Fatalf("exit %d: %s", code, stderr)
		}
		want := "writing the plan...\n" +
			"\nwrote kalfa.plan.json — 3 tasks, $0.0000\n\n" +
			"   1. T1: First <&>   [2 skipped if it blocks]\n" +
			"   2. T2: Second  <- T1   [1 skipped if it blocks]\n" +
			"   3. T3: Third  <- T2\n" +
			"\nwarning:  this plan is a strict linear chain — every task depends on exactly\n" +
			"          the one before it. Planners produce that shape by default and it is\n" +
			"          rarely the real graph. It also has no slack: the first task to block\n" +
			"          takes every task after it down with it, needed or not.\n" +
			"          Read each `deps` and delete the ones that are not real.\n" +
			"\nRead it before running. Every vague `details` field becomes an\n" +
			"assumption recorded as an ADR that nobody will be awake to catch.\n" +
			"Then: kalfa run\n"
		if stdout != want {
			t.Errorf("stdout\n%s\nwant\n%s", stdout, want)
		}
		wantPlan := `{
  "version": 1,
  "goal": "Chain",
  "tasks": [
    {
      "id": "T1",
      "title": "First <&>",
      "details": "one",
      "deps": [],
      "files": [],
      "acceptance": []
    },
    {
      "id": "T2",
      "title": "Second",
      "details": "two",
      "deps": [
        "T1"
      ],
      "files": [],
      "acceptance": []
    },
    {
      "id": "T3",
      "title": "Third",
      "details": "three",
      "deps": [
        "T2"
      ],
      "files": [],
      "acceptance": [],
      "review": false
    }
  ]
}
`
		if got := readFile(t, filepath.Join(cwd, "kalfa.plan.json")); got != wantPlan {
			t.Errorf("kalfa.plan.json\n%s\nwant\n%s", got, wantPlan)
		}
	})

	t.Run("a plan that never validates keeps the planner's last output", func(t *testing.T) {
		cwd := plannerRepo(t)
		stubPlanner(t, always("not json at all"))
		stdout, stderr, code := runIn(t, cwd, "plan", "--no-interview", "g")
		scratch := filepath.Join(cwd, ".kalfa", "last-plan-attempt.txt")
		want := "kalfa: planner did not produce a valid plan in 3 attempts. Last problems:\n" +
			"Your reply contained no parseable JSON object. Reply with JSON only.\n" +
			"the planner's last output is in " + scratch + "\n"
		if stderr != want || code != 1 {
			t.Errorf("got %q %d, want stderr %q", stderr, code, want)
		}
		if !strings.Contains(stdout, "  attempt 2 — previous plan failed validation:\n    Your reply contained no parseable JSON object. Reply with JSON only.\n") {
			t.Errorf("stdout %q", stdout)
		}
		if got := readFile(t, scratch); got != "not json at all" {
			t.Errorf("last attempt %q", got)
		}
		if exists(filepath.Join(cwd, "kalfa.plan.json")) {
			t.Error("an invalid plan was written")
		}
	})

	t.Run("the interview reads answers from stdin and takes the suggestion on an empty line", func(t *testing.T) {
		cwd := plannerRepo(t)
		questions := `{"questions":[` +
			`{"id":"q1","question":"Which language?","why":"it picks the toolchain","suggested":"Go"},` +
			`{"id":"q2","question":"Which name?","suggested":"greet"}]}`
		stub := stubPlanner(t, func(prompt string) string {
			if strings.Contains(prompt, "Then ask AT MOST") {
				return questions
			}
			return planReply
		})
		stdout, stderr, code := runWithStdin(cwd, "\r\n  hello  \n", "plan", "-q", "2", "Add a greeting")
		if code != 0 || stderr != "" {
			t.Fatalf("exit %d: %s", code, stderr)
		}
		want := "reading the repository...\n" +
			"\n2 questions. Press Enter to accept the suggested answer.\nThis is the only time you will be asked.\n\n" +
			"1. Which language?\n   why: it picks the toolchain\n   [Go] > \n" +
			"2. Which name?\n   [greet] > \n" +
			"writing the plan...\n"
		if !strings.HasPrefix(stdout, want) {
			t.Errorf("stdout\n%s\nwant prefix\n%s", stdout, want)
		}
		if len(stub.prompts) != 2 {
			t.Fatalf("%d prompts, want 2", len(stub.prompts))
		}
		if !strings.Contains(stub.prompts[0], "Then ask AT MOST 2 questions.") {
			t.Error("the interview prompt does not carry -q 2")
		}
		answers := []planning.Answer{
			{Question: "Which language?", Answer: "Go", Defaulted: true},
			{Question: "Which name?", Answer: "hello", Defaulted: false},
		}
		if wantPrompt := planning.PlanPrompt("Add a greeting", answers, "", ""); stub.prompts[1] != wantPrompt {
			t.Errorf("plan prompt\n%s\nwant\n%s", stub.prompts[1], wantPrompt)
		}
	})

	t.Run("an interrupt cancels the planner's context", func(t *testing.T) {
		cwd := plannerRepo(t)
		cancelled := make(chan bool, 1)
		relayed := make(chan chan<- os.Signal, 1)
		previous := newPlannerInvoker
		newPlannerInvoker = func(agent config.Agent, _ map[string]config.Price) agents.Invoker {
			return ctxInvoker{cancelled: cancelled}
		}
		t.Cleanup(func() { newPlannerInvoker = previous })
		env := Env{
			Cwd: cwd, Stdin: strings.NewReader(""), Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{},
			NotifySignals: func(c chan<- os.Signal) func() {
				relayed <- c
				return func() {}
			},
		}
		go func() { (<-relayed) <- os.Interrupt }()
		Run(context.Background(), []string{"plan", "--no-interview", "g"}, env)
		if !<-cancelled {
			t.Error("the planner's context was not cancelled")
		}
	})
}

// ctxInvoker waits for its context and reports whether it was cancelled.
type ctxInvoker struct{ cancelled chan bool }

func (ctxInvoker) Provider() string { return "claude" }
func (ctxInvoker) Label() string    { return "claude" }
func (c ctxInvoker) Invoke(ctx context.Context, _ string, _ agents.InvokeOptions) (types.AgentRun, error) {
	<-ctx.Done()
	c.cancelled <- true
	return types.AgentRun{}, ctx.Err()
}

func TestSpecCommand(t *testing.T) {
	t.Run("an existing document without --force fails", func(t *testing.T) {
		cwd := plannerRepo(t)
		writeFile(t, filepath.Join(cwd, "docs", "SPEC.md"), "# Spec\n")
		stub := stubPlanner(t, always(specReply))
		stdout, stderr, code := runIn(t, cwd, "spec", "--no-interview", "g")
		want := "kalfa: " + spec.SPECPath + " already exists — pass --force to overwrite it\n"
		if stdout != "" || stderr != want || code != 1 {
			t.Errorf("got %q %q %d, want stderr %q", stdout, stderr, code, want)
		}
		if len(stub.seen) != 0 {
			t.Error("the planner was invoked")
		}
	})

	t.Run("outside a git repository it fails", func(t *testing.T) {
		cwd := realTempDir(t)
		stdout, stderr, code := runIn(t, cwd, "spec", "g")
		want := "kalfa: not a git repository — spec from inside the repo you want built\n"
		if stdout != "" || stderr != want || code != 1 {
			t.Errorf("got %q %q %d, want stderr %q", stdout, stderr, code, want)
		}
	})

	t.Run("writes both documents and prints the closing paragraph", func(t *testing.T) {
		cwd := plannerRepo(t)
		stubPlanner(t, always(specReply))
		stdout, stderr, code := runIn(t, cwd, "spec", "--no-interview", "g")
		if code != 0 || stderr != "" {
			t.Fatalf("exit %d: %s", code, stderr)
		}
		want := "writing the specification...\n" +
			"\nwrote " + spec.PRDPath + " and " + spec.SPECPath + " — $0.0000\n\n" +
			"Read SPEC.md, and pay attention to its Non-goals section — that is what\n" +
			"stops an unattended agent building things nobody asked for.\n\n" +
			"Then: kalfa plan\n"
		if stdout != want {
			t.Errorf("stdout %q, want %q", stdout, want)
		}
		if got := readFile(t, filepath.Join(cwd, "docs", "PRD.md")); !strings.HasPrefix(got, "# Product Requirements") || !strings.HasSuffix(got, "it greets\n") {
			t.Errorf("PRD.md %q", got)
		}
	})

	t.Run("a spec that never validates fails with the planner's message", func(t *testing.T) {
		cwd := plannerRepo(t)
		stubPlanner(t, always(`{"prd":"x","spec":"y"}`))
		_, stderr, code := runIn(t, cwd, "spec", "--no-interview", "g")
		if code != 1 || !strings.HasPrefix(stderr, "kalfa: the spec did not pass validation in 3 attempts:\n") {
			t.Errorf("got %q %d", stderr, code)
		}
	})
}

func TestUsd(t *testing.T) {
	for in, want := range map[float64]string{0: "$0.0000", 1.23456: "$1.2346", 0.00005: "$0.0001"} {
		if got := usd(in); got != want {
			t.Errorf("usd(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestPlanScreens(t *testing.T) {
	const (
		goal   = "Add a greeting"
		shots  = "gates:\n  - { name: screens, run: snap, outputs: [\".shots/*.png\"] }\n"
		noShot = "gates:\n  - { name: unit, run: go test }\n"
	)
	for _, tc := range []struct {
		name, config string
		screens      planning.Screens
		broken       bool
	}{
		{name: "no config"},
		{name: "a gate without images", config: claudeCodex + noShot},
		{name: "a design can be reviewed", config: claudeCodex + shots, screens: planning.Screens{Gates: []string{"screens"}, Design: true}},
		{name: "no design can be reviewed", config: noneSees + shots, screens: planning.Screens{Gates: []string{"screens"}}},
		{name: "a config that does not load", config: "agents: 3\n" + shots, broken: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cwd := plannerRepo(t)
			if tc.config != "" {
				writeFile(t, filepath.Join(cwd, "kalfa.yaml"), tc.config)
			}
			want := planning.PlanPromptWithScreens(goal, nil, "", "", tc.screens)
			hasGate := len(tc.screens.Gates) > 0
			if strings.Contains(want, "`screens`") != hasGate {
				t.Fatalf("the prompt names the gate: %v", !hasGate)
			}
			stub := stubPlanner(t, always(planReply))
			probe := &stubProbe{}
			stdout, stderr, code := runProbed(cwd, probe, "plan", "--print-prompt", goal)
			if stdout != want+"\n" || stderr != "" || code != 0 {
				t.Errorf("--print-prompt: exit %d, stderr %q, stdout:\n%s", code, stderr, stdout)
			}
			_, stderr, code = runProbed(cwd, probe, "plan", "--no-interview", goal)
			if tc.broken {
				if code != 1 || stderr == "" || len(stub.prompts) != 0 {
					t.Errorf("plan with a broken config: exit %d, stderr %q, %d prompts", code, stderr, len(stub.prompts))
				}
			} else if code != 0 || len(stub.prompts) != 1 || stub.prompts[0] != want {
				t.Errorf("plan: exit %d, stderr %q, prompts %q", code, stderr, stub.prompts)
			}
			if probed := probe.calls.Load() > 0; probed != hasGate {
				t.Errorf("probed = %v, want %v", probed, hasGate)
			}
		})
	}
}
