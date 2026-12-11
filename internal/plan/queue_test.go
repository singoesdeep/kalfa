package plan

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/validation"
)

// decodeQueue turns JSON text into ParseQueue's input as ReadQueue does.
func decodeQueue(t *testing.T, text string) any {
	t.Helper()
	v, err := decodeJSONNumbers([]byte(text))
	if err != nil {
		t.Fatalf("bad test JSON: %v", err)
	}
	return v
}

// queueIssues parses {version: 1, goals} and returns the issue lines.
func queueIssues(t *testing.T, goals ...string) string {
	t.Helper()
	_, issues := ParseQueue(decodeQueue(t, `{"version":1,"goals":[`+strings.Join(goals, ",")+`]}`))
	return validation.FormatValidationErrors(issues)
}

const minimalGoal = `{"id":"G1","goal":"Do it","status":"pending"}`

// goalWith is minimalGoal with key set to the JSON value.
func goalWith(key, value string) string {
	var obj map[string]json.RawMessage
	_ = json.Unmarshal([]byte(minimalGoal), &obj)
	obj[key] = json.RawMessage(value)
	b, _ := json.Marshal(obj)
	return string(b)
}

func strp(s string) *string { return &s }

// Ported from describe('QueueSchema') in tests/queue-file.test.ts, with the
// exact messages asserted where the TypeScript only checks success.
func TestQueueSchema(t *testing.T) {
	ok := func(goals ...string) bool {
		_, issues := ParseQueue(decodeQueue(t, `{"version":1,"goals":[`+strings.Join(goals, ",")+`]}`))
		return issues == nil
	}

	t.Run("accepts a minimal and a fully recorded queue", func(t *testing.T) {
		if !ok() {
			t.Error("empty queue rejected")
		}
		full := `{"id":"G12","goal":"Next","spec":"docs/GC.md","status":"failed","chainId":"c","finalBranch":"kalfa/x",` +
			`"endReason":"error","costUsd":0,"startedAt":"a","finishedAt":"b","reason":"plan invalid"}`
		q, issues := ParseQueue(decodeQueue(t, `{"version":1,"goals":[`+minimalGoal+`,`+full+`]}`))
		if issues != nil {
			t.Fatalf("issues: %v", issues)
		}
		zero := 0.0
		want := Queue{Version: 1, Goals: []Goal{
			{ID: "G1", Goal: "Do it", Status: GoalPending},
			{ID: "G12", Goal: "Next", Spec: strp("docs/GC.md"), Status: GoalFailed, ChainID: strp("c"),
				FinalBranch: strp("kalfa/x"), EndReason: strp("error"), CostUSD: &zero, StartedAt: strp("a"),
				FinishedAt: strp("b"), Reason: strp("plan invalid")},
		}}
		if !reflect.DeepEqual(q, want) {
			t.Errorf("got %+v, want %+v", q, want)
		}
	})

	t.Run("rejects bad ids, duplicate ids, unknown statuses and unknown keys", func(t *testing.T) {
		for _, id := range []string{"G0", "G01", "g1", "1", "G", "G1a"} {
			if got, want := queueIssues(t, goalWith("id", strconv.Quote(id))), "goals.0.id: "+goalIDMessage; got != want {
				t.Errorf("id %q: got %q, want %q", id, got, want)
			}
		}
		if got, want := queueIssues(t, minimalGoal, goalWith("goal", `"again"`)), "goals.1.id: duplicate goal id G1"; got != want {
			t.Errorf("duplicate: got %q, want %q", got, want)
		}
		if got, want := queueIssues(t, goalWith("status", `"paused"`)),
			"goals.0.status: Invalid enum value. Expected 'pending' | 'running' | 'done' | 'failed' | 'skipped', received 'paused'"; got != want {
			t.Errorf("status: got %q, want %q", got, want)
		}
		if got, want := queueIssues(t, goalWith("extra", `true`)), "goals.0: Unrecognized key(s) in object: 'extra'"; got != want {
			t.Errorf("extra key: got %q, want %q", got, want)
		}
		_, issues := ParseQueue(decodeQueue(t, `{"version":2,"goals":[]}`))
		if got, want := validation.FormatValidationErrors(issues), "version: Invalid literal value, expected 1"; got != want {
			t.Errorf("version: got %q, want %q", got, want)
		}
		_, issues = ParseQueue(decodeQueue(t, `{"version":1,"goals":[],"more":1}`))
		if got, want := validation.FormatValidationErrors(issues), "(root): Unrecognized key(s) in object: 'more'"; got != want {
			t.Errorf("root key: got %q, want %q", got, want)
		}
	})

	t.Run("rejects a failed goal without a reason, an empty goal, a negative cost", func(t *testing.T) {
		if got, want := queueIssues(t, goalWith("status", `"failed"`)), "goals.0.reason: a failed goal needs a reason"; got != want {
			t.Errorf("failed: got %q, want %q", got, want)
		}
		failedEmpty := `{"id":"G1","goal":"x","status":"failed","reason":""}`
		if got, want := queueIssues(t, failedEmpty), "goals.0.reason: a failed goal needs a reason"; got != want {
			t.Errorf("empty reason: got %q, want %q", got, want)
		}
		if got, want := queueIssues(t, goalWith("goal", `""`)), "goals.0.goal: must not be empty"; got != want {
			t.Errorf("empty goal: got %q, want %q", got, want)
		}
		if got, want := queueIssues(t, goalWith("costUsd", `-1`)), "goals.0.costUsd: Number must be greater than or equal to 0"; got != want {
			t.Errorf("negative cost: got %q, want %q", got, want)
		}
	})

	t.Run("rejects a spec that is empty, absolute or climbs out with ..", func(t *testing.T) {
		if got, want := queueIssues(t, goalWith("spec", `""`)), "goals.0.spec: must not be empty"; got != want {
			t.Errorf("empty spec: got %q, want %q", got, want)
		}
		for _, spec := range []string{"/etc/passwd", `C:\x.md`, `\\server\share\x.md`, "../x.md", "docs/../../x.md", `docs\..\x.md`} {
			b, _ := json.Marshal(spec)
			if got, want := queueIssues(t, goalWith("spec", string(b))), "goals.0.spec: "+repoRelativeText; got != want {
				t.Errorf("spec %q: got %q, want %q", spec, got, want)
			}
		}
		if !ok(goalWith("spec", `"docs/..x.md"`)) {
			t.Error("docs/..x.md rejected")
		}
	})

	// The schema half of 'refuses a --spec with a Windows drive letter as not
	// repository-relative, in the CLI and the schema'. The CLI half is G5.
	t.Run("refuses a --spec with a Windows drive letter as not repository-relative, in the CLI and the schema", func(t *testing.T) {
		for _, spec := range []string{"D:spec.md", "c:spec.md"} {
			if got, want := queueIssues(t, goalWith("spec", strconv.Quote(spec))), "goals.0.spec: "+repoRelativeText; got != want {
				t.Errorf("spec %q: got %q, want %q", spec, got, want)
			}
		}
	})

	// The schema half of 'refuses a cost that overflows to infinity, leaving
	// the file byte-identical'. The CLI half is G5.
	t.Run("refuses a cost that overflows to infinity, leaving the file byte-identical", func(t *testing.T) {
		_, issues := ParseQueue(decodeQueue(t, `{ "version": 1, "goals": [ { "id": "G1", "goal": "a", "status": "done", "costUsd": 1e309 } ] }`))
		if got, want := validation.FormatValidationErrors(issues), "goals.0.costUsd: Number must be finite"; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
		_, issues = ParseQueue(decodeQueue(t, `{"version":1,"goals":[{"id":"G1","goal":"a","status":"done","costUsd":-1e309}]}`))
		if got, want := validation.FormatValidationErrors(issues),
			"goals.0.costUsd: Number must be finite\ngoals.0.costUsd: Number must be greater than or equal to 0"; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})

	t.Run("refinements still run over dirty goals and are skipped when a goal aborts", func(t *testing.T) {
		bad := `{"id":"X","goal":"x","status":"pending"}`
		if got, want := queueIssues(t, bad, bad),
			"goals.0.id: "+goalIDMessage+"\ngoals.1.id: "+goalIDMessage+"\ngoals.1.id: duplicate goal id X"; got != want {
			t.Errorf("dirty: got %q, want %q", got, want)
		}
		if got := queueIssues(t, minimalGoal, minimalGoal, goalWith("status", `"paused"`)); strings.Contains(got, "duplicate") {
			t.Errorf("refine ran over an aborted queue: %q", got)
		}
		failedExtra := `{"id":"G1","goal":"x","status":"failed","extra":1}`
		if got, want := queueIssues(t, failedExtra),
			"goals.0: Unrecognized key(s) in object: 'extra'\ngoals.0.reason: a failed goal needs a reason"; got != want {
			t.Errorf("strict and refine: got %q, want %q", got, want)
		}
	})
}

func TestIsRepoRelativePath(t *testing.T) {
	for path, want := range map[string]bool{
		"docs/GC.md": true, "docs/..x.md": true, "a..b": true, "": true, "xy:z": true, "1:x": true, "x:y": false,
		"/etc/passwd": false, `\x`: false, `\\server\share`: false, "//server/share": false,
		`C:\x`: false, "C:/x": false, "c:x": false, "Z:": false,
		"..": false, "a/..": false, `a\..\b`: false, "a/../b": false,
	} {
		if got := IsRepoRelativePath(path); got != want {
			t.Errorf("IsRepoRelativePath(%q) = %v, want %v", path, got, want)
		}
	}
}

// Ported from describe('queue file') in tests/queue-file.test.ts.
func TestQueueFile(t *testing.T) {
	t.Run("reads a missing file as an empty queue and numbers goals from G1", func(t *testing.T) {
		empty, err := ReadQueue(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(empty, Queue{Version: 1, Goals: []Goal{}}) {
			t.Errorf("got %+v", empty)
		}
		if got := NextGoalId(empty); got != "G1" {
			t.Errorf("NextGoalId(empty) = %q", got)
		}
		q := Queue{Version: 1, Goals: []Goal{{ID: "G7", Goal: "x", Status: GoalDone}, {ID: "G3", Goal: "y", Status: GoalPending}}}
		if got := NextGoalId(q); got != "G8" {
			t.Errorf("NextGoalId = %q, want G8", got)
		}
	})

	t.Run("writes two-space JSON with a trailing newline and leaves no temp file", func(t *testing.T) {
		cwd := t.TempDir()
		queue := Queue{Version: 1, Goals: []Goal{{ID: "G1", Goal: "x", Status: GoalPending}}}
		if err := WriteQueue(cwd, queue); err != nil {
			t.Fatal(err)
		}
		text, err := os.ReadFile(filepath.Join(cwd, QueueFile))
		if err != nil {
			t.Fatal(err)
		}
		want := "{\n  \"version\": 1,\n  \"goals\": [\n    {\n      \"id\": \"G1\",\n      \"goal\": \"x\",\n      \"status\": \"pending\"\n    }\n  ]\n}\n"
		if string(text) != want {
			t.Errorf("got %q, want %q", text, want)
		}
		back, err := ReadQueue(cwd)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(back, queue) {
			t.Errorf("read back %+v", back)
		}
		if _, err := os.Stat(filepath.Join(cwd, QueueFile+"."+strconv.Itoa(os.Getpid())+".tmp")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("temp file left: %v", err)
		}
		matches, _ := filepath.Glob(filepath.Join(cwd, QueueFile+".*.tmp"))
		if len(matches) != 0 {
			t.Errorf("temp files left: %v", matches)
		}
	})

	t.Run("throws QueueFileError naming the path and every problem", func(t *testing.T) {
		cwd := t.TempDir()
		path := filepath.Join(cwd, QueueFile)
		if err := os.WriteFile(path, []byte(`{"version":1,"goals":[{"id":"X","goal":"x","status":"paused"}]}`), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := ReadQueue(cwd)
		var qerr *QueueFileError
		if !errors.As(err, &qerr) {
			t.Fatalf("got %v, want *QueueFileError", err)
		}
		if !strings.Contains(qerr.Message, QueuePath(cwd)) || qerr.Path != QueuePath(cwd) {
			t.Errorf("message %q does not name %s", qerr.Message, QueuePath(cwd))
		}
		for _, re := range []string{`(?m)^goals\.0\.id: `, `(?m)^goals\.0\.status: `} {
			if !regexp.MustCompile(re).MatchString(qerr.Message) {
				t.Errorf("message %q does not match %s", qerr.Message, re)
			}
		}
		want := QueuePath(cwd) + " is not a valid queue file:\ngoals.0.id: " + goalIDMessage +
			"\ngoals.0.status: Invalid enum value. Expected 'pending' | 'running' | 'done' | 'failed' | 'skipped', received 'paused'"
		if qerr.Message != want {
			t.Errorf("got %q, want %q", qerr.Message, want)
		}
	})

	t.Run("refuses bad JSON with its path", func(t *testing.T) {
		cwd := t.TempDir()
		for _, text := range []string{`{ "version": 1, "goals": [ `, `{"version":1,"goals":[]} x`} {
			if err := os.WriteFile(filepath.Join(cwd, QueueFile), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := ReadQueue(cwd)
			var qerr *QueueFileError
			if !errors.As(err, &qerr) || !strings.HasPrefix(qerr.Message, QueuePath(cwd)+" is not valid JSON: ") {
				t.Errorf("%q: got %v", text, err)
			}
		}
	})

	t.Run("reports a read error other than a missing file", func(t *testing.T) {
		cwd := t.TempDir()
		// A directory where the file should be cannot be read.
		if err := os.Mkdir(filepath.Join(cwd, QueueFile), 0o755); err != nil {
			t.Fatal(err)
		}
		_, err := ReadQueue(cwd)
		var qerr *QueueFileError
		if !errors.As(err, &qerr) || !strings.HasPrefix(qerr.Message, "cannot read "+QueuePath(cwd)+": ") {
			t.Errorf("got %v", err)
		}
	})

	// Review finding 20261208-214933 T8: zod's z.number() refuses NaN as a
	// type error before .finite() runs; Go reported "Number must be finite".
	t.Run("refuses a NaN cost as zod's z.number() does, and writes nothing", func(t *testing.T) {
		cwd := t.TempDir()
		cost := math.NaN()
		err := WriteQueue(cwd, Queue{Version: 1, Goals: []Goal{{ID: "G1", Goal: "x", Status: GoalDone, CostUSD: &cost}}})
		want := "refusing to write an invalid queue to " + QueuePath(cwd) + ":\ngoals.0.costUsd: Expected number, received nan"
		if err == nil || err.Error() != want {
			t.Errorf("got %v, want %q", err, want)
		}
		entries, _ := os.ReadDir(cwd)
		if len(entries) != 0 {
			t.Errorf("wrote %v", entries)
		}
	})

	t.Run("refuses to write an invalid queue and writes nothing", func(t *testing.T) {
		cwd := t.TempDir()
		err := WriteQueue(cwd, Queue{Version: 1, Goals: []Goal{{ID: "G1", Goal: "x", Status: GoalFailed}}})
		if err == nil || !strings.Contains(err.Error(), "goals.0.reason: a failed goal needs a reason") {
			t.Errorf("got %v", err)
		}
		entries, _ := os.ReadDir(cwd)
		if len(entries) != 0 {
			t.Errorf("wrote %v", entries)
		}
	})

	t.Run("writes optional fields in schema order and numbers as JavaScript does", func(t *testing.T) {
		cwd := t.TempDir()
		cost := 1e21
		queue := Queue{Version: 1, Goals: []Goal{{ID: "G1", Goal: "a<b>&\u2028", Status: GoalDone, Reason: strp("r"),
			StartedAt: strp("s"), CostUSD: &cost, ChainID: strp("")}}}
		if err := WriteQueue(cwd, queue); err != nil {
			t.Fatal(err)
		}
		text, _ := os.ReadFile(filepath.Join(cwd, QueueFile))
		want := "{\n  \"version\": 1,\n  \"goals\": [\n    {\n      \"id\": \"G1\",\n      \"goal\": \"a<b>&\u2028\",\n" +
			"      \"status\": \"done\",\n      \"chainId\": \"\",\n      \"costUsd\": 1e+21,\n      \"startedAt\": \"s\",\n" +
			"      \"reason\": \"r\"\n    }\n  ]\n}\n"
		if string(text) != want {
			t.Errorf("got %q, want %q", text, want)
		}
	})

	// The NextGoalId half of 'add appends after a goal id above
	// Number.MAX_SAFE_INTEGER'. The `kalfa queue add` half is G5.
	t.Run("add appends after a goal id above Number.MAX_SAFE_INTEGER", func(t *testing.T) {
		for _, c := range []struct {
			ids  []string
			want string
		}{
			{[]string{"G9007199254740992"}, "G9007199254740993"},
			{[]string{"G9007199254740992", "G9007199254740993"}, "G9007199254740994"},
			{[]string{"G99999999999999999999", "G100000000000000000001"}, "G100000000000000000002"},
		} {
			q := Queue{Version: 1}
			for _, id := range c.ids {
				q.Goals = append(q.Goals, Goal{ID: id, Goal: "a", Status: GoalPending})
			}
			if got := NextGoalId(q); got != c.want {
				t.Errorf("NextGoalId(%v) = %q, want %q", c.ids, got, c.want)
			}
		}
	})

	// The remaining cases of describe('kalfa queue') drive the CLI and the
	// queue lock, which are G5 and G4:
	//   - lists its four subcommands in --help
	//   - add, list, remove and skip round-trip the file outside a git repository
	//   - list shows chain, branch and cost when present, and --json matches the file
	//   - refuses a --spec that is not an existing file in the checkout
	//   - refuses to remove or skip a goal that is not pending, leaving the file byte-identical
	//   - refuses an unknown id naming it, leaving the file byte-identical
	//   - describe('queue lock'), all three cases
	//   - refuses a --spec reached through a link that leads outside the checkout
	//   - list prints a goal with line breaks on one line, escaped, and --json keeps the original text
	//   - refuses a malformed file (%s) with its path and never rewrites it
}
