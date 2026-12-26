package audit

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/plan"
)

const workflowFile = ".github/workflows/ci.yml"

func workflow(commands ...string) string {
	text := "on: push\njobs:\n  check:\n    runs-on: ubuntu-latest\n    steps:\n"
	for _, command := range commands {
		text += "      - run: " + command + "\n"
	}
	return text
}

// lightWorkflow has a check that passes and one that fails. Neither compiles
// anything of the fixture, which has no Go module.
var lightWorkflow = workflow("go vet errors", "go vet ./missing")

const (
	lightPass = "go vet errors"
	lightFail = "go vet ./missing"
)

func put(t *testing.T, repo, name, text string) {
	t.Helper()
	path := filepath.Join(repo, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func content(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// committed is a repository with files in its last commit.
func committed(t *testing.T, files map[string]string) string {
	t.Helper()
	repo := repository(t)
	gitIn(t, repo, "config", "core.autocrlf", "false")
	for name, text := range files {
		put(t, repo, name, text)
	}
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "files")
	return repo
}

func lightRepo(t *testing.T) string {
	t.Helper()
	return committed(t, map[string]string{workflowFile: lightWorkflow})
}

var auditTime = time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local)

// audited runs an audit that has to succeed. n sets its id.
func audited(t *testing.T, repo string, n int, opts Options) Result {
	t.Helper()
	opts.Cwd, opts.Now = repo, auditTime.Add(time.Duration(n)*time.Second)
	result, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	noWorktree(t, repo)
	return result
}

func noWorktree(t *testing.T, repo string) {
	t.Helper()
	if entries := worktrees(t, repo); len(entries) != 1 {
		t.Errorf("worktrees = %+v", entries)
	}
	left, err := filepath.Glob(filepath.Join(filepath.Dir(repo), ".kalfa-worktrees", "project", "*"))
	if err != nil || len(left) > 0 {
		t.Errorf("left behind: %v, %v", left, err)
	}
}

func status(t *testing.T, repo string) string {
	t.Helper()
	return gitIn(t, repo, "status", "--porcelain", "--untracked-files=all")
}

// gitState is everything about the repository an audit must not change.
func gitState(t *testing.T, repo string) string {
	t.Helper()
	return status(t, repo) + gitIn(t, repo, "rev-parse", "HEAD") + gitIn(t, repo, "symbolic-ref", "HEAD") +
		gitIn(t, repo, "for-each-ref") + gitIn(t, repo, "worktree", "list", "--porcelain")
}

// sameFiles compares paths by the files they name: git may spell the
// repository's path in another way than the test.
func sameFiles(t *testing.T, got []string, dir string, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("paths = %v, want %v", got, want)
	}
	for _, name := range want {
		wanted, err := os.Stat(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil {
			t.Error(err)
			continue
		}
		if !slices.ContainsFunc(got, func(path string) bool {
			info, err := os.Stat(path)
			return err == nil && filepath.IsAbs(path) && os.SameFile(info, wanted)
		}) {
			t.Errorf("%s is not in %v", name, got)
		}
	}
}

func hasNote(r Result, parts ...string) bool {
	return slices.ContainsFunc(r.Notes, func(note string) bool {
		for _, part := range parts {
			if !strings.Contains(note, part) {
				return false
			}
		}
		return true
	})
}

func outcomes(r Result) map[string]Outcome {
	all := map[string]Outcome{}
	for _, c := range r.Checks {
		all[c.Candidate.Command()] = c.Outcome
	}
	return all
}

func gateRuns(cfg config.Config) []string {
	runs := []string{}
	for _, gate := range cfg.Gates {
		runs = append(runs, gate.Run)
	}
	return runs
}

// onlyNeededOnPath leaves the go tool, git and the shell on PATH, and
// returns a check whose tool is then missing.
func onlyNeededOnPath(t *testing.T) (command, tool string) {
	t.Helper()
	shell := "sh"
	if runtime.GOOS == "windows" {
		shell = "cmd.exe"
	}
	dirs := []string{}
	for _, name := range []string{"go", "git", shell} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		dirs = append(dirs, filepath.Dir(path))
	}
	t.Setenv("PATH", strings.Join(dirs, string(os.PathListSeparator)))
	for _, command := range []string{"cargo clippy", "golangci-lint run", "staticcheck ./...", "flake8"} {
		tool, _, _ := strings.Cut(command, " ")
		if _, err := exec.LookPath(tool); err != nil {
			return command, tool
		}
	}
	t.Fatal("every tool is next to go, git or the shell")
	return "", ""
}

func TestRunOnAProject(t *testing.T) {
	missing, tool := onlyNeededOnPath(t)
	repo := committed(t, map[string]string{
		"go.mod":         "module example.invalid/fixture\n\ngo 1.21\n",
		"ok/ok.go":       "package ok\n",
		"ok/ok_test.go":  "package ok\n\nimport \"testing\"\n\nfunc TestOk(t *testing.T) {}\n",
		"bad/bad.go":     "package bad\n",
		"bad/b_test.go":  "package bad\n\nimport \"testing\"\n\nfunc TestBad(t *testing.T) { t.Fatal(\"broken\") }\n",
		"sub/readme.txt": "a subdirectory to start from\n",
		workflowFile:     workflow("go vet ./...", "go test ./ok/...", "go test ./bad/...", missing, "./deploy.sh"),
	})
	before := gitState(t, repo)
	equal(t, "status before", status(t, repo), "")

	// From a subdirectory: the audit is of the whole repository.
	result := audited(t, filepath.Join(repo, "sub"), 0, Options{Flaky: true})
	equal(t, "repository", gitState(t, repo), before)
	equal(t, "outcomes", outcomes(result), map[string]Outcome{
		"go vet ./...":      OutcomePassed,
		"go build ./...":    OutcomePassed,
		"go test ./ok/...":  OutcomePassed,
		"go test ./bad/...": OutcomeFailed,
		missing:             OutcomeMissingTool,
	})
	dir := filepath.Join(repo, ".kalfa", "audit", "20260102-030405")
	equal(t, "id", result.ID, "20260102-030405")
	equal(t, "commit", result.Commit, strings.TrimSpace(gitIn(t, repo, "rev-parse", "HEAD")))
	sameFiles(t, []string{result.Dir}, dir, ".")
	sameFiles(t, result.Written, dir, "AUDIT.md", "kalfa.audit.yaml", "kalfa.findings.json")
	equal(t, "notes", result.Notes, []string{})
	if len(result.Skipped) != 1 || result.Skipped[0].Command != "./deploy.sh" {
		t.Errorf("skipped = %+v", result.Skipped)
	}
	if len(result.Findings) != 1 || result.NewFindings != 1 {
		t.Fatalf("findings = %+v, %d new", result.Findings, result.NewFindings)
	}
	for _, check := range result.Checks {
		if check.Rerun != (check.Candidate.Run == "go test ./ok/...") {
			t.Errorf("rerun of %s = %t", check.Candidate.Run, check.Rerun)
		}
		for _, path := range check.LogPaths {
			if !present(path) || filepath.Dir(path) != filepath.Join(result.Dir, "logs") {
				t.Errorf("log %s", path)
			}
		}
	}

	cfg, _, err := config.LoadConfig(dir, configFile)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "gates", gateRuns(cfg), []string{"go vet ./...", "go build ./...", "go test ./ok/..."})
	id := result.Findings[0].ID
	report := content(t, filepath.Join(dir, "AUDIT.md"))
	if !strings.HasPrefix(report, ReportMarker) || !strings.Contains(report, id) || !strings.Contains(report, tool) {
		t.Errorf("report:\n%s", report)
	}
	if !strings.Contains(content(t, filepath.Join(dir, configFile)), id) {
		t.Error("the config does not name the finding")
	}
	ledger, err := plan.ReadLedger(dir)
	if err != nil || len(ledger.Findings) != 1 || ledger.Findings[0].ID != id {
		t.Errorf("ledger = %+v, %v", ledger, err)
	}
}

func TestRunResultHasNoNullInJSON(t *testing.T) {
	t.Parallel()
	data, err := json.Marshal(audited(t, committed(t, nil), 0, Options{}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "null") {
		t.Errorf("null in %s", data)
	}
	for _, key := range []string{`"checks":[]`, `"skipped":[]`, `"findings":[]`, `"newFindings":0`, `"notes":[]`} {
		if !strings.Contains(string(data), key) {
			t.Errorf("no %s in %s", key, data)
		}
	}
}

func TestRunWriteWithoutAConfig(t *testing.T) {
	t.Parallel()
	repo := lightRepo(t)
	result := audited(t, repo, 0, Options{Write: true})
	equal(t, "status", status(t, repo),
		"?? docs/AUDIT.md\n?? kalfa.audit.yaml\n?? kalfa.findings.json\n?? kalfa.yaml\n")
	sameFiles(t, result.Written, repo, "docs/AUDIT.md", "kalfa.audit.yaml", "kalfa.findings.json", "kalfa.yaml")
	cfg, path, err := config.LoadConfig(repo, "kalfa.audit.yaml")
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "gates", gateRuns(cfg), []string{lightPass})
	equal(t, "kalfa.yaml", content(t, filepath.Join(repo, "kalfa.yaml")), content(t, path))
	for _, name := range []string{"AUDIT.md", "kalfa.audit.yaml", "kalfa.findings.json"} {
		if !present(filepath.Join(result.Dir, name)) {
			t.Errorf("no %s in the audit's directory", name)
		}
	}
}

func TestRunWriteKeepsAnExistingConfig(t *testing.T) {
	t.Parallel()
	for _, test := range []struct{ file, other, text string }{
		{"kalfa.yaml", "kalfa.yml", config.ExampleConfigFor(false)},
		{"kalfa.yml", "kalfa.yaml", config.ExampleConfigFor(false)},
		// Not valid, and still not the audit's to replace.
		{"kalfa.yaml", "kalfa.yml", "gates: 3\n"},
	} {
		repo := committed(t, map[string]string{workflowFile: lightWorkflow, test.file: test.text})
		result := audited(t, repo, 0, Options{Write: true})
		equal(t, test.file, content(t, filepath.Join(repo, test.file)), test.text)
		if present(filepath.Join(repo, test.other)) {
			t.Errorf("%s appeared beside %s", test.other, test.file)
		}
		sameFiles(t, result.Written, repo, "docs/AUDIT.md", "kalfa.audit.yaml", "kalfa.findings.json")
		equal(t, "invalid config noted", hasNote(result, "config is not valid", test.file), test.text == "gates: 3\n")
	}
}

func TestRunUsesTheConfigsSettings(t *testing.T) {
	t.Parallel()
	repo := committed(t, map[string]string{workflowFile: lightWorkflow})
	text := strings.Replace(config.StarterConfigWith(false, "", 1, []string{"echo installed"}),
		"redact_patterns: []", "redact_patterns: ['inst[a-z]+d']", 1)
	put(t, repo, "kalfa.yaml", text)
	if _, _, err := config.LoadConfig(repo, ""); err != nil {
		t.Fatal(err)
	}
	result := audited(t, repo, 0, Options{Setup: true})
	equal(t, "setup", result.Setup.Commands, []string{"echo installed"})
	if !result.Setup.Ok || strings.TrimSpace(result.Setup.Tail) != "[redacted]" {
		t.Errorf("setup = %+v", result.Setup)
	}
	cfg, _, err := config.LoadConfig(result.Dir, configFile)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "isolation.setup", cfg.Isolation.Setup, []string{"echo installed"})
}

func TestRunWriteAndTheReport(t *testing.T) {
	t.Parallel()
	const mine = "# Our audit\n\nWritten by hand.\n"
	repo := committed(t, map[string]string{workflowFile: lightWorkflow, "docs/AUDIT.md": mine})
	path := filepath.Join(repo, "docs", "AUDIT.md")
	result := audited(t, repo, 0, Options{Write: true})
	equal(t, "report by hand", content(t, path), mine)
	if !hasNote(result, filepath.Join(result.Dir, "AUDIT.md")) {
		t.Errorf("notes = %q", result.Notes)
	}
	sameFiles(t, result.Written, repo, "kalfa.audit.yaml", "kalfa.findings.json", "kalfa.yaml")

	put(t, repo, "docs/AUDIT.md", ReportMarker+"\n\nan old report\n")
	put(t, repo, "kalfa.audit.yaml", "old\n")
	result = audited(t, repo, 1, Options{Write: true})
	equal(t, "generated report", content(t, path), content(t, filepath.Join(result.Dir, "AUDIT.md")))
	equal(t, "audit config", content(t, filepath.Join(repo, configFile)), content(t, filepath.Join(result.Dir, configFile)))
	if hasNote(result, "left alone") {
		t.Errorf("notes = %q", result.Notes)
	}
}

func ledgerEntry(id string) plan.LedgerEntry {
	return plan.LedgerEntry{
		ID: id, Round: 1, RunID: "r1", Task: "T1", Severity: "minor", Message: "from " + id, Status: plan.FindingOpen,
	}
}

func ledgerIDs(t *testing.T, repo string) []string {
	t.Helper()
	ledger, err := plan.ReadLedger(repo)
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, entry := range ledger.Findings {
		ids = append(ids, entry.ID)
	}
	return ids
}

func TestRunWriteAndTheLedger(t *testing.T) {
	t.Parallel()
	repo := lightRepo(t)
	old, added := ledgerEntry("old"), ledgerEntry("added-meanwhile")
	if err := plan.WriteLedger(repo, plan.Ledger{Version: 1, Findings: []plan.LedgerEntry{old}}); err != nil {
		t.Fatal(err)
	}
	done := false
	first := audited(t, repo, 0, Options{Write: true, Progress: func(string) {
		if !done {
			done = true
			if err := plan.WriteLedger(repo, plan.Ledger{Version: 1, Findings: []plan.LedgerEntry{old, added}}); err != nil {
				t.Error(err)
			}
		}
	}})
	if len(first.Findings) != 1 || first.NewFindings != 1 {
		t.Fatalf("findings = %+v, %d new", first.Findings, first.NewFindings)
	}
	want := []string{"old", "added-meanwhile", first.Findings[0].ID}
	equal(t, "ledger", ledgerIDs(t, repo), want)

	before := content(t, plan.LedgerPath(repo))
	second := audited(t, repo, 1, Options{Write: true})
	equal(t, "ledger after the second audit", content(t, plan.LedgerPath(repo)), before)
	if len(second.Findings) != 1 || second.NewFindings != 0 {
		t.Errorf("findings = %+v, %d new", second.Findings, second.NewFindings)
	}
	sameFiles(t, second.Written, repo, "docs/AUDIT.md", "kalfa.audit.yaml")
	equal(t, "copy", ledgerIDs(t, second.Dir), want)

	// Broken while the checks run: left for the user to repair.
	third := audited(t, repo, 2, Options{Write: true, Progress: func(string) { put(t, repo, plan.LedgerFile, "{") }})
	equal(t, "broken ledger", content(t, plan.LedgerPath(repo)), "{")
	if !hasNote(third, plan.LedgerFile, "cannot be read") {
		t.Errorf("notes = %q", third.Notes)
	}
}

func TestRunMeasuresTheLastCommit(t *testing.T) {
	t.Parallel()
	repo := committed(t, nil)
	put(t, repo, workflowFile, lightWorkflow)
	result := audited(t, repo, 0, Options{})
	if len(result.Checks) != 0 || len(result.Project.Has.CI) != 0 {
		t.Errorf("found uncommitted files: %+v", result)
	}
	if !hasNote(result, "last commit") {
		t.Errorf("notes = %q", result.Notes)
	}
}

func TestRunRefuses(t *testing.T) {
	t.Parallel()
	empty := filepath.Join(tempDir(t), "project")
	if err := os.Mkdir(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, empty, "init", "-q")
	malformed := lightRepo(t)
	put(t, malformed, plan.LedgerFile, "{")
	taken := lightRepo(t)
	audited(t, taken, 0, Options{})
	blocked := lightRepo(t)
	put(t, blocked, "../.kalfa-worktrees", "a file where the worktrees go\n")

	for _, test := range []struct{ name, cwd, message string }{
		{"no repository", tempDir(t), "not a git repository"},
		{"no commits", empty, "no commits"},
		{"malformed ledger", malformed, plan.LedgerFile},
		{"id in use", taken, "already is an audit"},
		{"no room for the worktree", blocked, ".kalfa-worktrees"},
	} {
		result, err := Run(context.Background(), Options{Cwd: test.cwd, Now: auditTime, Write: true, Progress: func(line string) {
			t.Errorf("%s: %s", test.name, line)
		}})
		var refused *Error
		if !errors.As(err, &refused) || !strings.Contains(refused.Message, test.message) {
			t.Errorf("%s: error = %v", test.name, err)
		}
		if len(result.Written) != 0 || present(filepath.Join(test.cwd, configFile)) {
			t.Errorf("%s: written %v", test.name, result.Written)
		}
		if data, err := json.Marshal(result); err != nil || strings.Contains(string(data), "null") {
			t.Errorf("%s: %s, %v", test.name, data, err)
		}
	}
}

func TestRunCancelled(t *testing.T) {
	t.Parallel()
	repo := lightRepo(t)
	before := gitState(t, repo)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	open := 0
	result, err := Run(ctx, Options{Cwd: repo, Now: auditTime, Write: true, Progress: func(string) {
		open = len(worktrees(t, repo))
		cancel()
	}})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v", err)
	}
	equal(t, "worktrees when cancelled", open, 2)
	noWorktree(t, repo)
	equal(t, "repository", gitState(t, repo), before)
	equal(t, "written", result.Written, []string{})
}

func TestRunRemovesTheWorktreeOnAPanic(t *testing.T) {
	t.Parallel()
	repo := lightRepo(t)
	func() {
		defer func() {
			if recover() == nil {
				t.Error("no panic")
			}
		}()
		_, _ = Run(context.Background(), Options{Cwd: repo, Now: auditTime, Progress: func(string) { panic("stop") }})
	}()
	noWorktree(t, repo)
}
