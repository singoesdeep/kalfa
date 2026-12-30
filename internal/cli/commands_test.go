package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/browser"
	"github.com/singoesdeep/kalfa/internal/doctor"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
)

// runIn is Run with cwd as the working directory, stdout and stderr captured.
func runIn(t *testing.T, cwd string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = Run(context.Background(), args, Env{Cwd: cwd, Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut})
	return out.String(), errOut.String(), code
}

// gitRepo is a fresh temporary git repository, made with the real git.
func gitRepo(t *testing.T) string {
	t.Helper()
	dir := realTempDir(t)
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	return dir
}

// realTempDir is realpathSync.native(mkdtempSync(...)): t.TempDir with its
// links (and on Windows short names) resolved.
func realTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// ---- contract ----

func TestContractCommand(t *testing.T) {
	t.Run("writes the autonomy contract and a newline", func(t *testing.T) {
		want := readFile(t, filepath.Join("..", "..", "testdata", "parity", "prompts", "autonomy-contract.expected.txt"))
		stdout, stderr, code := runIn(t, gitRepo(t), "contract")
		if code != 0 || stderr != "" || stdout != want+"\n" {
			t.Fatalf("code %d stderr %q\nstdout %q\nwant %q", code, stderr, stdout, want+"\n")
		}
	})
}

// ---- validate ----

// The cases of internal/config's TestValidateParity, through cli.Run: each
// case directory is the working directory, as scripts/parity.mjs runs it.
func TestValidateParityThroughCli(t *testing.T) {
	root := filepath.Join("..", "..", "testdata", "parity", "validate")
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		t.Fatal("no validate cases")
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			dir, err := filepath.Abs(filepath.Join(root, name))
			if err != nil {
				t.Fatal(err)
			}
			want := readFile(t, filepath.Join(dir, "expected.txt"))
			stdout, stderr, code := runIn(t, dir, "validate", "-c", "kalfa.yaml", "-p", "kalfa.plan.json")
			if code != 0 || stderr != "" {
				t.Fatalf("code %d stderr %q", code, stderr)
			}
			// scrub in scripts/parity.mjs: longest path first.
			got := strings.ReplaceAll(stdout, filepath.Join(dir, "kalfa.plan.json"), "<PATH>")
			got = strings.ReplaceAll(got, filepath.Join(dir, "kalfa.yaml"), "<PATH>")
			if got != want {
				t.Fatalf("validate output mismatch\n--- got ---\n%s\n--- want ---\n%s", got, want)
			}
		})
	}
}

func TestValidateConfigError(t *testing.T) {
	t.Run("a config error is 'kalfa: <message>' on stderr and exit code 1", func(t *testing.T) {
		dir := gitRepo(t)
		stdout, stderr, code := runIn(t, dir, "validate")
		want := "kalfa: no config at " + filepath.Join(dir, "kalfa.yaml") + " — run `kalfa init` to write a starter one\n"
		if code != 1 || stdout != "" || stderr != want {
			t.Fatalf("code %d stdout %q stderr %q, want %q", code, stdout, stderr, want)
		}
	})
}

// ---- doctor ----

func TestDoctorCommand(t *testing.T) {
	runDoctor := func(t *testing.T, dir string, find func() (browser.Browser, error), args ...string) (string, int) {
		t.Helper()
		var out, errOut bytes.Buffer
		code := Run(context.Background(), append([]string{"doctor"}, args...),
			Env{Cwd: dir, Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut, FindBrowser: find})
		return out.String(), code
	}
	stub := func() (browser.Browser, error) { return browser.Browser{Name: "Stub", Path: "/stub/browser"}, nil }
	none := func() (browser.Browser, error) { return browser.Browser{}, browser.ErrNotFound }

	t.Run("--json writes the report as indented JSON and exits 1 when it is not ok", func(t *testing.T) {
		dir := gitRepo(t)
		// No kalfa.yaml: the config check fails, and nothing calls an agent.
		stdout, code := runDoctor(t, dir, stub, "--json")
		if code != 1 {
			t.Fatalf("code %d, stdout %s", code, stdout)
		}
		if !strings.HasPrefix(stdout, "{\n  \"ok\": false,\n  \"checks\": [\n") || !strings.HasSuffix(stdout, "\n}\n") {
			t.Fatalf("not JSON.stringify(report, null, 2) + newline: %q", stdout)
		}
		var report struct {
			OK     bool
			Checks []map[string]any
		}
		if err := json.Unmarshal([]byte(stdout), &report); err != nil {
			t.Fatal(err)
		}
		if report.OK || len(report.Checks) == 0 {
			t.Fatalf("report %+v", report)
		}
		// The state directory is claimed before the checks run.
		if !exists(filepath.Join(dir, ".kalfa", ".gitignore")) {
			t.Error("doctor did not claim .kalfa/ in a git repository")
		}
	})

	t.Run("without --json writes the rendered report and a newline", func(t *testing.T) {
		stdout, code := runDoctor(t, gitRepo(t), stub)
		if code != 1 || !strings.Contains(stdout, "Stub  /stub/browser") || !strings.HasSuffix(stdout, "\n") || strings.HasPrefix(stdout, "{") {
			t.Fatalf("code %d stdout %q", code, stdout)
		}
	})

	t.Run("a gate that uses kalfa snap fails it when there is no browser", func(t *testing.T) {
		dir := gitRepo(t)
		config := "agents:\n  builder:\n    provider: claude\n" +
			"gates:\n  - name: screens\n    run: kalfa snap http://127.0.0.1:1/\npolicy:\n  review: false\n"
		if err := os.WriteFile(filepath.Join(dir, "kalfa.yaml"), []byte(config), 0o644); err != nil {
			t.Fatal(err)
		}
		stdout, code := runDoctor(t, dir, none)
		if code != 1 || !regexp.MustCompile(`(?m)^ *FAIL +browser +no browser found`).MatchString(stdout) ||
			!strings.Contains(stdout, "gates that use `kalfa snap`: screens") {
			t.Fatalf("code %d stdout %s", code, stdout)
		}
	})

	t.Run("the JSON keeps &, < and > as JSON.stringify writes them", func(t *testing.T) {
		report := doctor.DoctorReport{Checks: []doctor.Check{{ID: "a", Label: "b", Status: doctor.StatusOK, Detail: "x && <y> "}}}
		got, err := stringifyIndent(report)
		if err != nil {
			t.Fatal(err)
		}
		want := "{\n  \"ok\": false,\n  \"checks\": [\n    {\n      \"id\": \"a\",\n      \"label\": \"b\",\n      \"status\": \"ok\",\n" +
			"      \"detail\": \"x && <y> \"\n    }\n  ],\n  \"counts\": {\n    \"ok\": 0,\n    \"warn\": 0,\n    \"fail\": 0,\n    \"skip\": 0\n  }\n}\n"
		if got != want {
			t.Fatalf("got\n%s\nwant\n%s", got, want)
		}
	})
}

// ---- gc ----

// Both cases of tests/gc.test.ts that call runGc ('the CLI lists each
// candidate run with the space it would free' and 'supplies the defaults of
// kalfa gc, and command-line flags win over it') are ported in
// internal/gc/command_test.go against gc.RunCommand, which this command
// wraps. Only what the CLI adds is tested here: the flag mapping, the
// `kalfa: ` prefix and the exit code.
func TestGcCommand(t *testing.T) {
	t.Run("an invalid --keep is 'kalfa: <message>' and exit code 1", func(t *testing.T) {
		stdout, stderr, code := runIn(t, gitRepo(t), "gc", "--keep", "x")
		if code != 1 || stdout != "" || stderr != "kalfa: --keep x: must be a whole number, 0 or more\n" {
			t.Fatalf("code %d stdout %q stderr %q", code, stdout, stderr)
		}
	})

	t.Run("a repository with no finished run lists nothing and deletes nothing", func(t *testing.T) {
		stdout, stderr, code := runIn(t, gitRepo(t), "gc")
		if code != 0 || stderr != "" || stdout != "no finished run to collect\nnothing deleted; pass --yes to remove\n" {
			t.Fatalf("code %d stdout %q stderr %q", code, stdout, stderr)
		}
	})

	t.Run("maps each flag, leaving --artifacts undefined unless given", func(t *testing.T) {
		cases := []struct {
			args      []string
			keep      string
			olderThan string
			artifacts string // "" undefined
			yes, json bool
		}{
			{args: nil},
			{args: []string{"--keep", "2", "--older-than", "1.5", "--yes", "--json"}, keep: "2", olderThan: "1.5", yes: true, json: true},
			{args: []string{"--artifacts"}, artifacts: "true"},
			{args: []string{"--no-artifacts"}, artifacts: "false"},
		}
		for _, c := range cases {
			var got *Invocation
			program := newProgram(&Env{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
			program.findCommand("gc").setAction(func(_ context.Context, inv *Invocation) error { got = inv; return nil })
			if err := program.parseCommand(context.Background(), nil, append([]string{"gc"}, c.args...)); err != nil {
				t.Fatal(err)
			}
			opts := gcOptions(got)
			str := func(p *string) string {
				if p == nil {
					return ""
				}
				return *p
			}
			artifacts := ""
			if opts.Artifacts != nil {
				artifacts = strconv.FormatBool(*opts.Artifacts)
			}
			if str(opts.Keep) != c.keep || str(opts.OlderThan) != c.olderThan || artifacts != c.artifacts || opts.Yes != c.yes || opts.JSON != c.json {
				t.Errorf("%q: got %+v (artifacts %q)", c.args, opts, artifacts)
			}
		}
	})
}

// ---- followup ----

// The fixture of tests/followup.test.ts (buildFixture), only as much of it
// as the CLI case needs, written as JSON files.
const followupRun = "20261201-120000"

func followupFixture(t *testing.T) string {
	t.Helper()
	dir := gitRepo(t)
	w := func(rel, text string) { writeFile(t, filepath.Join(dir, filepath.FromSlash(rel)), text) }
	attempt := func(task string, n int) string {
		return ".kalfa/runs/" + followupRun + "/artifacts/" + task + "/" + strconv.Itoa(n)
	}
	task := func(id string) string {
		return `{"id":"` + id + `","status":"done","attempts":[],"costUsd":0,"durationMs":0}`
	}
	w(".kalfa/.gitignore", "*\n")
	w(".kalfa/state.json", `{"schemaVersion":2,"runId":"`+followupRun+`","startedAt":"2026-12-01T12:00:00.000Z",`+
		`"finishedAt":"2026-12-01T13:00:00.000Z","planPath":"kalfa.plan.json",`+
		`"tasks":{"T1":`+task("T1")+`,"T2":`+task("T2")+`,"T3":`+task("T3")+`},"replans":[]}`+"\n")
	w("kalfa.plan.json", `{"version":1,"goal":"Build the thing","tasks":[{"id":"T1","title":"runner"},{"id":"T2","title":"cli"},{"id":"T3","title":"docs"}]}`+"\n")
	w(attempt("T1", 1)+"/review.findings.json",
		`{"findings":[{"severity":"blocker","summary":"stale finding from attempt 1","file":"src/runner/old.ts"}],"discarded":[]}`+"\n")
	w(attempt("T1", 2)+"/review.findings.json", `{"findings":[`+
		`{"severity":"major","summary":"Lane landing contradicts ADR 0007 (see docs/adr/0007-cache.md)","file":"src/runner/lanes.ts","line":42,"suggestion":"Follow ADR-0007"},`+
		`{"severity":"major","summary":"claims a change the diff does not have","file":"src/runner/ghost.ts","check":{"status":"unsupported","reason":"not in the diff"}},`+
		`{"severity":"minor","summary":"retry count is off by one","file":"src\\runner\\runner.ts","line":7}],`+
		`"discarded":[{"severity":"major","summary":"claims a change the diff does not have","file":"src/runner/ghost.ts"}]}`+"\n")
	w(attempt("T1", 3)+"/builder.stdout.log", "killed\n")
	w(attempt("T2", 2)+"/review.findings.json", `{"findings":[{"severity":"blocker","summary":"old","file":"src/cli/old.ts"}]}`+"\n")
	w(attempt("T2", 10)+"/review.findings.json",
		`{"findings":[{"severity":"major","summary":"status reads the lock wrong; the fix belongs in src/runner/lanes.ts too","file":"src/cli/main.ts","line":300}]}`+"\n")
	w(attempt("T3", 1)+"/review.findings.json",
		`{"findings":[{"severity":"minor","summary":"README never mentions followup","file":null,"line":null}]}`+"\n")
	w(".kalfa/journal.jsonl", strings.Join([]string{
		`{"at":"x","runId":"` + followupRun + `","type":"adrs_renumbered","taskId":"T1","attempt":2,"renumbered":[{"from":"0007-cache.md","to":"0009-cache.md"}]}`,
		`{"at":"x","runId":"other-run","type":"adrs_renumbered","taskId":"T1","attempt":2,"renumbered":[{"from":"0007-cache.md","to":"0042-cache.md"}]}`,
		`{"at":"x","runId":"` + followupRun + `","type":"adrs_renumbered","taskId":"T2","attempt":10,"renumbered":[{"from":"0003-x.md","to":"0005-x.md"}]}`,
		"not json",
	}, "\n")+"\n")
	return dir
}

// describe('A1: follow-up task sizes')
func TestFollowupCommand(t *testing.T) {
	t.Run("uses the configured limit when invoked through the followup command", func(t *testing.T) {
		dir := followupFixture(t)
		writeFile(t, filepath.Join(dir, "kalfa.yaml"),
			"agents:\n  builder:\n    provider: claude\npolicy:\n  review: false\n  followup_max_findings_per_task: 1\n")
		stdout, stderr, code := runIn(t, dir, "followup", "--force")
		if code != 0 {
			t.Fatalf("code %d stdout %q stderr %q", code, stdout, stderr)
		}
		var p struct {
			Tasks []struct{ Title string }
		}
		if err := json.Unmarshal([]byte(readFile(t, filepath.Join(dir, "kalfa.plan.json"))), &p); err != nil {
			t.Fatal(err)
		}
		var titles []string
		for _, task := range p.Tasks {
			titles = append(titles, task.Title)
		}
		want := []string{
			"Review findings in src/cli (1)",
			"Review findings in src/runner (part 1 of 2, 1)",
			"Review findings in src/runner (part 2 of 2, 1)",
			"Review findings in findings without a file (1)",
		}
		if !reflect.DeepEqual(titles, want) {
			t.Fatalf("titles %q, want %q", titles, want)
		}
		if !strings.Contains(stdout, "  F1.2: Review findings in src/runner (part 1 of 2, 1) (after F1.1)") {
			t.Fatalf("stdout %q", stdout)
		}
	})

	t.Run("an invalid config is 'kalfa: <message>' on stderr and exit code 1", func(t *testing.T) {
		dir := followupFixture(t)
		writeFile(t, filepath.Join(dir, "kalfa.yaml"), "agents:\n  builder:\n    provider: claude\npolicy:\n  followup_max_findings_per_task: 0\n")
		stdout, stderr, code := runIn(t, dir, "followup", "--force")
		if code != 1 || stdout != "" || !strings.HasPrefix(stderr, "kalfa: ") || !strings.Contains(stderr, "policy.followup_max_findings_per_task") {
			t.Fatalf("code %d stdout %q stderr %q", code, stdout, stderr)
		}
	})

	t.Run("followup's own 'kalfa: ' lines go to stderr with its exit code", func(t *testing.T) {
		stdout, stderr, code := runIn(t, followupFixture(t), "followup", "--run-id", "nope")
		if code != 1 || stdout != "" || stderr != "kalfa: no run nope: .kalfa/runs/nope does not exist\n" {
			t.Fatalf("code %d stdout %q stderr %q", code, stdout, stderr)
		}
	})
}

// ---- queue ----

// describe('kalfa queue') of tests/queue-file.test.ts. Its beforeEach makes
// a plain temp directory, deliberately not a git repository, and one case
// asserts .git is absent, so these cases do not use gitRepo.
func TestQueueCommand(t *testing.T) {
	queueFile := func(cwd string) string { return filepath.Join(cwd, plan.QueueFile) }
	readQueue := func(t *testing.T, cwd string) plan.Queue {
		t.Helper()
		q, err := plan.ReadQueue(cwd)
		if err != nil {
			t.Fatal(err)
		}
		return q
	}
	writeQueue := func(t *testing.T, cwd, text string) {
		t.Helper()
		var q plan.Queue
		if err := json.Unmarshal([]byte(text), &q); err != nil {
			t.Fatal(err)
		}
		if err := plan.WriteQueue(cwd, q); err != nil {
			t.Fatal(err)
		}
	}
	type goalView struct{ ID, Goal, Spec, Status string }
	view := func(q plan.Queue) []goalView {
		out := []goalView{}
		for _, g := range q.Goals {
			v := goalView{ID: g.ID, Goal: g.Goal, Status: string(g.Status)}
			if g.Spec != nil {
				v.Spec = *g.Spec
			}
			out = append(out, v)
		}
		return out
	}
	mustRun := func(t *testing.T, cwd string, args ...string) string {
		t.Helper()
		stdout, stderr, code := runIn(t, cwd, append([]string{"queue"}, args...)...)
		if code != 0 {
			t.Fatalf("%q: code %d stderr %q", args, code, stderr)
		}
		return stdout
	}

	t.Run("lists its four subcommands in --help", func(t *testing.T) {
		// The page itself is pinned byte for byte by the queue help golden
		// under testdata/parity/cli (TestHelpGoldens).
		stdout, _, code := runIn(t, realTempDir(t), "queue", "--help")
		if code != 0 {
			t.Fatalf("code %d", code)
		}
		for _, sub := range []string{"add", "list", "remove", "skip"} {
			if !regexp.MustCompile(`(?m)^ {2}` + sub + `\b`).MatchString(stdout) {
				t.Errorf("no %s in %q", sub, stdout)
			}
		}
	})

	t.Run("add, list, remove and skip round-trip the file outside a git repository", func(t *testing.T) {
		cwd := realTempDir(t)
		if exists(filepath.Join(cwd, ".git")) {
			t.Fatal(".git exists")
		}
		writeFile(t, filepath.Join(cwd, "docs", "GC.md"), "# gc\n")

		if out := mustRun(t, cwd, "add", "Add kalfa gc", "--spec", "docs/GC.md"); out != "G1\n" {
			t.Fatalf("out %q", out)
		}
		if out := mustRun(t, cwd, "add", "Second goal"); out != "G2\n" {
			t.Fatalf("out %q", out)
		}
		if out := mustRun(t, cwd, "add", "Third goal"); out != "G3\n" {
			t.Fatalf("out %q", out)
		}
		want := []goalView{
			{ID: "G1", Goal: "Add kalfa gc", Spec: "docs/GC.md", Status: "pending"},
			{ID: "G2", Goal: "Second goal", Status: "pending"},
			{ID: "G3", Goal: "Third goal", Status: "pending"},
		}
		if got := view(readQueue(t, cwd)); !reflect.DeepEqual(got, want) {
			t.Fatalf("goals %+v", got)
		}

		if out := mustRun(t, cwd, "skip", "G2"); out != "skipped G2\n" {
			t.Fatalf("out %q", out)
		}
		if out := mustRun(t, cwd, "remove", "G3"); out != "removed G3\n" {
			t.Fatalf("out %q", out)
		}
		want = []goalView{
			{ID: "G1", Goal: "Add kalfa gc", Spec: "docs/GC.md", Status: "pending"},
			{ID: "G2", Goal: "Second goal", Status: "skipped"},
		}
		if got := view(readQueue(t, cwd)); !reflect.DeepEqual(got, want) {
			t.Fatalf("goals %+v", got)
		}

		// The next id follows the highest one in the file, so it is unique
		// even though the removed G3 is given out again.
		if out := mustRun(t, cwd, "add", "Fourth goal"); out != "G3\n" {
			t.Fatalf("out %q", out)
		}

		out := mustRun(t, cwd, "list")
		if want := "G1  pending  Add kalfa gc  [spec: docs/GC.md]\nG2  skipped  Second goal\nG3  pending  Fourth goal\n"; out != want {
			t.Fatalf("list %q, want %q", out, want)
		}
		if exists(filepath.Join(cwd, ".git")) {
			t.Fatal(".git appeared")
		}
	})

	t.Run("list says the queue is empty, and --json writes an empty goals array", func(t *testing.T) {
		cwd := realTempDir(t)
		if out := mustRun(t, cwd, "list"); out != "the queue is empty\n" {
			t.Fatalf("out %q", out)
		}
		if out := mustRun(t, cwd, "list", "--json"); out != "{\n  \"version\": 1,\n  \"goals\": []\n}\n" {
			t.Fatalf("out %q", out)
		}
	})

	t.Run("list shows chain, branch and cost when present, and --json matches the file", func(t *testing.T) {
		cwd := realTempDir(t)
		writeQueue(t, cwd, `{"version":1,"goals":[{"id":"G1","goal":"Built","status":"done","chainId":"20261207-1","finalBranch":"kalfa/x","costUsd":1.5,"endReason":"converged"}]}`)
		if out := mustRun(t, cwd, "list"); out != "G1  done  Built  chain 20261207-1  branch kalfa/x  $1.50\n" {
			t.Fatalf("out %q", out)
		}
		// writeQueue writes JSON.stringify(queue, null, 2) and a newline, so
		// --json is byte-identical to the file.
		if out := mustRun(t, cwd, "list", "--json"); out != readFile(t, queueFile(cwd)) {
			t.Fatalf("--json %q\nfile %q", out, readFile(t, queueFile(cwd)))
		}
	})

	t.Run("refuses a --spec that is not an existing file in the checkout", func(t *testing.T) {
		cwd := realTempDir(t)
		if err := os.Mkdir(filepath.Join(cwd, "docs"), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, spec := range []string{"docs/MISSING.md", "docs", "../outside.md", filepath.Join(cwd, "docs")} {
			stdout, stderr, code := runIn(t, cwd, "queue", "add", "goal", "--spec", spec)
			if code != 1 || stdout != "" || !strings.HasPrefix(stderr, "kalfa: --spec "+spec+": ") {
				t.Errorf("%q: code %d stderr %q", spec, code, stderr)
			}
		}
		if exists(queueFile(cwd)) {
			t.Fatal("queue file written")
		}
	})

	t.Run("refuses to remove or skip a goal that is not pending, leaving the file byte-identical", func(t *testing.T) {
		cwd := realTempDir(t)
		writeQueue(t, cwd, `{"version":1,"goals":[{"id":"G1","goal":"a","status":"running"},{"id":"G2","goal":"b","status":"failed","reason":"invalid plan"},{"id":"G3","goal":"c","status":"skipped"}]}`)
		before := readFile(t, queueFile(cwd))
		for _, c := range [][2]string{{"G1", "running"}, {"G2", "failed"}, {"G3", "skipped"}} {
			for _, sub := range []string{"remove", "skip"} {
				_, stderr, code := runIn(t, cwd, "queue", sub, c[0])
				if want := "kalfa: goal " + c[0] + " is " + c[1] + "; only a pending goal can be removed\n"; code != 1 || stderr != want {
					t.Errorf("%s %s: code %d stderr %q", sub, c[0], code, stderr)
				}
			}
		}
		if readFile(t, queueFile(cwd)) != before {
			t.Fatal("file changed")
		}
	})

	t.Run("refuses an unknown id naming it, leaving the file byte-identical", func(t *testing.T) {
		cwd := realTempDir(t)
		writeQueue(t, cwd, `{"version":1,"goals":[{"id":"G1","goal":"a","status":"pending"}]}`)
		before := readFile(t, queueFile(cwd))
		for _, sub := range []string{"remove", "skip"} {
			_, stderr, code := runIn(t, cwd, "queue", sub, "G9")
			if code != 1 || stderr != "kalfa: no goal G9 in the queue\n" {
				t.Errorf("%s: code %d stderr %q", sub, code, stderr)
			}
		}
		if readFile(t, queueFile(cwd)) != before {
			t.Fatal("file changed")
		}
	})

	t.Run("queue lock", func(t *testing.T) {
		lockFor := func(t *testing.T, cwd, text string) string {
			t.Helper()
			path := state.QueueLockPath(cwd)
			writeFile(t, path, text)
			return path
		}

		t.Run("add, remove and skip wait for an edit another live process holds, then give up leaving the file byte-identical", func(t *testing.T) {
			cwd := realTempDir(t)
			writeQueue(t, cwd, `{"version":1,"goals":[{"id":"G1","goal":"a","status":"pending"}]}`)
			before := readFile(t, queueFile(cwd))
			// The live holder is this test process. The TypeScript mocks
			// Date.now to pass the 10s timeout at once; the Go lock reads the
			// real clock and its timeout seam is internal to internal/state,
			// so the three commands wait out the real timeout together.
			pid := strconv.Itoa(os.Getpid())
			// Claimed once up front, so the three commands do not race to
			// write .kalfa/.gitignore.
			if _, err := state.EnsureStateDir(cwd, state.StateDir); err != nil {
				t.Fatal(err)
			}
			lock := lockFor(t, cwd, pid+"\n")
			var wg sync.WaitGroup
			results := make([][2]any, 3)
			for i, args := range [][]string{{"add", "new goal"}, {"remove", "G1"}, {"skip", "G1"}} {
				wg.Add(1)
				go func(i int, args []string) {
					defer wg.Done()
					_, stderr, code := runIn(t, cwd, append([]string{"queue"}, args...)...)
					results[i] = [2]any{code, stderr}
				}(i, args)
			}
			wg.Wait()
			for i, r := range results {
				stderr := r[1].(string)
				if r[0] != 1 || !strings.Contains(stderr, "the queue is locked by another kalfa queue command") || !strings.Contains(stderr, "pid "+pid) {
					t.Errorf("command %d: code %v stderr %q", i, r[0], stderr)
				}
			}
			if readFile(t, queueFile(cwd)) != before {
				t.Fatal("file changed")
			}
			if !exists(lock) {
				t.Fatal("the live holder's lock was removed")
			}
		})

		t.Run("add reads the queue only once the holder of the lock has written and released it, so no edit is lost", func(t *testing.T) {
			cwd := realTempDir(t)
			theirs := "{\n  \"version\": 1,\n  \"goals\": [\n    {\n      \"id\": \"G1\",\n      \"goal\": \"theirs\",\n      \"status\": \"pending\"\n    }\n  ]\n}\n"
			// Another edit in progress: it holds the lock, writes its queue
			// after a pause, then releases. The TypeScript's holder is a child
			// process; here it is a goroutine of this (live) process.
			lock := lockFor(t, cwd, strconv.Itoa(os.Getpid())+"\n")
			done := make(chan error, 1)
			go func() {
				time.Sleep(300 * time.Millisecond)
				if err := os.WriteFile(queueFile(cwd), []byte(theirs), 0o644); err != nil {
					done <- err
					return
				}
				done <- os.Remove(lock)
			}()
			out := mustRun(t, cwd, "add", "mine")
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if out != "G2\n" {
				t.Fatalf("out %q", out)
			}
			want := []goalView{{ID: "G1", Goal: "theirs", Status: "pending"}, {ID: "G2", Goal: "mine", Status: "pending"}}
			if got := view(readQueue(t, cwd)); !reflect.DeepEqual(got, want) {
				t.Fatalf("goals %+v", got)
			}
			if exists(lock) {
				t.Fatal("lock left behind")
			}
		})

		t.Run("takes over a lock left by a process that is gone, and releases it after the edit", func(t *testing.T) {
			cwd := realTempDir(t)
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			gone := exec.Command(exe, "-test.run=^$")
			if err := gone.Run(); err != nil {
				t.Fatal(err)
			}
			lock := lockFor(t, cwd, strconv.Itoa(gone.Process.Pid)+"\n")
			if out := mustRun(t, cwd, "add", "goal"); out != "G1\n" {
				t.Fatalf("out %q", out)
			}
			if exists(lock) {
				t.Fatal("lock left behind after add")
			}
			mustRun(t, cwd, "skip", "G1")
			if got := view(readQueue(t, cwd)); !reflect.DeepEqual(got, []goalView{{ID: "G1", Goal: "goal", Status: "skipped"}}) {
				t.Fatalf("goals %+v", got)
			}
			if exists(lock) {
				t.Fatal("lock left behind after skip")
			}
		})
	})

	t.Run("refuses a --spec with a Windows drive letter as not repository-relative, in the CLI and the schema", func(t *testing.T) {
		cwd := realTempDir(t)
		writeFile(t, filepath.Join(cwd, "spec.md"), "# spec\n")
		for _, spec := range []string{"D:spec.md", "c:spec.md"} {
			_, stderr, code := runIn(t, cwd, "queue", "add", "goal", "--spec", spec)
			if code != 1 || !strings.Contains(stderr, "--spec "+spec+": must be a repository-relative path") {
				t.Errorf("%q: code %d stderr %q", spec, code, stderr)
			}
			if _, issues := plan.ParseQueue(map[string]any{"version": 1.0, "goals": []any{
				map[string]any{"id": "G1", "goal": "g", "spec": spec, "status": "pending"},
			}}); len(issues) == 0 {
				t.Errorf("schema accepted %q", spec)
			}
		}
		if exists(queueFile(cwd)) {
			t.Fatal("queue file written")
		}
	})

	t.Run("refuses a --spec reached through a link that leads outside the checkout", func(t *testing.T) {
		cwd := realTempDir(t)
		outside := realTempDir(t)
		writeFile(t, filepath.Join(outside, "SECRET.md"), "secret\n")
		link := filepath.Join(cwd, "docs")
		if runtime.GOOS == "windows" {
			if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, outside).CombinedOutput(); err != nil {
				t.Fatalf("mklink /J: %v %s", err, out)
			}
		} else if err := os.Symlink(outside, link); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(link) })
		if !exists(filepath.Join(link, "SECRET.md")) {
			t.Fatal("link does not lead to SECRET.md")
		}
		_, stderr, code := runIn(t, cwd, "queue", "add", "goal", "--spec", "docs/SECRET.md")
		if code != 1 || !strings.Contains(stderr, "--spec docs/SECRET.md: leads outside the checkout") {
			t.Fatalf("code %d stderr %q", code, stderr)
		}
		if exists(queueFile(cwd)) {
			t.Fatal("queue file written")
		}
	})

	t.Run("list prints a goal with line breaks on one line, escaped, and --json keeps the original text", func(t *testing.T) {
		cwd := realTempDir(t)
		goal := "First line\nsecond line\r\nthird fourth"
		mustRun(t, cwd, "add", goal)
		mustRun(t, cwd, "add", "Plain goal")
		if out := mustRun(t, cwd, "list"); out != "G1  pending  First line\\nsecond line\\r\\nthird\\u2028fourth\nG2  pending  Plain goal\n" {
			t.Fatalf("out %q", out)
		}
		var q struct{ Goals []struct{ Goal string } }
		if err := json.Unmarshal([]byte(mustRun(t, cwd, "list", "--json")), &q); err != nil {
			t.Fatal(err)
		}
		if q.Goals[0].Goal != goal {
			t.Fatalf("goal %q", q.Goals[0].Goal)
		}
	})

	t.Run("refuses a cost that overflows to infinity, leaving the file byte-identical", func(t *testing.T) {
		cwd := realTempDir(t)
		writeFile(t, queueFile(cwd), `{ "version": 1, "goals": [ { "id": "G1", "goal": "a", "status": "done", "costUsd": 1e309 } ] }`+"\n")
		before := readFile(t, queueFile(cwd))
		for _, args := range [][]string{{"add", "new goal"}, {"list"}, {"list", "--json"}, {"remove", "G1"}, {"skip", "G1"}} {
			stdout, stderr, code := runIn(t, cwd, append([]string{"queue"}, args...)...)
			if code != 1 || stdout != "" || !strings.Contains(stderr, queueFile(cwd)) || !strings.Contains(stderr, "goals.0.costUsd: ") {
				t.Errorf("%q: code %d stdout %q stderr %q", args, code, stdout, stderr)
			}
			if readFile(t, queueFile(cwd)) != before {
				t.Fatalf("%q changed the file", args)
			}
		}
	})

	t.Run("add appends after a goal id above Number.MAX_SAFE_INTEGER", func(t *testing.T) {
		cwd := realTempDir(t)
		writeQueue(t, cwd, `{"version":1,"goals":[{"id":"G9007199254740992","goal":"a","status":"pending"}]}`)
		if out := mustRun(t, cwd, "add", "next goal"); out != "G9007199254740993\n" {
			t.Fatalf("out %q", out)
		}
		var ids []string
		for _, g := range readQueue(t, cwd).Goals {
			ids = append(ids, g.ID)
		}
		if !reflect.DeepEqual(ids, []string{"G9007199254740992", "G9007199254740993"}) {
			t.Fatalf("ids %q", ids)
		}
		// The nextGoalId half of this case calls no command; it is
		// internal/plan's NextGoalId test.
	})

	for _, c := range []struct{ name, content, problem string }{
		{"bad JSON", `{ "version": 1, "goals": [ `, "is not valid JSON"},
		{"an unknown status", `{"version":1,"goals":[{"id":"G1","goal":"a","status":"paused"}]}` + "\n", "goals.0.status: "},
	} {
		t.Run("refuses a malformed file ("+c.name+") with its path and never rewrites it", func(t *testing.T) {
			cwd := realTempDir(t)
			writeFile(t, queueFile(cwd), c.content)
			for _, args := range [][]string{{"add", "new goal"}, {"list"}, {"list", "--json"}, {"remove", "G1"}, {"skip", "G1"}} {
				_, stderr, code := runIn(t, cwd, append([]string{"queue"}, args...)...)
				if code != 1 || !strings.Contains(stderr, queueFile(cwd)) || !strings.Contains(stderr, c.problem) {
					t.Errorf("%q: code %d stderr %q", args, code, stderr)
				}
				if readFile(t, queueFile(cwd)) != c.content {
					t.Fatalf("%q changed the file", args)
				}
			}
		})
	}

	// While a queue is unfinished (ADR 0135's rule), list reads its saved
	// state, where `kalfa auto --queue` keeps the statuses (ADR 0304).
	allPending := `{"version":1,"goals":[{"id":"G1","goal":"first","status":"pending"},{"id":"G2","goal":"second","status":"pending"},{"id":"G3","goal":"third","status":"pending"}]}`
	stateLines := "G1  done  first  chain 20261207-120001\nG2  running  second\nG3  pending  third\n"

	t.Run("list shows the unfinished queue's goals and statuses, not the file", func(t *testing.T) {
		cwd := realTempDir(t)
		writeQueue(t, cwd, allPending)
		fabricateQueue(t, cwd, nil)
		stdout, stderr, code := runIn(t, cwd, "queue", "list")
		if code != 0 || stderr != "" || stdout != stateLines {
			t.Fatalf("code %d stderr %q stdout %q", code, stderr, stdout)
		}
	})

	t.Run("--json prints the unfinished queue's goals", func(t *testing.T) {
		cwd := realTempDir(t)
		writeQueue(t, cwd, allPending)
		fabricateQueue(t, cwd, nil)
		stdout, stderr, code := runIn(t, cwd, "queue", "list", "--json")
		if code != 0 || stderr != "" {
			t.Fatalf("code %d stderr %q", code, stderr)
		}
		if !strings.HasSuffix(stdout, "\n") {
			t.Errorf("no trailing newline in %q", stdout)
		}
		if stdout == readFile(t, queueFile(cwd)) {
			t.Error("printed the queue file")
		}
		var q struct {
			Version int
			Goals   []struct{ ID, Status string }
		}
		if err := json.Unmarshal([]byte(stdout), &q); err != nil {
			t.Fatal(err)
		}
		var statuses []string
		for _, g := range q.Goals {
			statuses = append(statuses, g.ID+" "+g.Status)
		}
		if q.Version != 1 || !reflect.DeepEqual(statuses, []string{"G1 done", "G2 running", "G3 pending"}) {
			t.Fatalf("version %d goals %q", q.Version, statuses)
		}
	})

	t.Run("list works from the queue state when kalfa.queue.json is missing", func(t *testing.T) {
		cwd := realTempDir(t)
		fabricateQueue(t, cwd, nil)
		stdout, stderr, code := runIn(t, cwd, "queue", "list")
		if code != 0 || stderr != "" || stdout != stateLines {
			t.Fatalf("code %d stderr %q stdout %q", code, stderr, stdout)
		}
	})

	t.Run("list reads the file again once the queue has ended", func(t *testing.T) {
		cwd := realTempDir(t)
		writeQueue(t, cwd, allPending)
		ended := state.QueueEndNoPending
		fabricateQueue(t, cwd, func(q *state.QueueState) {
			q.Current = nil
			q.EndReason = &ended
			q.FinishedAt = strPtr("2026-12-07T13:00:00.000Z")
		})
		stdout, stderr, code := runIn(t, cwd, "queue", "list")
		want := "G1  pending  first\nG2  pending  second\nG3  pending  third\n"
		if code != 0 || stderr != "" || stdout != want {
			t.Fatalf("code %d stderr %q stdout %q", code, stderr, stdout)
		}
	})

	t.Run("list fails on an invalid queue state", func(t *testing.T) {
		cwd := realTempDir(t)
		writeQueue(t, cwd, allPending)
		writeFile(t, filepath.Join(state.QueueDir(cwd), "20261207-120000.json"), "{}")
		for _, args := range [][]string{{"list"}, {"list", "--json"}} {
			stdout, stderr, code := runIn(t, cwd, append([]string{"queue"}, args...)...)
			if code != 1 || stdout != "" || !strings.HasPrefix(stderr, "kalfa: ") || !strings.Contains(stderr, "invalid queue state") {
				t.Errorf("%q: code %d stdout %q stderr %q", args, code, stdout, stderr)
			}
		}
	})
}
