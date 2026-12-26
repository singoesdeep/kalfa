package panel

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/singoesdeep/kalfa/internal/browser"
	"github.com/singoesdeep/kalfa/internal/doctor"
	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// The port of tests/panel-repo.ts: temp repositories and panel servers for
// the read-API tests. Everything is created under t.TempDir(); nothing here
// touches a real .kalfa/.

const (
	repoRunID    = "20261201-152808"
	repoParentID = "20261130-090000"
)

var repoFixture = filepath.Join("..", "..", "testdata", "fixtures", "state", "interrupted-run.state.json")

// put writes content at rel (/-separated) under root, creating parents.
func put(t *testing.T, root, rel, content string) string {
	t.Helper()
	path := filepath.Join(append([]string{root}, strings.Split(rel, "/")...)...)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func appendText(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

// jsonLine is JSON.stringify(v), for a value written as a Go literal.
func jsonLine(t *testing.T, v any) string {
	t.Helper()
	ordered, err := jsstr.FromGo(v)
	if err != nil {
		t.Fatal(err)
	}
	return jsstr.Encode(ordered)
}

// gitRepo is gitRepo({ commit }).
func gitRepo(t *testing.T, commit bool) string {
	t.Helper()
	dir := t.TempDir()
	g := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	g("init", "-q")
	if commit {
		g("config", "user.email", "panel@test.invalid")
		g("config", "user.name", "panel test")
		g("config", "commit.gpgsign", "false")
		put(t, dir, "README.md", "# repo\n")
		g("add", "README.md")
		g("commit", "-q", "-m", "initial")
	}
	return dir
}

type fabricated struct {
	cwd      string
	worktree string
	journal  string
}

// ev is a journal event literal whose keys keep the order they are given
// in, as a JavaScript object literal does.
func ev(kv ...any) *jsstr.Object {
	o := jsstr.NewObject()
	for i := 0; i+1 < len(kv); i += 2 {
		v := kv[i+1]
		switch n := v.(type) {
		case int:
			v = json.Number(jsstr.Encode(n))
		case float64:
			v = json.Number(jsstr.Encode(n))
		}
		o.Set(kv[i].(string), v)
	}
	return o
}

// fabricate is fabricate(): a repository a real interrupted run left
// behind — the fixture's state, a lock, a journal, artifacts, an ancestor
// run's kept state, a plan, a config, a ledger and documents.
func fabricate(t *testing.T) fabricated {
	t.Helper()
	cwd := gitRepo(t, true)
	worktree := t.TempDir()

	raw, err := os.ReadFile(repoFixture)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := jsstr.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	st := parsed.(*jsstr.Object)
	st.Set("worktree", worktree)
	st.Set("parentRunId", repoParentID)
	text, err := jsstr.StringifyIndent(json.RawMessage(jsstr.Encode(st)), "  ")
	if err != nil {
		t.Fatal(err)
	}
	put(t, cwd, ".kalfa/state.json", text)
	put(t, cwd, ".kalfa/run.lock", jsonLine(t, ev("pid", 999999, "runId", repoRunID, "startedAt", "2026-12-01T12:28:08.421Z", "command", "kalfa run --secret-flag")))

	lines := []*jsstr.Object{
		ev("at", "2026-11-30T09:00:00.000Z", "runId", repoParentID, "type", "run_start", "total", 1, "goal", "The parent goal"),
		ev("at", "2026-11-30T10:00:00.000Z", "runId", repoParentID, "type", "run_end", "costUsd", 1.5),
		ev("at", "2026-12-01T12:28:09.000Z", "runId", repoRunID, "type", "run_start", "total", 3, "goal", "Ship the thing", "branch", "kalfa/x"),
		ev("at", "2026-12-01T12:29:00.000Z", "runId", repoRunID, "type", "task_done", "taskId", "R2", "attempt", 1, "commit", "abcdef0123456789"),
	}
	var journal strings.Builder
	for _, l := range lines {
		journal.WriteString(jsstr.Encode(l) + "\n")
	}
	journalPath := put(t, cwd, ".kalfa/journal.jsonl", journal.String())

	run := ".kalfa/runs/" + repoRunID
	put(t, cwd, run+"/artifacts/R2/1/diff.patch", "diff --git a/b.ts b/b.ts\n+added\n")
	put(t, cwd, run+"/artifacts/R2/1/builder.report.md", "# report\n")
	put(t, cwd, run+"/artifacts/R2/1/review.findings.json", "[]\n")
	put(t, cwd, run+"/artifacts/R2/1/decision.json", "{}\n")
	put(t, cwd, run+"/artifacts/R2/1/builder.tools.jsonl", "{}\n")
	put(t, cwd, run+"/artifacts/R2/1/gates/typecheck.stdout.log", "ok\n")
	put(t, cwd, run+"/artifacts/R1/1/builder.stdout.log", "started\n")
	put(t, cwd, run+"/setup/setup.log", "npm ci\n")

	put(t, cwd, ".kalfa/runs/"+repoParentID+"/state.json", jsonLine(t, ev(
		"schemaVersion", 2,
		"runId", repoParentID,
		"startedAt", "2026-11-30T09:00:00.000Z",
		"finishedAt", "2026-11-30T10:00:00.000Z",
		"planPath", "kalfa.plan.json",
		"branch", "kalfa/parent",
		"tasks", ev("P1", ev("id", "P1", "status", "done", "attempts", []any{}, "costUsd", 1.5, "durationMs", 10)),
	)))

	put(t, cwd, "kalfa.plan.json", `{
  "version": 1,
  "goal": "Ship the thing",
  "tasks": [
    { "id": "R1", "title": "First", "details": "d1", "files": ["a.ts"], "acceptance": ["a works"] },
    { "id": "R2", "title": "Second", "deps": ["R1"], "files": ["b.ts"] },
    { "id": "R5", "title": "Fifth", "deps": ["R1"] }
  ]
}`)
	put(t, cwd, "kalfa.yaml", repoConfig)
	put(t, cwd, "kalfa.findings.json", jsonLine(t, ev("version", 1, "findings", []any{
		ev("id", "f1", "round", 1, "runId", repoParentID, "task", "P1", "severity", "major", "file", "a.ts", "line", 3, "message", "m", "status", "open"),
	})))
	put(t, cwd, "docs/adr/0001-use-a-thing.md", "# 0001. Use a thing\n\n- **Status:** accepted\n- **Task:** P1\n")
	put(t, cwd, "docs/adr/README.md", "# index\n")
	put(t, cwd, "docs/SPEC.md", "# spec\n")
	put(t, cwd, "docs/review/round-1.md", "# round 1\n")
	put(t, cwd, ".env", "SECRET=1\n")
	put(t, worktree, "TASKS.md", "# tasks\n")
	put(t, worktree, "BLOCKED.md", "# blocked\n")
	put(t, worktree, "docs/adr/0002-worktree-thing.md", "# 0002. Worktree thing\n\n- **Status:** accepted\n")
	return fabricated{cwd: cwd, worktree: worktree, journal: journalPath}
}

type testPanel struct {
	t      *testing.T
	server *Server
	port   int
}

type panelResponse struct {
	status int
	// body is the JSON body decoded by encoding/json; nil when it is not
	// JSON.
	body any
	text string
}

// startPanel is panel(cwd, deps): the data routes only, the doctor's
// probes and browser lookup stubbed, no pid considered alive, on port 0.
func startPanel(t *testing.T, cwd string, deps DataDeps) *testPanel {
	t.Helper()
	if deps.IsAlive == nil {
		deps.IsAlive = func(int) bool { return false }
	}
	if deps.Probe == nil {
		deps.Probe = func(context.Context, string) (doctor.ProbeResult, error) {
			return doctor.ProbeResult{Found: false, Error: "stubbed"}, nil
		}
	}
	if deps.CapabilityProbe == nil {
		deps.CapabilityProbe = func(context.Context, string, ...string) (string, error) {
			return "", errors.New("stubbed")
		}
	}
	if deps.FindBrowser == nil {
		deps.FindBrowser = func() (browser.Browser, error) {
			return browser.Browser{Name: "Stub", Path: "/stub/browser"}, nil
		}
	}
	s, port := startServer(t, ServerOptions{
		Cwd:     cwd,
		Version: testVersion,
		Token:   "panel-data-test-token",
		Routes:  func(ctx *Context) []Route { return DataRoutes(ctx, deps) },
	})
	return &testPanel{t: t, server: s, port: port}
}

func (p *testPanel) get(target string) panelResponse {
	p.t.Helper()
	res := raw(p.t, p.port, target, rawOpts{headers: hdr("x-kalfa-token", p.server.Token())})
	var body any
	if err := json.Unmarshal([]byte(res.body), &body); err != nil {
		body = nil
	}
	return panelResponse{status: res.status, body: body, text: res.body}
}

// at walks a decoded JSON value by object keys and array indexes.
func at(v any, path ...any) any {
	for _, p := range path {
		switch k := p.(type) {
		case string:
			m, _ := v.(map[string]any)
			v = m[k]
		case int:
			a, _ := v.([]any)
			if k < 0 || k >= len(a) {
				return nil
			}
			v = a[k]
		}
	}
	return v
}

// symlinkOrSkip is symlinkSync(target, link, 'file'), skipping the test as
// the TypeScript does: on Windows only, when the link is refused for want
// of a privilege (EPERM or EACCES, which Node maps
// ERROR_PRIVILEGE_NOT_HELD and ERROR_ACCESS_DENIED to).
func symlinkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	err := os.Symlink(target, link)
	if err == nil {
		return
	}
	if runtime.GOOS == "windows" {
		var errno syscall.Errno
		const errorPrivilegeNotHeld = 1314
		if errors.Is(err, fs.ErrPermission) || (errors.As(err, &errno) && errno == errorPrivilegeNotHeld) {
			t.Skipf("cannot create symbolic links here: %v", err)
		}
	}
	t.Fatal(err)
}

// junction is symlinkSync(target, link, 'junction'): a junction on Windows,
// which needs no privilege, a symbolic link elsewhere.
func junction(t *testing.T, target, link string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Fatalf("mklink /J: %v %s", err, out)
		}
		return
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// repoPlan is PLAN of tests/panel-repo.ts.
const repoPlan = `{"version":1,"goal":"Ship the thing","tasks":[` +
	`{"id":"R1","title":"First","details":"d1","files":["a.ts"],"acceptance":["a works"]},` +
	`{"id":"R2","title":"Second","deps":["R1"],"files":["b.ts"]},` +
	`{"id":"R5","title":"Fifth","deps":["R1"]}]}`

// repoConfig is CONFIG of tests/panel-repo.ts.
const repoConfig = "agents:\n  builder:\n    provider: claude\npolicy:\n  review: false\n  parallel: 2\n"
