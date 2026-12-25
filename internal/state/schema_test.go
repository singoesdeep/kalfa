package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/types"
)

// Ports the cases of tests/state-schema.test.ts that exercise parsing,
// migration or readStateFile directly. Every case under "state this build
// cannot read" is here; the ones that go through StateStore or readRunRecord
// in TypeScript drive ReadStateFile instead, which is what those wrap, and
// the store half of them comes with the store.
//
// Not ported here, because they construct a StateStore; store_test.go ports
// them:
//   - the costEstimated field: "round-trips through the store without a migration"
//   - reading state written by an older kalfa: "resumes the old run without
//     repeating the task it already finished", "writes the migrated record
//     back, stamped", "keeps a timestamped backup of the pre-migration file",
//     "does not migrate again on the next open"
//   - v1 -> v2: replanning: "keeps a .v1. backup when a v1 run is resumed",
//     "round-trips a replanned run: history, active revision and planner spend"
//   - where a run worked: "round-trips the worktree, base branch and setup marker"
//
// Every case of "doctor reports state compatibility before a resume spends
// anything" belongs to internal/doctor (G4), which ports runDoctor.
//
// Upgrading Kalfa must not cost the user a run.

// legacyState is state exactly as Kalfa 0.1.0 wrote it: no version stamp.
func legacyState() map[string]any {
	return map[string]any{
		"runId":      "20260816-031500",
		"startedAt":  "2026-08-16T03:15:00.000Z",
		"planPath":   "kalfa.plan.json",
		"branch":     "kalfa/20260816-031500",
		"baseCommit": "abc1234",
		"tasks": map[string]any{
			"T1": map[string]any{
				"id":     "T1",
				"status": "done",
				"attempts": []any{
					map[string]any{
						"attempt":       1.0,
						"agentCostUsd":  0.4,
						"reviewCostUsd": 0.1,
						"durationMs":    1000.0,
						"gates": []any{
							map[string]any{"name": "typecheck", "ok": true, "exitCode": 0.0, "output": "", "durationMs": 5.0},
						},
						"reviewFindings":   0.0,
						"blockingFindings": 0.0,
						"outcome":          "passed",
					},
				},
				"commit":     "deadbee",
				"costUsd":    0.5,
				"durationMs": 1000.0,
			},
			"T5": map[string]any{
				"id":             "T5",
				"status":         "blocked",
				"attempts":       []any{},
				"reason":         "reviewer held the line",
				"stashRef":       "stash@{0}",
				"protectedPaths": []any{"tests/limiter.test.ts"},
				"costUsd":        0.25,
				"durationMs":     900.0,
			},
		},
	}
}

func with(base map[string]any, kv ...any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	for i := 0; i < len(kv); i += 2 {
		out[kv[i].(string)] = kv[i+1]
	}
	return out
}

func writeState(t *testing.T, dir string, value any) string {
	t.Helper()
	path := filepath.Join(dir, ".kalfa", "state.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		t.Fatal(err)
	}
	b, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, string(b))
	return path
}

func mustRead(t *testing.T, path string) *LoadedState {
	t.Helper()
	loaded, err := ReadStateFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded == nil {
		t.Fatal("ReadStateFile returned nil")
	}
	return loaded
}

func stateError(t *testing.T, err error) *StateError {
	t.Helper()
	se, ok := err.(*StateError)
	if !ok {
		t.Fatalf("error %v (%T) is not a *StateError", err, err)
	}
	return se
}

func task(t *testing.T, r RunRecord, id string) *TaskRecord {
	t.Helper()
	rec, ok := r.Tasks.Get(id)
	if !ok {
		t.Fatalf("no task %s", id)
	}
	return rec
}

// costEstimated arrived after v1 shipped. It is optional and additive, so it
// needs no version bump.
func TestCostEstimatedField(t *testing.T) {
	current := func() map[string]any {
		return with(legacyState(), "schemaVersion", float64(StateSchemaVersion), "replans", []any{})
	}

	t.Run("is absent from state written before it existed, and that still loads", func(t *testing.T) {
		loaded := mustRead(t, writeState(t, t.TempDir(), current()))
		if loaded.Migrated {
			t.Error("Migrated = true")
		}
		if loaded.Record.CostEstimated != nil {
			t.Errorf("CostEstimated = %v, want nil", *loaded.Record.CostEstimated)
		}
	})
}

func TestReadingOlderState(t *testing.T) {
	t.Run("migrates an unstamped 0.1.0 record instead of rejecting it", func(t *testing.T) {
		loaded := mustRead(t, writeState(t, t.TempDir(), legacyState()))

		if loaded.DiskVersion != 0 {
			t.Errorf("DiskVersion = %d", loaded.DiskVersion)
		}
		if !loaded.Migrated {
			t.Error("Migrated = false")
		}
		if loaded.Record.SchemaVersion != StateSchemaVersion {
			t.Errorf("SchemaVersion = %d", loaded.Record.SchemaVersion)
		}
		if loaded.Record.RunID != "20260816-031500" {
			t.Errorf("RunID = %q", loaded.Record.RunID)
		}
	})

	t.Run("keeps every task, cost, commit and stash ref the old run recorded", func(t *testing.T) {
		record := mustRead(t, writeState(t, t.TempDir(), legacyState())).Record

		t1, t5 := task(t, record, "T1"), task(t, record, "T5")
		if t1.Status != TaskDone {
			t.Errorf("T1 status = %q", t1.Status)
		}
		if t1.Commit == nil || *t1.Commit != "deadbee" {
			t.Errorf("T1 commit = %v", t1.Commit)
		}
		if t1.Attempts[0].Gates[0].Name != "typecheck" {
			t.Errorf("T1 gate = %q", t1.Attempts[0].Gates[0].Name)
		}
		if t5.StashRef == nil || *t5.StashRef != "stash@{0}" {
			t.Errorf("T5 stashRef = %v", t5.StashRef)
		}
		if !reflect.DeepEqual(t5.ProtectedPaths, []string{"tests/limiter.test.ts"}) {
			t.Errorf("T5 protectedPaths = %q", t5.ProtectedPaths)
		}
		if record.BaseCommit == nil || *record.BaseCommit != "abc1234" {
			t.Errorf("baseCommit = %v", record.BaseCommit)
		}
	})

	t.Run("is idempotent: migrating an already-current record changes nothing", func(t *testing.T) {
		current := with(legacyState(), "schemaVersion", float64(StateSchemaVersion))
		first, err := ParseState(current, "state.json")
		if err != nil {
			t.Fatal(err)
		}
		// parseState(first.record) in TypeScript: a Go record is encoded and
		// decoded back into a JSON value before it is parsed.
		second, err := ParseState(first.Record, "state.json")
		if err != nil {
			t.Fatal(err)
		}

		if first.Migrated {
			t.Error("Migrated = true")
		}
		if !reflect.DeepEqual(second.Record, first.Record) {
			t.Errorf("second parse differs:\n%+v\n%+v", second.Record, first.Record)
		}
	})

	t.Run("preserves fields it does not know about rather than stripping them", func(t *testing.T) {
		// A patch release that adds a field must not have it deleted by the
		// first older reader that touches the file.
		path := writeState(t, t.TempDir(), with(legacyState(), "somethingNewer", map[string]any{"keep": "me"}))
		record := mustRead(t, path).Record

		if got, _ := record.Extra.Get("somethingNewer"); !reflect.DeepEqual(got, map[string]any{"keep": "me"}) {
			t.Errorf("somethingNewer = %v", got)
		}
		// ...and it is written back.
		b, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), `"somethingNewer":{"keep":"me"}`) {
			t.Errorf("marshalled record lost it: %s", b)
		}
	})
}

func TestV1ToV2Replanning(t *testing.T) {
	t.Run("migrates a v1 record to an empty replan history and no active revision", func(t *testing.T) {
		loaded := mustRead(t, writeState(t, t.TempDir(), with(legacyState(), "schemaVersion", 1.0)))

		if loaded.DiskVersion != 1 {
			t.Errorf("DiskVersion = %d", loaded.DiskVersion)
		}
		if !loaded.Migrated {
			t.Error("Migrated = false")
		}
		if loaded.Record.SchemaVersion != 2 {
			t.Errorf("SchemaVersion = %d", loaded.Record.SchemaVersion)
		}
		if loaded.Record.Replans == nil || len(loaded.Record.Replans) != 0 {
			t.Errorf("Replans = %#v, want []", loaded.Record.Replans)
		}
		if loaded.Record.ActivePlan != nil {
			t.Errorf("ActivePlan = %+v", loaded.Record.ActivePlan)
		}
		if c := task(t, loaded.Record, "T1").Commit; c == nil || *c != "deadbee" {
			t.Errorf("T1 commit = %v", c)
		}
	})
}

func TestWhereARunWorked(t *testing.T) {
	// Optional fields, no version bump: a record without them is an in-place
	// run, which is exactly what every record before worktree isolation is.
	t.Run("reads an older record as an in-place run", func(t *testing.T) {
		loaded := mustRead(t, writeState(t, t.TempDir(), with(legacyState(), "schemaVersion", float64(StateSchemaVersion))))

		if loaded.Migrated {
			t.Error("Migrated = true")
		}
		if loaded.Record.Isolation != nil || loaded.Record.Worktree != nil {
			t.Errorf("isolation = %v, worktree = %v", loaded.Record.Isolation, loaded.Record.Worktree)
		}
	})

	t.Run("rejects an isolation mode it does not know", func(t *testing.T) {
		path := writeState(t, t.TempDir(), with(legacyState(), "schemaVersion", float64(StateSchemaVersion), "isolation", "container"))
		_, err := ReadStateFile(path)
		stateError(t, err)
	})
}

func TestStateThisBuildCannotRead(t *testing.T) {
	t.Run("reports the file and the offending field, not a generic parse error", func(t *testing.T) {
		broken := legacyState()
		broken["tasks"].(map[string]any)["T1"].(map[string]any)["status"] = "finished"
		path := writeState(t, t.TempDir(), broken)

		_, err := ReadStateFile(path)
		se := stateError(t, err)
		if se.Problem != ProblemInvalid {
			t.Errorf("Problem = %q", se.Problem)
		}
		if !strings.Contains(se.Message, "tasks.T1.status") {
			t.Errorf("message lacks the field: %q", se.Message)
		}
		if !strings.Contains(se.Message, path) {
			t.Errorf("message lacks the path: %q", se.Message)
		}
	})

	// In TypeScript the StateStore constructor throws; it does so because
	// readStateFile does, which is what this pins. The store half (no record
	// is created in its place) comes with the store.
	t.Run("refuses rather than silently starting a fresh run", func(t *testing.T) {
		path := writeState(t, t.TempDir(), map[string]any{"runId": "r1", "tasks": "not a map of tasks"})
		loaded, err := ReadStateFile(path)
		if loaded != nil {
			t.Errorf("loaded = %+v", loaded)
		}
		if se := stateError(t, err); se.Problem != ProblemInvalid {
			t.Errorf("Problem = %q", se.Problem)
		}
	})

	// readRunRecord in TypeScript, which is readStateFile(...)?.record.
	t.Run("treats truncated JSON as a problem, not as an empty repository", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), ".kalfa", "state.json")
		mkdirAll(t, filepath.Dir(path))
		writeFile(t, path, `{"runId": "r1", "tas`)

		loaded, err := ReadStateFile(path)
		if loaded != nil {
			t.Errorf("loaded = %+v", loaded)
		}
		se := stateError(t, err)
		if se.Problem != ProblemUnreadable || !strings.Contains(se.Message, "not valid JSON") {
			t.Errorf("got %q (%s)", se.Message, se.Problem)
		}
	})

	t.Run("rejects state from a newer kalfa without touching it", func(t *testing.T) {
		dir := t.TempDir()
		path := writeState(t, dir, with(legacyState(), "schemaVersion", float64(StateSchemaVersion+1)))
		before := readFile(t, path)

		_, err := ReadStateFile(path)
		se := stateError(t, err)
		if se.Problem != ProblemTooNew || !strings.Contains(se.Message, "newer kalfa") {
			t.Errorf("got %q (%s)", se.Message, se.Problem)
		}
		if after := readFile(t, path); after != before {
			t.Error("the state file was rewritten")
		}
		entries, err := os.ReadDir(filepath.Join(dir, ".kalfa"))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".bak") {
				t.Errorf("backup written: %s", e.Name())
			}
		}
	})

	t.Run("rejects a schemaVersion that is not a whole number", func(t *testing.T) {
		_, err := ReadStateFile(writeState(t, t.TempDir(), with(legacyState(), "schemaVersion", "one")))
		if se := stateError(t, err); !strings.Contains(se.Message, "unreadable schemaVersion") {
			t.Errorf("message = %q", se.Message)
		}
	})

	// readRunRecord in TypeScript returns undefined; ReadStateFile, which it
	// wraps, returns nil, nil.
	t.Run("reports no state at all as no state, not as an error", func(t *testing.T) {
		loaded, err := ReadStateFile(filepath.Join(t.TempDir(), ".kalfa", "state.json"))
		if loaded != nil || err != nil {
			t.Errorf("got %v, %v", loaded, err)
		}
	})
}

// The cases below are not in state-schema.test.ts. They pin schema.ts's
// messages verbatim and the ReadStateFile behaviour the store cases above
// rely on.
func TestStateMessages(t *testing.T) {
	t.Run("remedyFor", func(t *testing.T) {
		want := map[StateProblem]string{
			ProblemTooNew:     "upgrade kalfa to the version that wrote this run, or start a fresh run in a clean checkout",
			ProblemUnreadable: "the file was likely truncated by a crash — move it aside and start a new run with `kalfa run --new`",
			ProblemInvalid:    "move `.kalfa/state.json` aside and start a new run with `kalfa run --new` — kalfa will not guess at what the run had already done",
		}
		for problem, text := range want {
			if got := RemedyFor(problem); got != text {
				t.Errorf("RemedyFor(%q) = %q", problem, got)
			}
		}
	})

	t.Run("StateError messages", func(t *testing.T) {
		cases := []struct {
			raw     any
			message string
			problem StateProblem
		}{
			{[]any{}, "s.json is not a run state object", ProblemInvalid},
			{nil, "s.json is not a run state object", ProblemInvalid},
			{with(legacyState(), "schemaVersion", "one"), `s.json has an unreadable schemaVersion ("one") — expected a whole number`, ProblemInvalid},
			{with(legacyState(), "schemaVersion", nil), `s.json has an unreadable schemaVersion (null) — expected a whole number`, ProblemInvalid},
			{with(legacyState(), "schemaVersion", 1.5), `s.json has an unreadable schemaVersion (1.5) — expected a whole number`, ProblemInvalid},
			{with(legacyState(), "schemaVersion", 0.0), `s.json has an unreadable schemaVersion (0) — expected a whole number`, ProblemInvalid},
			{with(legacyState(), "schemaVersion", 3.0), "s.json was written by a newer kalfa (state schema v3; this build reads v2)", ProblemTooNew},
			{map[string]any{"runId": "r1"}, "s.json is not valid run state:\n  startedAt: Required\n  planPath: Required", ProblemInvalid},
			{
				map[string]any{"schemaVersion": 2.0, "runId": "", "startedAt": "x", "planPath": "p", "parallel": 1.5, "tasks": "not a map of tasks", "replans": []any{map[string]any{"revision": 0.0}}},
				"s.json is not valid run state:\n" +
					"  runId: String must contain at least 1 character(s)\n" +
					"  parallel: Expected integer, received float\n" +
					"  tasks: Expected object, received string\n" +
					"  replans.0.revision: Number must be greater than or equal to 1\n" +
					"  replans.0.at: Required\n" +
					"  replans.0.trigger: Required\n" +
					"  replans.0.outcome: Required",
				ProblemInvalid,
			},
			{
				with(legacyState(), "tasks", map[string]any{"T1": map[string]any{"id": "T1", "status": "finished", "attempts": []any{map[string]any{"attempt": "1", "outcome": "ok", "gates": []any{map[string]any{"name": "g"}}}}}}),
				"s.json is not valid run state:\n" +
					"  tasks.T1.status: Invalid enum value. Expected 'pending' | 'running' | 'done' | 'blocked' | 'skipped', received 'finished'\n" +
					"  tasks.T1.attempts.0.attempt: Expected number, received string\n" +
					"  tasks.T1.attempts.0.gates.0.ok: Required\n" +
					"  tasks.T1.attempts.0.outcome: Invalid enum value. Expected 'passed' | 'gate_failed' | 'review_failed' | 'agent_failed', received 'ok'",
				ProblemInvalid,
			},
		}
		// A status that is not a string at all: z.enum's invalid_type issue,
		// as the built TypeScript reports it.
		for status, received := range map[string]any{"number": 5.0, "object": map[string]any{}} {
			cases = append(cases, struct {
				raw     any
				message string
				problem StateProblem
			}{
				with(legacyState(), "schemaVersion", 2.0, "tasks", map[string]any{"T1": map[string]any{"id": "T1", "status": received}}),
				"s.json is not valid run state:\n  tasks.T1.status: Expected 'pending' | 'running' | 'done' | 'blocked' | 'skipped', received " + status,
				ProblemInvalid,
			})
		}
		for _, c := range cases {
			_, err := ParseState(c.raw, "s.json")
			se := stateError(t, err)
			if se.Message != c.message || se.Problem != c.problem || se.Path != "s.json" {
				t.Errorf("got %q (%s), want %q (%s)", se.Message, se.Problem, c.message, c.problem)
			}
			if se.Error() != se.Message {
				t.Errorf("Error() = %q", se.Error())
			}
		}
	})

	t.Run("ReadStateFile reports no file as nil", func(t *testing.T) {
		loaded, err := ReadStateFile(filepath.Join(t.TempDir(), ".kalfa", "state.json"))
		if loaded != nil || err != nil {
			t.Errorf("got %v, %v", loaded, err)
		}
	})

	t.Run("ReadStateFile reports truncated JSON as unreadable", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "state.json")
		writeFile(t, path, `{"runId": "r1", "tas`)
		_, err := ReadStateFile(path)
		se := stateError(t, err)
		if se.Problem != ProblemUnreadable || !strings.HasPrefix(se.Message, path+" is not valid JSON: ") {
			t.Errorf("got %q (%s)", se.Message, se.Problem)
		}
	})
}

// Not in state-schema.test.ts: the encoding ADR 0188 pins.
func TestRunRecordEncoding(t *testing.T) {
	t.Run("writes schema key order, [] for nil required lists, no HTML escapes, extras last in the order they were set", func(t *testing.T) {
		parallel := 2
		var r RunRecord
		r.SchemaVersion = 2
		r.RunID = "r1"
		r.StartedAt = "now"
		r.PlanPath = "p"
		r.Parallel = &parallel
		mustSet(t, &r.Extra, "zNew", 1.0)
		mustSet(t, &r.Extra, "aNew", "x")
		r.Tasks.Set("T1", &TaskRecord{ID: "T1", Status: TaskDone, CostUsd: 0.5})
		gate := GateRecord{GateResult: types.GateResult{Name: "g", Output: "<a> & b "}}
		mustSet(t, &gate.Extra, "later", true)
		r.Tasks.Set("T2", &TaskRecord{ID: "T2", Status: TaskBlocked, Attempts: []AttemptRecord{{
			Attempt: 1, Outcome: OutcomeGateFailed,
			Gates: []GateRecord{gate},
		}}})
		r.Replans = []ReplanRecord{{Revision: 1, Trigger: ReplanTrigger{ID: "T2"}, Outcome: "failed"}}

		got, err := encodeJSON(r)
		if err != nil {
			t.Fatal(err)
		}
		want := `{"schemaVersion":2,"runId":"r1","startedAt":"now","planPath":"p","parallel":2,` +
			`"tasks":{"T1":{"id":"T1","status":"done","attempts":[],"costUsd":0.5,"durationMs":0},` +
			`"T2":{"id":"T2","status":"blocked","attempts":[{"attempt":1,"agentCostUsd":0,"reviewCostUsd":0,"durationMs":0,` +
			`"gates":[{"name":"g","ok":false,"exitCode":0,"output":"<a> & b` + " " + `","durationMs":0,"later":true}],` +
			`"reviewFindings":0,"blockingFindings":0,"outcome":"gate_failed"}],"costUsd":0,"durationMs":0}},` +
			`"replans":[{"revision":1,"at":"","trigger":{"id":"T2","title":""},"outcome":"failed","changes":[],"tries":0,"costUsd":0}],` +
			`"zNew":1,"aNew":"x"}`
		if string(got) != want {
			t.Errorf("got\n%s\nwant\n%s", got, want)
		}
	})

	t.Run("keeps the task order of the document, integer-like ids first", func(t *testing.T) {
		doc := `{"schemaVersion":2,"runId":"r","startedAt":"s","planPath":"p","tasks":{` +
			`"T2":{"id":"T2","status":"done"},"T10":{"id":"T10","status":"done"},"T1":{"id":"T1","status":"done"},` +
			`"7":{"id":"7","status":"done"},"3":{"id":"3","status":"done"}}}`
		path := filepath.Join(t.TempDir(), "state.json")
		writeFile(t, path, doc)
		r := mustRead(t, path).Record
		if want := []string{"3", "7", "T2", "T10", "T1"}; !reflect.DeepEqual(r.Tasks.Keys(), want) {
			t.Errorf("Keys = %q, want %q", r.Tasks.Keys(), want)
		}
		b, err := encodeJSON(r.Tasks)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(b), `{"3":`) || !strings.Contains(string(b), `"T10":{"id":"T10","status":"done","attempts":[],"costUsd":0,"durationMs":0},"T1":`) {
			t.Errorf("tasks written as %s", b)
		}
	})
}

// testdata/fixtures/state/interrupted-run.state.json was written by the
// TypeScript runner and interrupted mid-run.
func TestInterruptedRunFixture(t *testing.T) {
	path := filepath.Join("..", "..", "testdata", "fixtures", "state", "interrupted-run.state.json")
	loaded, err := ReadStateFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded == nil {
		t.Fatal("ReadStateFile returned nil")
	}
	if loaded.Migrated || loaded.DiskVersion != 2 {
		t.Errorf("Migrated = %v, DiskVersion = %d", loaded.Migrated, loaded.DiskVersion)
	}
	r := loaded.Record
	if r.RunID != "20261201-152808" {
		t.Errorf("RunID = %q", r.RunID)
	}
	if !reflect.DeepEqual(r.Tasks.Keys(), []string{"R1", "R2", "R5"}) {
		t.Errorf("task order = %q", r.Tasks.Keys())
	}
	wantStatus := map[string]TaskStatus{"R1": TaskRunning, "R2": TaskDone, "R5": TaskRunning}
	for id, status := range wantStatus {
		if got := task(t, r, id).Status; got != status {
			t.Errorf("%s status = %q, want %q", id, got, status)
		}
	}
	r2 := task(t, r, "R2")
	if r2.CostUsd != 4.0595404 || r2.DurationMs != 952687 {
		t.Errorf("R2 cost = %v, duration = %v", r2.CostUsd, r2.DurationMs)
	}
	if a := r2.Attempts[0]; a.AgentCostUsd != 3.9386634000000007 || a.ReviewCostUsd != 0.120877 || a.Outcome != OutcomePassed {
		t.Errorf("R2 attempt = %+v", a)
	}
	if r2.AdrsWritten == nil || *r2.AdrsWritten != 2 {
		t.Errorf("R2 adrsWritten = %v", r2.AdrsWritten)
	}
	if g := r2.Attempts[0].Gates[1]; g.Truncated == nil || !*g.Truncated || g.Command == nil || *g.Command != "cargo test --workspace" {
		t.Errorf("R2 test gate = %+v", g)
	}
	if c := task(t, r, "R1").CostUsd; c != 0 {
		t.Errorf("R1 cost = %v", c)
	}
	if r.CostEstimated == nil || !*r.CostEstimated {
		t.Errorf("CostEstimated = %v", r.CostEstimated)
	}
	if r.CostIncomplete != nil {
		t.Errorf("CostIncomplete = %v", *r.CostIncomplete)
	}
	if r.Parallel == nil || *r.Parallel != 2 {
		t.Errorf("Parallel = %v", r.Parallel)
	}

	// Writing the record back loses nothing: the same document, plus the
	// replans default the schema adds.
	written, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var got, want map[string]any
	if err := json.Unmarshal(written, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(readFile(t, path)), &want); err != nil {
		t.Fatal(err)
	}
	want["replans"] = []any{}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("round trip differs:\n got %v\nwant %v", got, want)
	}
	if strings.Contains(string(written), `<`) || strings.Contains(string(written), "null") {
		t.Errorf("record written with HTML escapes or null: %s", written)
	}
}

func mustSet(t *testing.T, e *Extra, key string, value any) {
	t.Helper()
	if err := e.Set(key, value); err != nil {
		t.Fatal(err)
	}
}

// Not in state-schema.test.ts: zod's output order for passed-through keys,
// which JSON.stringify then writes.
func TestPassthroughKeyOrder(t *testing.T) {
	t.Run("writes passed-through keys in document order, typed or not, integer-like keys first", func(t *testing.T) {
		doc := `{"zFirst":{"b":1,"a":[1e21,0.1]},"schemaVersion":2,"runId":"r","startedAt":"s","planPath":"p",` +
			`"tasks":{"T1":{"status":"done","note":"n","id":"T1","attempts":[{"stoppedBy":"cost_ceiling","attempt":1,"outcome":"passed",` +
			`"gates":[{"stdoutPath":"o.log","name":"g","mystery":null,"ok":true,"command":"go test","exitCode":1,"truncated":"yes"}]}]}},` +
			`"aLast":"x","5":"five","__proto__":{"dropped":true}}`
		path := filepath.Join(t.TempDir(), "state.json")
		writeFile(t, path, doc)
		r := mustRead(t, path).Record

		g := task(t, r, "T1").Attempts[0].Gates[0]
		if g.Command == nil || *g.Command != "go test" || g.StdoutPath == nil || g.ExitCode != 1 {
			t.Errorf("gate = %+v", g)
		}
		// truncated is not the boolean the TypeScript writes, so it stays
		// untyped and still round-trips.
		if g.Truncated != nil {
			t.Errorf("Truncated = %v", *g.Truncated)
		}
		if got := g.Extra.Keys(); !reflect.DeepEqual(got, []string{"mystery", "truncated"}) {
			t.Errorf("gate Extra keys = %q", got)
		}

		got, err := r.Stringify()
		if err != nil {
			t.Fatal(err)
		}
		want := `{"5":"five","schemaVersion":2,"runId":"r","startedAt":"s","planPath":"p",` +
			`"tasks":{"T1":{"id":"T1","status":"done","attempts":[{"attempt":1,"agentCostUsd":0,"reviewCostUsd":0,"durationMs":0,` +
			`"gates":[{"name":"g","ok":true,"exitCode":1,"output":"","durationMs":0,"stdoutPath":"o.log","mystery":null,"command":"go test","truncated":"yes"}],` +
			`"reviewFindings":0,"blockingFindings":0,"outcome":"passed","stoppedBy":"cost_ceiling"}],"costUsd":0,"durationMs":0,"note":"n"}},` +
			`"replans":[],"zFirst":{"b":1,"a":[1e+21,0.1]},"aLast":"x"}`
		if got != want {
			t.Errorf("got\n%s\nwant\n%s", got, want)
		}

		// Parsing what was written gives the same record back.
		again, err := ParseState(r, "state.json")
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(again.Record, r) {
			t.Errorf("reparse differs:\n%+v\n%+v", again.Record, r)
		}
	})

	t.Run("a typed passed-through field set by Go goes after the ones read", func(t *testing.T) {
		var g GateRecord
		g.Name = "g"
		mustSet(t, &g.Extra, "later", 1)
		skipped := true
		g.Skipped = &skipped
		b, err := encodeJSON(g)
		if err != nil {
			t.Fatal(err)
		}
		if want := `{"name":"g","ok":false,"exitCode":0,"output":"","durationMs":0,"later":1,"skipped":true}`; string(b) != want {
			t.Errorf("got %s", b)
		}
	})
}

func TestGateOutputsFields(t *testing.T) {
	// gateFrom reads a state file whose one gate has fields, and returns the
	// gate and the text it is written back as.
	gateFrom := func(t *testing.T, fields string) (GateRecord, string) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "state.json")
		writeFile(t, path, `{"schemaVersion":2,"runId":"r","startedAt":"s","planPath":"p","tasks":{"T1":{"id":"T1","status":"done",`+
			`"attempts":[{"attempt":1,"outcome":"passed","gates":[{"name":"g","ok":true,`+fields+`}]}]}}}`)
		g := task(t, mustRead(t, path).Record, "T1").Attempts[0].Gates[0]
		b, err := encodeJSON(g)
		if err != nil {
			t.Fatal(err)
		}
		return g, string(b)
	}
	const head = `{"name":"g","ok":true,"exitCode":0,"output":"","durationMs":0,`

	t.Run("lists of strings are typed and written back", func(t *testing.T) {
		fields := `"skippedOutputs":["c.png"],"outputs":["x/a.png","x/b.png"]`
		g, got := gateFrom(t, fields)
		if !reflect.DeepEqual(g.Outputs, []string{"x/a.png", "x/b.png"}) || !reflect.DeepEqual(g.SkippedOutputs, []string{"c.png"}) {
			t.Errorf("gate = %+v", g)
		}
		if keys := g.Extra.Keys(); len(keys) != 0 {
			t.Errorf("Extra keys = %q", keys)
		}
		if want := head + fields + "}"; got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	})

	t.Run("serveLogPath is typed when it is a string and written back", func(t *testing.T) {
		fields := `"stderrPath":"x/g.stderr.log","serveLogPath":"x/g/serve.log","outputs":["x/a.png"]`
		g, got := gateFrom(t, fields)
		if g.ServeLogPath == nil || *g.ServeLogPath != "x/g/serve.log" || len(g.Extra.Keys()) != 0 {
			t.Errorf("gate = %+v", g)
		}
		if want := head + fields + "}"; got != want {
			t.Errorf("got %s, want %s", got, want)
		}

		g, got = gateFrom(t, `"serveLogPath":1`)
		if g.ServeLogPath != nil {
			t.Errorf("a number was typed: %+v", g)
		}
		if want := head + `"serveLogPath":1}`; got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	})

	t.Run("any other shape stays in Extra", func(t *testing.T) {
		for _, value := range []string{`"a.png"`, `["a.png",1]`, `[null]`, `{"a":"b"}`, `null`, `[]`} {
			fields := `"outputs":` + value + `,"skippedOutputs":` + value
			g, got := gateFrom(t, fields)
			if g.Outputs != nil || g.SkippedOutputs != nil {
				t.Errorf("%s was typed: %+v", value, g)
			}
			if keys := g.Extra.Keys(); !reflect.DeepEqual(keys, []string{"outputs", "skippedOutputs"}) {
				t.Errorf("%s: Extra keys = %q", value, keys)
			}
			if want := head + fields + "}"; got != want {
				t.Errorf("got %s, want %s", got, want)
			}
		}
	})
}

// Not in state-schema.test.ts: GateResult.ExitCode is an int (ADR 0162), so
// a fraction is refused rather than truncated (ADR 0188).
func TestGateExitCodeIsAnInteger(t *testing.T) {
	state := with(legacyState(), "tasks", map[string]any{"T1": map[string]any{"id": "T1", "status": "done", "attempts": []any{
		map[string]any{"attempt": 1.0, "outcome": "passed", "gates": []any{map[string]any{"name": "g", "ok": true, "exitCode": 1.5}}},
	}}})
	_, err := ParseState(state, "s.json")
	se := stateError(t, err)
	if want := "s.json is not valid run state:\n  tasks.T1.attempts.0.gates.0.exitCode: Expected integer, received float"; se.Message != want {
		t.Errorf("message = %q", se.Message)
	}

	state = with(legacyState())
	loaded, err := ParseState(state, "s.json")
	if err != nil {
		t.Fatal(err)
	}
	if g := task(t, loaded.Record, "T1").Attempts[0].Gates[0]; g.ExitCode != 0 {
		t.Errorf("ExitCode = %d", g.ExitCode)
	}
}

// Every state file the TypeScript wrote for the parity suite loads, and the
// record reads back as JSON.stringify writes readStateFile's record: the
// `loaded.record` of its expected.json, byte for byte once minified.
func TestParityStateFiles(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "testdata", "parity", "state", "*.state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 4 {
		t.Fatalf("found %d parity state files, want 4: %q", len(files), files)
	}
	for _, path := range files {
		name := strings.TrimSuffix(filepath.Base(path), ".state.json")
		t.Run(name, func(t *testing.T) {
			loaded := mustRead(t, path)
			var expected struct {
				Loaded struct {
					Record      json.RawMessage `json:"record"`
					DiskVersion int             `json:"diskVersion"`
					Migrated    bool            `json:"migrated"`
				} `json:"loaded"`
			}
			if err := json.Unmarshal([]byte(readFile(t, filepath.Join(filepath.Dir(path), name+".expected.json"))), &expected); err != nil {
				t.Fatal(err)
			}
			if loaded.DiskVersion != expected.Loaded.DiskVersion || loaded.Migrated != expected.Loaded.Migrated {
				t.Errorf("DiskVersion, Migrated = %d, %v; want %d, %v", loaded.DiskVersion, loaded.Migrated,
					expected.Loaded.DiskVersion, expected.Loaded.Migrated)
			}
			want, err := jsstr.Stringify(expected.Loaded.Record)
			if err != nil {
				t.Fatal(err)
			}
			got, err := loaded.Record.Stringify()
			if err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Errorf("record differs:\n got %s\nwant %s", got, want)
			}
		})
	}
}

// testdata/parity/board/mixed/state.json holds the lane fields the
// TypeScript runner wrote in a parallel run: the run's parallel, a running
// task's worktree, a blocked task's blockedBranch and the landing outcome
// of an attempt that passed and failed to land.
func TestParallelRunLaneFields(t *testing.T) {
	t.Parallel()
	path := filepath.Join("..", "..", "testdata", "parity", "board", "mixed", "state.json")
	loaded, err := ReadStateFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded == nil {
		t.Fatal("ReadStateFile returned nil")
	}
	r := loaded.Record
	if r.Parallel == nil || *r.Parallel != 3 {
		t.Errorf("Parallel = %v, want 3", r.Parallel)
	}
	if d := task(t, r, "D"); d.Status != TaskRunning || d.Worktree == nil || *d.Worktree != "/wt/20261202-031500.tasks/D-1" {
		t.Errorf("D = %+v", d)
	}
	g := task(t, r, "G")
	if g.BlockedBranch == nil || *g.BlockedBranch != "kalfa/20261202-031500-G-blocked" {
		t.Errorf("G blockedBranch = %v", g.BlockedBranch)
	}
	if a := g.Attempts[0]; a.Outcome != OutcomePassed || a.Landing == nil || *a.Landing != "conflict" {
		t.Errorf("G attempt = %+v", a)
	}
	if a := task(t, r, "H").Attempts[0]; a.Landing == nil || *a.Landing != "reverted" {
		t.Errorf("H attempt = %+v", a)
	}
	out, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"parallel":3`, `"worktree":"/wt/20261202-031500.tasks/D-1"`, `"blockedBranch":"kalfa/20261202-031500-G-blocked"`, `"landing":"conflict"`, `"landing":"reverted"`} {
		if !strings.Contains(string(out), want) {
			t.Errorf("written back without %s", want)
		}
	}
}
