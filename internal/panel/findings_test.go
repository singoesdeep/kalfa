package panel

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/state"
)

// Every case of tests/panel-read-findings.test.ts: regression tests for the
// review findings of run 20261204-171053 against the panel read API (P2),
// each through HTTP on the real routes, named after the originals.

func findingsLine(t *testing.T, kv ...any) string {
	t.Helper()
	return jsonLine(t, ev(kv...)) + "\n"
}

// setActivePlan points the current state's activePlan at path.
func setActivePlan(t *testing.T, cwd, path string) {
	t.Helper()
	file := filepath.Join(cwd, ".kalfa", "state.json")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var st map[string]any
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatal(err)
	}
	st["activePlan"] = map[string]any{"path": path, "revision": 1}
	out, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, out, 0o644); err != nil {
		t.Fatal(err)
	}
}

func artifactStore(t *testing.T, cwd string) *state.ArtifactStore {
	t.Helper()
	store, err := state.NewArtifactStore(cwd, repoRunID, nil, ".kalfa")
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func sinkWrite(t *testing.T, store *state.ArtifactStore, task, name, text string) {
	t.Helper()
	sink, err := store.Sink(task, 1, name)
	if err != nil {
		t.Fatal(err)
	}
	sink.Write(text)
	sink.Close()
}

func storeWrite(t *testing.T, store *state.ArtifactStore, task, name, text string) {
	t.Helper()
	if _, err := store.Write(task, 1, name, text); err != nil {
		t.Fatal(err)
	}
}

func artifactURL(rel string) string {
	return "/api/runs/" + repoRunID + "/artifact?path=" + url.QueryEscape(rel)
}

func findTask(t *testing.T, detail any, id string) any {
	t.Helper()
	for _, task := range at(detail, "tasks").([]any) {
		if at(task, "id") == id {
			return task
		}
	}
	t.Fatalf("no task %s", id)
	return nil
}

func attemptFiles(task any) []string {
	out := []string{}
	for _, p := range listed(at(task, "attempts", 0, "files"), "path") {
		out = append(out, p.(string))
	}
	return out
}

func TestPanelReadFindingsArtifacts(t *testing.T) {
	t.Parallel()

	t.Run("lists and serves only lane setup log paths inside an attempt", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		store := artifactStore(t, f.cwd)
		attempt := "artifacts/R2/1/setup"
		allowed := []string{"setup-1.stdout.log", "setup-12.stderr.log"}
		stray := []string{"notes.stdout.log", "nested/setup-1.stdout.log", "setup-0.stderr.log", "setup-01.stdout.log"}
		for _, name := range allowed {
			sinkWrite(t, store, "R2", "setup/"+name, name+"\n")
		}
		for _, name := range stray {
			put(t, f.cwd, ".kalfa/runs/"+repoRunID+"/"+attempt+"/"+name, "stray\n")
		}
		p := startPanel(t, f.cwd, DataDeps{})

		detail := p.get("/api/runs/" + repoRunID)
		wantStatus(t, detail, 200, "run detail")
		inSetup := []string{}
		for _, path := range attemptFiles(findTask(t, detail.body, "R2")) {
			if strings.HasPrefix(path, attempt+"/") {
				inSetup = append(inSetup, path)
			}
		}
		sort.Strings(inSetup)
		want := []string{attempt + "/" + allowed[0], attempt + "/" + allowed[1]}
		sort.Strings(want)
		wantEqual(t, inSetup, want, "listed setup logs")

		for _, name := range allowed {
			res := p.get(artifactURL(attempt + "/" + name))
			wantStatus(t, res, 200, name)
			wantEqual(t, at(res.body, "text"), name+"\n", name)
		}
		for _, name := range stray {
			wantStatus(t, p.get(artifactURL(attempt+"/"+name)), 404, name)
		}
	})

	t.Run("neither lists nor serves a stray file inside an attempt that no writer produces", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		store := artifactStore(t, f.cwd)
		storeWrite(t, store, "R2", "review.second.raw.txt", "second opinion\n")
		storeWrite(t, store, "R2", "landing.conflict.txt", "conflict\n")
		sinkWrite(t, store, "R2", "landing-gates/build.stderr.log", "built\n")
		run := ".kalfa/runs/" + repoRunID
		put(t, f.cwd, run+"/artifacts/R2/1/notes.txt", "SECRET=stray\n")
		put(t, f.cwd, run+"/artifacts/R2/1/sub/dropped.log", "SECRET=nested\n")
		put(t, f.cwd, run+"/artifacts/R2/1/gates/notes.txt", "SECRET=gate-folder\n")
		p := startPanel(t, f.cwd, DataDeps{})

		for _, rel := range []string{"artifacts/R2/1/notes.txt", "artifacts/R2/1/sub/dropped.log", "artifacts/R2/1/gates/notes.txt"} {
			res := p.get(artifactURL(rel))
			wantStatus(t, res, 404, rel)
			wantNoText(t, res, "SECRET", rel)
		}

		detail := p.get("/api/runs/" + repoRunID)
		files := attemptFiles(findTask(t, detail.body, "R2"))
		for _, want := range []string{
			"artifacts/R2/1/review.second.raw.txt",
			"artifacts/R2/1/landing.conflict.txt",
			"artifacts/R2/1/landing-gates/build.stderr.log",
			"artifacts/R2/1/diff.patch",
		} {
			found := false
			for _, path := range files {
				found = found || path == want
			}
			if !found {
				t.Fatalf("%s not listed in %v", want, files)
			}
		}
		for _, path := range files {
			if regexp.MustCompile(`notes\.txt|dropped`).MatchString(path) {
				t.Fatalf("stray %s listed", path)
			}
		}
		wantNoText(t, detail, "SECRET", "run detail")
		wantStatus(t, p.get(artifactURL("artifacts/R2/1/landing-gates/build.stderr.log")), 200, "landing gate log")
	})

	t.Run("lists and serves the log of a gate's server, and never a declared output of that name", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		store := artifactStore(t, f.cwd)
		allowed := []string{"gates/screens/serve.log", "gates/web/shots/serve.log", "landing-gates/screens/serve.log"}
		refused := []string{
			"gates/serve.log",
			"landing-gates/serve.log",
			"serve.log",
			"setup/screens/serve.log",
			"gates/screens/notserve.log",
			"gates/.hidden/serve.log",
			"gates/screens/outputs/serve.log",
			"gates/screens/outputs/sub/serve.log",
			"landing-gates/web/shots/outputs/serve.log",
		}
		for _, name := range allowed {
			sinkWrite(t, store, "R2", name, name+"\n")
		}
		for _, name := range refused {
			put(t, f.cwd, ".kalfa/runs/"+repoRunID+"/artifacts/R2/1/"+name, "SECRET=stray\n")
		}
		p := startPanel(t, f.cwd, DataDeps{})

		detail := p.get("/api/runs/" + repoRunID)
		wantStatus(t, detail, 200, "run detail")
		files := []string{}
		for _, path := range attemptFiles(findTask(t, detail.body, "R2")) {
			if strings.HasSuffix(path, "serve.log") {
				files = append(files, strings.TrimPrefix(path, "artifacts/R2/1/"))
			}
		}
		sort.Strings(files)
		wantEqual(t, files, allowed, "listed server logs")
		for _, name := range allowed {
			res := p.get(artifactURL("artifacts/R2/1/" + name))
			wantStatus(t, res, 200, name)
			wantEqual(t, at(res.body, "text"), name+"\n", name)
		}
		for _, name := range append(refused, "gates/screens/OUTPUTS/serve.log") {
			res := p.get(artifactURL("artifacts/R2/1/" + name))
			wantStatus(t, res, 404, name)
			wantNoText(t, res, "SECRET", name)
		}
	})

	t.Run("applies the writer layout to the canonical path too: a writer-named path that resolves to a stray file is 404", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		attempt := filepath.Join(f.cwd, ".kalfa", "runs", repoRunID, "artifacts", "R1", "1")
		put(t, attempt, "sub/x.stdout.log", "SECRET=behind-a-junction\n")
		junction(t, filepath.Join(attempt, "sub"), filepath.Join(attempt, "gates"))
		p := startPanel(t, f.cwd, DataDeps{})
		res := p.get(artifactURL("artifacts/R1/1/gates/x.stdout.log"))
		wantStatus(t, res, 404, "junctioned gate log")
		wantNoText(t, res, "SECRET", "junctioned gate log")
	})

	t.Run("lists and serves the artifacts of a task whose id starts with a dot", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		store := artifactStore(t, f.cwd)
		storeWrite(t, store, ".hidden", "diff.patch", "diff --git a/x b/x\n")
		sinkWrite(t, store, ".hidden", "gates/typecheck.stdout.log", "ok\n")
		p := startPanel(t, f.cwd, DataDeps{})

		detail := p.get("/api/runs/" + repoRunID).body
		task := findTask(t, detail, ".hidden")
		wantEqual(t, len(at(task, "attempts").([]any)), 1, "attempts")
		files := attemptFiles(task)
		sort.Strings(files)
		wantEqual(t, files, []string{"artifacts/.hidden/1/diff.patch", "artifacts/.hidden/1/gates/typecheck.stdout.log"}, "files")

		res := p.get(artifactURL("artifacts/.hidden/1/diff.patch"))
		wantStatus(t, res, 200, "diff")
		wantEqual(t, at(res.body, "text"), "diff --git a/x b/x\n", "diff text")
		// A dot-file inside that task's attempt is still refused.
		put(t, f.cwd, ".kalfa/runs/"+repoRunID+"/artifacts/.hidden/1/.env", "SECRET=1\n")
		wantStatus(t, p.get(artifactURL("artifacts/.hidden/1/.env")), 404, ".env")
	})
}

func TestPanelReadFindingsOverview(t *testing.T) {
	t.Parallel()

	t.Run("does not load a revision the state points at outside the run directory", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		outside := put(t, t.TempDir(), "plan.rev-1.json", strings.Replace(repoPlan, `"Ship the thing"`, `"Outside goal"`, 1))
		setActivePlan(t, f.cwd, outside)
		p := startPanel(t, f.cwd, DataDeps{})
		res := p.get("/api/overview")
		wantStatus(t, res, 200, "/api/overview")
		wantMatch(t, at(res.body, "plan", "problem"), `not a plan revision`, "plan.problem")
		wantNoText(t, res, "Outside goal", "/api/overview")

		setActivePlan(t, f.cwd, "kalfa.plan.json")
		wantMatch(t, at(p.get("/api/overview").body, "plan", "problem"), `not a plan revision`, "plan.problem")
	})

	t.Run("answers plan: null for a missing revision, a problem for a malformed one, and the plan for a good one", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		rel := ".kalfa/runs/" + repoRunID + "/plan.rev-1.json"
		setActivePlan(t, f.cwd, rel)
		p := startPanel(t, f.cwd, DataDeps{})

		missing := p.get("/api/overview")
		wantStatus(t, missing, 200, "missing")
		wantEqual(t, at(missing.body, "plan"), nil, "missing plan")

		put(t, f.cwd, rel, "{ not json")
		malformed := p.get("/api/overview")
		wantStatus(t, malformed, 200, "malformed")
		wantMatch(t, at(malformed.body, "plan", "problem"), `not valid JSON`, "malformed plan")

		put(t, f.cwd, rel, strings.Replace(repoPlan, `"Ship the thing"`, `"Revised goal"`, 1))
		good := p.get("/api/overview")
		wantEqual(t, at(good.body, "plan", "goal"), "Revised goal", "good plan goal")
		wantEqual(t, at(good.body, "plan", "path"), rel, "good plan path")

		// The state survives its run directory: the revision is missing,
		// not refused.
		if err := os.RemoveAll(filepath.Join(f.cwd, ".kalfa", "runs", repoRunID)); err != nil {
			t.Fatal(err)
		}
		gone := p.get("/api/overview")
		wantStatus(t, gone, 200, "gone")
		wantEqual(t, at(gone.body, "plan"), nil, "gone plan")
	})

	t.Run("reports a lock that is not JSON, or lacks a pid, as a problem without quoting it; no lock is null", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		lock := filepath.Join(f.cwd, ".kalfa", "run.lock")
		if err := os.WriteFile(lock, []byte(`{"pid": 12, "command": "kalfa run --secret-flag"`), 0o644); err != nil {
			t.Fatal(err)
		}
		p := startPanel(t, f.cwd, DataDeps{IsAlive: func(int) bool { return true }})
		invalid := map[string]any{"problem": "the run lock exists but is not a valid lock"}

		corrupt := p.get("/api/overview")
		wantStatus(t, corrupt, 200, "corrupt")
		wantEqual(t, at(corrupt.body, "lock"), invalid, "corrupt lock")
		wantNoText(t, corrupt, "secret-flag", "corrupt")
		// Liveness still treats a corrupt lock as no lock.
		wantEqual(t, at(corrupt.body, "live"), false, "corrupt live")

		if err := os.WriteFile(lock, []byte(jsonLine(t, ev("runId", repoRunID, "startedAt", "x", "command", "kalfa run --secret-flag"))), 0o644); err != nil {
			t.Fatal(err)
		}
		noPid := p.get("/api/overview")
		wantEqual(t, at(noPid.body, "lock"), invalid, "lock without a pid")
		wantNoText(t, noPid, "secret-flag", "lock without a pid")

		if err := os.Remove(lock); err != nil {
			t.Fatal(err)
		}
		wantEqual(t, at(p.get("/api/overview").body, "lock"), nil, "no lock")
	})

	t.Run("overview validates the lock shape (20261205-001619:F1.5:3)", func(t *testing.T) {
		t.Parallel()
		pid := os.Getpid()
		for _, c := range []struct {
			name    string
			pid     any
			command any
			live    bool
		}{
			{"a missing command", pid, nil, true},
			{"a non-string command", pid, 42, true},
			{"a fractional pid", 1.5, "kalfa run", false},
			{"a zero pid", 0, "kalfa run", false},
			{"a negative pid", -1, "kalfa run", false},
		} {
			t.Run("reports a lock with "+c.name+" as a problem", func(t *testing.T) {
				t.Parallel()
				f := fabricate(t)
				lock := ev("pid", c.pid, "runId", repoRunID, "startedAt", "2026-12-01T12:28:08.421Z")
				if c.command != nil {
					lock.Set("command", c.command)
				}
				put(t, f.cwd, ".kalfa/run.lock", jsonLine(t, lock))
				p := startPanel(t, f.cwd, DataDeps{IsAlive: state.IsProcessAlive})

				overview := p.get("/api/overview")
				wantStatus(t, overview, 200, "/api/overview")
				wantEqual(t, at(overview.body, "lock"), map[string]any{"problem": "the run lock exists but is not a valid lock"}, "lock")
				wantEqual(t, at(overview.body, "live"), c.live, "live")
			})
		}
	})
}

func TestPanelReadFindingsJournal(t *testing.T) {
	t.Parallel()

	t.Run("counts a malformed complete line as a problem, still returns the next event, and holds back an unfinished line", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		appendText(t, f.journal, "{\"at\": \"broken\n")
		appendText(t, f.journal, findingsLine(t, "at", "2026-12-01T12:31:00.000Z", "runId", repoRunID, "type", "task_done", "taskId", "R1", "attempt", 1, "commit", "0123456789ab"))
		// Half-written, as a run appending right now leaves it: not a
		// problem yet.
		appendText(t, f.journal, `{"at": "2026-12-01T12:32:00.000Z", "runId"`)
		p := startPanel(t, f.cwd, DataDeps{})

		res := p.get("/api/journal")
		wantStatus(t, res, 200, "/api/journal")
		wantEqual(t, at(res.body, "problem"), "1 journal entry is not a valid event and was skipped", "problem")
		wantEqual(t, listed(at(res.body, "events"), "seq"), []any{3.0, 4.0, 5.0}, "seqs")
		wantEqual(t, at(res.body, "events", 2, "description"), "R1/1 DONE 01234567", "events[2].description")
	})

	t.Run("sends ids that match GET /api/journal after the file is truncated and rewritten", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		p := startPanel(t, f.cwd, DataDeps{PollInterval: 20 * time.Millisecond})
		client := connectSSE(t, p.port, streamTarget(p, ""))
		client.waitFor(`: open`)

		if err := os.WriteFile(f.journal, []byte(findingsLine(t, "at", "2026-12-02T00:00:00.000Z", "runId", repoRunID, "type", "task_blocked", "taskId", "R1", "attempt", 3, "reason", "after rotation")), 0o644); err != nil {
			t.Fatal(err)
		}
		got := client.waitFor(`after rotation`)
		history := p.get("/api/journal").body
		wantEqual(t, len(at(history, "events").([]any)), 1, "history length")
		wantEqual(t, at(history, "events", 0, "seq"), 1.0, "history seq")
		if !regexp.MustCompile(`^id: 1\nevent: journal\n`).MatchString(got[strings.Index(got, "id: "):]) {
			t.Fatalf("got:\n%s", got)
		}
		client.destroy()
	})

	t.Run("sends ids matching history after the first poll of a shrunken journal fails to open it", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		// Past a directory's reported size, so a failing poll sees the
		// journal shrink.
		var notes strings.Builder
		for i := 0; i < 80; i++ {
			notes.WriteString(findingsLine(t, "at", "2026-12-01T12:30:00.000Z", "runId", repoRunID, "type", "note", "n", i))
		}
		appendText(t, f.journal, notes.String())
		p := startPanel(t, f.cwd, DataDeps{PollInterval: 20 * time.Millisecond})
		client := connectSSE(t, p.port, streamTarget(p, ""))
		client.waitFor(`: open`)

		// The Go form of the mocked openSync failure (ADR 0276): polls that
		// see the rewritten journal cannot open (Windows) or read (elsewhere)
		// it for a while.
		rewriteJournalFailingOpens(t, f.journal, findingsLine(t, "at", "2026-12-02T00:00:00.000Z", "runId", repoRunID, "type", "task_blocked", "taskId", "R1", "attempt", 3, "reason", "after failed poll"), 200*time.Millisecond)
		got := client.waitFor(`after failed poll`)

		history := p.get("/api/journal").body
		wantEqual(t, len(at(history, "events").([]any)), 1, "history length")
		wantEqual(t, at(history, "events", 0, "seq"), 1.0, "history seq")
		if !regexp.MustCompile(`^id: 1\nevent: journal\n`).MatchString(got[strings.Index(got, "id: "):]) {
			t.Fatalf("got:\n%s", got)
		}
		client.destroy()
	})

	t.Run("rejects an explicit empty runId on journal history and stream", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		p := startPanel(t, f.cwd, DataDeps{})
		history := p.get("/api/journal?runId=")
		client := connectSSE(t, p.port, streamTarget(p, "&runId="))
		client.destroy()
		wantEqual(t, []int{history.status, client.res.StatusCode}, []int{404, 404}, "statuses")
	})

	t.Run("404s an explicit runId whose run directory is gone, even when it is the current run, and still defaults to it", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		if err := os.RemoveAll(filepath.Join(f.cwd, ".kalfa", "runs", repoRunID)); err != nil {
			t.Fatal(err)
		}
		p := startPanel(t, f.cwd, DataDeps{})

		wantStatus(t, p.get("/api/journal?runId="+repoRunID), 404, "journal")
		wantStatus(t, p.get(streamTarget(p, "&runId="+repoRunID)), 404, "stream")

		current := p.get("/api/journal").body
		wantEqual(t, at(current, "runId"), repoRunID, "runId")
		wantEqual(t, listed(at(current, "events"), "seq"), []any{3.0, 4.0}, "seqs")
	})
}

func TestPanelReadFindingsDocs(t *testing.T) {
	t.Parallel()

	t.Run("answers 200 on the document routes and /api/findings when a regular file occupies docs/adr", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		if err := os.RemoveAll(filepath.Join(f.cwd, "docs", "adr")); err != nil {
			t.Fatal(err)
		}
		put(t, f.cwd, "docs/adr", "not a directory\n")
		p := startPanel(t, f.cwd, DataDeps{})

		docs := p.get("/api/docs")
		wantStatus(t, docs, 200, "/api/docs")
		paths := listed(at(docs.body, "docs"), "path")
		found := false
		for _, path := range paths {
			found = found || path == "docs/SPEC.md"
		}
		if !found {
			t.Fatalf("docs/SPEC.md not listed in %v", paths)
		}
		for _, d := range at(docs.body, "docs").([]any) {
			if at(d, "kind") == "adr" && at(d, "root") == "repo" {
				t.Fatalf("a repo ADR is listed: %v", d)
			}
		}
		wantStatus(t, p.get("/api/docs/file?root=repo&path=docs%2FSPEC.md"), 200, "SPEC")
		wantStatus(t, p.get("/api/findings"), 200, "/api/findings")
	})
}
