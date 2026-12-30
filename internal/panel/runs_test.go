package panel

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The 'GET /api/runs...' cases of tests/panel-data.test.ts ('read API over a
// fabricated run'), named after the originals.

func wantStatus(t *testing.T, res panelResponse, status int, what string) {
	t.Helper()
	if res.status != status {
		t.Fatalf("%s: status = %d, want %d (%s)", what, res.status, status, res.text)
	}
}

func wantEqual(t *testing.T, got, want any, what string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s = %#v, want %#v", what, got, want)
	}
}

func listed(v any, key string) []any {
	out := []any{}
	items, _ := v.([]any)
	for _, item := range items {
		out = append(out, at(item, key))
	}
	return out
}

func TestPanelDataRuns(t *testing.T) {
	t.Parallel()

	t.Run("GET /api/runs: every run directory newest first, each from its own state file", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		p := startPanel(t, f.cwd, DataDeps{})
		res := p.get("/api/runs")
		wantStatus(t, res, 200, "/api/runs")
		runs := at(res.body, "runs")
		wantEqual(t, listed(runs, "runId"), []any{repoRunID, repoParentID}, "run ids")

		current, parent := at(runs, 0), at(runs, 1)
		wantEqual(t, at(current, "current"), true, "current.current")
		wantEqual(t, at(current, "goal"), "Ship the thing", "current.goal")
		wantEqual(t, at(current, "state", "counts", "done"), 1.0, "current.state.counts.done")
		wantEqual(t, at(current, "state", "costEstimated"), true, "current.state.costEstimated")
		wantEqual(t, at(current, "state", "startedAt"), "2026-12-01T12:28:08.631Z", "current.state.startedAt")
		wantEqual(t, at(current, "state", "finishedAt"), nil, "current.state.finishedAt")
		wantEqual(t, at(current, "state", "branch"), "kalfa/"+repoRunID, "current.state.branch")
		wantEqual(t, at(current, "state", "parentRunId"), repoParentID, "current.state.parentRunId")

		wantEqual(t, at(parent, "current"), false, "parent.current")
		wantEqual(t, at(parent, "goal"), "The parent goal", "parent.goal")
		wantEqual(t, at(parent, "state", "costUsd"), 1.5, "parent.state.costUsd")
		wantEqual(t, at(parent, "state", "finishedAt"), "2026-11-30T10:00:00.000Z", "parent.state.finishedAt")
		wantEqual(t, at(parent, "state", "branch"), "kalfa/parent", "parent.state.branch")
		wantEqual(t, at(parent, "state", "parentRunId"), nil, "parent.state.parentRunId")

		// Not in the TypeScript case: the keys, null and absent, and their
		// order are the TypeScript's.
		summary := regexp.MustCompile(`"state":\{"counts":\{"pending":0,"running":0,"done":1,"blocked":0,"skipped":0\},"costUsd":1\.5,"costEstimated":false,"costIncomplete":false,"startedAt":"2026-11-30T09:00:00\.000Z","finishedAt":"2026-11-30T10:00:00\.000Z","branch":"kalfa/parent","parentRunId":null\}`)
		if !strings.HasPrefix(res.text, `{"runs":[{"runId":"`+repoRunID+`","current":true,"goal":"Ship the thing","state":{"counts":{`) || !summary.MatchString(res.text) {
			t.Fatalf("body = %s", res.text)
		}
	})

	t.Run("GET /api/runs lists a run directory with no state as null, and an unreadable one as a problem", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		if err := os.MkdirAll(filepath.Join(f.cwd, ".kalfa", "runs", "20261101-000000"), 0o755); err != nil {
			t.Fatal(err)
		}
		put(t, f.cwd, ".kalfa/runs/20261102-000000/state.json", "{ not json")
		p := startPanel(t, f.cwd, DataDeps{})
		res := p.get("/api/runs")
		wantStatus(t, res, 200, "/api/runs")
		byID := map[string]any{}
		for _, r := range at(res.body, "runs").([]any) {
			byID[at(r, "runId").(string)] = r
		}
		if r, ok := byID["20261101-000000"].(map[string]any); !ok || r["state"] != nil {
			t.Fatalf("20261101-000000 = %#v, want state null", byID["20261101-000000"])
		}
		problem, _ := at(byID["20261102-000000"], "state", "problem").(string)
		if !strings.Contains(problem, "not valid JSON") {
			t.Fatalf("problem = %q", problem)
		}
	})

	t.Run("GET /api/runs/:runId: tasks, and per task its attempts with artifact files", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		p := startPanel(t, f.cwd, DataDeps{})
		res := p.get("/api/runs/" + repoRunID)
		wantStatus(t, res, 200, "run detail")
		b := res.body
		wantEqual(t, at(b, "runId"), repoRunID, "runId")
		wantEqual(t, at(b, "goal"), "Ship the thing", "goal")
		wantEqual(t, at(b, "state", "runId"), repoRunID, "state.runId")
		wantEqual(t, listed(at(b, "tasks"), "id"), []any{"R1", "R2", "R5"}, "task ids")

		var r1, r2 any
		for _, task := range at(b, "tasks").([]any) {
			switch at(task, "id") {
			case "R1":
				r1 = task
			case "R2":
				r2 = task
			}
		}
		wantEqual(t, at(r2, "record", "status"), "done", "R2 status")
		if n := len(at(r2, "attempts").([]any)); n != 1 {
			t.Fatalf("R2 has %d attempts", n)
		}
		wantEqual(t, at(r2, "attempts", 0, "attempt"), 1.0, "R2 attempt")
		if at(r2, "attempts", 0, "record", "outcome") == nil {
			t.Fatal("R2 attempt 1 has no recorded outcome")
		}
		files := map[string]any{}
		for _, file := range at(r2, "attempts", 0, "files").([]any) {
			files[at(file, "path").(string)] = file
		}
		base := "artifacts/R2/1"
		wantEqual(t, files[base+"/diff.patch"], map[string]any{"path": base + "/diff.patch", "size": 32.0, "kind": "diff"}, "diff.patch")
		wantEqual(t, at(files[base+"/builder.report.md"], "kind"), "markdown", "report kind")
		wantEqual(t, at(files[base+"/review.findings.json"], "kind"), "findings", "findings kind")
		wantEqual(t, at(files[base+"/decision.json"], "kind"), "decision", "decision kind")
		wantEqual(t, at(files[base+"/builder.tools.jsonl"], "kind"), "jsonl", "tools kind")
		wantEqual(t, at(files[base+"/gates/typecheck.stdout.log"], "kind"), "gate", "gate kind")

		// An attempt the state never recorded still shows its files.
		wantEqual(t, at(r1, "attempts"), []any{map[string]any{
			"attempt": 1.0,
			"record":  nil,
			"files":   []any{map[string]any{"path": "artifacts/R1/1/builder.stdout.log", "size": 8.0, "kind": "text"}},
		}}, "R1 attempts")
		// Run-level files, outside any attempt.
		found := false
		for _, path := range listed(at(b, "files"), "path") {
			found = found || path == "setup/setup.log"
		}
		if !found {
			t.Fatalf("files = %v, want setup/setup.log among them", at(b, "files"))
		}
	})

	t.Run("GET /api/runs/:runId returns a gate's outputs in the record, and neither lists nor serves the files", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		statePath := filepath.Join(f.cwd, ".kalfa", "state.json")
		data, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		var record map[string]any
		if err := json.Unmarshal(data, &record); err != nil {
			t.Fatal(err)
		}
		run := ".kalfa/runs/" + repoRunID + "/"
		// One path the dot rule refuses, and one only the log-name rule does.
		rels := []string{
			"artifacts/R2/1/gates/screens/outputs/.kalfa-shots/review.png",
			"artifacts/R2/1/gates/screens/outputs/shots/review.png",
		}
		outputs := []any{}
		for _, rel := range rels {
			put(t, f.cwd, run+rel, "not really a png")
			outputs = append(outputs, run+rel)
		}
		skipped := []any{".kalfa-shots/big.png"}
		at(record, "tasks", "R2", "attempts", 0).(map[string]any)["gates"] = []any{map[string]any{
			"name": "screens", "ok": true, "exitCode": 0, "output": "", "durationMs": 1,
			"outputs": outputs, "skippedOutputs": skipped,
		}}
		put(t, f.cwd, ".kalfa/state.json", jsonLine(t, record))
		p := startPanel(t, f.cwd, DataDeps{})

		detail := p.get("/api/runs/" + repoRunID)
		wantStatus(t, detail, 200, "detail")
		var r2 any
		for _, task := range at(detail.body, "tasks").([]any) {
			if at(task, "id") == "R2" {
				r2 = at(task, "attempts", 0)
			}
		}
		wantEqual(t, at(r2, "record", "gates", 0, "outputs"), outputs, "outputs")
		wantEqual(t, at(r2, "record", "gates", 0, "skippedOutputs"), skipped, "skippedOutputs")
		files := listed(at(r2, "files"), "path")
		if len(files) == 0 {
			t.Fatal("the attempt lists no files at all")
		}
		for _, path := range files {
			if strings.Contains(path.(string), "/outputs/") {
				t.Errorf("listed %s", path)
			}
		}
		for _, rel := range rels {
			wantStatus(t, p.get("/api/runs/"+repoRunID+"/artifact?path="+url.QueryEscape(rel)), 404, rel)
		}
	})

	t.Run("GET /api/runs/:runId is 404 for anything that is not a run directory name", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		put(t, f.cwd, ".kalfa/not-a-run.txt", "x")
		p := startPanel(t, f.cwd, DataDeps{})
		for _, id := range []string{"nope", "..", "%2e%2e", ".", "..%2F..", repoRunID + "%2F..", "..%5C..", "%2Fetc", "C%3A%5C", "state.json"} {
			res := p.get("/api/runs/" + id)
			wantStatus(t, res, 404, id)
			wantEqual(t, at(res.body, "error", "code"), "not_found", id+" code")
		}
		wantStatus(t, p.get("/api/runs/"+repoParentID), 200, "parent")
	})

	t.Run("GET /api/runs/:runId/artifact: one file as text", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		p := startPanel(t, f.cwd, DataDeps{})
		res := p.get("/api/runs/" + repoRunID + "/artifact?path=" + url.QueryEscape("artifacts/R2/1/diff.patch"))
		wantStatus(t, res, 200, "artifact")
		wantEqual(t, res.text, `{"path":"artifacts/R2/1/diff.patch","text":"diff --git a/b.ts b/b.ts\n+added\n","size":32,"truncated":false}`, "body")
	})

	t.Run("GET /api/runs/:runId/artifact truncates past 2 MB and says how big the file is", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		size := 2*1024*1024 + 4096
		put(t, f.cwd, ".kalfa/runs/"+repoRunID+"/artifacts/R2/1/builder.stdout.log", strings.Repeat("a", size))
		p := startPanel(t, f.cwd, DataDeps{})
		res := p.get("/api/runs/" + repoRunID + "/artifact?path=artifacts%2FR2%2F1%2Fbuilder.stdout.log")
		wantStatus(t, res, 200, "artifact")
		wantEqual(t, at(res.body, "truncated"), true, "truncated")
		wantEqual(t, at(res.body, "size"), float64(size), "size")
		wantEqual(t, len(at(res.body, "text").(string)), 2*1024*1024, "text length")
	})

	t.Run("GET /api/runs/:runId/artifact is 404 for a path that escapes the run directory", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		outside := put(t, f.cwd, "outside.txt", "not an artifact")
		p := startPanel(t, f.cwd, DataDeps{})
		bad := []string{
			"../../state.json",
			"artifacts/../../../kalfa.yaml",
			"..%2F..%2F..%2F.env",
			url.QueryEscape(outside),
			url.QueryEscape(filepath.Join(f.cwd, ".env")),
			"%2Fetc%2Fpasswd",
			"artifacts%5C..%5C..%5C..%5C.env",
			"C%3A%5CWindows%5Cwin.ini",
			"artifacts/R2/1",
			"",
			"artifacts/R2/1/missing.txt",
		}
		for _, path := range bad {
			wantStatus(t, p.get("/api/runs/"+repoRunID+"/artifact?path="+path), 404, path)
		}
		wantStatus(t, p.get("/api/runs/"+repoRunID+"/artifact"), 404, "no path")
	})

	t.Run("GET /api/runs/:runId/artifact is 404 for a symlink that points out of the run directory", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		link := filepath.Join(f.cwd, ".kalfa", "runs", repoRunID, "artifacts", "R2", "1", "escape.log")
		symlinkOrSkip(t, filepath.Join(f.cwd, ".env"), link)
		p := startPanel(t, f.cwd, DataDeps{})
		res := p.get("/api/runs/" + repoRunID + "/artifact?path=artifacts%2FR2%2F1%2Fescape.log")
		wantStatus(t, res, 404, "escape.log")
		if strings.Contains(res.text, "SECRET") {
			t.Fatalf("body = %s", res.text)
		}
	})

	t.Run("GET /api/runs/:runId/artifact serves only artifact files, never .env, state.json or stray run files", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		run := ".kalfa/runs/" + repoRunID
		put(t, f.cwd, run+"/.env", "SECRET=run-root\n")
		put(t, f.cwd, run+"/artifacts/R2/1/.env", "SECRET=attempt\n")
		put(t, f.cwd, run+"/artifacts/R2/1/gates/.env.local", "SECRET=gate\n")
		put(t, f.cwd, run+"/artifacts/R2/.env", "SECRET=task\n")
		put(t, f.cwd, run+"/artifacts/R2/notes.txt", "SECRET=not-in-an-attempt\n")
		put(t, f.cwd, run+"/state.json", `{"SECRET":"state"}`+"\n")
		put(t, f.cwd, run+"/notes.txt", "SECRET=stray\n")
		put(t, f.cwd, run+"/plan.rev-1.md", "# why the plan changed\n")
		p := startPanel(t, f.cwd, DataDeps{})

		for _, rel := range []string{
			".env",
			"artifacts/R2/1/.env",
			"artifacts/R2/1/gates/.env.local",
			"artifacts/R2/.env",
			"artifacts/R2/notes.txt",
			"state.json",
			"notes.txt",
		} {
			res := p.get("/api/runs/" + repoRunID + "/artifact?path=" + url.QueryEscape(rel))
			wantStatus(t, res, 404, rel)
			if strings.Contains(res.text, "SECRET") {
				t.Fatalf("%s: body = %s", rel, res.text)
			}
		}
		rev := p.get("/api/runs/" + repoRunID + "/artifact?path=plan.rev-1.md")
		wantStatus(t, rev, 200, "plan.rev-1.md")
		wantEqual(t, at(rev.body, "text"), "# why the plan changed\n", "plan.rev-1.md text")
		wantStatus(t, p.get("/api/runs/"+repoRunID+"/artifact?path=setup%2Fsetup.log"), 200, "setup.log")

		// The listing offers exactly what the route serves.
		detail := p.get("/api/runs/" + repoRunID)
		runFiles := []string{}
		for _, path := range listed(at(detail.body, "files"), "path") {
			runFiles = append(runFiles, path.(string))
		}
		sort.Strings(runFiles)
		wantEqual(t, runFiles, []string{"plan.rev-1.md", "setup/setup.log"}, "run files")
		all := append([]any{}, listed(at(detail.body, "files"), "path")...)
		for _, task := range at(detail.body, "tasks").([]any) {
			for _, a := range at(task, "attempts").([]any) {
				all = append(all, listed(at(a, "files"), "path")...)
			}
		}
		forbidden := regexp.MustCompile(`\.env|state\.json|notes\.txt`)
		for _, path := range all {
			if forbidden.MatchString(path.(string)) {
				t.Fatalf("listed %s", path)
			}
		}
		if strings.Contains(detail.text, "SECRET") {
			t.Fatalf("detail = %s", detail.text)
		}
	})

	t.Run("GET /api/runs/:runId/artifact is 404 for a symlink inside the artifacts that points at a run file it does not serve", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		run := filepath.Join(f.cwd, ".kalfa", "runs", repoRunID)
		put(t, f.cwd, ".kalfa/runs/"+repoRunID+"/.env", "SECRET=run-root\n")
		link := filepath.Join(run, "artifacts", "R2", "1", "innocent.log")
		symlinkOrSkip(t, filepath.Join(run, ".env"), link)
		p := startPanel(t, f.cwd, DataDeps{})
		res := p.get("/api/runs/" + repoRunID + "/artifact?path=artifacts%2FR2%2F1%2Finnocent.log")
		wantStatus(t, res, 404, "innocent.log")
		if strings.Contains(res.text, "SECRET") {
			t.Fatalf("body = %s", res.text)
		}
	})
}

// Not a case of the TypeScript, whose Dirent calls a link or junction not a
// directory: the run listings skip a linked directory everywhere they list
// one, as internal/gc does with its explicit mode check. On Windows this
// checks that os.ReadDir reports a junction as irregular, not a directory.
func TestPanelRunListingsSkipLinkedDirectories(t *testing.T) {
	t.Parallel()
	f := fabricate(t)
	outside := t.TempDir()
	put(t, outside, "1/outside.log", "x\n")
	put(t, outside, "outside.log", "x\n")
	run := filepath.Join(f.cwd, ".kalfa", "runs", repoRunID)
	junction(t, outside, filepath.Join(f.cwd, ".kalfa", "runs", "20991231-000000"))
	junction(t, outside, filepath.Join(run, "artifacts", "ZZ"))
	junction(t, outside, filepath.Join(run, "artifacts", "R1", "7"))
	junction(t, outside, filepath.Join(run, "linked"))

	ids, err := listRunIds(f.cwd, ".kalfa")
	if err != nil {
		t.Fatal(err)
	}
	wantEqual(t, ids, []string{repoRunID, repoParentID}, "run ids")

	detail, err := runDetail(f.cwd, ".kalfa", repoRunID)
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range detail.Tasks {
		if task.ID == "ZZ" {
			t.Errorf("a linked task directory was listed: %#v", task)
		}
		for _, a := range task.Attempts {
			if a.Attempt == 7 {
				t.Errorf("a linked attempt directory was listed for %s", task.ID)
			}
			for _, file := range a.Files {
				if strings.Contains(file.Path, "outside") {
					t.Errorf("a file behind a link was listed: %s", file.Path)
				}
			}
		}
	}
	for _, file := range detail.Files {
		if strings.Contains(file.Path, "outside") || strings.HasPrefix(file.Path, "linked") {
			t.Errorf("a file behind a link was listed: %s", file.Path)
		}
	}
}
