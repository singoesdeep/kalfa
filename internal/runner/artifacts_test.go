package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// This file ports tests/artifacts.test.ts: "where is the complete,
// untruncated evidence?" Every summary the run prints names a file, and that
// file exists.
//
// Left out here:
//   - 'keeps the reviewer's complete response, not just the count', 'keeps
//     the reviewer's raw text even when it could not be parsed' and
//     describe('artifacts: the reviewer is as visible as the builder') are in
//     review_test.go, with the reviewer harness.
//   - describe('kalfa followup reads what a real run left behind') needs
//     kalfa followup, which is G4.

// eventLog collects OnEvent events; gate output arrives from the gate's
// stream readers.
type eventLog struct {
	mu     sync.Mutex
	events []Event
}

func (l *eventLog) add(e Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, e)
}

func (l *eventLog) all() []Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.events)
}

// find is the first event of type typ that match accepts.
func (l *eventLog) find(typ string, match func(Event) bool) (Event, bool) {
	for _, e := range l.all() {
		if e.Type == typ && (match == nil || match(e)) {
			return e, true
		}
	}
	return Event{}, false
}

type artifactsHarness struct {
	runner  *Runner
	store   *state.StateStore
	journal *journal.Journal
	events  *eventLog
}

// artifactsHarness is the harness of tests/artifacts.test.ts: the runner's,
// with an ArtifactStore and an event collector.
func newArtifactsHarness(t *testing.T, repo string, configOver map[string]any, tasks []any, builder agents.Invoker) artifactsHarness {
	t.Helper()
	cfg := mustConfig(t, configOver)
	p, issues := plan.ParsePlan(map[string]any{"version": 1, "goal": "test", "tasks": tasks})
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
	events := &eventLog{}
	r := New(Options{
		Cwd:       repo,
		Config:    cfg,
		Plan:      p,
		PlanPath:  "plan.json",
		RunID:     "testrun",
		Store:     store,
		Journal:   j,
		Artifacts: artifacts,
		OnEvent:   events.add,
		MakeInvoker: func(role string) agents.Invoker {
			if role != "builder" {
				t.Fatalf("unexpected invoker role %q", role)
			}
			return builder
		},
	})
	return artifactsHarness{runner: r, store: store, journal: j, events: events}
}

func (h artifactsHarness) run(t *testing.T) {
	t.Helper()
	if _, err := h.runner.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func existsIn(repo, relative string) bool {
	_, err := os.Stat(filepath.Join(repo, filepath.FromSlash(relative)))
	return err == nil
}

func failedRun(message string) func(string) types.AgentRun {
	return func(string) types.AgentRun {
		run := okRun()
		run.Ok = false
		run.Error = &message
		return run
	}
}

func TestArtifactsPerAttempt(t *testing.T) {
	t.Parallel()
	// The reviewer half of the original ("the diff the reviewer was shown")
	// is the diff captured before review; here policy.review is false and
	// the same capture runs.
	t.Run("writes the builder report and the diff the reviewer was shown", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := newArtifactsHarness(t, repo, nil, []any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "hello\n")))
		h.run(t)

		dir := ".kalfa/runs/testrun/artifacts/T1/1"
		if !existsIn(repo, dir+"/builder.report.md") {
			t.Fatal("no builder.report.md")
		}
		if !existsIn(repo, dir+"/diff.patch") {
			t.Fatal("no diff.patch")
		}
		if patch := readText(t, filepath.Join(repo, dir, "diff.patch")); !strings.Contains(patch, "hello") {
			t.Fatalf("diff.patch = %q", patch)
		}
		if !existsIn(repo, dir+"/decision.json") {
			t.Fatal("no decision.json")
		}
	})

	t.Run("keeps each gate's streams separately, at a path the failure line cites", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := newArtifactsHarness(t, repo, map[string]any{
			"gates":  []any{gate("check", "echo to-stdout && echo to-stderr 1>&2 && exit 1")},
			"policy": policy("max_attempts", 1),
		}, []any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")))
		h.run(t)

		dir := ".kalfa/runs/testrun/artifacts/T1/1/gates"
		if out := readText(t, filepath.Join(repo, dir, "check.stdout.log")); !strings.Contains(out, "to-stdout") {
			t.Fatalf("stdout log = %q", out)
		}
		if out := readText(t, filepath.Join(repo, dir, "check.stderr.log")); !strings.Contains(out, "to-stderr") {
			t.Fatalf("stderr log = %q", out)
		}

		done, ok := h.events.find("gates_done", nil)
		if !ok {
			t.Fatal("no gates_done event")
		}
		results, _ := done.Get("results")
		gr := results.([]types.GateResult)
		if len(gr) == 0 || gr[0].StdoutPath == nil || *gr[0].StdoutPath != dir+"/check.stdout.log" {
			t.Fatalf("results = %+v", gr)
		}
	})

	t.Run("announces the exact gate command before running it", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := newArtifactsHarness(t, repo, map[string]any{"gates": []any{gate("check", "echo hi")}},
			[]any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")))
		h.run(t)

		start, ok := h.events.find("command_start", func(e Event) bool {
			phase, _ := e.Get("phase")
			return phase == "gate"
		})
		if !ok {
			t.Fatal("no gate command_start event")
		}
		if command, _ := start.Get("command"); command != "echo hi" {
			t.Fatalf("command = %v", command)
		}
	})

	t.Run("names the active phase as it happens, not afterwards", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := newArtifactsHarness(t, repo, map[string]any{"gates": []any{gate("check", "echo hi")}},
			[]any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")))
		h.run(t)

		phases := []string{}
		for _, e := range h.events.all() {
			if e.Type == "phase" {
				phase, _ := e.Get("phase")
				phases = append(phases, phase.(string))
			}
		}
		for _, want := range []string{"preparing", "builder", "collecting_diff", "commit"} {
			if !slices.Contains(phases, want) {
				t.Fatalf("phases %v lack %q", phases, want)
			}
		}
	})

	t.Run("makes a retry cite the attempt that caused it", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := newArtifactsHarness(t, repo, map[string]any{
			"gates":  []any{gate("check", `node -e "process.exit(process.argv[1]?0:0)"`)},
			"policy": policy("max_attempts", 2),
		}, []any{task("T1", "first")}, newStub(failedRun("worker exploded"), writes(t, repo, "a.txt", "x\n")))
		h.run(t)

		retry, ok := h.events.find("retrying", nil)
		if !ok {
			t.Fatal("no retrying event")
		}
		if causedBy, _ := retry.Get("causedBy"); causedBy != ".kalfa/runs/testrun/artifacts/T1/1" {
			t.Fatalf("causedBy = %v", causedBy)
		}

		var decision struct {
			Outcome string `json:"outcome"`
			Next    string `json:"next"`
			Reason  string `json:"reason"`
		}
		raw := readText(t, filepath.Join(repo, ".kalfa/runs/testrun/artifacts/T1/1/decision.json"))
		if err := json.Unmarshal([]byte(raw), &decision); err != nil {
			t.Fatal(err)
		}
		if decision.Outcome != "agent_failed" {
			t.Fatalf("outcome = %q", decision.Outcome)
		}
		if decision.Next != "retry" {
			t.Fatalf("next = %q", decision.Next)
		}
		if !strings.Contains(decision.Reason, "worker exploded") {
			t.Fatalf("reason = %q", decision.Reason)
		}
	})

	t.Run("points BLOCKED.md at the evidence rather than describing it", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := newArtifactsHarness(t, repo, map[string]any{
			"gates":  []any{gate("check", "exit 1")},
			"policy": policy("max_attempts", 1),
		}, []any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")))
		h.run(t)

		blocked := readText(t, filepath.Join(repo, "BLOCKED.md"))
		if !strings.Contains(blocked, "FULL EVIDENCE: .kalfa/runs/testrun/artifacts/T1/1/") {
			t.Fatalf("BLOCKED.md = %q", blocked)
		}
		if !strings.Contains(blocked, "gates/check.stdout.log") {
			t.Fatalf("BLOCKED.md = %q", blocked)
		}
	})

	t.Run("records the artifact directory on the attempt, so state.json cites it too", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := newArtifactsHarness(t, repo, nil, []any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")))
		h.run(t)

		attempts := h.store.Task("T1").Attempts
		if len(attempts) == 0 || attempts[0].ArtifactsDir == nil || *attempts[0].ArtifactsDir != ".kalfa/runs/testrun/artifacts/T1/1" {
			t.Fatalf("attempts = %+v", attempts)
		}
		if d := h.store.Run().RunDir; d == nil || *d != ".kalfa/runs/testrun" {
			t.Fatalf("runDir = %v", d)
		}
	})
}

func TestArtifactsTheEventStream(t *testing.T) {
	t.Parallel()
	t.Run("journals phases and commands, not only outcomes", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := newArtifactsHarness(t, repo, map[string]any{"gates": []any{gate("check", "echo hi")}},
			[]any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")))
		h.run(t)

		entries := h.journal.Read()
		types := []string{}
		for _, e := range entries {
			types = append(types, e["type"].(string))
		}
		for _, want := range []string{"phase", "command_started", "command_finished"} {
			if !slices.Contains(types, want) {
				t.Fatalf("journal types %v lack %q", types, want)
			}
		}

		var command map[string]any
		for _, e := range entries {
			if e["type"] == "command_started" && e["name"] == "check" {
				command = e
				break
			}
		}
		if command == nil {
			t.Fatal("no command_started for check")
		}
		if command["command"] != "echo hi" {
			t.Fatalf("command = %v", command["command"])
		}
		if command["phase"] != "gate" {
			t.Fatalf("phase = %v", command["phase"])
		}
		if command["attempt"] != float64(1) {
			t.Fatalf("attempt = %v", command["attempt"])
		}
	})

	t.Run("is append-only and stays parseable line by line", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := newArtifactsHarness(t, repo, nil, []any{task("T1", "first"), task("T2", "second")},
			newStub(writes(t, repo, "a.txt", "x\n"), writes(t, repo, "b.txt", "x\n")))
		h.run(t)

		raw := readText(t, filepath.Join(repo, ".kalfa", "journal.jsonl"))
		events := []map[string]any{}
		for _, line := range strings.Split(raw, "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			var e map[string]any
			if err := json.Unmarshal([]byte(line), &e); err != nil {
				t.Fatalf("unparseable line %q: %v", line, err)
			}
			events = append(events, e)
		}
		if len(events) <= 10 {
			t.Fatalf("only %d events", len(events))
		}
		for _, e := range events {
			if _, ok := e["at"].(string); !ok || e["runId"] != "testrun" {
				t.Fatalf("event = %v", e)
			}
		}
		if events[0]["type"] != "run_start" {
			t.Fatalf("first = %v", events[0]["type"])
		}
		if last := events[len(events)-1]["type"]; last != "run_end" {
			t.Fatalf("last = %v", last)
		}
	})

	t.Run("never commits its own artifacts into the user's history", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := newArtifactsHarness(t, repo, nil, []any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")))
		h.run(t)

		if log := gitIn(t, repo, "log", "--name-only", "--format="); strings.Contains(log, ".kalfa") {
			t.Fatalf("history holds .kalfa: %q", log)
		}
		if s := gitIn(t, repo, "status", "--porcelain"); s != "" {
			t.Fatalf("tree is not clean: %q", s)
		}
	})
}

// talkingBuilder is a builder that reports what a real CLI does while it
// runs: its spawn, both streams and a tool call, then writes a file.
type talkingBuilder struct {
	repo string
}

func (b *talkingBuilder) Provider() string { return "claude" }
func (b *talkingBuilder) Label() string    { return "stub" }

func (b *talkingBuilder) Invoke(_ context.Context, _ string, opts agents.InvokeOptions) (types.AgentRun, error) {
	opts.OnSpawn(agents.SpawnInfo{CommandLine: "claude -p", Pid: 4242})
	opts.OnOutput("stdout", `{"type":"assistant"}`+"\n")
	opts.OnOutput("stderr", "warming up\n")
	detail := "npm test"
	opts.OnToolEvent(types.ToolEvent{At: "2026-01-01T00:00:00.000Z", Name: "Bash", Detail: &detail})
	if err := os.WriteFile(filepath.Join(b.repo, "a.txt"), []byte("x\n"), 0o644); err != nil {
		return types.AgentRun{}, err
	}
	run := okRun()
	run.ToolEventsSupported = true
	return run, nil
}

// Not a case of tests/artifacts.test.ts: none of those stubs reports a
// spawn, a stream or a tool call, so this is what shows the builder's
// sinks land and are cited.
func TestArtifactsBuilderStreams(t *testing.T) {
	t.Parallel()
	repo := newRunnerRepo(t)
	h := newArtifactsHarness(t, repo, map[string]any{"observability": map[string]any{"capture_prompts": true}},
		[]any{task("T1", "first")}, &talkingBuilder{repo: repo})
	h.run(t)

	dir := ".kalfa/runs/testrun/artifacts/T1/1"
	if out := readText(t, filepath.Join(repo, dir, "builder.stdout.log")); out != `{"type":"assistant"}`+"\n" {
		t.Fatalf("builder.stdout.log = %q", out)
	}
	if out := readText(t, filepath.Join(repo, dir, "builder.stderr.log")); out != "warming up\n" {
		t.Fatalf("builder.stderr.log = %q", out)
	}
	want := `{"at":"2026-01-01T00:00:00.000Z","name":"Bash","detail":"npm test","taskId":"T1","attempt":1}` + "\n"
	if out := readText(t, filepath.Join(repo, dir, "builder.tools.jsonl")); out != want {
		t.Fatalf("builder.tools.jsonl = %q, want %q", out, want)
	}

	start, ok := h.events.find("command_start", func(e Event) bool {
		phase, _ := e.Get("phase")
		return phase == "builder"
	})
	if !ok {
		t.Fatal("no builder command_start")
	}
	keys := []string{}
	for _, f := range start.Fields {
		keys = append(keys, f.Key)
	}
	if want := []string{"taskId", "attempt", "phase", "name", "command", "pid", "stdoutPath", "stderrPath"}; !slices.Equal(keys, want) {
		t.Fatalf("command_start keys = %v, want %v", keys, want)
	}
	if _, ok := h.events.find("tool_event", nil); !ok {
		t.Fatal("no tool_event")
	}
	if _, ok := h.events.find("output", func(e Event) bool { s, _ := e.Get("stream"); return s == "stderr" }); !ok {
		t.Fatal("no stderr output event")
	}

	var decision struct {
		Evidence []string `json:"evidence"`
	}
	if err := json.Unmarshal([]byte(readText(t, filepath.Join(repo, dir, "decision.json"))), &decision); err != nil {
		t.Fatal(err)
	}
	wantEvidence := []string{
		dir + "/builder.prompt.md", dir + "/builder.stdout.log", dir + "/builder.stderr.log", dir + "/builder.tools.jsonl",
		dir + "/builder.report.md", dir + "/diff.patch", dir + "/diff.stat.txt",
	}
	if !slices.Equal(decision.Evidence, wantEvidence) {
		t.Fatalf("evidence = %v, want %v", decision.Evidence, wantEvidence)
	}
	agentDone := false
	for _, e := range h.journal.Read() {
		if e["type"] == "agent_done" {
			agentDone = true
			if e["reportPath"] != dir+"/builder.report.md" || e["toolEventsPath"] != dir+"/builder.tools.jsonl" {
				t.Fatalf("agent_done = %v", e)
			}
		}
	}
	if !agentDone {
		t.Fatal("no agent_done in the journal")
	}
}

type decisionText struct {
	Reason   string   `json:"reason"`
	Evidence []string `json:"evidence"`
}

// readDecision reads the decision.json of the attempt whose artifacts are in
// dir.
func readDecision(t *testing.T, repo, dir string) decisionText {
	t.Helper()
	var d decisionText
	if err := json.Unmarshal([]byte(readText(t, filepath.Join(repo, dir, "decision.json"))), &d); err != nil {
		t.Fatal(err)
	}
	return d
}

// gatesDone is the gate results of each gates_done event in the journal.
func gatesDone(j *journal.Journal) [][]any {
	var out [][]any
	for _, e := range j.Read() {
		if e["type"] == "gates_done" {
			out = append(out, e["results"].([]any))
		}
	}
	return out
}

func sortedKeys(m map[string]any) []string {
	keys := []string{}
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// A gate's declared outputs (docs/VISUAL.md V1) are kept with the attempt.
func TestArtifactsGateOutputs(t *testing.T) {
	t.Parallel()
	const dir = ".kalfa/runs/testrun/artifacts/T1/1"
	globs := []any{".kalfa-shots/**/*.png"}

	t.Run("saves, cites and journals them, and commits none", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := newArtifactsHarness(t, repo, map[string]any{"gates": []any{
			outputsGate("shots", globs, "emit", ".kalfa-shots/sub/a.png"),
			helperGate("plain", "pass"),
		}}, []any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")))
		h.run(t)

		saved := dir + "/gates/shots/outputs/.kalfa-shots/sub/a.png"
		if got := readText(t, filepath.Join(repo, saved)); got != helperOutput {
			t.Fatalf("saved = %q", got)
		}
		if existsIn(repo, ".kalfa-shots") {
			t.Fatal("the output is still in the worktree")
		}
		commit := h.store.Task("T1").Commit
		if commit == nil {
			t.Fatal("T1 has no commit")
		}
		if files := gitIn(t, repo, "show", "--name-only", "--format=", *commit); files != "a.txt" {
			t.Fatalf("commit holds %q", files)
		}
		if s := gitIn(t, repo, "status", "--porcelain"); s != "" {
			t.Fatalf("status = %q", s)
		}

		results := gatesDone(h.journal)[0]
		shots, plain := results[0].(map[string]any), results[1].(map[string]any)
		if outputs, _ := shots["outputs"].([]any); !slices.Equal(outputs, []any{saved}) {
			t.Fatalf("journalled outputs = %v", shots["outputs"])
		}
		want := []string{"command", "durationMs", "exitCode", "name", "ok", "stderrPath", "stdoutPath"}
		if keys := sortedKeys(plain); !slices.Equal(keys, want) {
			t.Fatalf("a gate without outputs journals %v, want %v", keys, want)
		}

		evidence := readDecision(t, repo, dir).Evidence
		at := slices.Index(evidence, dir+"/gates/shots.stderr.log")
		if at < 0 || at+1 >= len(evidence) || evidence[at+1] != saved {
			t.Fatalf("evidence = %q", evidence)
		}
		loaded, err := state.ReadStateFile(filepath.Join(repo, ".kalfa", "state.json"))
		if err != nil || loaded == nil {
			t.Fatalf("state: %v, %v", loaded, err)
		}
		rec, ok := loaded.Record.Tasks.Get("T1")
		if !ok {
			t.Fatal("no T1 in state.json")
		}
		if got := rec.Attempts[0].Gates[0].Outputs; !slices.Equal(got, []string{saved}) {
			t.Fatalf("outputs in state.json = %q", got)
		}
	})

	t.Run("a gate that produced none fails the attempt and says why", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		var retryPrompt string
		h := newArtifactsHarness(t, repo, map[string]any{
			"gates":  []any{outputsGate("shots", globs, "pass")},
			"policy": policy("max_attempts", 2),
		}, []any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n"), func(prompt string) types.AgentRun {
			retryPrompt = prompt
			return okRun()
		}))
		h.run(t)

		if got := outcomes(h.store.Task("T1")); !slices.Equal(got, []state.AttemptOutcome{state.OutcomeGateFailed, state.OutcomeGateFailed}) {
			t.Fatalf("outcomes = %v", got)
		}
		if !strings.Contains(retryPrompt, "declared outputs missing") {
			t.Fatalf("retry prompt:\n%s", retryPrompt)
		}
		if got, want := readDecision(t, repo, dir).Reason, "shots: declared outputs missing: .kalfa-shots/**/*.png"; got != want {
			t.Fatalf("reason = %q, want %q", got, want)
		}
	})

	t.Run("an output that cannot be saved fails the gate, not the run", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		// A file where the gate's artifact directory has to go.
		writeFile(t, filepath.Join(repo, dir, "gates", "shots"), "in the way")
		h := newArtifactsHarness(t, repo, map[string]any{
			"gates":  []any{outputsGate("shots", globs, "emit", ".kalfa-shots/a.png")},
			"policy": policy("max_attempts", 1),
		}, []any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")))
		h.run(t)

		if got := readDecision(t, repo, dir).Reason; !strings.HasPrefix(got, "shots: could not save declared output .kalfa-shots/a.png: ") {
			t.Fatalf("reason = %q", got)
		}
	})

	t.Run("without artifacts they are removed and not recorded", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := harness(t, repo, map[string]any{"gates": []any{outputsGate("shots", globs, "emit", ".kalfa-shots/a.png")}},
			[]any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")))
		h.run(t)

		if existsIn(repo, ".kalfa-shots") {
			t.Fatal("the output is still in the worktree")
		}
		if files := gitIn(t, repo, "log", "--name-only", "--format="); strings.Contains(files, ".png") {
			t.Fatalf("history holds an output: %q", files)
		}
		g := h.store.Task("T1").Attempts[0].Gates[0]
		if !g.Ok || g.Outputs != nil || g.SkippedOutputs != nil {
			t.Fatalf("gate = %+v", g)
		}
		if raw := readText(t, filepath.Join(repo, ".kalfa", "journal.jsonl")); strings.Contains(raw, `"outputs"`) {
			t.Fatalf("journal names outputs:\n%s", raw)
		}
	})
}

// The log of the server a gate runs against (docs/VISUAL.md V4) is kept with
// the attempt.
func TestArtifactsServeLog(t *testing.T) {
	t.Parallel()
	const dir = ".kalfa/runs/testrun/artifacts/T1/1"
	const log = dir + "/gates/smoke/serve.log"

	t.Run("keeps it redacted, and records, journals and cites it", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		h := newArtifactsHarness(t, repo, map[string]any{"gates": []any{
			serveGate("smoke", "serve", "{port}"),
			helperGate("plain", "pass"),
		}}, []any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n")))
		h.run(t)

		text := readText(t, filepath.Join(repo, log))
		if !strings.Contains(text, "token ") || !strings.Contains(text, "serving PORT=") {
			t.Errorf("serve.log = %q", text)
		}
		if strings.Contains(text, serveSecret) {
			t.Errorf("serve.log is not redacted: %q", text)
		}

		plainKeys := []string{"command", "durationMs", "exitCode", "name", "ok", "stderrPath", "stdoutPath"}
		results := gatesDone(h.journal)[0]
		smoke, plain := results[0].(map[string]any), results[1].(map[string]any)
		if smoke["ok"] != true || smoke["serveLogPath"] != log {
			t.Errorf("journalled = %v", smoke)
		}
		if keys := sortedKeys(plain); !slices.Equal(keys, plainKeys) {
			t.Errorf("a gate without serve journals %v, want %v", keys, plainKeys)
		}
		for name, want := range map[string]any{"smoke": log, "plain": nil} {
			end, ok := h.events.find("command_end", func(e Event) bool { n, _ := e.Get("name"); return n == name })
			if !ok {
				t.Fatalf("no command_end for %s", name)
			}
			var got any
			for _, f := range end.Fields {
				if f.Key == "serveLogPath" {
					got = f.Value
				}
			}
			if got != want {
				t.Errorf("%s: command_end serveLogPath = %v, want %v", name, got, want)
			}
		}

		evidence := readDecision(t, repo, dir).Evidence
		at := slices.Index(evidence, dir+"/gates/smoke.stderr.log")
		if at < 0 || at+1 >= len(evidence) || evidence[at+1] != log {
			t.Errorf("evidence = %q", evidence)
		}
		loaded, err := state.ReadStateFile(filepath.Join(repo, ".kalfa", "state.json"))
		if err != nil || loaded == nil {
			t.Fatalf("state: %v, %v", loaded, err)
		}
		rec, ok := loaded.Record.Tasks.Get("T1")
		if !ok {
			t.Fatal("no T1 in state.json")
		}
		recorded := rec.Attempts[0].Gates
		if got := recorded[0].ServeLogPath; got == nil || *got != log {
			t.Errorf("serveLogPath in state.json = %v", got)
		}
		raw, err := json.Marshal(recorded[1])
		if err != nil {
			t.Fatal(err)
		}
		var keys map[string]any
		if err := json.Unmarshal(raw, &keys); err != nil {
			t.Fatal(err)
		}
		if got, want := sortedKeys(keys), []string{"command", "durationMs", "exitCode", "name", "ok", "output", "stderrPath", "stdoutPath"}; !slices.Equal(got, want) {
			t.Errorf("a gate without serve records %v, want %v", got, want)
		}
	})

	t.Run("a server that never becomes ready fails the attempt and its output reaches the builder", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		var retryPrompt string
		h := newArtifactsHarness(t, repo, map[string]any{
			"gates":  []any{serveGate("smoke", "crash")},
			"policy": policy("max_attempts", 2),
		}, []any{task("T1", "first")}, newStub(writes(t, repo, "a.txt", "x\n"), func(prompt string) types.AgentRun {
			retryPrompt = prompt
			return okRun()
		}))
		h.run(t)

		if got := outcomes(h.store.Task("T1")); !slices.Equal(got, []state.AttemptOutcome{state.OutcomeGateFailed, state.OutcomeGateFailed}) {
			t.Fatalf("outcomes = %v", got)
		}
		for _, want := range []string{"server never became ready", "server-line-11", "server-line-60"} {
			if !strings.Contains(retryPrompt, want) {
				t.Errorf("no %q in the retry prompt:\n%s", want, retryPrompt)
			}
		}
		if strings.Contains(retryPrompt, "server-line-10") {
			t.Errorf("the retry prompt holds more than the last 50 lines:\n%s", retryPrompt)
		}
		if text := readText(t, filepath.Join(repo, log)); !strings.Contains(text, "server-line-01") {
			t.Errorf("serve.log = %q", text)
		}
	})
}
