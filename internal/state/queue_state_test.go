package state

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/validation"
)

// Tests for queue_state.go (src/queue/state.ts). The TypeScript exercises it
// through the queue engine in tests/queue-engine.test.ts, whose engine-level
// cases are ported with G4. These tests pin the file format, the schema's
// messages, the sort and the id choice.

// queueGolden is a queue state with every optional present, in
// QueueStateSchema's declaration order, as JSON.stringify writes it.
const queueGolden = `{
  "version": 1,
  "queueId": "20261208-140000",
  "startedAt": "2026-12-08T14:00:00.000Z",
  "baseSha": "0123456789abcdef0123456789abcdef01234567",
  "baseBranch": "main",
  "goals": [
    {
      "id": "G1",
      "goal": "First <goal> & more",
      "status": "done",
      "chainId": "20261208-140001",
      "finalBranch": "kalfa/20261208-140001",
      "endReason": "converged",
      "costUsd": 1.5,
      "startedAt": "2026-12-08T14:00:01.000Z",
      "finishedAt": "2026-12-08T14:30:00.000Z"
    },
    {
      "id": "G2",
      "goal": "Second",
      "status": "running"
    }
  ],
  "initialPlan": {
    "chainId": "20261208-135900",
    "finalBranch": "kalfa/20261208-135900",
    "endReason": "converged",
    "costUsd": 0.5
  },
  "current": {
    "goalId": "G2",
    "phase": "running",
    "chainId": "20261208-143001",
    "planCommit": "fedcba",
    "planCostUsd": 0.25,
    "planWorktree": {
      "path": "/work/plan-G2",
      "token": "nonce"
    }
  },
  "costUsd": 2.25,
  "maxGoals": 3,
  "maxCostUsd": 10,
  "endReason": "cost",
  "lastStop": {
    "reason": "interrupted",
    "detail": "SIGINT"
  },
  "finishedAt": "2026-12-08T15:00:00.000Z",
  "finalBranch": "kalfa/20261208-143001"
}
`

func writeQueueStateFile(t *testing.T, cwd, name, text string) string {
	t.Helper()
	dir := QueueDir(cwd)
	if err := os.MkdirAll(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestQueueStateRoundTrip(t *testing.T) {
	t.Run("a saved queue state reads back and re-saves byte-identically", func(t *testing.T) {
		cwd := t.TempDir()
		path := writeQueueStateFile(t, cwd, "20261208-140000.json", queueGolden)
		queues, err := ReadQueues(cwd)
		if err != nil {
			t.Fatal(err)
		}
		if len(queues) != 1 {
			t.Fatalf("ReadQueues found %d, want 1", len(queues))
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := SaveQueueState(cwd, queues[0]); err != nil {
			t.Fatal(err)
		}
		if got := readText(t, path); got != queueGolden {
			t.Fatalf("re-saved queue state differs:\n%s", got)
		}
		// SaveQueueState makes the state dir invisible to git.
		if _, err := os.Stat(filepath.Join(cwd, StateDir, ".gitignore")); err != nil {
			t.Fatalf("state dir has no .gitignore: %v", err)
		}
	})

	t.Run("unknown keys are dropped at every level, as a non-strict zod object strips them", func(t *testing.T) {
		cwd := t.TempDir()
		var doc map[string]any
		if err := json.Unmarshal([]byte(queueGolden), &doc); err != nil {
			t.Fatal(err)
		}
		doc["futureKey"] = 1
		doc["initialPlan"].(map[string]any)["futureKey"] = 2
		doc["current"].(map[string]any)["futureKey"] = 3
		doc["current"].(map[string]any)["planWorktree"].(map[string]any)["futureKey"] = 4
		doc["lastStop"].(map[string]any)["futureKey"] = 5
		text, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		path := writeQueueStateFile(t, cwd, "20261208-140000.json", string(text))
		queues, err := ReadQueues(cwd)
		if err != nil {
			t.Fatal(err)
		}
		if err := SaveQueueState(cwd, queues[0]); err != nil {
			t.Fatal(err)
		}
		if got := readText(t, path); got != queueGolden {
			t.Fatalf("saved queue state kept an unknown key:\n%s", got)
		}
	})

	t.Run("a minimal state writes no absent optional and an empty goal list", func(t *testing.T) {
		cwd := t.TempDir()
		state := QueueState{Version: 1, QueueID: "20261208-140000", StartedAt: "s", BaseSha: "b", BaseBranch: "main"}
		if err := SaveQueueState(cwd, state); err != nil {
			t.Fatal(err)
		}
		want := "{\n  \"version\": 1,\n  \"queueId\": \"20261208-140000\",\n  \"startedAt\": \"s\",\n" +
			"  \"baseSha\": \"b\",\n  \"baseBranch\": \"main\",\n  \"goals\": [],\n  \"costUsd\": 0\n}\n"
		if got := readText(t, filepath.Join(QueueDir(cwd), "20261208-140000.json")); got != want {
			t.Fatalf("got:\n%s", got)
		}
	})
}

func TestSaveQueueStateRefusesAnInvalidState(t *testing.T) {
	cwd := t.TempDir()
	zero := 0
	state := QueueState{Version: 1, QueueID: "2026-1208", StartedAt: "s", BaseSha: "b", BaseBranch: "m", CostUsd: -1, MaxGoals: &zero}
	err := SaveQueueState(cwd, state)
	if err == nil {
		t.Fatal("SaveQueueState accepted an invalid state")
	}
	for _, want := range []string{"queueId: Invalid", "costUsd: Number must be greater than or equal to 0", "maxGoals: Number must be greater than 0"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q:\n%v", want, err)
		}
	}
	if _, err := os.Stat(QueueDir(cwd)); !os.IsNotExist(err) {
		t.Fatalf("queue dir exists after a refused save: %v", err)
	}
}

func TestParseQueueStateMessages(t *testing.T) {
	parse := func(t *testing.T, text string) []string {
		t.Helper()
		doc, err := decodeNumbers([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		_, issues := ParseQueueState(doc)
		var out []string
		for _, line := range strings.Split(validation.FormatValidationErrors(issues), "\n") {
			if line != "" {
				out = append(out, line)
			}
		}
		return out
	}
	base := `"version":1,"queueId":"20261208-140000","startedAt":"s","baseSha":"b","baseBranch":"m","goals":[],"costUsd":0`
	cases := []struct {
		name string
		text string
		want []string
	}{
		{"an empty object reports every required field in schema order", `{}`, []string{
			"version: Invalid literal value, expected 1",
			"queueId: Required", "startedAt: Required", "baseSha: Required", "baseBranch: Required",
			"goals: Required", "costUsd: Required",
		}},
		{"a non-object is an invalid type", `[]`, []string{"(root): Expected object, received array"}},
		{"a queueId that is not a run id fails the regex with zod's default message", `{` + strings.Replace(base, `"20261208-140000"`, `"q1"`, 1) + `}`, []string{"queueId: Invalid"}},
		{"a numeric queueId is an invalid type", `{` + strings.Replace(base, `"20261208-140000"`, `5`, 1) + `}`, []string{"queueId: Expected string, received number"}},
		{"maxGoals must be a positive integer", `{` + base + `,"maxGoals":-1.5}`, []string{
			"maxGoals: Expected integer, received float", "maxGoals: Number must be greater than 0",
		}},
		{"costs must not be negative", `{` + base + `,"maxCostUsd":-1,"initialPlan":{"chainId":"c","endReason":"e","costUsd":-2}}`, []string{
			"initialPlan.costUsd: Number must be greater than or equal to 0",
			"maxCostUsd: Number must be greater than or equal to 0",
		}},
		{"current checks its phase and its planning worktree", `{` + base + `,"current":{"goalId":"G1","phase":"done","planCostUsd":"x","planWorktree":{"path":"p"}}}`, []string{
			"current.phase: Invalid enum value. Expected 'planning' | 'running', received 'done'",
			"current.planCostUsd: Expected number, received string",
			"current.planWorktree.token: Required",
		}},
		{"endReason and lastStop.reason are enums", `{` + base + `,"endReason":"done","lastStop":{"reason":"crash","detail":"d"}}`, []string{
			"endReason: Invalid enum value. Expected 'no_pending' | 'max_goals' | 'cost' | 'blocked' | 'abandoned', received 'done'",
			"lastStop.reason: Invalid enum value. Expected 'provider_unavailable' | 'interrupted', received 'crash'",
		}},
		{"goals use the goal schema, which is strict", `{` + strings.Replace(base, `"goals":[]`, `"goals":[{"id":"X1","goal":"g","status":"pending","extra":1}]`, 1) + `}`, []string{
			"goals.0.id: must be G followed by a number from 1, e.g. G1",
			"goals.0: Unrecognized key(s) in object: 'extra'",
		}},
		{"goals do not get the queue file's refinements", `{` + strings.Replace(base, `"goals":[]`, `"goals":[{"id":"G1","goal":"g","status":"failed"},{"id":"G1","goal":"h","status":"pending"}]`, 1) + `}`, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := parse(t, c.text)
			if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
				t.Fatalf("issues:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(c.want, "\n"))
			}
		})
	}
}

func minimalQueue(id, startedAt string) string {
	return `{"version":1,"queueId":"` + id + `","startedAt":"` + startedAt + `","baseSha":"b","baseBranch":"m","goals":[],"costUsd":0}`
}

func TestReadQueues(t *testing.T) {
	t.Run("a missing directory has no queues", func(t *testing.T) {
		queues, err := ReadQueues(t.TempDir())
		if err != nil || len(queues) != 0 {
			t.Fatalf("ReadQueues = %v, %v", queues, err)
		}
	})

	t.Run("reads only <run id>.json files, newest first by startedAt then queueId", func(t *testing.T) {
		cwd := t.TempDir()
		writeQueueStateFile(t, cwd, "20261208-100000.json", minimalQueue("20261208-100000", "2026-12-08T10:00:00.000Z"))
		writeQueueStateFile(t, cwd, "20261208-110000.json", minimalQueue("20261208-110000", "2026-12-08T11:00:00.000Z"))
		writeQueueStateFile(t, cwd, "20261208-090000.json", minimalQueue("20261208-090000", "2026-12-08T12:00:00.000Z"))
		writeQueueStateFile(t, cwd, "20261208-090001.json", minimalQueue("20261208-090001", "2026-12-08T12:00:00.000Z"))
		writeQueueStateFile(t, cwd, "notes.json", "not read")
		writeQueueStateFile(t, cwd, "20261208-100000.json.1a2b.tmp", "not read")
		queues, err := ReadQueues(cwd)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, q := range queues {
			ids = append(ids, q.QueueID)
		}
		want := "20261208-090001 20261208-090000 20261208-110000 20261208-100000"
		if got := strings.Join(ids, " "); got != want {
			t.Fatalf("order = %s, want %s", got, want)
		}
	})

	t.Run("refuses a file that does not validate, naming its path", func(t *testing.T) {
		cwd := t.TempDir()
		writeQueueStateFile(t, cwd, "20261208-100000.json", minimalQueue("20261208-100000", "a"))
		path := writeQueueStateFile(t, cwd, "20261208-110000.json", `{"version":2}`)
		if _, err := ReadQueues(cwd); err == nil || err.Error() != "invalid queue state at "+path {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("refuses a file whose queueId is not its name, naming its path", func(t *testing.T) {
		cwd := t.TempDir()
		path := writeQueueStateFile(t, cwd, "20261208-100000.json", minimalQueue("20261208-100001", "a"))
		if _, err := ReadQueues(cwd); err == nil || err.Error() != "invalid queue state at "+path {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("returns the decoder's error for a file that is not JSON", func(t *testing.T) {
		cwd := t.TempDir()
		writeQueueStateFile(t, cwd, "20261208-100000.json", "{oops")
		_, err := ReadQueues(cwd)
		var syntax *json.SyntaxError
		if !errors.As(err, &syntax) {
			t.Fatalf("err = %T %v, want *json.SyntaxError", err, err)
		}
	})
}

func TestNewQueueId(t *testing.T) {
	cwd := t.TempDir()
	now := time.Date(2026, 12, 8, 14, 0, 0, 0, time.Local)
	if got, want := NewQueueId(cwd, now), MakeRunId(now); got != want {
		t.Fatalf("NewQueueId with no queues = %s, want %s", got, want)
	}
	for _, offset := range []time.Duration{0, time.Second} {
		id := MakeRunId(now.Add(offset))
		writeQueueStateFile(t, cwd, id+".json", minimalQueue(id, "a"))
	}
	if got, want := NewQueueId(cwd, now), MakeRunId(now.Add(2*time.Second)); got != want {
		t.Fatalf("NewQueueId = %s, want %s (the next free second)", got, want)
	}
}
