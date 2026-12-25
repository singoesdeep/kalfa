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
	"strconv"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
)

// This file ports tests/status-liveness.test.ts and describe('kalfa status')
// of tests/chain-cost.test.ts. The interrupted tohum run was killed by hand,
// and `kalfa status` went on printing "in progress" for a run nothing was
// running, with a lock naming the dead pid 45632. These use that run's real
// state and lock from testdata/fixtures/state. Every liveness check in the
// ported cases is injected; TestStatusCommand runs cli.Run with real pids.

var statusFixtures = filepath.Join("..", "..", "testdata", "fixtures", "state")

const statusRunID = "20261201-152808"

const statusPlanJSON = `{"version":1,"goal":"Fix the QUIC findings","tasks":[` +
	`{"id":"R1","title":"Fix stream limits"},` +
	`{"id":"R2","title":"Fix idle timeout overflow"},` +
	`{"id":"R5","title":"Fix close reason length"}]}`

func copyFixture(t *testing.T, name, to string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(statusFixtures, name))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// statusRepo is the beforeEach: the fixture state and stale lock, and the plan.
func statusRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if _, err := state.EnsureStateDir(dir, state.StateDir); err != nil {
		t.Fatal(err)
	}
	copyFixture(t, "interrupted-run.state.json", statePathOf(dir))
	copyFixture(t, "stale.run.lock", lockPathOf(dir))
	writeFile(t, filepath.Join(dir, "kalfa.plan.json"), statusPlanJSON)
	return dir
}

func statePathOf(dir string) string { return filepath.Join(dir, ".kalfa", "state.json") }
func lockPathOf(dir string) string  { return filepath.Join(dir, ".kalfa", "run.lock") }

// runStatus is status() of the test file: showStatus with every write collected.
func runStatus(t *testing.T, dir string, isAlive func(int) bool, asJSON bool) (int, string) {
	t.Helper()
	var out strings.Builder
	code, err := showStatus(statusOptions{
		Cwd: dir, PlanPath: "kalfa.plan.json", JSON: asJSON, IsAlive: isAlive,
		Write: func(text string) { out.WriteString(text) },
	})
	if err != nil {
		t.Fatalf("showStatus: %v", err)
	}
	return code, out.String()
}

func parseJSONObject(t *testing.T, text string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("parse %q: %v", text, err)
	}
	return out
}

func firstLine(s string) string { return strings.SplitN(s, "\n", 2)[0] }

func mustContain(t *testing.T, out, want string) {
	t.Helper()
	if !strings.Contains(out, want) {
		t.Errorf("output does not contain %q:\n%s", want, out)
	}
}

func mustNotContain(t *testing.T, out, unwanted string) {
	t.Helper()
	if strings.Contains(out, unwanted) {
		t.Errorf("output contains %q:\n%s", unwanted, out)
	}
}

// finishRun is `{ ...record, finishedAt: '2026-12-01T13:00:00Z' }` written back.
func finishRun(t *testing.T, dir string) {
	t.Helper()
	data, err := os.ReadFile(statePathOf(dir))
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := jsstr.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	record := parsed.(*jsstr.Object)
	record.Set("finishedAt", "2026-12-01T13:00:00Z")
	writeFile(t, statePathOf(dir), jsstr.Encode(record))
}

func parsedStatusPlan(t *testing.T) plan.Plan {
	t.Helper()
	var raw any
	if err := json.Unmarshal([]byte(statusPlanJSON), &raw); err != nil {
		t.Fatal(err)
	}
	p, issues := plan.ParsePlan(raw)
	if len(issues) > 0 {
		t.Fatalf("plan: %v", issues)
	}
	return p
}

func TestStatusLivenessOnTheInterruptedTohumRun(t *testing.T) {
	t.Run("reports the run as interrupted, lists R1 and R5, and prints the resume command", func(t *testing.T) {
		dir := statusRepo(t)
		var checked []int
		code, out := runStatus(t, dir, func(pid int) bool {
			checked = append(checked, pid)
			return false
		}, false)

		if code != 0 {
			t.Errorf("code = %d, want 0", code)
		}
		if !reflect.DeepEqual(checked, []int{45632}) {
			t.Errorf("checked = %v, want [45632]", checked)
		}
		mustContain(t, out, "run "+statusRunID)
		if !strings.HasSuffix(firstLine(out), " interrupted") {
			t.Errorf("first line %q does not end in interrupted", firstLine(out))
		}
		mustNotContain(t, out, "in progress")
		// The board agrees with the header: nothing is running any more.
		mustNotContain(t, out, "running now")
		if regexp.MustCompile(`\] R1\s+running`).MatchString(out) {
			t.Errorf("R1 shown as running:\n%s", out)
		}
		if !regexp.MustCompile(`\] R1\s+interrupted`).MatchString(out) {
			t.Errorf("R1 not shown as interrupted:\n%s", out)
		}
		mustContain(t, out, "interrupted: R1, R5")
		mustContain(t, out, "2 interrupted (a resume restarts them)")
		mustContain(t, out, "resume with: kalfa run --run-id "+statusRunID)
		// Nothing to follow: a watcher would only report that it died.
		mustNotContain(t, out, "kalfa status --watch")
	})

	t.Run("--json carries live: false alongside the unchanged record", func(t *testing.T) {
		dir := statusRepo(t)
		code, out := runStatus(t, dir, func(int) bool { return false }, true)
		parsed := parseJSONObject(t, out)
		if code != 0 {
			t.Errorf("code = %d, want 0", code)
		}
		if parsed["live"] != false {
			t.Errorf("live = %v, want false", parsed["live"])
		}
		if parsed["runId"] != statusRunID {
			t.Errorf("runId = %v", parsed["runId"])
		}
		if _, ok := parsed["finishedAt"]; ok {
			t.Errorf("finishedAt is present")
		}
	})

	t.Run("leaves the state and the lock byte-for-byte as they were, and the state still loads", func(t *testing.T) {
		dir := statusRepo(t)
		stateBefore, _ := os.ReadFile(statePathOf(dir))
		lockBefore, _ := os.ReadFile(lockPathOf(dir))

		runStatus(t, dir, func(int) bool { return false }, false)
		runStatus(t, dir, func(int) bool { return false }, true)

		stateAfter, _ := os.ReadFile(statePathOf(dir))
		lockAfter, _ := os.ReadFile(lockPathOf(dir))
		if !bytes.Equal(stateAfter, stateBefore) || !bytes.Equal(lockAfter, lockBefore) {
			t.Fatal("status changed the state or the lock")
		}

		run, err := state.ReadRunRecord(dir, "")
		if err != nil || run == nil {
			t.Fatalf("ReadRunRecord: %v %v", run, err)
		}
		text, err := run.Stringify()
		if err != nil {
			t.Fatal(err)
		}
		got := parseJSONObject(t, text)
		raw := parseJSONObject(t, string(stateBefore))
		// The only difference is the schema's long-standing default for `replans`.
		raw["replans"] = []any{}
		if !reflect.DeepEqual(got, raw) {
			t.Errorf("record = %v\nwant %v", got, raw)
		}
		if run.SchemaVersion != 2 {
			t.Errorf("schemaVersion = %d", run.SchemaVersion)
		}
		if run.FinishedAt != nil {
			t.Errorf("finishedAt = %q", *run.FinishedAt)
		}
		for id, want := range map[string]state.TaskStatus{"R1": state.TaskRunning, "R2": state.TaskDone, "R5": state.TaskRunning} {
			if task, ok := run.Tasks.Get(id); !ok || task.Status != want {
				t.Errorf("%s status wrong, want %s", id, want)
			}
		}
	})

	t.Run("still says in progress while the lock holder is alive", func(t *testing.T) {
		dir := statusRepo(t)
		_, out := runStatus(t, dir, func(int) bool { return true }, false)
		if !strings.HasSuffix(firstLine(out), " in progress") {
			t.Errorf("first line %q does not end in in progress", firstLine(out))
		}
		mustContain(t, out, "2 running")
		mustContain(t, out, "running now: 2")
		if !regexp.MustCompile(`\] R1\s+running`).MatchString(out) {
			t.Errorf("R1 not shown as running:\n%s", out)
		}
		mustContain(t, out, "follow it with: kalfa status --watch")
		mustNotContain(t, out, "interrupted: ")

		_, text := runStatus(t, dir, func(int) bool { return true }, true)
		if parseJSONObject(t, text)["live"] != true {
			t.Error("live is not true")
		}
	})

	t.Run("is interrupted when no lock exists at all", func(t *testing.T) {
		dir := statusRepo(t)
		if err := os.Remove(lockPathOf(dir)); err != nil {
			t.Fatal(err)
		}
		asked := false
		_, out := runStatus(t, dir, func(int) bool { asked = true; return true }, false)
		if asked {
			t.Error("the pid check was asked with no lock")
		}
		if !strings.HasSuffix(firstLine(out), " interrupted") {
			t.Errorf("first line %q does not end in interrupted", firstLine(out))
		}
	})

	t.Run("is interrupted when a live process holds the lock for a different run", func(t *testing.T) {
		dir := statusRepo(t)
		writeFile(t, lockPathOf(dir), `{"pid":777,"runId":"someone-else","startedAt":"","command":"kalfa run"}`)
		if state.IsRunLive(dir, statusRunID, state.LiveOptions{IsAlive: func(int) bool { return true }}) {
			t.Error("IsRunLive is true for a lock naming another run")
		}
		_, out := runStatus(t, dir, func(int) bool { return true }, false)
		if !strings.HasSuffix(firstLine(out), " interrupted") {
			t.Errorf("first line %q does not end in interrupted", firstLine(out))
		}
	})

	t.Run("a finished run stays finished and is never live", func(t *testing.T) {
		dir := statusRepo(t)
		finishRun(t, dir)
		_, out := runStatus(t, dir, func(int) bool { return true }, false)
		if !strings.HasSuffix(firstLine(out), " finished") {
			t.Errorf("first line %q does not end in finished", firstLine(out))
		}
		_, text := runStatus(t, dir, func(int) bool { return true }, true)
		if parseJSONObject(t, text)["live"] != false {
			t.Error("live is not false")
		}
	})

	t.Run("renders the same report from a record directly", func(t *testing.T) {
		dir := statusRepo(t)
		run, err := state.ReadRunRecord(dir, "")
		if err != nil || run == nil {
			t.Fatalf("ReadRunRecord: %v %v", run, err)
		}
		mustContain(t, renderStatus(parsedStatusPlan(t), run, false, nil, ""), "interrupted: R1, R5")
	})

	t.Run("exits 1 with a message when there is no run state", func(t *testing.T) {
		dir := statusRepo(t)
		if err := os.Remove(statePathOf(dir)); err != nil {
			t.Fatal(err)
		}
		code, out := runStatus(t, dir, func(int) bool { return false }, false)
		if code != 1 {
			t.Errorf("code = %d, want 1", code)
		}
		mustContain(t, out, "no run state found")
	})
}

// describe('status --watch uses the injected pid check').
func TestStatusWatchUsesTheInjectedPidCheck(t *testing.T) {
	t.Run("reports the fixture run as died when its pid is not alive", func(t *testing.T) {
		dir := statusRepo(t)
		var checked []int
		var out strings.Builder
		code, err := watchRun(watchOptions{
			Cwd:   dir,
			Write: func(text string) { out.WriteString(text) },
			Sleep: func(context.Context, int) {},
			IsAlive: func(pid int) bool {
				checked = append(checked, pid)
				return false
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if code != watchExit.Died {
			t.Errorf("code = %d, want %d", code, watchExit.Died)
		}
		if !reflect.DeepEqual(checked, []int{45632}) {
			t.Errorf("checked = %v, want [45632]", checked)
		}
		mustContain(t, out.String(), "kalfa run --run-id "+statusRunID)
	})

	t.Run("keeps watching while the injected check says the pid is alive", func(t *testing.T) {
		dir := statusRepo(t)
		ticks := 0
		code, err := watchRun(watchOptions{
			Cwd:   dir,
			Write: func(string) {},
			// The run "finishes" on the second tick, so the loop has a way out.
			Sleep: func(context.Context, int) {
				ticks++
				if ticks == 2 {
					finishRun(t, dir)
				}
			},
			IsAlive: func(int) bool { return true },
		})
		if err != nil {
			t.Fatal(err)
		}
		if ticks != 2 {
			t.Errorf("ticks = %d, want 2", ticks)
		}
		// R1 and R5 are still `running` in a finished record: interrupted, needs you.
		if code != watchExit.NeedsYou {
			t.Errorf("code = %d, want %d", code, watchExit.NeedsYou)
		}
	})
}

func strPtr(s string) *string { return &s }

// fabricateQueue is fabricate() of the test file.
func fabricateQueue(t *testing.T, dir string, edit func(*state.QueueState)) {
	t.Helper()
	queue := state.QueueState{
		Version: 1, QueueID: "20261207-120000", StartedAt: "2026-12-07T12:00:00.000Z",
		BaseSha: strings.Repeat("a", 40), BaseBranch: "main", CostUsd: 1.25,
		Goals: []plan.Goal{
			{ID: "G1", Goal: "first", Status: plan.GoalDone, StartedAt: strPtr("2026-12-07T12:00:01.000Z"), ChainID: strPtr("20261207-120001")},
			{ID: "G2", Goal: "second", Status: plan.GoalRunning, StartedAt: strPtr("2026-12-07T12:10:00.000Z")},
			{ID: "G3", Goal: "third", Status: plan.GoalPending},
		},
		Current: &state.QueueCurrent{GoalID: "G2", Phase: "running", ChainID: strPtr("20261207-121000")},
	}
	if edit != nil {
		edit(&queue)
	}
	if err := state.SaveQueueState(dir, queue); err != nil {
		t.Fatal(err)
	}
}

// queueOwnerPid is the pid holdQueue's owner file names; tests that inject
// a pid check treat it as the live process running the queue.
const queueOwnerPid = 424242

// holdQueue writes the queue's owner file naming pid, as a running RunQueue
// holds it: without one, an unfinished queue with no recorded stop has
// crashed (ADR 0318).
func holdQueue(t *testing.T, dir, queueID string, pid int) {
	t.Helper()
	writeFile(t, state.QueueOwnerPath(dir, queueID),
		`{"pid":`+strconv.Itoa(pid)+`,"runId":"`+queueID+`","startedAt":"2026-12-07T12:00:00.000Z","command":"kalfa auto --queue"}`)
}

func TestStatusWhileAQueueIsUnfinished(t *testing.T) {
	never := func(int) bool { return false }
	queueLive := func(pid int) bool { return pid == queueOwnerPid }

	t.Run("prints the queue line and adds a queue object to --json", func(t *testing.T) {
		dir := statusRepo(t)
		fabricateQueue(t, dir, func(q *state.QueueState) {
			q.LastStop = &state.QueueLastStop{Reason: state.QueueStopInterrupted, Detail: "killed"}
		})
		code, out := runStatus(t, dir, never, false)
		if code != 0 {
			t.Errorf("code = %d", code)
		}
		mustContain(t, out, "run "+statusRunID)
		mustContain(t, out, "queue 20261207-120000 · goal G2 (2 of 3) · running")

		code, text := runStatus(t, dir, never, true)
		if code != 0 {
			t.Errorf("code = %d", code)
		}
		parsed := parseJSONObject(t, text)
		if parsed["runId"] != statusRunID {
			t.Errorf("runId = %v", parsed["runId"])
		}
		want := map[string]any{
			"queueId": "20261207-120000", "goalId": "G2", "position": 2.0, "total": 3.0, "phase": "running", "costUsd": 1.25,
			"lastStop": map[string]any{"reason": "interrupted", "detail": "killed"},
		}
		if !reflect.DeepEqual(parsed["queue"], want) {
			t.Errorf("queue = %v, want %v", parsed["queue"], want)
		}
	})

	t.Run("shows the next pending goal between goals", func(t *testing.T) {
		dir := statusRepo(t)
		fabricateQueue(t, dir, func(q *state.QueueState) { q.Current = nil })
		holdQueue(t, dir, "20261207-120000", queueOwnerPid)
		_, out := runStatus(t, dir, queueLive, false)
		mustContain(t, out, "queue 20261207-120000 · goal G3 (3 of 3) · pending")
	})

	t.Run("shows the unfinished queue even when a newer queue has ended", func(t *testing.T) {
		dir := statusRepo(t)
		// The queue `kalfa auto --queue --resume` would continue: the newest without an endReason.
		fabricateQueue(t, dir, nil)
		ended := state.QueueEndNoPending
		if err := state.SaveQueueState(dir, state.QueueState{
			Version: 1, QueueID: "20261207-130000", StartedAt: "2026-12-07T13:00:00.000Z",
			BaseSha: strings.Repeat("a", 40), BaseBranch: "main", CostUsd: 0,
			Goals:     []plan.Goal{{ID: "G1", Goal: "other", Status: plan.GoalDone}},
			EndReason: &ended, FinishedAt: strPtr("2026-12-07T13:05:00.000Z"),
		}); err != nil {
			t.Fatal(err)
		}
		holdQueue(t, dir, "20261207-120000", queueOwnerPid)
		_, out := runStatus(t, dir, queueLive, false)
		mustContain(t, out, "queue 20261207-120000 · goal G2 (2 of 3) · running")
		_, text := runStatus(t, dir, queueLive, true)
		queue, _ := parseJSONObject(t, text)["queue"].(map[string]any)
		for key, want := range map[string]any{"queueId": "20261207-120000", "goalId": "G2", "position": 2.0, "total": 3.0, "phase": "running"} {
			if queue[key] != want {
				t.Errorf("queue.%s = %v, want %v", key, queue[key], want)
			}
		}
	})

	t.Run("leaves text and --json unchanged once the queue has ended", func(t *testing.T) {
		dir := statusRepo(t)
		_, beforeText := runStatus(t, dir, never, false)
		_, beforeJSON := runStatus(t, dir, never, true)
		ended := state.QueueEndNoPending
		fabricateQueue(t, dir, func(q *state.QueueState) {
			q.Current = nil
			q.EndReason = &ended
			q.FinishedAt = strPtr("2026-12-07T13:00:00.000Z")
		})
		_, text := runStatus(t, dir, never, false)
		_, js := runStatus(t, dir, never, true)
		if text != beforeText {
			t.Errorf("text changed:\n%s\nwas\n%s", text, beforeText)
		}
		mustNotContain(t, text, "queue ")
		if js != beforeJSON {
			t.Errorf("json changed")
		}
		if _, ok := parseJSONObject(t, js)["queue"]; ok {
			t.Error("json has a queue")
		}
	})
}

// describe('kalfa status') of tests/chain-cost.test.ts.
func TestChainCostKalfaStatus(t *testing.T) {
	ancestorState := func(t *testing.T, repo, runID string, costUsd float64) {
		t.Helper()
		record := `{"schemaVersion":2,"runId":"` + runID + `","startedAt":"2026-12-01T00:00:00.000Z",` +
			`"finishedAt":"2026-12-01T01:00:00.000Z","planPath":"kalfa.plan.json",` +
			`"tasks":{"A":{"id":"A","status":"done","attempts":[],"costUsd":` + strconv.FormatFloat(costUsd, 'f', -1, 64) +
			`,"durationMs":0}},"replans":[]}`
		writeFile(t, filepath.Join(repo, ".kalfa", "runs", runID, "state.json"), record)
	}
	fixtureRecord := func(t *testing.T) *state.RunRecord {
		t.Helper()
		loaded, err := state.ReadStateFile(filepath.Join(statusFixtures, "interrupted-run.state.json"))
		if err != nil || loaded == nil {
			t.Fatalf("ReadStateFile: %v", err)
		}
		return &loaded.Record
	}
	const chainPlan = `{"version":1,"goal":"Fix the QUIC findings","tasks":[{"id":"R1","title":"Fix stream limits"}]}`
	statusOf := func(t *testing.T, repo, parentRunID string) string {
		t.Helper()
		record := fixtureRecord(t)
		text, err := record.Stringify()
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := jsstr.Parse([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		if parentRunID != "" {
			parsed.(*jsstr.Object).Set("parentRunId", parentRunID)
		}
		if _, err := state.EnsureStateDir(repo, state.StateDir); err != nil {
			t.Fatal(err)
		}
		writeFile(t, statePathOf(repo), jsstr.Encode(parsed))
		writeFile(t, filepath.Join(repo, "kalfa.plan.json"), chainPlan)
		_, out := runStatus(t, repo, func(int) bool { return false }, false)
		return out
	}

	t.Run("shows the chain total when the run has a parent", func(t *testing.T) {
		repo := t.TempDir()
		ancestorState(t, repo, "parent", 10)
		own := state.RecordCostUsd(fixtureRecord(t))
		out := statusOf(t, repo, "parent")
		mustContain(t, out, "chain total $"+jsstr.ToFixed(own+10, 4)+" over 2 run(s), following up parent")
	})

	t.Run("says which ancestor counted as $0", func(t *testing.T) {
		repo := t.TempDir()
		out := statusOf(t, repo, "gone")
		if !regexp.MustCompile(`chain total .* over 1 run\(s\), following up gone — no readable state for gone`).MatchString(out) {
			t.Errorf("no missing-ancestor chain line:\n%s", out)
		}
	})

	t.Run("shows no chain line without a parent", func(t *testing.T) {
		repo := t.TempDir()
		mustNotContain(t, statusOf(t, repo, ""), "chain total")
		var raw any
		if err := json.Unmarshal([]byte(chainPlan), &raw); err != nil {
			t.Fatal(err)
		}
		p, _ := plan.ParsePlan(raw)
		mustNotContain(t, renderStatus(p, fixtureRecord(t), false, nil, ""), "chain total")
	})
}

// exitedPid is the pid of a process that has exited.
func exitedPid(t *testing.T) int {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

// TestStatusCommand runs `kalfa status` through cli.Run, with the real pid
// check and the stream split.
func TestStatusCommand(t *testing.T) {
	run := func(t *testing.T, dir string, args ...string) (string, string, int) {
		t.Helper()
		var out, errOut bytes.Buffer
		code := Run(context.Background(), append([]string{"status"}, args...),
			Env{Cwd: dir, Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut})
		return out.String(), errOut.String(), code
	}
	lockFor := func(t *testing.T, dir string, pid int) {
		t.Helper()
		writeFile(t, lockPathOf(dir), `{"pid":`+strconv.Itoa(pid)+`,"runId":"`+statusRunID+`","startedAt":"2026-12-01T12:28:08.421Z","command":"kalfa run"}`)
	}

	t.Run("with no run state, prints the TypeScript message on stderr and exits 1", func(t *testing.T) {
		out, errOut, code := run(t, t.TempDir())
		want := "kalfa: no run state found — nothing has been run in this repository yet\n"
		if out != "" || errOut != want || code != 1 {
			t.Errorf("got %q %q %d, want no stdout, %q and 1", out, errOut, code, want)
		}
	})

	t.Run("a broken state.json prints the message and its remedy on stderr and exits 1", func(t *testing.T) {
		dir := statusRepo(t)
		writeFile(t, statePathOf(dir), "{ not json")
		_, readErr := state.ReadRunRecord(dir, "")
		stateErr, ok := readErr.(*state.StateError)
		if !ok {
			t.Fatalf("ReadRunRecord error = %v, want a StateError", readErr)
		}
		out, errOut, code := run(t, dir)
		want := "kalfa: " + stateErr.Message + "\n  " + state.RemedyFor(state.ProblemUnreadable) + "\n"
		if out != "" || errOut != want || code != 1 {
			t.Errorf("got %q %q %d, want no stdout, %q and 1", out, errOut, code, want)
		}
	})

	t.Run("a live lock holder is in progress", func(t *testing.T) {
		dir := statusRepo(t)
		lockFor(t, dir, os.Getpid())
		out, errOut, code := run(t, dir)
		if !strings.HasSuffix(firstLine(out), " in progress") || errOut != "" || code != 0 {
			t.Errorf("got %q %q %d", out, errOut, code)
		}
	})

	t.Run("a dead lock holder is interrupted", func(t *testing.T) {
		dir := statusRepo(t)
		lockFor(t, dir, exitedPid(t))
		out, errOut, code := run(t, dir)
		if !strings.HasSuffix(firstLine(out), " interrupted") || errOut != "" || code != 0 {
			t.Errorf("got %q %q %d", out, errOut, code)
		}
		mustContain(t, out, "interrupted: R1, R5")
	})

	t.Run("--json is the record, live and the queue, indented as JSON.stringify(x, null, 2)", func(t *testing.T) {
		dir := statusRepo(t)
		lockFor(t, dir, exitedPid(t))
		fabricateQueue(t, dir, nil)
		holdQueue(t, dir, "20261207-120000", os.Getpid())
		out, errOut, code := run(t, dir, "--json")
		if errOut != "" || code != 0 {
			t.Fatalf("got %q %d", errOut, code)
		}
		run, err := state.ReadRunRecord(dir, "")
		if err != nil {
			t.Fatal(err)
		}
		text, err := run.Stringify()
		if err != nil {
			t.Fatal(err)
		}
		record, err := jsstr.Parse([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		queue, err := jsstr.Parse([]byte(`{"queueId":"20261207-120000","goalId":"G2","position":2,"total":3,"phase":"running","costUsd":1.25}`))
		if err != nil {
			t.Fatal(err)
		}
		record.(*jsstr.Object).Set("live", false)
		record.(*jsstr.Object).Set("queue", queue)
		want, err := jsstr.StringifyIndent([]byte(jsstr.Encode(record)), "  ")
		if err != nil {
			t.Fatal(err)
		}
		if out != want+"\n" {
			t.Errorf("--json output differs:\n%s\nwant\n%s", out, want)
		}
	})

	t.Run("with no run state, a queue planning its first goal prints only the queue line", func(t *testing.T) {
		dir := t.TempDir()
		fabricateQueue(t, dir, func(q *state.QueueState) { q.Current.Phase = "planning" })
		holdQueue(t, dir, "20261207-120000", os.Getpid())
		out, errOut, code := run(t, dir)
		if want := "queue 20261207-120000 · goal G2 (2 of 3) · planning\n"; out != want || errOut != "" || code != 0 {
			t.Errorf("got %q %q %d, want %q", out, errOut, code, want)
		}
		out, _, code = run(t, dir, "--json")
		want := "{\n  \"queue\": {\n    \"queueId\": \"20261207-120000\",\n    \"goalId\": \"G2\",\n    \"position\": 2,\n" +
			"    \"total\": 3,\n    \"phase\": \"planning\",\n    \"costUsd\": 1.25\n  }\n}\n"
		if out != want || code != 0 {
			t.Errorf("got %q %d, want %q", out, code, want)
		}
	})

	t.Run("an unreadable plan names --plan", func(t *testing.T) {
		dir := statusRepo(t)
		out, errOut, code := run(t, dir, "--plan", "missing.json")
		want := "kalfa: run " + statusRunID + " exists but missing.json could not be read — pass --plan\n"
		if out != "" || errOut != want || code != 1 {
			t.Errorf("got %q %q %d, want %q", out, errOut, code, want)
		}
	})

	t.Run("an autopilot round reports its chain, resumes with kalfa auto and reads the chain's plan", func(t *testing.T) {
		dir := statusRepo(t)
		lockFor(t, dir, exitedPid(t))
		round := `{"runId":"` + statusRunID + `","branch":"kalfa/x","startPoint":"` + strings.Repeat("a", 40) + `","worktree":"C:/w",` +
			`"status":"running","costUsd":0,"done":0,"blocked":[],"protected":[],"raised":0,"fixed":0,"rejected":0,` +
			`"open":{"blocker":0,"major":0,"minor":0},"openAtThreshold":0,"openIds":[]}`
		writeFile(t, filepath.Join(dir, ".kalfa", "auto", statusRunID+".json"), `{"chainId":"`+statusRunID+`",`+
			`"startedAt":"2026-12-01T12:00:00.000Z","settings":{"fix_severity":"major","max_rounds":3,"stall_rounds":2,"max_cost_usd":null},`+
			`"maxFindingsPerTask":5,"branchTemplate":"kalfa/{runId}","baseCommit":"`+strings.Repeat("a", 40)+`",`+
			`"planPath":"chainplan.json","runs":[`+round+`],"residual":[],"phase":"run","lastStop":"interrupted"}`)
		writeFile(t, filepath.Join(dir, "chainplan.json"), strings.Replace(statusPlanJSON, "Fix the QUIC findings", "chain plan goal", 1))

		out, errOut, code := run(t, dir)
		if errOut != "" || code != 0 {
			t.Fatalf("got %q %d", errOut, code)
		}
		mustContain(t, out, "\nchain plan goal\n")
		if want := "\nresume with: kalfa auto --resume\ndetails in TASKS.md and BLOCKED.md in the worktree\n" +
			"autopilot " + statusRunID + " · round 0 of at most 3 · run\n"; !strings.HasSuffix(out, want) {
			t.Errorf("output does not end in %q:\n%s", want, out)
		}

		out, _, _ = run(t, dir, "--json")
		autopilot := parseJSONObject(t, out)["autopilot"]
		want := map[string]any{"chainId": statusRunID, "round": 0.0, "maxRounds": 3.0, "phase": "run", "lastStop": "interrupted"}
		if !reflect.DeepEqual(autopilot, want) {
			t.Errorf("autopilot = %v, want %v", autopilot, want)
		}
	})

	// queueGoalRepo is statusRepo in a real git repository whose one commit,
	// under subject, holds kalfa.plan.json with goal "queue goal plan". The
	// plan file is then deleted from the tree, and the chain names that
	// commit as its base and the round's start point, with planPath; an
	// empty planPath is an absolute path inside a directory that does not exist.
	queueGoalRepo := func(t *testing.T, subject, planPath string) string {
		t.Helper()
		dir := statusRepo(t)
		lockFor(t, dir, exitedPid(t))
		gitIn(t, dir, "init", "-q")
		gitIn(t, dir, "config", "user.email", "test@example.com")
		gitIn(t, dir, "config", "user.name", "Test")
		gitIn(t, dir, "config", "commit.gpgsign", "false")
		writeFile(t, filepath.Join(dir, "kalfa.plan.json"), strings.Replace(statusPlanJSON, "Fix the QUIC findings", "queue goal plan", 1))
		gitIn(t, dir, "add", "kalfa.plan.json")
		gitIn(t, dir, "commit", "-q", "-m", subject)
		sha := gitIn(t, dir, "rev-parse", "HEAD")
		if err := os.Remove(filepath.Join(dir, "kalfa.plan.json")); err != nil {
			t.Fatal(err)
		}
		if planPath == "" {
			planPath = filepath.Join(dir, "gone", "kalfa.plan.json")
		}
		planPathJSON, err := json.Marshal(planPath)
		if err != nil {
			t.Fatal(err)
		}
		round := `{"runId":"` + statusRunID + `","branch":"kalfa/x","startPoint":"` + sha + `","worktree":"C:/w",` +
			`"status":"running","costUsd":0,"done":0,"blocked":[],"protected":[],"raised":0,"fixed":0,"rejected":0,` +
			`"open":{"blocker":0,"major":0,"minor":0},"openAtThreshold":0,"openIds":[]}`
		writeFile(t, filepath.Join(dir, ".kalfa", "auto", statusRunID+".json"), `{"chainId":"`+statusRunID+`",`+
			`"startedAt":"2026-12-01T12:00:00.000Z","settings":{"fix_severity":"major","max_rounds":3,"stall_rounds":2,"max_cost_usd":null},`+
			`"maxFindingsPerTask":5,"branchTemplate":"kalfa/{runId}","baseCommit":"`+sha+`",`+
			`"planPath":`+string(planPathJSON)+`,"runs":[`+round+`],"residual":[],"phase":"run","lastStop":"interrupted"}`)
		return dir
	}

	t.Run("a queue goal's plan is read from its plan commit", func(t *testing.T) {
		dir := queueGoalRepo(t, "kalfa: plan goal G1", "")
		out, errOut, code := run(t, dir)
		if errOut != "" || code != 0 {
			t.Fatalf("got %q %q %d", out, errOut, code)
		}
		mustContain(t, out, "\nqueue goal plan\n")
	})

	t.Run("an explicit --plan overrides the chain's plan", func(t *testing.T) {
		dir := queueGoalRepo(t, "kalfa: plan goal G1", "chainplan.json")
		writeFile(t, filepath.Join(dir, "chainplan.json"), strings.Replace(statusPlanJSON, "Fix the QUIC findings", "chain plan goal", 1))
		writeFile(t, filepath.Join(dir, "other.json"), strings.Replace(statusPlanJSON, "Fix the QUIC findings", "explicit plan goal", 1))
		out, errOut, code := run(t, dir, "--plan", "other.json")
		if errOut != "" || code != 0 {
			t.Fatalf("got %q %q %d", out, errOut, code)
		}
		mustContain(t, out, "\nexplicit plan goal\n")
		if strings.Contains(out, "chain plan goal") {
			t.Errorf("output reports the chain's plan:\n%s", out)
		}
	})

	t.Run("a chain whose base commit is not a plan commit keeps the old message", func(t *testing.T) {
		dir := queueGoalRepo(t, "seed", "")
		out, errOut, code := run(t, dir)
		want := "kalfa: run " + statusRunID + " exists but kalfa.plan.json could not be read — pass --plan\n"
		if out != "" || errOut != want || code != 1 {
			t.Errorf("got %q %q %d, want %q", out, errOut, code, want)
		}
	})

	t.Run("an explicit --plan that cannot be read does not fall back", func(t *testing.T) {
		dir := queueGoalRepo(t, "kalfa: plan goal G1", "")
		out, errOut, code := run(t, dir, "--plan", "missing.json")
		want := "kalfa: run " + statusRunID + " exists but missing.json could not be read — pass --plan\n"
		if out != "" || errOut != want || code != 1 {
			t.Errorf("got %q %q %d, want %q", out, errOut, code, want)
		}
	})

	t.Run("--watch writes its nothing-to-watch line to stdout", func(t *testing.T) {
		out, errOut, code := run(t, t.TempDir(), "--watch")
		if want := "kalfa: no run state found — nothing has been run in this repository yet\n"; out != want || errOut != "" || code != 1 {
			t.Errorf("got %q %q %d", out, errOut, code)
		}
	})
}

// The renderStatus assertions of 'stops on the real Claude OAuth result and
// resumes the same run' in tests/provider-unavailable.test.ts.
// internal/runner's TestProviderStopsOnTheRealClaudeOAuthResultAndResumesTheSameRun
// ports the run itself; internal/cli imports internal/runner, so the status
// half lives here, on the record that run leaves: run provider-test, finished,
// stopped early on the provider, both tasks never started.
func TestProviderUnavailableStatus(t *testing.T) {
	t.Run("stops on the real Claude OAuth result and resumes the same run", func(t *testing.T) {
		repo := t.TempDir()
		store, err := state.NewStateStore(repo, "provider-test", "kalfa.plan.json", state.StateDir, state.StoreOptions{})
		if err != nil {
			t.Fatal(err)
		}
		const oauth = "Failed to authenticate: OAuth session expired and could not be refreshed"
		stoppedEarly := "provider unavailable: claude: " + oauth
		finishedAt := "2026-12-10T00:00:00.000Z"
		if err := store.SetRunMeta(state.RunMeta{FinishedAt: &finishedAt, StoppedEarly: &stoppedEarly}); err != nil {
			t.Fatal(err)
		}
		var raw any
		if err := json.Unmarshal([]byte(`{"version":1,"goal":"Build two tasks","tasks":[`+
			`{"id":"T1","title":"First"},{"id":"T2","title":"Second","deps":["T1"]}]}`), &raw); err != nil {
			t.Fatal(err)
		}
		p, issues := plan.ParsePlan(raw)
		if len(issues) > 0 {
			t.Fatalf("plan: %v", issues)
		}
		status := renderStatus(p, store.Run(), false, nil, "")
		mustContain(t, status, stoppedEarly)
		mustContain(t, status, "kalfa run --run-id provider-test")
	})
}

// ADR 0312: a live run names the lanes waiting for a gate slot; a dead one
// does not, since nothing is waiting any more.
func TestStatusShowsGateSlotWaits(t *testing.T) {
	t.Parallel()
	dir := statusRepo(t)
	writeFile(t, filepath.Join(dir, ".kalfa", "journal.jsonl"),
		`{"at":"2026-12-01T15:30:00.000Z","runId":"`+statusRunID+`","type":"gate_slot_wait","taskId":"R5","attempt":1,"name":"test","inUse":1,"slots":1}`+"\n")
	_, out := runStatus(t, dir, func(int) bool { return true }, false)
	mustContain(t, out, "waiting for a gate slot (policy.gate_slots):\n  R5/1  test  since 2026-12-01T15:30:00.000Z\n")
	_, out = runStatus(t, dir, func(int) bool { return false }, false)
	mustNotContain(t, out, "waiting for a gate slot")
}

// ADR 0331: a live run names the heavy gates waiting for a machine-wide
// gate slot and who holds it; an acquired one, or a dead run, lists none.
func TestStatusShowsMachineSlotWaits(t *testing.T) {
	t.Parallel()
	dir := statusRepo(t)
	at := `{"at":"2026-12-01T15:30:00.000Z","runId":"` + statusRunID + `",`
	writeFile(t, filepath.Join(dir, ".kalfa", "journal.jsonl"),
		at+`"type":"machine_slot_wait","taskId":"R5","attempt":1,"name":"test","slots":1,"heldBy":"gate suite of task X1 in /home/u/other (run other-run, pid 4242)"}`+"\n"+
			at+`"type":"machine_slot_wait","taskId":"R6","attempt":1,"name":"test","slots":1,"heldBy":"x"}`+"\n"+
			at+`"type":"machine_slot_acquired","taskId":"R6","attempt":1,"name":"test","waitedMs":900,"acquired":true}`+"\n")
	_, out := runStatus(t, dir, func(int) bool { return true }, false)
	mustContain(t, out, "waiting for a machine-wide gate slot (policy.machine_gate_slots):\n"+
		"  R5/1  test  since 2026-12-01T15:30:00.000Z — held by gate suite of task X1 in /home/u/other (run other-run, pid 4242)\n")
	mustNotContain(t, out, "R6/1")
	_, out = runStatus(t, dir, func(int) bool { return false }, false)
	mustNotContain(t, out, "machine-wide gate slot")
}

// ADR 0314: a live run names the lanes and gates held on the machine's
// load, with the numbers; an admitted one is no longer listed.
func TestStatusShowsLoadWaits(t *testing.T) {
	t.Parallel()
	dir := statusRepo(t)
	at := `{"at":"2026-12-01T15:30:00.000Z","runId":"` + statusRunID + `",`
	writeFile(t, filepath.Join(dir, ".kalfa", "journal.jsonl"),
		at+`"type":"load_wait","taskId":"R5","kind":"lane","freeMb":900,"totalMb":16000,"minFreeMb":4000,"maxCpuBusy":0.9,"reason":"free memory 900 MB is below 4000 MB"}`+"\n"+
			at+`"type":"load_wait","taskId":"R6","attempt":2,"kind":"gate","phase":"gate","name":"test","cpuBusy":0.97,"maxCpuBusy":0.9,"reason":"CPU 97% busy is above 90%"}`+"\n"+
			at+`"type":"load_wait","taskId":"R7","kind":"lane","reason":"free memory 1 MB is below 4000 MB"}`+"\n"+
			at+`"type":"load_admitted","taskId":"R7","kind":"lane","waitedMs":5000,"admitted":true}`+"\n")
	_, out := runStatus(t, dir, func(int) bool { return true }, false)
	mustContain(t, out, "waiting for the machine (policy.min_free_memory_mb, policy.max_cpu_busy):\n"+
		"  R5  new lane  since 2026-12-01T15:30:00.000Z — free memory 900 MB is below 4000 MB\n"+
		"  R6/2  test  since 2026-12-01T15:30:00.000Z — CPU 97% busy is above 90%\n")
	mustNotContain(t, out, "R7")
	_, out = runStatus(t, dir, func(int) bool { return false }, false)
	mustNotContain(t, out, "waiting for the machine")
}

// recordOutputs gives the fixture's R2 a second attempt, and gate outputs in
// both.
func recordOutputs(t *testing.T, dir string) {
	t.Helper()
	data, err := os.ReadFile(statePathOf(dir))
	if err != nil {
		t.Fatal(err)
	}
	record := parseJSONObject(t, string(data))
	record["runDir"] = ".kalfa/runs/" + statusRunID
	r2 := record["tasks"].(map[string]any)["R2"].(map[string]any)
	attempt := func(n int, gates ...any) map[string]any {
		out := map[string]any{}
		for k, v := range r2["attempts"].([]any)[0].(map[string]any) {
			out[k] = v
		}
		out["attempt"], out["gates"] = n, gates
		return out
	}
	gate := func(name string, outputs, skipped []string) map[string]any {
		g := map[string]any{"name": name, "ok": true, "exitCode": 0, "output": "", "durationMs": 1}
		if outputs != nil {
			g["outputs"] = outputs
		}
		if skipped != nil {
			g["skippedOutputs"] = skipped
		}
		return g
	}
	r2["attempts"] = []any{
		attempt(1, gate("build", nil, nil), gate("screens", []string{"art/R2/1/a.png", "art/R2/1/b.png"}, nil)),
		attempt(2, gate("screens", []string{"art/R2/2/a.png"}, []string{".kalfa-shots/x.png", ".kalfa-shots/y.png"}),
			gate("video", nil, []string{"v.mp4"})),
	}
	text, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, statePathOf(dir), string(text))
}

// docs/VISUAL.md V1: every attempt's gate outputs are listed, and the ones
// over a cap; a run without any prints no such section.
func TestStatusListsGateOutputs(t *testing.T) {
	t.Parallel()
	dead := func(int) bool { return false }
	dir := statusRepo(t)
	_, out := runStatus(t, dir, dead, false)
	mustNotContain(t, out, "gate outputs")

	recordOutputs(t, dir)
	_, out = runStatus(t, dir, dead, false)
	mustContain(t, out, "\n\ngate outputs:\n"+
		"  R2/1  screens  art/R2/1/a.png\n"+
		"  R2/1  screens  art/R2/1/b.png\n"+
		"  R2/2  screens  art/R2/2/a.png\n"+
		"  R2/2  screens  2 over the cap, not kept: .kalfa-shots/x.png, .kalfa-shots/y.png\n"+
		"  R2/2  video  1 over the cap, not kept: v.mp4\n"+
		"\nfull evidence per attempt in ")

	_, text := runStatus(t, dir, dead, true)
	tasks := parseJSONObject(t, text)["tasks"].(map[string]any)
	attempts := tasks["R2"].(map[string]any)["attempts"].([]any)
	gate := attempts[1].(map[string]any)["gates"].([]any)[0].(map[string]any)
	if want := []any{"art/R2/2/a.png"}; !reflect.DeepEqual(gate["outputs"], want) {
		t.Errorf("outputs = %v, want %v", gate["outputs"], want)
	}
	if want := []any{".kalfa-shots/x.png", ".kalfa-shots/y.png"}; !reflect.DeepEqual(gate["skippedOutputs"], want) {
		t.Errorf("skippedOutputs = %v, want %v", gate["skippedOutputs"], want)
	}
}

// A live parallel run, from its state file and journal: kalfa status lists
// every lane with its worktree, the lanes waiting for a gate slot and for
// the machine, and none of it once the run is no longer live.
func TestStatusShowsTheLanesOfARunningParallelRun(t *testing.T) {
	t.Parallel()
	// The fixture is a parallel: 2 run with R1 and R5 running in lanes.
	const lane1 = `C:\work\.kalfa-worktrees\tohum\20261201-152808.tasks\R1-1`
	const lane5 = `C:\work\.kalfa-worktrees\tohum\20261201-152808.tasks\R5-1`
	dir := statusRepo(t)
	at := `{"at":"2026-12-01T12:40:00.000Z","runId":"` + statusRunID + `",`
	writeFile(t, filepath.Join(dir, ".kalfa", "journal.jsonl"),
		at+`"type":"gate_slot_wait","taskId":"R1","attempt":1,"name":"test","inUse":1,"slots":1}`+"\n"+
			at+`"type":"load_wait","taskId":"R5","kind":"lane","freeMb":900,"totalMb":16000,"minFreeMb":4000,"maxCpuBusy":0.9,"reason":"free memory 900 MB is below 4000 MB"}`+"\n"+
			// Another run's wait is not this run's.
			`{"at":"2026-12-01T12:40:00.000Z","runId":"other-run","type":"gate_slot_wait","taskId":"X9","attempt":1,"name":"test","inUse":1,"slots":1}`+"\n")

	_, out := runStatus(t, dir, func(int) bool { return true }, false)
	if !strings.HasSuffix(firstLine(out), " in progress") {
		t.Errorf("first line %q does not end in in progress", firstLine(out))
	}
	mustContain(t, out, "  running now: 2\n"+
		"    R1  "+lane1+"\n"+
		"    R5  "+lane5+"\n")
	mustContain(t, out, "1/3 done, 2 running")
	mustContain(t, out, "\nwaiting for a gate slot (policy.gate_slots):\n  R1/1  test  since 2026-12-01T12:40:00.000Z\n")
	mustContain(t, out, "\nwaiting for the machine (policy.min_free_memory_mb, policy.max_cpu_busy):\n"+
		"  R5  new lane  since 2026-12-01T12:40:00.000Z — free memory 900 MB is below 4000 MB\n")
	mustNotContain(t, out, "X9")

	// Once the slot is taken and the lane admitted, nothing is waiting.
	f, err := os.OpenFile(filepath.Join(dir, ".kalfa", "journal.jsonl"), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(at + `"type":"gate_slot_acquired","taskId":"R1","attempt":1,"name":"test","waitedMs":4000,"acquired":true}` + "\n" +
		at + `"type":"load_admitted","taskId":"R5","kind":"lane","waitedMs":5000,"admitted":true}` + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}
	_, out = runStatus(t, dir, func(int) bool { return true }, false)
	mustContain(t, out, "running now: 2")
	mustNotContain(t, out, "waiting for a gate slot")
	mustNotContain(t, out, "waiting for the machine")

	// A dead run's lanes are interrupted, not running, and wait for nothing.
	_, out = runStatus(t, dir, func(int) bool { return false }, false)
	mustContain(t, out, "  interrupted: 2\n"+
		"    R1  "+lane1+"\n"+
		"    R5  "+lane5+"\n")
	mustContain(t, out, "2 interrupted (a resume restarts them)")
	mustNotContain(t, out, "running now")
}

// A real run of a document task: its last lines, its notification and both
// forms of `kalfa status` say it was reviewed, not tested. The one fake claude
// is builder and reviewer: it writes the document and answers with a verdict.
func TestRunAndStatusOfAReviewedTask(t *testing.T) {
	const sentence = "1 task reviewed against criteria; taste and truth beyond the criteria are not verified.\n"
	base := realTempDir(t)
	hook, payloadPath := notifyHook(t)
	repo := runRepo(t, base, "agents:\n  builder: { provider: claude }\n  reviewer: { provider: claude }\n"+
		"isolation:\n  dir: "+yamlString(filepath.Join(base, "worktrees"))+"\n"+
		"notify:\n  command: "+yamlString(hook)+"\n",
		`{"version":1,"goal":"a handbook","tasks":[{"id":"T1","title":"handbook","kind":"document",`+
			`"output":"docs/ops.md","criteria":["a newcomer can follow it"]}]}`)
	answer, err := json.Marshal(map[string]any{"type": "result", "subtype": "success", "is_error": false, "total_cost_usd": 0,
		"result": `{"criteria":[{"criterion":1,"verdict":"met","saw":"clear steps","files":["docs/ops.md"]}],"findings":[]}`})
	if err != nil {
		t.Fatal(err)
	}
	fakeClaude(t, fakeClaudeScript{stdout: string(answer) + "\n", file: "docs/ops.md", text: "# Ops\n"})

	stdout, stderr, code := runProbed(repo, &stubProbe{}, "run")
	if code != 0 {
		t.Fatalf("exit %d:\n%s\n%s", code, stdout, stderr)
	}
	mustContain(t, stdout, "s\n"+sentence)
	if payload := readPayload(t, payloadPath); payload["reviewedNotTested"] != 1.0 {
		t.Errorf("payload: %v", payload)
	}

	stdout, stderr, code = runIn(t, repo, "status", "--json")
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, stderr)
	}
	task := parseJSONObject(t, stdout)["tasks"].(map[string]any)["T1"].(map[string]any)
	criteria := []any{map[string]any{"criterion": "a newcomer can follow it", "verdict": "met",
		"saw": "clear steps", "files": []any{"docs/ops.md"}}}
	if task["checked"] != "reviewed, not tested" || !reflect.DeepEqual(task["criteria"], criteria) ||
		!reflect.DeepEqual(task["products"], []any{"docs/ops.md"}) || task["kind"] != "document" {
		t.Errorf("task: %v", task)
	}

	stdout, _, _ = runIn(t, repo, "status")
	mustContain(t, stdout, "[reviewed, not tested]  handbook\n        met: a newcomer can follow it — clear steps\n        product: docs/ops.md\n")
	mustContain(t, stdout, sentence)
}

// Without such a task nothing is added, and the payload keeps its fields.
func TestRunOfABuildTaskClaimsNoReview(t *testing.T) {
	base := realTempDir(t)
	hook, payloadPath := notifyHook(t)
	repo := runRepo(t, base, worktreeConfig(base, "")+"notify:\n  command: "+yamlString(hook)+"\n", onePlan)
	builtFile(t)
	stdout, stderr, code := runIn(t, repo, "run")
	if code != 0 {
		t.Fatalf("exit %d:\n%s\n%s", code, stdout, stderr)
	}
	mustNotContain(t, stdout, "reviewed against")
	if _, has := readPayload(t, payloadPath)["reviewedNotTested"]; has {
		t.Error("the payload counts reviewed tasks")
	}
}
