package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/prompts"
	"github.com/singoesdeep/kalfa/internal/types"
)

// stubReviewer is an agents.Invoker that records what it was asked and
// returns a canned run.
type stubReviewer struct {
	label  string
	run    types.AgentRun
	err    error
	calls  int
	prompt string
	opts   agents.InvokeOptions
}

func (s *stubReviewer) Provider() string { return "codex" }
func (s *stubReviewer) Label() string    { return s.label }
func (s *stubReviewer) Invoke(_ context.Context, prompt string, opts agents.InvokeOptions) (types.AgentRun, error) {
	s.calls++
	s.prompt = prompt
	s.opts = opts
	return s.run, s.err
}

var _ agents.Invoker = (*stubReviewer)(nil)

type captured struct{ kind, content string }

// recorder is a Capture callback that keeps every capture and returns a
// path per kind.
type recorder struct{ got []captured }

func (r *recorder) capture(kind, content string) string {
	r.got = append(r.got, captured{kind, content})
	return ".kalfa/runs/r1/review-" + kind + ".txt"
}

func (r *recorder) content(t *testing.T, kind string) string {
	t.Helper()
	for _, c := range r.got {
		if c.kind == kind {
			return c.content
		}
	}
	t.Fatalf("no %s capture in %v", kind, r.got)
	return ""
}

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// newReviewRepo makes a repository with one commit and an uncommitted
// change to src/app.ts.
func newReviewRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitRun(t, dir, "init", "-q", "-b", "main")
	gitRun(t, dir, "config", "user.email", "test@example.com")
	gitRun(t, dir, "config", "user.name", "Test")
	gitRun(t, dir, "config", "commit.gpgsign", "false")
	gitRun(t, dir, "config", "core.autocrlf", "false")
	write(t, dir, "src/app.ts", "export const a = 1;\n")
	gitRun(t, dir, "add", "-A")
	gitRun(t, dir, "commit", "-q", "-m", "init")
	write(t, dir, "src/app.ts", "export const a = 2; // INLINE-MARKER\n")
	return dir
}

func write(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func testTask() plan.Task {
	return plan.Task{
		ID:         "T3",
		Title:      "Add the widget",
		Details:    "Build it.",
		Deps:       []string{},
		Files:      []string{"src/app.ts"},
		Acceptance: []string{"it works"},
	}
}

func okRun(text string) types.AgentRun {
	return types.AgentRun{Text: text, Ok: true, CostUsd: 0.25, DurationMs: 1200}
}

func baseOptions(dir string, reviewer agents.Invoker, rec *recorder) ReviewOptions {
	return ReviewOptions{
		Reviewer:     reviewer,
		Task:         testTask(),
		Cwd:          dir,
		GateCommands: []string{"npm test"},
		Policy:       config.Policy{BlockingSeverity: "major"},
		Capture:      rec.capture,
	}
}

const outsideFinding = `{"findings":[{"severity":"blocker","summary":"deleted the config loader","file":"src/config.ts","line":3,"suggestion":null,"claim":"file_changed"}]}`

func TestReviewTaskRequestCapture(t *testing.T) {
	dir := newReviewRepo(t)
	stub := &stubReviewer{label: "codex:gpt-5", run: okRun(`{"findings":[]}`)}
	rec := &recorder{}
	opts := baseOptions(dir, stub, rec)
	opts.GateCommands = []string{"npm test", "go vet ./..."}
	opts.Upcoming = []prompts.TaskRef{{ID: "T4", Title: "Ship it — ünïcode"}}

	if _, err := ReviewTask(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	want := `{
  "reviewer": "codex:gpt-5",
  "task": "T3",
  "blockingSeverity": "major",
  "gateCommands": [
    "npm test",
    "go vet ./..."
  ],
  "protectedCallout": null,
  "promptChars": ` + itoa(jsstr.Len(stub.prompt)) + `
}`
	if got := rec.content(t, "request"); got != want {
		t.Fatalf("request capture:\n%s\nwant:\n%s", got, want)
	}
	if jsstr.Len(stub.prompt) == len(stub.prompt) {
		t.Fatalf("the prompt should hold non-ASCII text, so UTF-16 and byte lengths differ")
	}
	kinds := []string{}
	for _, c := range rec.got {
		kinds = append(kinds, c.kind)
	}
	if strings.Join(kinds, ",") != "request,raw,findings" {
		t.Fatalf("capture order %v", kinds)
	}
}

func TestReviewTaskRequestCaptureEscaping(t *testing.T) {
	dir := newReviewRepo(t)
	stub := &stubReviewer{label: "claude", run: okRun(`{"findings":[]}`)}
	rec := &recorder{}
	opts := baseOptions(dir, stub, rec)
	callout := "touches <a> & \"b\"\u2028next"
	opts.ProtectedCallout = &callout
	opts.GateCommands = nil

	if _, err := ReviewTask(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"reviewer\": \"claude\",\n  \"task\": \"T3\",\n  \"blockingSeverity\": \"major\",\n" +
		"  \"gateCommands\": [],\n  \"protectedCallout\": \"touches <a> & \\\"b\\\"\u2028next\",\n" +
		"  \"promptChars\": " + itoa(jsstr.Len(stub.prompt)) + "\n}"
	if got := rec.content(t, "request"); got != want {
		t.Fatalf("request capture:\n%q\nwant:\n%q", got, want)
	}
	if !strings.Contains(stub.prompt, callout) {
		t.Fatalf("prompt lacks the protected callout")
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestReviewTaskInvokeOptions(t *testing.T) {
	dir := newReviewRepo(t)
	stub := &stubReviewer{label: "codex", run: okRun(`{"findings":[]}`)}
	rec := &recorder{}
	opts := baseOptions(dir, stub, rec)
	budget := 1.5
	opts.MaxBudgetUsd = &budget
	opts.SystemPrompt = "be strict"
	spawned := 0
	opts.OnSpawn = func(agents.SpawnInfo) { spawned++ }
	outputs := 0
	opts.OnOutput = func(string, string) { outputs++ }

	if _, err := ReviewTask(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	schema, ok := stub.opts.OutputSchema.(json.RawMessage)
	if !ok || !bytes.Equal(schema, prompts.ReviewOutputSchema) {
		t.Fatalf("OutputSchema = %#v, want prompts.ReviewOutputSchema", stub.opts.OutputSchema)
	}
	if stub.opts.Cwd != dir || stub.opts.SystemPrompt != "be strict" || stub.opts.MaxBudgetUsd != &budget {
		t.Fatalf("pass-through options wrong: %+v", stub.opts)
	}
	stub.opts.OnSpawn(agents.SpawnInfo{})
	stub.opts.OnOutput("stdout", "x")
	if spawned != 1 || outputs != 1 {
		t.Fatalf("callbacks not passed through")
	}
	if stub.opts.DenyCommands != nil || stub.opts.OnToolEvent != nil {
		t.Fatalf("unexpected options set: %+v", stub.opts)
	}
}

func TestReviewTaskPromptCarriesInlinePatch(t *testing.T) {
	dir := newReviewRepo(t)
	stub := &stubReviewer{label: "codex", run: okRun(`{"findings":[]}`)}
	rec := &recorder{}
	if _, err := ReviewTask(context.Background(), baseOptions(dir, stub, rec)); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"```diff",
		"+export const a = 2; // INLINE-MARKER",
		"Files (`git diff HEAD --name-only` + untracked): src/app.ts",
		"This is the complete diff.",
	} {
		if !strings.Contains(stub.prompt, want) {
			t.Fatalf("prompt lacks %q:\n%s", want, stub.prompt)
		}
	}
}

func TestReviewTaskFailedRun(t *testing.T) {
	dir := newReviewRepo(t)
	msg := "codex exited with code 1"
	note := "retried once"
	run := types.AgentRun{Text: "partial output", Ok: false, CostUsd: 0.1, DurationMs: 50, Error: &msg, Note: &note}
	stub := &stubReviewer{label: "codex", run: run}
	rec := &recorder{}

	r, err := ReviewTask(context.Background(), baseOptions(dir, stub, rec))
	if err != nil {
		t.Fatal(err)
	}
	if r.Error == nil || *r.Error != msg {
		t.Fatalf("error = %v", r.Error)
	}
	if r.RawPath == nil || *r.RawPath != ".kalfa/runs/r1/review-raw.txt" {
		t.Fatalf("rawPath = %v", r.RawPath)
	}
	if rec.content(t, "raw") != "partial output" {
		t.Fatalf("raw capture wrong")
	}
	if r.Note == nil || *r.Note != note || r.FindingsPath != nil {
		t.Fatalf("note/findingsPath wrong: %+v", r)
	}
	if r.Findings == nil || r.Blocking == nil || r.Discarded == nil ||
		len(r.Findings)+len(r.Blocking)+len(r.Discarded) != 0 {
		t.Fatalf("finding lists should be empty and non-nil: %+v", r)
	}
	if r.CostUsd != 0.1 || r.DurationMs != 50 {
		t.Fatalf("cost/duration wrong: %+v", r)
	}
}

func TestReviewTaskFailedRunWithoutError(t *testing.T) {
	dir := newReviewRepo(t)
	stub := &stubReviewer{label: "codex", run: types.AgentRun{Ok: false}}
	rec := &recorder{}

	r, err := ReviewTask(context.Background(), baseOptions(dir, stub, rec))
	if err != nil {
		t.Fatal(err)
	}
	if r.Error == nil || *r.Error != "reviewer failed" {
		t.Fatalf("error = %v", r.Error)
	}
	if r.RawPath != nil {
		t.Fatalf("an empty text must not be captured")
	}
	for _, c := range rec.got {
		if c.kind != "request" {
			t.Fatalf("unexpected %s capture", c.kind)
		}
	}
}

func TestReviewTaskUnparseableOutput(t *testing.T) {
	dir := newReviewRepo(t)
	// One ASCII character first, so unit 500 falls inside a surrogate pair.
	text := "x" + strings.Repeat("😀", 400)
	stub := &stubReviewer{label: "codex", run: okRun(text)}
	rec := &recorder{}

	r, err := ReviewTask(context.Background(), baseOptions(dir, stub, rec))
	if err != nil {
		t.Fatal(err)
	}
	const prefix = "reviewer returned unparseable output: "
	if r.Error == nil || !strings.HasPrefix(*r.Error, prefix) {
		t.Fatalf("error = %v", r.Error)
	}
	tail := strings.TrimPrefix(*r.Error, prefix)
	if jsstr.Len(tail) != 500 {
		t.Fatalf("tail is %d UTF-16 units, want 500", jsstr.Len(tail))
	}
	// 1 + 249 pairs = 499 units, then half a pair, which Node writes as U+FFFD.
	if want := "x" + strings.Repeat("😀", 249) + "\uFFFD"; tail != want {
		t.Fatalf("tail = %q", tail)
	}
	if r.RawPath == nil || rec.content(t, "raw") != text {
		t.Fatalf("the full text should be captured raw")
	}
	if r.FindingsPath != nil || len(r.Findings) != 0 || r.Findings == nil {
		t.Fatalf("unexpected findings: %+v", r)
	}
}

func TestReviewTaskDiscardsRefutedClaim(t *testing.T) {
	dir := newReviewRepo(t)
	stub := &stubReviewer{label: "codex", run: okRun(outsideFinding)}
	rec := &recorder{}
	opts := baseOptions(dir, stub, rec)
	opts.ChangedFiles = []string{"src/app.ts"}

	r, err := ReviewTask(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Discarded) != 1 || r.Discarded[0].Summary != "deleted the config loader" {
		t.Fatalf("discarded = %+v", r.Discarded)
	}
	if len(r.Blocking) != 0 || r.Blocking == nil {
		t.Fatalf("a refuted finding must not block: %+v", r.Blocking)
	}
	if len(r.Findings) != 1 || r.Findings[0].Check == nil || r.Findings[0].Check.Status != "unsupported" {
		t.Fatalf("findings = %+v", r.Findings)
	}
	if r.Error != nil || r.FindingsPath == nil || *r.FindingsPath != ".kalfa/runs/r1/review-findings.txt" {
		t.Fatalf("result = %+v", r)
	}
	// The prompt lists the supplied files, not git's.
	if !strings.Contains(stub.prompt, "untracked): src/app.ts\n") {
		t.Fatalf("prompt file list wrong")
	}
}

func TestReviewTaskWithoutChangedFilesKeepsClaims(t *testing.T) {
	dir := newReviewRepo(t)
	stub := &stubReviewer{label: "codex", run: okRun(outsideFinding)}
	rec := &recorder{}

	r, err := ReviewTask(context.Background(), baseOptions(dir, stub, rec))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Discarded) != 0 || r.Discarded == nil {
		t.Fatalf("nothing should be discarded: %+v", r.Discarded)
	}
	if len(r.Blocking) != 1 || len(r.Findings) != 1 || r.Findings[0].Check != nil {
		t.Fatalf("result = %+v", r)
	}
}

func TestReviewTaskEmptyChangedFilesStillChecks(t *testing.T) {
	dir := newReviewRepo(t)
	stub := &stubReviewer{label: "codex", run: okRun(outsideFinding)}
	opts := baseOptions(dir, stub, &recorder{})
	opts.ChangedFiles = []string{}

	r, err := ReviewTask(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Discarded) != 1 || len(r.Blocking) != 0 {
		t.Fatalf("an empty, supplied list still checks claims: %+v", r)
	}
}

func TestReviewTaskBlockingThreshold(t *testing.T) {
	dir := newReviewRepo(t)
	text := "Here you go:\n```json\n" + `{"findings":[
	{"severity":"blocker","summary":"b","file":null,"line":null,"suggestion":null,"claim":null},
	{"severity":"major","summary":"M","file":null,"line":null,"suggestion":null,"claim":null},
	{"severity":"minor","summary":"m","file":null,"line":null,"suggestion":null,"claim":null}]}` + "\n```"
	for _, tc := range []struct {
		threshold string
		want      string
	}{
		{"blocker", "b"},
		{"major", "b,M"},
		{"minor", "b,M,m"},
	} {
		t.Run(tc.threshold, func(t *testing.T) {
			stub := &stubReviewer{label: "codex", run: okRun(text)}
			opts := baseOptions(dir, stub, &recorder{})
			opts.Policy.BlockingSeverity = tc.threshold
			r, err := ReviewTask(context.Background(), opts)
			if err != nil {
				t.Fatal(err)
			}
			got := []string{}
			for _, f := range r.Blocking {
				got = append(got, f.Summary)
			}
			if strings.Join(got, ",") != tc.want || len(r.Findings) != 3 {
				t.Fatalf("blocking = %v, want %s", got, tc.want)
			}
		})
	}
}

func TestReviewTaskFindingsCapture(t *testing.T) {
	dir := newReviewRepo(t)
	stub := &stubReviewer{label: "codex", run: okRun(outsideFinding)}
	rec := &recorder{}
	opts := baseOptions(dir, stub, rec)
	opts.ChangedFiles = []string{"src/app.ts"}

	if _, err := ReviewTask(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	finding := `{
      "severity": "blocker",
      "summary": "deleted the config loader",
      "file": "src/config.ts",
      "line": 3,
      "claim": "file_changed",
      "check": {
        "status": "unsupported",
        "reason": "claims this diff changed ` + "`src/config.ts`" + `, but git shows it untouched (1 file(s) changed)"
      }
    }`
	want := "{\n  \"findings\": [\n    " + finding + "\n  ],\n  \"discarded\": [\n    " + finding + "\n  ]\n}\n"
	if got := rec.content(t, "findings"); got != want {
		t.Fatalf("findings capture:\n%s\nwant:\n%s", got, want)
	}

	// A clean review writes empty arrays.
	stub.run = okRun(`{"findings":[]}`)
	rec.got = nil
	opts.ChangedFiles = nil
	if _, err := ReviewTask(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if got := rec.content(t, "findings"); got != "{\n  \"findings\": [],\n  \"discarded\": []\n}\n" {
		t.Fatalf("empty findings capture: %q", got)
	}
}

func TestReviewTaskCostFields(t *testing.T) {
	dir := newReviewRepo(t)
	unknown := types.CostUnknown
	exceeded := true
	run := okRun(`{"findings":[]}`)
	run.CostQuality = &unknown
	run.BudgetExceeded = &exceeded
	stub := &stubReviewer{label: "codex", run: run}

	r, err := ReviewTask(context.Background(), baseOptions(dir, stub, &recorder{}))
	if err != nil {
		t.Fatal(err)
	}
	if r.CostQuality == nil || *r.CostQuality != types.CostUnknown || r.CostKnown == nil || *r.CostKnown {
		t.Fatalf("cost fields wrong: %+v", r)
	}
	if r.BudgetExceeded == nil || !*r.BudgetExceeded {
		t.Fatalf("budgetExceeded should be set")
	}

	stub.run = okRun(`{"findings":[]}`)
	r, err = ReviewTask(context.Background(), baseOptions(dir, stub, &recorder{}))
	if err != nil {
		t.Fatal(err)
	}
	if *r.CostQuality != types.CostReported || !*r.CostKnown || r.BudgetExceeded != nil || r.Note != nil {
		t.Fatalf("cost fields wrong: %+v", r)
	}
}

func TestReviewTaskInvokeError(t *testing.T) {
	dir := newReviewRepo(t)
	boom := errors.New("spawn failed")
	stub := &stubReviewer{label: "codex", err: boom}
	rec := &recorder{}

	_, err := ReviewTask(context.Background(), baseOptions(dir, stub, rec))
	if err != boom {
		t.Fatalf("err = %v, want the Invoke error as is", err)
	}
	if len(rec.got) != 1 || rec.got[0].kind != "request" {
		t.Fatalf("only the request should be captured: %v", rec.got)
	}
}

func TestReviewTaskWithoutCapture(t *testing.T) {
	dir := newReviewRepo(t)
	stub := &stubReviewer{label: "codex", run: okRun(outsideFinding)}
	opts := baseOptions(dir, stub, &recorder{})
	opts.Capture = nil

	r, err := ReviewTask(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if r.RawPath != nil || r.FindingsPath != nil || len(r.Findings) != 1 {
		t.Fatalf("result = %+v", r)
	}
}

func TestInlineDiff(t *testing.T) {
	t.Run("carries the patch and git's file list", func(t *testing.T) {
		dir := newReviewRepo(t)
		write(t, dir, "notes.md", "new\n")
		d := InlineDiff(dir, nil)
		if d == nil || d.Truncated || !strings.Contains(d.Patch, "INLINE-MARKER") {
			t.Fatalf("diff = %+v", d)
		}
		if strings.Join(d.Files, ",") != "notes.md,src/app.ts" && strings.Join(d.Files, ",") != "src/app.ts,notes.md" {
			t.Fatalf("files = %v", d.Files)
		}
	})

	t.Run("uses supplied files, even an empty list", func(t *testing.T) {
		dir := newReviewRepo(t)
		d := InlineDiff(dir, []string{})
		if d == nil || d.Files == nil || len(d.Files) != 0 {
			t.Fatalf("diff = %+v", d)
		}
	})

	t.Run("truncates past 80000 UTF-16 units", func(t *testing.T) {
		dir := newReviewRepo(t)
		write(t, dir, "big.txt", strings.Repeat("a", 99)+"\n")
		gitRun(t, dir, "add", "big.txt")
		write(t, dir, "big.txt", strings.Repeat(strings.Repeat("b", 99)+"\n", 1000))
		d := InlineDiff(dir, nil)
		if d == nil || !d.Truncated || jsstr.Len(d.Patch) != InlineDiffMaxChars {
			t.Fatalf("diff truncated=%v len=%d", d != nil && d.Truncated, jsstr.Len(d.Patch))
		}
	})

	t.Run("counts UTF-16 units, not bytes", func(t *testing.T) {
		dir := newReviewRepo(t)
		// 30000 three-byte characters: 90000 bytes, 30000 units.
		write(t, dir, "src/app.ts", strings.Repeat("€", 30000)+"\n")
		d := InlineDiff(dir, nil)
		if d == nil || d.Truncated || len(d.Patch) <= InlineDiffMaxChars {
			t.Fatalf("diff truncated=%v bytes=%d", d != nil && d.Truncated, len(d.Patch))
		}
	})

	t.Run("returns nil outside a git repository", func(t *testing.T) {
		if d := InlineDiff(t.TempDir(), nil); d != nil {
			t.Fatalf("diff = %+v", d)
		}
		if d := InlineDiff(t.TempDir(), []string{"a"}); d != nil {
			t.Fatalf("diff = %+v", d)
		}
	})
}

func TestReviewTaskOutsideRepoStillReviews(t *testing.T) {
	stub := &stubReviewer{label: "codex", run: okRun(`{"findings":[]}`)}
	r, err := ReviewTask(context.Background(), baseOptions(t.TempDir(), stub, &recorder{}))
	if err != nil || r.Error != nil {
		t.Fatalf("r=%+v err=%v", r, err)
	}
	if stub.calls != 1 || strings.Contains(stub.prompt, "```diff") {
		t.Fatalf("a tree git cannot diff is reviewed without the inline diff")
	}
}
