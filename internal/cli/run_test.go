package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"github.com/singoesdeep/kalfa/internal/state"
)

// gitIn runs git in dir and returns its trimmed stdout.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %s: %v %s", strings.Join(args, " "), err, errOut.String())
	}
	return strings.TrimSpace(out.String())
}

// runRepo is a repository with a committed kalfa.yaml and plan, made under
// base/repo.
func runRepo(t *testing.T, base, configYAML, planJSON string) string {
	t.Helper()
	repo := filepath.Join(base, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "init", "-q")
	gitIn(t, repo, "config", "user.email", "test@example.com")
	gitIn(t, repo, "config", "user.name", "Test")
	gitIn(t, repo, "config", "commit.gpgsign", "false")
	gitIn(t, repo, "config", "core.autocrlf", "false")
	writeFile(t, filepath.Join(repo, "seed.txt"), "seed\n")
	writeFile(t, filepath.Join(repo, "kalfa.yaml"), configYAML)
	writeFile(t, filepath.Join(repo, "kalfa.plan.json"), planJSON)
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-q", "-m", "seed")
	return repo
}

// yamlString is a YAML double-quoted scalar: JSON's string form.
func yamlString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

const onePlan = `{"version":1,"goal":"write a file","tasks":[{"id":"T1","title":"write built.txt"}]}`

// builtFile is the F2.3 fake claude: it writes built.txt and succeeds.
func builtFile(t *testing.T) {
	fakeClaude(t, fakeClaudeScript{
		stdout: `{"type":"result","subtype":"success","is_error":false,"result":"done","total_cost_usd":0}` + "\n",
		file:   "built.txt",
		text:   "built\n",
	})
}

// worktreeConfig is a review-free worktree config that keeps its worktrees
// under base/worktrees.
func worktreeConfig(base string, extra string) string {
	return "agents:\n  builder:\n    provider: claude\n" +
		"policy:\n  review: false\n" +
		"isolation:\n  dir: " + yamlString(filepath.Join(base, "worktrees")) + "\n" + extra
}

func readPayload(t *testing.T, path string) map[string]any {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal([]byte(readFile(t, path)), &payload); err != nil {
		t.Fatal(err)
	}
	return payload
}

// F2.3 of tests/operator-docs.test.ts: kalfa run with isolation.keep: false,
// through the CLI.
func TestRunKeepFalse(t *testing.T) {
	setup := func(t *testing.T, commitPerTask string) (string, string) {
		base := realTempDir(t)
		repo := runRepo(t, base,
			"agents:\n  builder:\n    provider: claude\n"+
				"policy:\n  review: false\n  commit_per_task: "+commitPerTask+"\n"+
				"isolation:\n  keep: false\n  dir: "+yamlString(filepath.Join(base, "worktrees"))+"\n",
			onePlan)
		builtFile(t)
		return base, repo
	}

	t.Run("removes a clean finished run worktree and keeps the run branch with its commit", func(t *testing.T) {
		_, repo := setup(t, "true")
		stdout, stderr, code := runIn(t, repo, "run")
		out := stdout + stderr
		if code != 0 {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		if !strings.Contains(out, "1 done") || strings.Contains(out, "kept the worktree") {
			t.Errorf("output:\n%s", out)
		}
		// Only the user's checkout is left as a worktree.
		if n := len(regexp.MustCompile(`(?m)^worktree `).FindAllString(gitIn(t, repo, "worktree", "list", "--porcelain"), -1)); n != 1 {
			t.Errorf("%d worktrees", n)
		}
		var runBranch string
		for _, b := range strings.Split(gitIn(t, repo, "branch", "--format=%(refname:short)"), "\n") {
			if strings.HasPrefix(b, "kalfa/") {
				runBranch = b
			}
		}
		if runBranch == "" {
			t.Fatal("no run branch")
		}
		if !regexp.MustCompile(`(?m)^T1:`).MatchString(gitIn(t, repo, "log", "--format=%s", runBranch)) {
			t.Errorf("no T1 commit on %s", runBranch)
		}
		if got := gitIn(t, repo, "show", runBranch+":built.txt"); got != "built" {
			t.Errorf("built.txt on the branch: %q", got)
		}
		// The user's checkout was never touched.
		if _, err := os.Stat(filepath.Join(repo, "built.txt")); err == nil {
			t.Error("built.txt is in the user's checkout")
		}
	})

	t.Run("keeps a run worktree that has uncommitted work, says so, and does not force it", func(t *testing.T) {
		_, repo := setup(t, "false")
		stdout, stderr, code := runIn(t, repo, "run")
		out := stdout + stderr
		if code != 0 {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		if !strings.Contains(out, "1 done") || !strings.Contains(out, "kalfa: kept the worktree at") {
			t.Errorf("output:\n%s", out)
		}
		var listed []string
		for _, l := range strings.Split(gitIn(t, repo, "worktree", "list", "--porcelain"), "\n") {
			if strings.HasPrefix(l, "worktree ") {
				listed = append(listed, strings.TrimPrefix(l, "worktree "))
			}
		}
		if len(listed) != 2 {
			t.Fatalf("worktrees: %v", listed)
		}
		kept := ""
		for _, p := range listed {
			if _, err := os.Stat(filepath.Join(p, "built.txt")); err == nil {
				kept = p
			}
		}
		if kept == "" {
			t.Fatalf("no kept worktree with built.txt in %v", listed)
		}
		if got := readFile(t, filepath.Join(kept, "built.txt")); got != "built\n" {
			t.Errorf("built.txt: %q", got)
		}
	})
}

const oauth = "Failed to authenticate: OAuth session expired and could not be refreshed"

// The CLI case of tests/provider-unavailable.test.ts.
func TestRunProviderUnavailable(t *testing.T) {
	base := realTempDir(t)
	hook, payloadPath := notifyHook(t)
	repo := runRepo(t, base,
		`{"agents":{"builder":{"provider":"claude"}},"gates":[],"policy":{"review":false},`+
			`"isolation":{"mode":"none"},"notify":{"command":`+yamlString(hook)+`,"on":["failed"]}}`,
		`{"version":1,"goal":"Build two tasks","tasks":[{"id":"T1","title":"First"},{"id":"T2","title":"Second","deps":["T1"]}]}`)
	raw := `{"type":"result","result":` + yamlString(oauth) + `,"terminal_reason":"api_error","is_error":true,"total_cost_usd":0}` + "\n"
	fakeClaude(t, fakeClaudeScript{stdout: raw})

	stdout, stderr, code := runIn(t, repo, "run")
	if code != 1 {
		t.Fatalf("exit %d:\n%s\n%s", code, stdout, stderr)
	}
	record, err := state.ReadRunRecord(repo, "")
	if err != nil || record == nil {
		t.Fatalf("record: %v", err)
	}
	if n := strings.Count(stdout, "provider unavailable:"); n != 1 {
		t.Errorf("provider unavailable printed %d times:\n%s", n, stdout)
	}
	if !strings.Contains(stdout, "kalfa run --run-id "+record.RunID) {
		t.Errorf("no resume line:\n%s", stdout)
	}
	payload := readPayload(t, payloadPath)
	counts, _ := payload["counts"].(map[string]any)
	if payload["event"] != "failed" || payload["stoppedEarly"] != "provider unavailable: claude: "+oauth ||
		counts["pending"] != 2.0 || counts["blocked"] != 0.0 {
		t.Errorf("payload: %v", payload)
	}

	fakeClaude(t, fakeClaudeScript{
		stdout: `{"type":"result","result":"done","is_error":false,"total_cost_usd":0}` + "\n",
		file:   "work.txt", text: "change\n", append: true,
	})
	stdout, stderr, code = runIn(t, repo, "run", "--run-id", record.RunID)
	if code != 0 {
		t.Fatalf("resume exit %d:\n%s\n%s", code, stdout, stderr)
	}
	resumed, err := state.ReadRunRecord(repo, "")
	if err != nil {
		t.Fatal(err)
	}
	var statuses []string
	for _, task := range resumed.Tasks.Values() {
		statuses = append(statuses, string(task.Status))
	}
	if strings.Join(statuses, ",") != "done,done" {
		t.Errorf("statuses: %v", statuses)
	}
}

func TestRunDryRun(t *testing.T) {
	repo := realTempDir(t)
	writeFile(t, filepath.Join(repo, "kalfa.yaml"), "agents:\n  builder:\n    provider: claude\npolicy:\n  review: false\n  parallel: 2\n")
	writeFile(t, filepath.Join(repo, "kalfa.plan.json"),
		`{"version":1,"goal":"g","tasks":[{"id":"T1","title":"first"},{"id":"T2","title":"second","deps":["T1"]},{"id":"T3","title":"third"}]}`)
	stdout, stderr, code := runIn(t, repo, "run", "--dry-run")
	// The TypeScript's output for the same files.
	want := " 1. T1: first\n 2. T2: second\n 3. T3: third\n\n" +
		"parallel schedule (policy.parallel: 2) — up to 2 at once:\n" +
		"  wave 1: T1, T3\n  wave 2: T2\n"
	if stdout != want || stderr != "" || code != 0 {
		t.Errorf("got %q %q %d, want %q", stdout, stderr, code, want)
	}
}

func TestRunConfigError(t *testing.T) {
	repo := realTempDir(t)
	stdout, stderr, code := runIn(t, repo, "run")
	if stdout != "" || !strings.HasPrefix(stderr, "kalfa: no config at ") || code != 1 {
		t.Errorf("got %q %q %d", stdout, stderr, code)
	}
}

func TestRunRefusesAnInterruptedRun(t *testing.T) {
	base := realTempDir(t)
	repo := runRepo(t, base, worktreeConfig(base, ""), onePlan)
	store, err := state.NewStateStore(repo, "20261201-010203", "kalfa.plan.json", "", state.StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetRunMeta(state.RunMeta{}); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := runIn(t, repo, "run")
	want := "kalfa: run 20261201-010203 was interrupted and never finished (0 task(s) done).\n" +
		"  resume it:      kalfa run --run-id 20261201-010203\n" +
		"  start over:     kalfa run --new\n" +
		"Starting a new run would redo work you have already paid for.\n"
	if stdout != "" || stderr != want || code != 1 {
		t.Errorf("got %q %q %d", stdout, stderr, code)
	}

	// --new starts a fresh run anyway.
	builtFile(t)
	stdout, stderr, code = runIn(t, repo, "run", "--new")
	if code != 0 {
		t.Fatalf("--new exit %d:\n%s\n%s", code, stdout, stderr)
	}
}

func TestRunDirtyTree(t *testing.T) {
	t.Run("mode none refuses", func(t *testing.T) {
		base := realTempDir(t)
		repo := runRepo(t, base, worktreeConfig(base, "  mode: none\n"), onePlan)
		writeFile(t, filepath.Join(repo, "notes.txt"), "mine\n")
		stdout, stderr, code := runIn(t, repo, "run")
		want := "kalfa: working tree is dirty — commit or stash first, so kalfa can tell its own work from yours:\n" +
			"  ?? notes.txt\n"
		if stdout != "" || stderr != want || code != 1 {
			t.Errorf("got %q %q %d", stdout, stderr, code)
		}
	})

	t.Run("worktree mode warns and proceeds", func(t *testing.T) {
		base := realTempDir(t)
		repo := runRepo(t, base, worktreeConfig(base, "  mode: worktree\n"), onePlan)
		writeFile(t, filepath.Join(repo, "notes.txt"), "mine\n")
		builtFile(t)
		stdout, stderr, code := runIn(t, repo, "run")
		warning := "warning: uncommitted changes in your checkout are NOT part of this run — the\n" +
			"worktree starts from your last commit (HEAD):\n  ?? notes.txt\n\n"
		if code != 0 || !strings.HasPrefix(stdout, warning) || !strings.Contains(stdout, "1 done") {
			t.Errorf("exit %d:\n%s\n%s", code, stdout, stderr)
		}
	})
}

func TestRunLockHeld(t *testing.T) {
	base := realTempDir(t)
	hook, payloadPath := notifyHook(t)
	repo := runRepo(t, base, worktreeConfig(base, "")+
		"notify:\n  command: "+yamlString(hook)+"\n  on: [failed]\n", onePlan)
	held, err := state.AcquireLock(repo, state.AcquireOptions{RunID: "other-run", Command: "kalfa run"})
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()

	stdout, stderr, code := runIn(t, repo, "run")
	if code != 1 || stdout != "" || !strings.HasPrefix(stderr, "kalfa: another kalfa run is already active in this repository:\n  run other-run, pid ") {
		t.Fatalf("got %q %q %d", stdout, stderr, code)
	}
	payload := readPayload(t, payloadPath)
	if payload["event"] != "failed" || payload["goal"] != "write a file" ||
		!strings.HasPrefix(payload["error"].(string), "another kalfa run is already active") {
		t.Errorf("payload: %v", payload)
	}
	// The refusal's payload has exactly the TypeScript's fields, in order.
	body := readFile(t, payloadPath)
	keys := regexp.MustCompile(`(?m)^  "(\w+)"`).FindAllStringSubmatch(body, -1)
	var order []string
	for _, k := range keys {
		order = append(order, k[1])
	}
	if strings.Join(order, ",") != "event,runId,goal,error,paths" {
		t.Errorf("payload keys: %v\n%s", order, body)
	}

	builtFile(t)
	stdout, stderr, code = runIn(t, repo, "run", "--force")
	if code != 0 || !strings.Contains(stdout, "1 done") {
		t.Errorf("--force exit %d:\n%s\n%s", code, stdout, stderr)
	}
}

func TestRunBlockedExitsTwo(t *testing.T) {
	base := realTempDir(t)
	hook, payloadPath := notifyHook(t)
	repo := runRepo(t, base, worktreeConfig(base, "")+
		"gates:\n  - name: check\n    run: exit 1\n"+
		"notify:\n  command: "+yamlString(hook)+"\n  on: [blocked]\n", onePlan)
	// Correct the policy: one attempt.
	writeFile(t, filepath.Join(repo, "kalfa.yaml"), strings.Replace(readFile(t, filepath.Join(repo, "kalfa.yaml")),
		"  review: false\n", "  review: false\n  max_attempts: 1\n", 1))
	gitIn(t, repo, "commit", "-q", "-am", "one attempt")
	builtFile(t)

	stdout, stderr, code := runIn(t, repo, "run")
	if code != 2 {
		t.Fatalf("exit %d:\n%s\n%s", code, stdout, stderr)
	}
	record, err := state.ReadRunRecord(repo, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout, "0 done, 1 blocked") ||
		!strings.Contains(stdout, " for what needs you\n") ||
		!strings.HasSuffix(stdout, "resume with: kalfa run --run-id "+record.RunID+"\n") {
		t.Errorf("output:\n%s", stdout)
	}
	if payload := readPayload(t, payloadPath); payload["event"] != "blocked" || payload["runId"] != record.RunID {
		t.Errorf("payload: %v", payload)
	}
}

func TestRunJSONL(t *testing.T) {
	base := realTempDir(t)
	repo := runRepo(t, base, worktreeConfig(base, ""), onePlan)
	builtFile(t)
	stdout, stderr, code := runIn(t, repo, "run", "--jsonl")
	if code != 0 {
		t.Fatalf("exit %d:\n%s\n%s", code, stdout, stderr)
	}
	lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if len(lines) < 2 {
		t.Fatalf("stdout:\n%s", stdout)
	}
	for _, line := range lines {
		var v map[string]any
		if err := json.Unmarshal([]byte(line), &v); err != nil {
			t.Errorf("not a JSON line: %q", line)
		}
	}
	if !strings.Contains(stderr, "1 done") || !strings.Contains(stderr, "for what it decided instead of asking") {
		t.Errorf("stderr:\n%s", stderr)
	}
}

// The first relayed signal stops the run after the current step; the second
// exits 130 through the seam.
func TestRunSignals(t *testing.T) {
	base := realTempDir(t)
	repo := runRepo(t, base, worktreeConfig(base, ""), onePlan)
	builtFile(t)
	exited := make(chan int, 1)
	exitProcess = func(code int) { exited <- code }
	defer func() { exitProcess = os.Exit }()

	var out, errOut bytes.Buffer
	env := Env{
		Cwd: repo, Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut,
		NotifySignals: func(c chan<- os.Signal) func() {
			c <- os.Interrupt
			c <- os.Interrupt
			return func() {}
		},
	}
	code := Run(context.Background(), []string{"run"}, env)
	select {
	case got := <-exited:
		if got != 130 {
			t.Errorf("exit %d", got)
		}
	default:
		t.Error("the second signal did not exit")
	}
	if !strings.Contains(out.String(), "\n\nstopping after the current step — press Ctrl-C again to kill\n") {
		t.Errorf("exit %d:\n%s\n%s", code, out.String(), errOut.String())
	}
	// The first signal cancelled the runner: the task never finished.
	if record, err := state.ReadRunRecord(repo, ""); err != nil {
		t.Fatal(err)
	} else if record != nil {
		for _, task := range record.Tasks.Values() {
			if task.Status == state.TaskDone {
				t.Errorf("%s finished after the stop", task.ID)
			}
		}
	}
	if strings.Contains(out.String(), "1 done") {
		t.Errorf("the run was not stopped:\n%s", out.String())
	}
}

// SIGTERM is relayed like Ctrl-C (ADR 0259, kept by ADR 0294): the first one
// stops the run after the current step, without exiting; a second exits 130.
func TestRunSIGTERMStopsGracefully(t *testing.T) {
	builtFile(t)
	exited := make(chan int, 2)
	exitProcess = func(code int) { exited <- code }
	defer func() { exitProcess = os.Exit }()

	t.Run("the first SIGTERM stops the run after the current step", func(t *testing.T) {
		base := realTempDir(t)
		repo := runRepo(t, base, worktreeConfig(base, ""), onePlan)
		var out, errOut bytes.Buffer
		env := Env{
			Cwd: repo, Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut,
			NotifySignals: func(c chan<- os.Signal) func() {
				c <- syscall.SIGTERM
				return func() {}
			},
		}
		code := Run(context.Background(), []string{"run"}, env)
		select {
		case got := <-exited:
			t.Fatalf("one SIGTERM exited %d", got)
		default:
		}
		if !strings.Contains(out.String(), "\n\nstopping after the current step — press Ctrl-C again to kill\n") {
			t.Fatalf("exit %d:\n%s\n%s", code, out.String(), errOut.String())
		}
		if strings.Contains(out.String(), "1 done") {
			t.Errorf("the run was not stopped:\n%s", out.String())
		}
	})

	t.Run("a second SIGTERM exits 130", func(t *testing.T) {
		base := realTempDir(t)
		repo := runRepo(t, base, worktreeConfig(base, ""), onePlan)
		var out, errOut bytes.Buffer
		env := Env{
			Cwd: repo, Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut,
			NotifySignals: func(c chan<- os.Signal) func() {
				c <- syscall.SIGTERM
				c <- syscall.SIGTERM
				return func() {}
			},
		}
		Run(context.Background(), []string{"run"}, env)
		select {
		case got := <-exited:
			if got != 130 {
				t.Errorf("exit %d", got)
			}
		default:
			t.Errorf("the second SIGTERM did not exit:\n%s\n%s", out.String(), errOut.String())
		}
	})
}
