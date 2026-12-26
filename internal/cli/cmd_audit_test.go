package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/audit"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/process"
)

const (
	passingTest = "package tiny\n\nimport \"testing\"\n\nfunc TestTwo(t *testing.T) {\n\tif Two() != 2 {\n\t\tt.Fatal()\n\t}\n}\n"
	failingTest = "package tiny\n\nimport \"testing\"\n\nfunc TestTwo(t *testing.T) { t.Fatal(\"broken\") }\n"
	hangingTest = "package tiny\n\nimport (\n\t\"testing\"\n\t\"time\"\n)\n\nfunc TestTwo(t *testing.T) { time.Sleep(5 * time.Minute) }\n"
)

// auditRepo is a committed Go module without dependencies, whose test file is
// test. files are more files of the commit, as pairs of a name and a text.
func auditRepo(t *testing.T, test string, files ...string) string {
	t.Helper()
	// Not the machine's real slots, which another run may hold.
	t.Setenv(process.GateSlotDirEnv, t.TempDir())
	dir := gitRepo(t)
	for _, setting := range [][2]string{
		{"user.email", "test@example.com"}, {"user.name", "Test"},
		{"commit.gpgsign", "false"}, {"core.autocrlf", "false"},
	} {
		gitIn(t, dir, "config", setting[0], setting[1])
	}
	files = append([]string{
		"go.mod", "module example.com/tiny\n\ngo 1.21\n",
		"tiny.go", "package tiny\n\n// Two is 2.\nfunc Two() int { return 2 }\n",
		"tiny_test.go", test,
	}, files...)
	for i := 0; i < len(files); i += 2 {
		writeFile(t, filepath.Join(dir, filepath.FromSlash(files[i])), files[i+1])
	}
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", "tiny")
	return dir
}

var wrotePath = regexp.MustCompile(`(?m)^wrote (.+)$`)

// wrote are the paths an audit printed, which all have to exist, relative to
// dir and with forward slashes.
func wrote(t *testing.T, dir, stdout string) []string {
	t.Helper()
	paths := []string{}
	for _, m := range wrotePath.FindAllStringSubmatch(stdout, -1) {
		path, err := filepath.EvalSymlinks(m[1])
		if err != nil {
			t.Fatal(err)
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			t.Fatal(err)
		}
		paths = append(paths, filepath.ToSlash(rel))
	}
	return paths
}

func TestAuditCommand(t *testing.T) {
	t.Run("writes to .kalfa/audit/<id>/ and leaves the project alone", func(t *testing.T) {
		dir := auditRepo(t, passingTest, ".github/workflows/ci.yml",
			"on: push\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n      - run: ./deploy.sh\n")
		stdout, stderr, code := runIn(t, dir, "audit")
		if code != 0 || stderr != "" {
			t.Fatalf("code %d stderr %q\n%s", code, stderr, stdout)
		}
		paths := wrote(t, dir, stdout)
		if len(paths) != 3 {
			t.Fatalf("wrote %v", paths)
		}
		for i, name := range []string{"AUDIT.md", "kalfa.audit.yaml", "kalfa.findings.json"} {
			if !regexp.MustCompile(`^\.kalfa/audit/[^/]+/` + regexp.QuoteMeta(name) + `$`).MatchString(paths[i]) {
				t.Errorf("wrote %s, want %s", paths[i], name)
			}
		}
		if status := gitIn(t, dir, "status", "--porcelain"); status != "" {
			t.Errorf("git status: %s", status)
		}
		for _, want := range []string{
			`running test: go test \./\.\.\.\n`, `running test again`,
			`  ✓ go build \./\.\.\.  \d+\.\ds  passed\n`, `  ✓ go vet \./\.\.\.  \d+\.\ds  passed\n`,
			`  ✓ go test \./\.\.\.  \d+\.\ds  passed\n`,
			`\n1 command in the CI files not run`, `\n0 new findings\n`, "`kalfa audit --write`",
		} {
			if !regexp.MustCompile(want).MatchString(stdout) {
				t.Errorf("no %s in\n%s", want, stdout)
			}
		}
		mustNotContain(t, stdout, "--setup")
		mustNotContain(t, stdout, "kalfa plan")
		mustNotContain(t, stdout, "followup")
	})

	t.Run("a failing check is a finding, not a failure of the audit", func(t *testing.T) {
		stdout, stderr, code := runIn(t, auditRepo(t, failingTest), "audit", "--no-flaky")
		if code != 0 || stderr != "" {
			t.Fatalf("code %d stderr %q\n%s", code, stderr, stdout)
		}
		if !regexp.MustCompile(`  ✗ go test \./\.\.\.  \d+\.\ds  failed \(exit 1\)\n`).MatchString(stdout) {
			t.Errorf("no failed test in\n%s", stdout)
		}
		mustContain(t, stdout, "\n1 new finding\n")
	})

	t.Run("--write writes into the project, and the config validates with the starter plan", func(t *testing.T) {
		dir := auditRepo(t, failingTest, "kalfa.plan.json", config.ExamplePlan)
		stdout, stderr, code := runIn(t, dir, "audit", "--write")
		if code != 0 || stderr != "" {
			t.Fatalf("code %d stderr %q\n%s", code, stderr, stdout)
		}
		if got := strings.Join(wrote(t, dir, stdout), " "); got != "kalfa.findings.json docs/AUDIT.md kalfa.audit.yaml kalfa.yaml" {
			t.Errorf("wrote %s", got)
		}
		if readFile(t, filepath.Join(dir, "kalfa.yaml")) != readFile(t, filepath.Join(dir, "kalfa.audit.yaml")) {
			t.Error("kalfa.yaml is not a copy of kalfa.audit.yaml")
		}
		mustContain(t, stdout, "review kalfa.audit.yaml")
		mustContain(t, stdout, "commit the files")
		mustContain(t, stdout, "`kalfa plan \"fix what the audit found\"`")
		mustNotContain(t, stdout, "kalfa audit --write")
		mustNotContain(t, stdout, "followup")

		stdout, stderr, code = runIn(t, dir, "validate", "-c", "kalfa.audit.yaml")
		if code != 0 {
			t.Errorf("validate: code %d stderr %q\n%s", code, stderr, stdout)
		}
	})

	t.Run("--write keeps an existing kalfa.yaml", func(t *testing.T) {
		const mine = "# mine\nagents:\n  builder:\n    provider: claude\npolicy:\n  review: false\n"
		dir := auditRepo(t, passingTest, "kalfa.yaml", mine)
		stdout, stderr, code := runIn(t, dir, "audit", "--write", "--no-flaky")
		if code != 0 || stderr != "" {
			t.Fatalf("code %d stderr %q\n%s", code, stderr, stdout)
		}
		if got := readFile(t, filepath.Join(dir, "kalfa.yaml")); got != mine {
			t.Errorf("kalfa.yaml is now\n%s", got)
		}
		if got := strings.Join(wrote(t, dir, stdout), " "); got != "docs/AUDIT.md kalfa.audit.yaml" {
			t.Errorf("wrote %s", got)
		}
		mustContain(t, stdout, "which was left alone")
		mustNotContain(t, stdout, "running test again")
		mustNotContain(t, stdout, "kalfa plan")
	})

	t.Run("--json prints one document on stdout and progress on stderr", func(t *testing.T) {
		stdout, stderr, code := runIn(t, auditRepo(t, passingTest), "audit", "--json", "--no-flaky", "--timeout", "7.5")
		if code != 0 {
			t.Fatalf("code %d stderr %q", code, stderr)
		}
		var result audit.Result
		// Unmarshal refuses anything after the document.
		if err := json.Unmarshal([]byte(stdout), &result); err != nil {
			t.Fatalf("%v\n%s", err, stdout)
		}
		if result.ID == "" || len(result.Checks) != 3 || len(result.Written) != 3 {
			t.Errorf("result %+v", result)
		}
		mustContain(t, stderr, "running test: go test ./...\n")
	})

	t.Run("outside a git repository it exits 1", func(t *testing.T) {
		t.Setenv(process.GateSlotDirEnv, t.TempDir())
		stdout, stderr, code := runIn(t, realTempDir(t), "audit")
		if code != 1 || stdout != "" || !strings.HasPrefix(stderr, "kalfa: not a git repository") {
			t.Fatalf("code %d stdout %q stderr %q", code, stdout, stderr)
		}
	})

	t.Run("an interrupt stops it and removes the worktree", func(t *testing.T) {
		dir := auditRepo(t, hangingTest)
		signals := make(chan chan<- os.Signal, 1)
		out := &watchedOutput{text: "running test: ", seen: func() { (<-signals) <- os.Interrupt }}
		errOut := &watchedOutput{}
		started := time.Now()
		code := Run(context.Background(), []string{"audit"}, Env{
			Cwd: dir, Stdin: strings.NewReader(""), Stdout: out, Stderr: errOut,
			NotifySignals: func(c chan<- os.Signal) func() {
				signals <- c
				return func() {}
			},
		})
		if code != 1 || errOut.String() != "kalfa: audit interrupted\n" {
			t.Errorf("code %d stderr %q\n%s", code, errOut.String(), out.String())
		}
		if took := time.Since(started); took > 2*time.Minute {
			t.Errorf("took %s", took)
		}
		if list := gitIn(t, dir, "worktree", "list", "--porcelain"); strings.Count(list, "worktree ") != 1 {
			t.Errorf("worktrees left:\n%s", list)
		}
	})
}

// watchedOutput calls seen the first time text is written.
type watchedOutput struct {
	mu   sync.Mutex
	b    strings.Builder
	text string
	seen func()
}

func (w *watchedOutput) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.b.Write(p)
	if w.seen != nil && strings.Contains(w.b.String(), w.text) {
		w.seen()
		w.seen = nil
	}
	return len(p), nil
}

func (w *watchedOutput) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

func TestAuditOptions(t *testing.T) {
	for _, value := range []string{"x", "0", "-1", "", "NaN", "Infinity", "1e999", "5m"} {
		stdout, stderr, code := run(t, "audit", "--timeout", value)
		want := "error: option '--timeout <min>' argument '" + value + "' is invalid. expected a number of minutes above 0\n"
		if code != 1 || stdout != "" || stderr != want {
			t.Errorf("--timeout %q: code %d stdout %q stderr %q", value, code, stdout, stderr)
		}
	}
	// They come with the deep read (docs/AUDIT.md A3).
	for _, flag := range []string{"--deep", "--no-deep", "--max-cost"} {
		_, stderr, code := run(t, "audit", flag)
		if code != 1 || !strings.HasPrefix(stderr, "error: unknown option '"+flag+"'") {
			t.Errorf("%s: code %d stderr %q", flag, code, stderr)
		}
	}
	for _, c := range []struct {
		value any
		want  time.Duration
	}{
		{"20", 20 * time.Minute}, // the default is not parsed
		{0.5, 30 * time.Second},
		{1e-12, time.Millisecond},
		{1e300, 1<<63 - 1},
	} {
		got, err := auditTimeout(&Invocation{values: map[string]any{"timeout": c.value}})
		if err != nil || got != c.want {
			t.Errorf("auditTimeout(%v) = %v, %v; want %v", c.value, got, err, c.want)
		}
	}
}

func TestAuditMachineSlots(t *testing.T) {
	dir := gitRepo(t)
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := auditMachineSlots(sub); got != config.DefaultMachineGateSlots {
		t.Errorf("without a config: %d", got)
	}
	writeFile(t, filepath.Join(dir, "kalfa.yaml"), "agents:\n  builder:\n    provider: claude\npolicy:\n  review: false\n  machine_gate_slots: 3\n")
	if got := auditMachineSlots(sub); got != 3 {
		t.Errorf("machine_gate_slots 3 in the config at the root: %d", got)
	}
}

// The checks an existing project rarely has in a test's reach.
func TestAuditSummary(t *testing.T) {
	check := func(run string, outcome audit.Outcome) audit.CheckResult {
		return audit.CheckResult{Candidate: audit.Candidate{Run: run}, Outcome: outcome, ExitCode: 1, DurationMs: 1500}
	}
	missing := check("golangci-lint run", audit.OutcomeMissingTool)
	missing.Tool = "golangci-lint"
	flaky := check("npm test", audit.OutcomeFlaky)
	flaky.FlakyTests = []string{"TestA", "TestB"}
	result := audit.Result{
		ID: "1", Commit: "0123456789", Notes: []string{"a note"},
		Checks:  []audit.CheckResult{missing, flaky, check("npm run lint", audit.OutcomeNeedsSetup), check("npm run e2e", audit.OutcomeTimedOut)},
		Skipped: []audit.Skipped{{Command: "a"}, {Command: "b"}, {Reason: "unreadable"}},
	}
	got := auditSummary(result, false, false)
	for _, want := range []string{
		"audit 1 of commit 0123456\n",
		"  - golangci-lint run  -  not run: golangci-lint is not installed\n",
		"  ✗ npm test  1.5s  flaky: passed, then failed (TestA, TestB)\n",
		"  - npm run lint  -  needs setup: the project's dependencies are not installed\n",
		"  ✗ npm run e2e  1.5s  timed out\n",
		"\n2 commands in the CI files not run", "\n1 CI file could not be used", "\nnote: a note\n", "`--setup`",
	} {
		mustContain(t, got, want)
	}

	result.Setup = audit.SetupResult{Ran: true}
	got = auditSummary(result, false, true)
	mustContain(t, got, "installing the project's dependencies failed")
	mustContain(t, got, "needs setup, which failed")
	mustContain(t, got, "`kalfa audit --write --setup`")
	mustNotContain(t, got, "run it again with")
}
