package panel

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/doctor"
	"github.com/singoesdeep/kalfa/internal/prompts"
)

// The cases of tests/panel-data.test.ts that tests/panel-data.test.ts's
// runs and journal cases (runs_test.go, journal_test.go) do not cover:
// 'read API in a repository with nothing in it', 'autopilot read API',
// 'queue read API', 'read API over files that do not parse', and the
// remaining cases of 'read API over a fabricated run', named after the
// originals.

var dataRoutes = []string{
	"/api/overview",
	"/api/auto",
	"/api/queue",
	"/api/plan",
	"/api/config",
	"/api/doctor",
	"/api/contract",
	"/api/runs",
	"/api/journal",
	"/api/findings",
	"/api/docs",
}

// decode is JSON.parse of a literal the test writes.
func decode(t *testing.T, text string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		t.Fatalf("decode %s: %v", text, err)
	}
	return v
}

func wantMatch(t *testing.T, got any, pattern, what string) {
	t.Helper()
	s, ok := got.(string)
	if !ok || !regexp.MustCompile(pattern).MatchString(s) {
		t.Fatalf("%s = %#v, want a match for %s", what, got, pattern)
	}
}

func wantNoText(t *testing.T, res panelResponse, text, what string) {
	t.Helper()
	if strings.Contains(res.text, text) {
		t.Fatalf("%s contains %q:\n%s", what, text, res.text)
	}
}

func wantAllOK(t *testing.T, p *testPanel) {
	t.Helper()
	for _, route := range dataRoutes {
		wantStatus(t, p.get(route), 200, route)
	}
}

// eventLine is JSON.stringify({ at: '2026-12-02T10:00:00Z', ...e }) + '\n'.
func eventLine(t *testing.T, kv ...any) string {
	t.Helper()
	return jsonLine(t, ev(append([]any{"at", "2026-12-02T10:00:00Z"}, kv...)...)) + "\n"
}

// checkpoint writes a chain checkpoint as the autopilot cases do and
// returns its JSON text.
func checkpoint(t *testing.T, cwd, chainID, startedAt string, followups ...string) string {
	t.Helper()
	runs := []any{}
	for _, id := range append([]string{chainID}, followups...) {
		runs = append(runs, ev("runId", id))
	}
	text := jsonLine(t, ev("chainId", chainID, "startedAt", startedAt, "phase", "ended", "endReason", "converged", "runs", runs))
	put(t, cwd, ".kalfa/auto/"+chainID+".json", text)
	return text
}

// wantEvent checks that a served latestEvent has this seq and that its
// event has these fields (toMatchObject).
func wantEvent(t *testing.T, latest any, seq float64, fields map[string]any) {
	t.Helper()
	if latest == nil {
		t.Fatalf("latestEvent is null, want seq %v", seq)
	}
	wantEqual(t, at(latest, "seq"), seq, "latestEvent.seq")
	for k, v := range fields {
		wantEqual(t, at(latest, "event", k), v, "latestEvent.event."+k)
	}
}

func TestPanelDataEmptyRepositoryDoctorIndex(t *testing.T) {
	// Not parallel: it sets an environment variable.
	t.Run("GET /api/doctor checks cleanliness without refreshing the Git index", func(t *testing.T) {
		t.Setenv("GIT_OPTIONAL_LOCKS", "1")
		cwd := gitRepo(t, true)
		indexPath := filepath.Join(cwd, ".git", "index")
		original, err := os.ReadFile(indexPath)
		if err != nil {
			t.Fatal(err)
		}
		// Keep the content clean while making the index's cached stat data
		// stale.
		older := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
		if err := os.Chtimes(filepath.Join(cwd, "README.md"), older, older); err != nil {
			t.Fatal(err)
		}
		p := startPanel(t, cwd, DataDeps{})

		report := p.get("/api/doctor")
		wantStatus(t, report, 200, "/api/doctor")
		found := false
		for _, c := range at(report.body, "checks").([]any) {
			found = found || (at(c, "id") == "git-clean" && at(c, "status") == "ok")
		}
		if !found {
			t.Fatalf("no ok git-clean check: %s", report.text)
		}
		after, err := os.ReadFile(indexPath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(after, original) {
			t.Fatal("the git index changed")
		}
	})
}

func TestPanelDataEmptyRepository(t *testing.T) {
	t.Parallel()

	t.Run("answers 200 with null or empty values on every route, and creates no .kalfa/", func(t *testing.T) {
		t.Parallel()
		cwd := gitRepo(t, false)
		p := startPanel(t, cwd, DataDeps{})
		wantAllOK(t, p)

		overview := p.get("/api/overview").body
		wantEqual(t, at(overview, "run"), nil, "overview.run")
		wantEqual(t, at(overview, "live"), false, "overview.live")
		wantEqual(t, at(overview, "lock"), nil, "overview.lock")
		wantEqual(t, at(overview, "plan"), nil, "overview.plan")
		wantEqual(t, at(overview, "costUsd"), nil, "overview.costUsd")
		wantEqual(t, at(overview, "chain"), nil, "overview.chain")
		wantEqual(t, at(overview, "autopilot"), nil, "overview.autopilot")
		wantEqual(t, p.get("/api/auto").text, "null", "/api/auto")
		wantEqual(t, p.get("/api/queue").body, decode(t, `{"queue":null,"file":null}`), "/api/queue")
		wantEqual(t, at(overview, "repo", "head"), nil, "overview.repo.head")

		plan := p.get("/api/plan").body
		wantEqual(t, at(plan, "plan"), nil, "plan.plan")
		wantEqual(t, at(plan, "order"), nil, "plan.order")

		config := p.get("/api/config").body
		wantEqual(t, at(config, "config"), nil, "config.config")
		wantEqual(t, at(config, "raw"), nil, "config.raw")

		wantEqual(t, p.get("/api/runs").body, decode(t, `{"runs":[]}`), "/api/runs")
		wantEqual(t, p.get("/api/journal").body, decode(t, `{"runId":null,"events":[],"problem":null}`), "/api/journal")
		wantEqual(t, p.get("/api/findings").body, decode(t, `{"ledger":null,"trend":[],"reviews":[]}`), "/api/findings")
		wantEqual(t, p.get("/api/docs").body, decode(t, `{"docs":[]}`), "/api/docs")

		// An unknown run is a 404, never a 5xx, even with no runs directory.
		wantStatus(t, p.get("/api/runs/"+repoRunID), 404, "run")
		wantStatus(t, p.get("/api/runs/"+repoRunID+"/artifact?path=x"), 404, "artifact")
		wantStatus(t, p.get("/api/docs/file?root=repo&path=docs%2FSPEC.md"), 404, "doc")

		// Reading is all it did.
		if _, err := os.Stat(filepath.Join(cwd, ".kalfa")); err == nil {
			t.Fatal(".kalfa/ was created")
		}
	})

	t.Run("answers in a directory that is not a git repository too", func(t *testing.T) {
		t.Parallel()
		cwd := t.TempDir()
		p := startPanel(t, cwd, DataDeps{})
		wantAllOK(t, p)
		overview := p.get("/api/overview").body
		wantEqual(t, at(overview, "repo", "branch"), nil, "repo.branch")
		wantEqual(t, at(overview, "repo", "head"), nil, "repo.head")
		if _, err := os.Stat(filepath.Join(cwd, ".kalfa")); err == nil {
			t.Fatal(".kalfa/ was created")
		}
	})
}

// autoIndexFor is the overview's event index for the fabricated journal.
func autoIndexFor(t *testing.T, cwd string) *autoEventIndex {
	t.Helper()
	path, ok := stateFile(repo{cwd: cwd, stateDir: ".kalfa"}, "journal.jsonl")
	if !ok {
		t.Fatal("no confined journal")
	}
	autoEventIndexes.Lock()
	defer autoEventIndexes.Unlock()
	return autoEventIndexes.byPath[path]
}

func TestPanelDataAutopilot(t *testing.T) {
	t.Parallel()

	t.Run("serves the latest checkpoint and looks up the displayed run in an older chain", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		newer := "20261202-100000"
		checkpoint(t, f.cwd, repoParentID, "2026-11-30T09:00:00Z", repoRunID)
		latest := checkpoint(t, f.cwd, newer, "2026-12-02T10:00:00Z")
		appendText(t, f.journal,
			eventLine(t, "type", "auto_round", "chainId", repoParentID, "runId", repoRunID, "round", 1)+
				eventLine(t, "type", "auto_end", "chainId", repoParentID, "runId", repoParentID, "reason", "converged")+
				eventLine(t, "type", "auto_start", "chainId", newer, "runId", newer))
		p := startPanel(t, f.cwd, DataDeps{})
		auto := p.get("/api/auto")
		wantEqual(t, auto.body, decode(t, latest), "/api/auto")
		wantEqual(t, auto.text, latest, "/api/auto text")

		autopilot := at(p.get("/api/overview").body, "autopilot")
		wantEqual(t, at(autopilot, "chainId"), repoParentID, "autopilot.chainId")
		wantEqual(t, at(autopilot, "round"), 1.0, "autopilot.round")
		wantEqual(t, at(autopilot, "hasReport"), false, "autopilot.hasReport")
		wantEvent(t, at(autopilot, "latestEvent"), 6, map[string]any{
			"type": "auto_end", "chainId": repoParentID, "runId": repoParentID, "reason": "converged",
		})

		route := "/api/auto/" + repoParentID + "/report"
		wantStatus(t, p.get(route), 404, "report before it exists")
		put(t, f.cwd, ".kalfa/auto/"+repoParentID+"/REPORT.md", "# Converged\n")
		report := p.get(route)
		wantStatus(t, report, 200, "report")
		wantEqual(t, report.body, decode(t, `{"text":"# Converged\n","size":12,"truncated":false}`), "report body")
		wantEqual(t, at(p.get("/api/overview").body, "autopilot", "hasReport"), true, "hasReport")
	})

	t.Run("keeps the round-zero plan snapshot of a chain out of GET /api/auto", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		checkpoint(t, f.cwd, repoParentID, "2026-11-30T09:00:00Z", repoRunID)
		secret := "Rotate the external vault credentials"
		withPlan := jsonLine(t, ev(
			"chainId", repoParentID, "startedAt", "2026-11-30T09:00:00Z", "phase", "ended", "endReason", "converged",
			"runs", []any{ev("runId", repoParentID), ev("runId", repoRunID)},
			"planPath", "/outside/the/repository/custom-plan.json",
			"plan", ev("version", 1, "goal", "External goal", "tasks", []any{
				ev("id", "S1", "title", secret, "acceptance", []any{"no external acceptance text"}),
			}),
		))
		file := ".kalfa/auto/" + repoParentID + ".json"
		put(t, f.cwd, file, withPlan)
		p := startPanel(t, f.cwd, DataDeps{})
		res := p.get("/api/auto")
		wantStatus(t, res, 200, "/api/auto")
		wantEqual(t, res.body, decode(t, jsonLine(t, ev(
			"chainId", repoParentID, "startedAt", "2026-11-30T09:00:00Z", "phase", "ended", "endReason", "converged",
			"runs", []any{ev("runId", repoParentID), ev("runId", repoRunID)},
			"planPath", "/outside/the/repository/custom-plan.json",
		))), "/api/auto")
		if _, has := res.body.(map[string]any)["plan"]; has {
			t.Fatal("the plan snapshot was served")
		}
		wantNoText(t, res, secret, "/api/auto")
		wantNoText(t, res, "no external acceptance text", "/api/auto")
		kept, err := os.ReadFile(filepath.Join(f.cwd, filepath.FromSlash(file)))
		if err != nil {
			t.Fatal(err)
		}
		wantEqual(t, at(decode(t, string(kept)), "plan", "tasks", 0, "title"), secret, "the file on disk")
	})

	t.Run("reads only what was appended to the journal on each overview poll, and starts over when it is truncated", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		checkpoint(t, f.cwd, repoParentID, "2026-11-30T09:00:00Z", repoRunID)
		var history strings.Builder
		for i := 0; i < 2000; i++ {
			history.WriteString(eventLine(t, "type", "note", "runId", repoRunID, "n", i))
		}
		first := map[string]any{"type": "auto_round", "chainId": repoParentID, "runId": repoRunID, "round": 1.0}
		appendText(t, f.journal, history.String()+eventLine(t, "type", "auto_round", "chainId", repoParentID, "runId", repoRunID, "round", 1))
		p := startPanel(t, f.cwd, DataDeps{})
		// Four fabricated events, the history, then the auto event.
		wantEvent(t, at(p.get("/api/overview").body, "autopilot", "latestEvent"), 2005, first)

		index := autoIndexFor(t, f.cwd)
		if index == nil {
			t.Fatal("no event index after the first poll")
		}
		tail, before := index.tail, index.read
		appendText(t, f.journal, eventLine(t, "type", "auto_end", "chainId", repoParentID, "runId", repoRunID, "reason", "converged"))
		wantEvent(t, at(p.get("/api/overview").body, "autopilot", "latestEvent"), 2006, map[string]any{"type": "auto_end", "reason": "converged"})
		// The Go form of the TypeScript's JSON.parse count (ADR 0276): the
		// same index and tail, and exactly the one appended line parsed,
		// never the 2006 journal lines again.
		if autoIndexFor(t, f.cwd) != index || index.tail != tail {
			t.Fatal("the overview poll started a new index")
		}
		wantEqual(t, index.read-before, 1, "entries parsed by the second poll")

		// Truncated and rewritten: the index starts over with the new
		// contents.
		if err := os.WriteFile(f.journal, []byte(eventLine(t, "type", "auto_start", "chainId", repoParentID, "runId", repoParentID)), 0o644); err != nil {
			t.Fatal(err)
		}
		wantEvent(t, at(p.get("/api/overview").body, "autopilot", "latestEvent"), 1, map[string]any{"type": "auto_start"})

		// Replaced by a longer file renamed over it: no shrink to see, a
		// different file.
		sibling := f.journal + ".new"
		note := eventLine(t, "type", "note", "runId", repoRunID)
		replacement := eventLine(t, "type", "auto_round", "chainId", repoParentID, "runId", repoRunID, "round", 3)
		if err := os.WriteFile(sibling, []byte(strings.Repeat(note, 3)+replacement), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(sibling, f.journal); err != nil {
			t.Fatal(err)
		}
		wantEvent(t, at(p.get("/api/overview").body, "autopilot", "latestEvent"), 4, map[string]any{"type": "auto_round", "round": 3.0})
	})

	t.Run("notices a journal rewritten in place to the same size between overview polls (20261206-001551:C2.5:1)", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		checkpoint(t, f.cwd, repoParentID, "2026-11-30T09:00:00Z", repoRunID)
		before, err := os.ReadFile(f.journal)
		if err != nil {
			t.Fatal(err)
		}
		appendText(t, f.journal, eventLine(t, "type", "auto_round", "chainId", repoParentID, "runId", repoRunID, "round", 1))
		p := startPanel(t, f.cwd, DataDeps{})
		wantEvent(t, at(p.get("/api/overview").body, "autopilot", "latestEvent"), 5, map[string]any{"type": "auto_round"})

		// The same file, the same byte length, the autopilot event gone.
		info, err := os.Stat(f.journal)
		if err != nil {
			t.Fatal(err)
		}
		size := int(info.Size())
		pad := size - len(string(before)+eventLine(t, "type", "note", "runId", repoRunID, "pad", ""))
		rewritten := string(before) + eventLine(t, "type", "note", "runId", repoRunID, "pad", strings.Repeat("x", pad))
		wantEqual(t, len(rewritten), size, "rewritten size")
		if err := os.WriteFile(f.journal, []byte(rewritten), 0o644); err != nil {
			t.Fatal(err)
		}
		wantEqual(t, at(p.get("/api/overview").body, "autopilot", "latestEvent"), nil, "latestEvent")

		// Rewritten longer in place: the seq overview gives is the one GET
		// /api/journal gives.
		longer := strings.Repeat(eventLine(t, "type", "note", "runId", repoRunID), 12) +
			eventLine(t, "type", "auto_end", "chainId", repoParentID, "runId", repoRunID, "reason", "converged")
		if len(longer) <= size {
			t.Fatalf("longer is %d bytes, not more than %d", len(longer), size)
		}
		if err := os.WriteFile(f.journal, []byte(longer), 0o644); err != nil {
			t.Fatal(err)
		}
		served := at(p.get("/api/overview").body, "autopilot", "latestEvent")
		wantEvent(t, served, 13, map[string]any{"type": "auto_end"})
		var journalSeq any
		for _, e := range at(p.get("/api/journal").body, "events").([]any) {
			if at(e, "event", "type") == "auto_end" {
				journalSeq = at(e, "seq")
			}
		}
		wantEqual(t, at(served, "seq"), journalSeq, "seq against GET /api/journal")
	})

	t.Run("keeps a multibyte character an overview poll split in two (20261206-001551:C2.5:2)", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		checkpoint(t, f.cwd, repoParentID, "2026-11-30T09:00:00Z", repoRunID)
		p := startPanel(t, f.cwd, DataDeps{})
		wantEqual(t, at(p.get("/api/overview").body, "autopilot", "latestEvent"), nil, "latestEvent")

		round := []byte(eventLine(t, "type", "auto_round", "chainId", repoParentID, "runId", repoRunID, "round", 1, "branch", "kalfa/ünïcødé-λ"))
		// Cut inside the two bytes of "ü".
		cut := bytes.Index(round, []byte("ü")) + 1
		appendText(t, f.journal, string(round[:cut]))
		wantEqual(t, at(p.get("/api/overview").body, "autopilot", "latestEvent"), nil, "latestEvent")
		appendText(t, f.journal, string(round[cut:]))
		served := at(p.get("/api/overview").body, "autopilot", "latestEvent")
		wantEvent(t, served, 5, map[string]any{"type": "auto_round", "at": "2026-12-02T10:00:00Z"})
		wantEqual(t, at(served, "event", "branch"), "kalfa/ünïcødé-λ", "branch")
	})

	t.Run("refuses traversal, a report without a checkpoint and a mismatched checkpoint", func(t *testing.T) {
		t.Parallel()
		cwd := t.TempDir()
		put(t, cwd, ".kalfa/auto/"+repoRunID+"/REPORT.md", "orphan report")
		put(t, cwd, ".kalfa/auto/"+repoParentID+"/REPORT.md", "mismatched report")
		put(t, cwd, ".kalfa/auto/"+repoParentID+".json", jsonLine(t, ev("chainId", repoRunID)))
		p := startPanel(t, cwd, DataDeps{})
		wantMatch(t, at(p.get("/api/auto").body, "problem"), `invalid autopilot chain`, "/api/auto problem")
		for _, id := range []string{repoRunID, repoParentID, "..%2F..", "a%5Cb", "not-a-chain"} {
			wantStatus(t, p.get("/api/auto/"+id+"/report"), 404, id)
		}
	})

	t.Run("refuses a report directory redirected through a symlink or junction", func(t *testing.T) {
		t.Parallel()
		cwd := t.TempDir()
		other := t.TempDir()
		checkpoint(t, cwd, repoRunID, "2026-12-01T12:28:08Z")
		put(t, other, "REPORT.md", "outside the repository")
		junction(t, other, filepath.Join(cwd, ".kalfa", "auto", repoRunID))
		p := startPanel(t, cwd, DataDeps{})
		report := p.get("/api/auto/" + repoRunID + "/report")
		wantStatus(t, report, 404, "report")
		wantNoText(t, report, "outside the repository", "report")
		wantEqual(t, at(p.get("/api/auto").body, "chainId"), repoRunID, "/api/auto chainId")
	})
}

const (
	testQueueID = "20261207-110000"
	testChain   = "20261207-110500"
)

// queueGoals is goals of the 'queue read API' cases.
const queueGoals = `[
	{ "id": "G1", "goal": "Add a dark theme", "status": "done", "chainId": "` + testChain + `", "finalBranch": "kalfa/20261207-111500", "endReason": "converged", "costUsd": 1.5, "startedAt": "2026-12-07T11:05:00Z" },
	{ "id": "G2", "goal": "Fix the login bug", "status": "failed", "reason": "the plan did not validate", "costUsd": 0.25, "startedAt": "2026-12-07T12:00:00Z" },
	{ "id": "G3", "goal": "Write the docs", "status": "pending" }
]`

// queueState is state(queueId, extra): extra is the JSON text of more keys,
// which replace the defaults (goals included) as the spread does.
func queueState(queueID, goals, extra string) string {
	if goals == "" {
		goals = queueGoals
	}
	text := `{"version":1,"queueId":"` + queueID + `","startedAt":"2026-12-07T11:00:00Z","baseSha":"` +
		strings.Repeat("a", 40) + `","baseBranch":"main","goals":` + goals + `,"costUsd":1.75`
	if extra != "" {
		text += "," + extra
	}
	return text + "}"
}

func TestPanelDataQueue(t *testing.T) {
	t.Parallel()

	t.Run("serves the newest queue state as a view, with which goal reports the panel can show, and the queue file", func(t *testing.T) {
		t.Parallel()
		cwd := t.TempDir()
		put(t, cwd, ".kalfa/queue/20261201-090000.json", queueState("20261201-090000", "[]", ""))
		put(t, cwd, ".kalfa/queue/"+testQueueID+".json", queueState(testQueueID, "", `"endReason":"no_pending","finalBranch":"kalfa/20261207-111500","finishedAt":"2026-12-07T13:00:00Z",`+
			`"current":{"goalId":"G3","phase":"planning","planWorktree":{"path":"C:/elsewhere","token":"secret-token"}}`))
		put(t, cwd, ".kalfa/auto/"+testChain+".json", `{"chainId":"`+testChain+`","startedAt":"2026-12-07T11:05:00Z","phase":"ended","endReason":"converged","runs":[{"runId":"`+testChain+`"}]}`)
		put(t, cwd, ".kalfa/auto/"+testChain+"/REPORT.md", "# Converged\n")
		put(t, cwd, "kalfa.queue.json", `{"version":1,"goals":[{"id":"G1","goal":"Add a dark theme","status":"pending"}]}`)
		p := startPanel(t, cwd, DataDeps{})
		res := p.get("/api/queue")
		wantEqual(t, at(res.body, "queue"), decode(t, `{
			"queueId": "`+testQueueID+`",
			"endReason": "no_pending",
			"costUsd": 1.75,
			"finalBranch": "kalfa/20261207-111500",
			"current": { "goalId": "G3", "phase": "planning" },
			"goals": [
				{ "id": "G1", "goal": "Add a dark theme", "status": "done", "chainId": "`+testChain+`", "finalBranch": "kalfa/20261207-111500", "endReason": "converged", "costUsd": 1.5, "reportAvailable": true },
				{ "id": "G2", "goal": "Fix the login bug", "status": "failed", "reason": "the plan did not validate", "costUsd": 0.25, "reportAvailable": false },
				{ "id": "G3", "goal": "Write the docs", "status": "pending", "reportAvailable": false }
			]
		}`), "queue")
		wantNoText(t, res, "secret-token", "/api/queue")
		wantEqual(t, at(res.body, "file"), decode(t, `{"version":1,"goals":[{"id":"G1","goal":"Add a dark theme","status":"pending"}]}`), "file")
		// The report the view links to is the one the existing route serves.
		wantEqual(t, at(p.get("/api/auto/"+testChain+"/report").body, "text"), "# Converged\n", "report")
	})

	t.Run("reports a malformed newest queue state and a malformed queue file as problems", func(t *testing.T) {
		t.Parallel()
		cwd := t.TempDir()
		put(t, cwd, ".kalfa/queue/20261201-090000.json", queueState("20261201-090000", "", ""))
		put(t, cwd, ".kalfa/queue/"+testQueueID+".json", `{"version": 1, "queueId": `)
		put(t, cwd, "kalfa.queue.json", `{"version":1,"goals":[{"id":"nope","goal":"","status":"pending"}]}`)
		p := startPanel(t, cwd, DataDeps{})
		res := p.get("/api/queue")
		wantStatus(t, res, 200, "/api/queue")
		wantMatch(t, at(res.body, "queue", "problem"), `^invalid queue state at \.kalfa/queue/`+testQueueID+`\.json: `, "queue.problem")
		wantMatch(t, at(res.body, "file", "problem"), `not a valid queue file`, "file.problem")

		put(t, cwd, ".kalfa/queue/"+testQueueID+".json", queueState("20261207-120000", "", ""))
		wantEqual(t, at(p.get("/api/queue").body, "queue", "problem"), "invalid queue state at .kalfa/queue/"+testQueueID+".json", "queue.problem")
	})

	t.Run("never reads a queue state or a chain report through a path with '..' or a redirected queue directory", func(t *testing.T) {
		t.Parallel()
		cwd := t.TempDir()
		other := t.TempDir()
		// A goal whose chain id climbs out of .kalfa/auto: no report, though
		// the climbed-to files exist.
		climbing := "../../outside"
		put(t, cwd, "outside.json", `{"chainId":"../../outside","runs":[]}`)
		put(t, cwd, "outside/REPORT.md", "outside the state directory")
		put(t, cwd, ".kalfa/queue/"+testQueueID+".json", queueState(testQueueID, `[{"id":"G1","goal":"g","status":"done","chainId":"`+climbing+`"}]`, ""))
		// A state file named with '..' is not a queue state name, newer or
		// not.
		put(t, cwd, ".kalfa/queue/..99999999-999999.json", queueState("99999999-999999", "", ""))
		p := startPanel(t, cwd, DataDeps{})
		body := p.get("/api/queue").body
		wantEqual(t, at(body, "queue", "queueId"), testQueueID, "queueId")
		wantEqual(t, at(body, "queue", "goals", 0, "chainId"), climbing, "goals[0].chainId")
		wantEqual(t, at(body, "queue", "goals", 0, "reportAvailable"), false, "goals[0].reportAvailable")

		// The queue directory redirected out of the repository is never read.
		redirected := t.TempDir()
		put(t, other, testQueueID+".json", queueState(testQueueID, "", ""))
		if err := os.MkdirAll(filepath.Join(redirected, ".kalfa"), 0o755); err != nil {
			t.Fatal(err)
		}
		junction(t, other, filepath.Join(redirected, ".kalfa", "queue"))
		q := startPanel(t, redirected, DataDeps{})
		wantEqual(t, q.get("/api/queue").body, decode(t, `{"queue":null,"file":null}`), "redirected /api/queue")
	})
}

func TestPanelDataFabricated(t *testing.T) {
	t.Parallel()

	t.Run("GET /api/overview: run, liveness, lock, plan joined to states, counts, cost, chain, worktree, git", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		p := startPanel(t, f.cwd, DataDeps{})
		res := p.get("/api/overview")
		wantStatus(t, res, 200, "/api/overview")
		o := res.body
		wantEqual(t, at(o, "run", "runId"), repoRunID, "run.runId")
		wantEqual(t, at(o, "live"), false, "live")
		// Only pid and start time from the lock.
		wantEqual(t, at(o, "lock"), decode(t, `{"pid":999999,"startedAt":"2026-12-01T12:28:08.421Z"}`), "lock")
		wantNoText(t, res, "secret-flag", "/api/overview")

		wantEqual(t, at(o, "plan", "goal"), "Ship the thing", "plan.goal")
		wantEqual(t, listed(at(o, "plan", "tasks"), "id"), []any{"R1", "R2", "R5"}, "plan task ids")
		var r2 any
		for _, task := range at(o, "plan", "tasks").([]any) {
			if at(task, "id") == "R2" {
				r2 = task
			}
		}
		wantEqual(t, at(r2, "record", "status"), "done", "R2 record.status")
		wantEqual(t, at(r2, "deps"), []any{"R1"}, "R2 deps")
		wantEqual(t, at(o, "counts"), decode(t, `{"pending":0,"running":2,"done":1,"blocked":0,"skipped":0}`), "counts")

		cost, ok := at(o, "costUsd").(float64)
		if !ok {
			t.Fatalf("costUsd = %#v", at(o, "costUsd"))
		}
		wantEqual(t, at(o, "costEstimated"), true, "costEstimated")
		wantEqual(t, at(o, "chain", "parentRunId"), repoParentID, "chain.parentRunId")
		if chainCost := at(o, "chain", "costUsd").(float64); math.Abs(chainCost-(cost+1.5)) > 5e-7 {
			t.Fatalf("chain.costUsd = %v, want %v", chainCost, cost+1.5)
		}
		wantEqual(t, at(o, "chain", "runs"), 2.0, "chain.runs")
		wantEqual(t, at(o, "worktree"), f.worktree, "worktree")
		wantEqual(t, at(o, "branch"), "kalfa/"+repoRunID, "branch")
		if _, ok := at(o, "repo", "name").(string); !ok {
			t.Fatalf("repo.name = %#v", at(o, "repo", "name"))
		}
		wantMatch(t, at(o, "repo", "branch"), `\S`, "repo.branch")
		wantMatch(t, at(o, "repo", "head"), `^[0-9a-f]{40}$`, "repo.head")
	})

	t.Run("GET /api/overview reports live when the lock names the run and its pid is alive", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		p := startPanel(t, f.cwd, DataDeps{IsAlive: func(pid int) bool { return pid == 999999 }})
		wantEqual(t, at(p.get("/api/overview").body, "live"), true, "live")
	})

	t.Run("GET /api/plan: plan, order, blast radius, dependency warnings, waves", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		p := startPanel(t, f.cwd, DataDeps{})
		res := p.get("/api/plan")
		wantStatus(t, res, 200, "/api/plan")
		b := res.body
		wantEqual(t, at(b, "plan", "goal"), "Ship the thing", "plan.goal")
		wantEqual(t, at(b, "order"), []any{"R1", "R2", "R5"}, "order")
		wantEqual(t, at(b, "blastRadius"), decode(t, `{"R1":2,"R2":0,"R5":0}`), "blastRadius")
		wantEqual(t, at(b, "deps", "isChain"), false, "deps.isChain")
		wantEqual(t, at(b, "deps", "worst"), decode(t, `{"taskId":"R1","count":2}`), "deps.worst")
		wantEqual(t, at(b, "deps", "unshared"), decode(t, `[{"taskId":"R2","dep":"R1","files":["b.ts"],"depFiles":["a.ts"]}]`), "deps.unshared")
		warnings, ok := at(b, "warnings").([]any)
		if !ok {
			t.Fatalf("warnings = %#v", at(b, "warnings"))
		}
		joined := ""
		for _, w := range warnings {
			joined += w.(string) + "\n"
		}
		if !strings.Contains(joined, "R2") {
			t.Fatalf("warnings %q do not name R2", joined)
		}
		wantEqual(t, at(b, "waves", "parallel"), 2.0, "waves.parallel")
		wantEqual(t, at(b, "waves", "waves"), decode(t, `[["R1"],["R2","R5"]]`), "waves.waves")
		wantMatch(t, at(b, "waves", "lines", 0), `policy\.parallel: 2`, "waves.lines[0]")
	})

	t.Run("GET /api/config: parsed config, its path and the raw text", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		p := startPanel(t, f.cwd, DataDeps{})
		b := p.get("/api/config").body
		wantEqual(t, at(b, "path"), filepath.Join(f.cwd, "kalfa.yaml"), "path")
		wantEqual(t, at(b, "raw"), repoConfig, "raw")
		wantEqual(t, at(b, "config", "agents", "builder", "provider"), "claude", "config.agents.builder.provider")
		wantEqual(t, at(b, "config", "policy", "parallel"), 2.0, "config.policy.parallel")
	})

	t.Run("GET /api/doctor: the DoctorReport, with the injected probe", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		var mu sync.Mutex
		probed := []string{}
		p := startPanel(t, f.cwd, DataDeps{Probe: func(_ context.Context, binary string) (doctor.ProbeResult, error) {
			mu.Lock()
			defer mu.Unlock()
			probed = append(probed, binary)
			return doctor.ProbeResult{Found: true, Version: "9.9.9"}, nil
		}})
		b := p.get("/api/doctor").body
		if _, ok := at(b, "ok").(bool); !ok {
			t.Fatalf("ok = %#v", at(b, "ok"))
		}
		checks, ok := at(b, "checks").([]any)
		if !ok {
			t.Fatalf("checks = %#v", at(b, "checks"))
		}
		found, stubbed := false, false
		for _, c := range checks {
			found = found || at(c, "id") == "config"
			stubbed = stubbed || at(c, "id") == "browser" && at(c, "detail") == "Stub  /stub/browser"
		}
		if !found {
			t.Fatal("no config check")
		}
		if !stubbed {
			t.Fatal("no browser check with the injected browser")
		}
		keys := []string{}
		for k := range at(b, "counts").(map[string]any) {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		wantEqual(t, keys, []string{"fail", "ok", "skip", "warn"}, "counts keys")
		mu.Lock()
		defer mu.Unlock()
		sort.Strings(probed)
		wantEqual(t, probed, []string{"claude", "codex"}, "probed")
	})

	t.Run("GET /api/contract: the autonomy contract", func(t *testing.T) {
		t.Parallel()
		p := startPanel(t, gitRepo(t, false), DataDeps{})
		wantEqual(t, p.get("/api/contract").body, map[string]any{"text": prompts.AutonomyContract}, "/api/contract")
	})

	t.Run("GET /api/docs never lists or serves a document that is a symlink, even one pointing inside the repository", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		symlinkOrSkip(t, filepath.Join(f.cwd, ".env"), filepath.Join(f.cwd, "docs", "review", "round-2.md"))
		p := startPanel(t, f.cwd, DataDeps{})
		for _, path := range listed(at(p.get("/api/docs").body, "docs"), "path") {
			if path == "docs/review/round-2.md" {
				t.Fatal("the symlink is listed")
			}
		}
		res := p.get("/api/docs/file?root=repo&path=docs%2Freview%2Fround-2.md")
		wantStatus(t, res, 404, "symlinked document")
		wantNoText(t, res, "SECRET", "symlinked document")
	})

	t.Run("GET /api/findings: the ledger, the round trend and the review documents", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		p := startPanel(t, f.cwd, DataDeps{})
		b := p.get("/api/findings").body
		findings, _ := at(b, "ledger", "findings").([]any)
		wantEqual(t, len(findings), 1, "ledger.findings length")
		wantEqual(t, at(findings, 0, "id"), "f1", "ledger.findings[0].id")
		wantEqual(t, at(b, "trend"), decode(t, `[{"round":1,"findings":1,"costUsd":1.5}]`), "trend")
		wantEqual(t, listed(at(b, "reviews"), "path"), []any{"docs/review/round-1.md"}, "reviews")
	})

	t.Run("GET /api/docs: ADRs, SPEC, review documents, and the worktree TASKS.md, BLOCKED.md and ADRs", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		p := startPanel(t, f.cwd, DataDeps{})
		res := p.get("/api/docs")
		docs := at(res.body, "docs").([]any)
		keys := []any{}
		for _, d := range docs {
			keys = append(keys, at(d, "root").(string)+":"+at(d, "path").(string))
		}
		wantEqual(t, keys, []any{
			"repo:docs/adr/0001-use-a-thing.md",
			"repo:docs/SPEC.md",
			"repo:docs/review/round-1.md",
			"worktree:TASKS.md",
			"worktree:BLOCKED.md",
			"worktree:docs/adr/0002-worktree-thing.md",
		}, "docs")
		adr := docs[0]
		wantEqual(t, at(adr, "kind"), "adr", "adr.kind")
		wantEqual(t, at(adr, "number"), 1.0, "adr.number")
		wantEqual(t, at(adr, "title"), "Use a thing", "adr.title")
		wantEqual(t, at(adr, "status"), "accepted", "adr.status")
		// { ...entry, size }: the size comes last.
		if !strings.Contains(res.text, `"status":"accepted","size":`) {
			t.Fatalf("key order: %s", res.text)
		}
	})

	t.Run("GET /api/docs/file serves a listed document and refuses everything else with 404", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		p := startPanel(t, f.cwd, DataDeps{})

		spec := p.get("/api/docs/file?root=repo&path=docs%2FSPEC.md")
		wantStatus(t, spec, 200, "SPEC")
		for k, v := range map[string]any{"root": "repo", "path": "docs/SPEC.md", "kind": "spec", "text": "# spec\n", "truncated": false} {
			wantEqual(t, at(spec.body, k), v, "spec."+k)
		}

		blocked := p.get("/api/docs/file?root=worktree&path=BLOCKED.md")
		wantStatus(t, blocked, 200, "BLOCKED")
		wantEqual(t, at(blocked.body, "text"), "# blocked\n", "blocked.text")

		for _, query := range []string{
			"root=repo&path=.env",
			"root=repo&path=kalfa.yaml",
			"root=repo&path=docs%2Fadr%2FREADME.md",
			"root=repo&path=README.md",
			"root=repo&path=docs%2F..%2F.env",
			"root=repo&path=..%2F..%2Fetc%2Fpasswd",
			"root=repo&path=BLOCKED.md",
			"root=worktree&path=docs%2FSPEC.md",
			"root=elsewhere&path=docs%2FSPEC.md",
			"root=repo&path=" + urlEncode(filepath.Join(f.cwd, "docs", "SPEC.md")),
			"root=repo",
			"",
		} {
			wantStatus(t, p.get("/api/docs/file?"+query), 404, query)
		}
	})
}

// urlEncode is encodeURIComponent.
func urlEncode(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

func TestPanelDataUnparsable(t *testing.T) {
	t.Parallel()

	t.Run("reports a broken state file, plan, config and ledger as problems, not 500s", func(t *testing.T) {
		t.Parallel()
		cwd := gitRepo(t, false)
		put(t, cwd, ".kalfa/state.json", `{ "schemaVersion": 2, "runId": `)
		put(t, cwd, "kalfa.plan.json", `{ "version": 1, "goal": "x", "tasks": [ { "id": "A" } ] }`)
		put(t, cwd, "kalfa.yaml", "agents: [unclosed\n")
		put(t, cwd, "kalfa.findings.json", "{ nope")
		p := startPanel(t, cwd, DataDeps{})
		wantAllOK(t, p)

		overview := p.get("/api/overview").body
		wantMatch(t, at(overview, "run", "problem"), `not valid JSON`, "overview.run.problem")
		wantEqual(t, at(overview, "live"), false, "overview.live")
		wantMatch(t, at(overview, "plan", "problem"), `not valid`, "overview.plan.problem")

		plan := p.get("/api/plan").body
		wantMatch(t, at(plan, "plan", "problem"), `tasks`, "plan.plan.problem")
		wantEqual(t, at(plan, "order"), nil, "plan.order")

		config := p.get("/api/config").body
		wantMatch(t, at(config, "config", "problem"), `not valid YAML`, "config.config.problem")
		wantEqual(t, at(config, "raw"), "agents: [unclosed\n", "config.raw")

		wantMatch(t, at(p.get("/api/findings").body, "ledger", "problem"), `not valid JSON`, "findings.ledger.problem")
	})

	t.Run("reports a plan that is not JSON at all as a problem", func(t *testing.T) {
		t.Parallel()
		cwd := gitRepo(t, false)
		put(t, cwd, "kalfa.plan.json", "not json")
		p := startPanel(t, cwd, DataDeps{})
		res := p.get("/api/plan")
		wantStatus(t, res, 200, "/api/plan")
		wantMatch(t, at(res.body, "plan", "problem"), `could not be parsed`, "plan.problem")
	})
}

// docs/HANDOFF.md H3 (ADR 0318): the overview's autopilot and the queue view
// say a chain or queue crashed as `kalfa status` does.
func TestPanelDataCrashed(t *testing.T) {
	t.Parallel()
	unfinished := func(t *testing.T, cwd string) {
		t.Helper()
		put(t, cwd, ".kalfa/auto/"+repoParentID+".json", jsonLine(t, ev("chainId", repoParentID,
			"startedAt", "2026-11-30T09:00:00Z", "phase", "run", "runs", []any{ev("runId", repoParentID), ev("runId", repoRunID)})))
	}
	queueState := `{"version":1,"queueId":"20261207-120000","startedAt":"2026-12-07T12:00:00.000Z","baseSha":"` +
		strings.Repeat("a", 40) + `","baseBranch":"main","goals":[{"id":"G1","goal":"g","status":"running"}],` +
		`"current":{"goalId":"G1","phase":"planning"},"costUsd":0}`

	t.Run("an unfinished chain and queue that no live process holds crashed", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		unfinished(t, f.cwd)
		put(t, f.cwd, ".kalfa/queue/20261207-120000.json", queueState)
		p := startPanel(t, f.cwd, DataDeps{})
		wantEqual(t, at(p.get("/api/overview").body, "autopilot", "crashed"), true, "autopilot.crashed")
		wantEqual(t, at(p.get("/api/queue").body, "queue", "crashed"), true, "queue.crashed")
	})

	t.Run("a later auto_recovered does not replace the chain's latest event", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		checkpoint(t, f.cwd, repoParentID, "2026-11-30T09:00:00Z", repoRunID)
		appendText(t, f.journal,
			eventLine(t, "type", "auto_end", "chainId", repoParentID, "runId", repoParentID, "reason", "converged")+
				eventLine(t, "type", "auto_recovered", "kind", "chain", "chainId", repoParentID, "runId", repoParentID, "found", "ended", "resumed", false))
		p := startPanel(t, f.cwd, DataDeps{})
		wantEqual(t, at(p.get("/api/overview").body, "autopilot", "latestEvent", "event", "type"), "auto_end", "latestEvent type")
	})

	t.Run("a live run lock on the chain's round and a live queue owner are not a crash", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		unfinished(t, f.cwd)
		put(t, f.cwd, ".kalfa/queue/20261207-120000.json", queueState)
		put(t, f.cwd, ".kalfa/run.lock", `{"pid":999999,"runId":"`+repoRunID+`","startedAt":"x","command":"kalfa auto"}`)
		put(t, f.cwd, ".kalfa/queue/20261207-120000.lock", `{"pid":999999,"runId":"20261207-120000","startedAt":"x","command":"kalfa auto --queue"}`)
		p := startPanel(t, f.cwd, DataDeps{IsAlive: func(pid int) bool { return pid == 999999 }})
		if _, ok := at(p.get("/api/overview").body, "autopilot").(map[string]any)["crashed"]; ok {
			t.Error("autopilot.crashed is set for a held chain")
		}
		if _, ok := at(p.get("/api/queue").body, "queue").(map[string]any)["crashed"]; ok {
			t.Error("queue.crashed is set for a held queue")
		}
	})
}
