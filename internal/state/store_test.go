package state

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Ports the StateStore cases of tests/state-schema.test.ts that
// schema_test.go left for the store: the costEstimated field (both cases),
// "resumes the old run without repeating the task it already finished",
// "writes the migrated record back, stamped", "keeps a timestamped backup of
// the pre-migration file", "does not migrate again on the next open", "keeps
// a .v1. backup when a v1 run is resumed", "round-trips a replanned run:
// history, active revision and planner spend" and "round-trips the worktree,
// base branch and setup marker". "is idempotent: migrating an
// already-current record changes nothing" drives parseState only and is in
// schema_test.go. The rest pins the store's own behaviour from
// src/state/store.ts.

const legacyRunID = "20260816-031500"

func openStore(t *testing.T, dir, runID string) *StateStore {
	t.Helper()
	s, err := NewStateStore(dir, runID, "kalfa.plan.json", "", StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func backups(t *testing.T, dir string, match func(string) bool) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, ".kalfa"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if match(e.Name()) {
			out = append(out, e.Name())
		}
	}
	return out
}

func isBak(name string) bool { return strings.HasSuffix(name, ".bak") }

func ptr[T any](v T) *T { return &v }

func TestStoreCostEstimatedField(t *testing.T) {
	current := func() map[string]any {
		return with(legacyState(), "schemaVersion", float64(StateSchemaVersion), "replans", []any{})
	}

	t.Run("is absent from state written before it existed, and that still loads", func(t *testing.T) {
		dir := t.TempDir()
		path := writeState(t, dir, current())
		loaded := mustRead(t, path)
		if loaded.Migrated || loaded.Record.CostEstimated != nil {
			t.Errorf("Migrated = %v, CostEstimated = %v", loaded.Migrated, loaded.Record.CostEstimated)
		}
	})

	t.Run("round-trips through the store without a migration", func(t *testing.T) {
		dir := t.TempDir()
		path := writeState(t, dir, current())
		store := openStore(t, dir, legacyRunID)
		must(t, store.SetRunMeta(RunMeta{CostEstimated: ptr(true)}))
		loaded := mustRead(t, path)
		if loaded.Record.SchemaVersion != StateSchemaVersion {
			t.Errorf("SchemaVersion = %d", loaded.Record.SchemaVersion)
		}
		if loaded.Record.CostEstimated == nil || !*loaded.Record.CostEstimated {
			t.Errorf("CostEstimated = %v", loaded.Record.CostEstimated)
		}
		if loaded.Migrated {
			t.Error("Migrated = true")
		}
	})
}

func TestStoreReadingOlderState(t *testing.T) {
	t.Run("resumes the old run without repeating the task it already finished", func(t *testing.T) {
		dir := t.TempDir()
		writeState(t, dir, legacyState())
		store := openStore(t, dir, legacyRunID)
		if !store.IsDone("T1") {
			t.Error("IsDone(T1) = false")
		}
		if got := task(t, *store.Run(), "T5").Status; got != TaskBlocked {
			t.Errorf("T5 status = %q", got)
		}
		if got := store.TotalCostUsd(); math.Abs(got-0.75) > 5e-3 {
			t.Errorf("TotalCostUsd = %v, want about 0.75", got)
		}
	})

	t.Run("writes the migrated record back, stamped", func(t *testing.T) {
		dir := t.TempDir()
		path := writeState(t, dir, legacyState())
		openStore(t, dir, legacyRunID)
		var onDisk struct {
			SchemaVersion int `json:"schemaVersion"`
		}
		must(t, json.Unmarshal([]byte(readFile(t, path)), &onDisk))
		if onDisk.SchemaVersion != StateSchemaVersion {
			t.Errorf("schemaVersion on disk = %d", onDisk.SchemaVersion)
		}
	})

	t.Run("keeps a timestamped backup of the pre-migration file", func(t *testing.T) {
		dir := t.TempDir()
		path := writeState(t, dir, legacyState())
		before := readFile(t, path)
		openStore(t, dir, legacyRunID)
		baks := backups(t, dir, isBak)
		if len(baks) != 1 {
			t.Fatalf("backups = %v, want one", baks)
		}
		if !strings.Contains(baks[0], ".v0.") {
			t.Errorf("backup %q has no .v0.", baks[0])
		}
		var original map[string]any
		must(t, json.Unmarshal([]byte(readFile(t, filepath.Join(dir, ".kalfa", baks[0]))), &original))
		if _, ok := original["schemaVersion"]; ok {
			t.Error("backup has a schemaVersion")
		}
		// The backup is the file as it was, and its stamp is toISOString
		// with ':' and '.' replaced: state.json.v0.YYYY-MM-DDTHH-MM-SS-mmmZ.bak.
		if readFile(t, filepath.Join(dir, ".kalfa", baks[0])) != before {
			t.Error("backup is not a byte copy of the pre-migration file")
		}
		stamp := strings.TrimSuffix(strings.TrimPrefix(baks[0], "state.json.v0."), ".bak")
		if !regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}-\d{2}-\d{2}-\d{3}Z$`).MatchString(stamp) {
			t.Errorf("backup stamp %q is not toISOString with ':' and '.' as '-'", stamp)
		}
	})

	t.Run("does not migrate again on the next open", func(t *testing.T) {
		dir := t.TempDir()
		writeState(t, dir, legacyState())
		openStore(t, dir, legacyRunID)
		openStore(t, dir, legacyRunID)
		if baks := backups(t, dir, isBak); len(baks) != 1 {
			t.Errorf("backups = %v, want one", baks)
		}
	})

	t.Run("refuses rather than silently starting a fresh run", func(t *testing.T) {
		dir := t.TempDir()
		writeState(t, dir, map[string]any{"runId": "r1", "tasks": "not a map of tasks"})
		_, err := NewStateStore(dir, "r1", "kalfa.plan.json", "", StoreOptions{})
		stateError(t, err)
	})

	t.Run("rejects state from a newer kalfa without touching it", func(t *testing.T) {
		dir := t.TempDir()
		path := writeState(t, dir, with(legacyState(), "schemaVersion", float64(StateSchemaVersion+1)))
		before := readFile(t, path)
		_, err := NewStateStore(dir, legacyRunID, "kalfa.plan.json", "", StoreOptions{})
		if err == nil || !strings.Contains(err.Error(), "newer kalfa") {
			t.Fatalf("err = %v", err)
		}
		if readFile(t, path) != before {
			t.Error("state.json changed")
		}
		if baks := backups(t, dir, isBak); len(baks) != 0 {
			t.Errorf("backups = %v", baks)
		}
	})
}

func TestStoreV1ToV2Replanning(t *testing.T) {
	t.Run("keeps a .v1. backup when a v1 run is resumed", func(t *testing.T) {
		dir := t.TempDir()
		writeState(t, dir, with(legacyState(), "schemaVersion", 1.0))
		store := openStore(t, dir, legacyRunID)
		if store.ReplanCount() != 0 {
			t.Errorf("ReplanCount = %d", store.ReplanCount())
		}
		if baks := backups(t, dir, func(n string) bool { return strings.Contains(n, ".v1.") }); len(baks) != 1 {
			t.Errorf(".v1. backups = %v, want one", baks)
		}
	})

	t.Run("round-trips a replanned run: history, active revision and planner spend", func(t *testing.T) {
		dir := t.TempDir()
		must(t, openStore(t, dir, "r2").AddReplan(
			ReplanRecord{
				Revision: 1,
				At:       "now",
				Trigger:  ReplanTrigger{ID: "T4", Title: "four"},
				Outcome:  "revised",
				Changes:  []ReplanChange{{Kind: "rewrite", Task: "T4", Into: []string{"T4b"}, Why: "too big"}},
				Tries:    2,
				CostUsd:  0.3,
			},
			&ActivePlan{Path: ".kalfa/runs/r2/plan.rev-1.json", Revision: 1},
		))
		store := openStore(t, dir, "r2")
		ap := store.Run().ActivePlan
		if ap == nil || ap.Path != ".kalfa/runs/r2/plan.rev-1.json" || ap.Revision != 1 {
			t.Errorf("ActivePlan = %+v", ap)
		}
		if got := store.Run().Replans; len(got) != 1 || !reflect.DeepEqual(got[0].Changes[0].Into, []string{"T4b"}) {
			t.Errorf("Replans = %+v", got)
		}
		if got := store.TotalCostUsd(); math.Abs(got-0.3) > 5e-3 {
			t.Errorf("TotalCostUsd = %v, want about 0.3", got)
		}
		if store.ReplanCount() != 1 {
			t.Errorf("ReplanCount = %d", store.ReplanCount())
		}
	})
}

func TestStoreWhereARunWorked(t *testing.T) {
	t.Run("round-trips the worktree, base branch and setup marker", func(t *testing.T) {
		dir := t.TempDir()
		store := openStore(t, dir, "r1")
		worktree := `C:\Users\some one\.kalfa-worktrees\repo\r1`
		must(t, store.SetRunMeta(RunMeta{
			Isolation:        ptr("worktree"),
			Worktree:         ptr(worktree),
			BaseBranch:       ptr("main"),
			SetupCompletedAt: ptr("2026-11-30T00:00:00.000Z"),
		}))
		record, err := ReadRunRecord(dir, "")
		must(t, err)
		if record == nil {
			t.Fatal("ReadRunRecord = nil")
		}
		if *record.Isolation != "worktree" || *record.Worktree != worktree || *record.BaseBranch != "main" ||
			*record.SetupCompletedAt != "2026-11-30T00:00:00.000Z" {
			t.Errorf("record = %+v", record)
		}
		// ...and a resume of the same id sees them.
		if got := openStore(t, dir, "r1").Run().Worktree; got == nil || *got != worktree {
			t.Errorf("resumed Worktree = %v", got)
		}
	})
}

// testdata/fixtures/state/interrupted-run.state.json is a real interrupted run.
func TestStoreResumesInterruptedRunFixture(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "fixtures", "state", "interrupted-run.state.json"))
	must(t, err)
	dir := t.TempDir()
	path := filepath.Join(dir, ".kalfa", "state.json")
	mkdirAll(t, filepath.Dir(path))
	writeFile(t, path, string(data))

	store := openStore(t, dir, "20261201-152808")
	if got := store.Run().StartedAt; got != "2026-12-01T12:28:08.631Z" {
		t.Fatalf("StartedAt = %q: the store did not load the run", got)
	}
	if baks := backups(t, dir, isBak); len(baks) != 0 {
		t.Errorf("a current-version file was backed up: %v", baks)
	}
	if !store.IsDone("R2") {
		t.Error("IsDone(R2) = false")
	}
	for _, id := range []string{"R1", "R5"} {
		if store.IsDone(id) {
			t.Errorf("IsDone(%s) = true", id)
		}
	}
	counts := store.Counts()
	if counts[TaskDone] != 1 || counts[TaskRunning] != 2 {
		t.Errorf("Counts = %v", counts)
	}
	// Resuming: the running task goes back to pending and is written down.
	must(t, store.Reopen())
	must(t, store.SetStatus("R1", TaskPending, nil))
	record, err := ReadRunRecord(dir, "")
	must(t, err)
	if task(t, *record, "R1").Status != TaskPending || task(t, *record, "R2").Status != TaskDone {
		t.Errorf("after resume: R1 %q, R2 %q", task(t, *record, "R1").Status, task(t, *record, "R2").Status)
	}
	if record.RunID != "20261201-152808" {
		t.Errorf("RunID = %q", record.RunID)
	}
}

func TestStoreWrites(t *testing.T) {
	t.Run("writes JSON.stringify(record, null, 2) with no trailing newline, through state.json.tmp", func(t *testing.T) {
		dir := t.TempDir()
		store := openStore(t, dir, "r1")
		path := filepath.Join(dir, ".kalfa", "state.json")
		if _, err := os.Stat(path); err == nil {
			t.Fatal("a fresh store wrote before its first mutation")
		}
		// A stale temp file from a crash is replaced, and never left behind.
		writeFile(t, path+".tmp", "half a record")
		must(t, store.SetStatus("T1", TaskRunning, nil))
		if _, err := os.Stat(path + ".tmp"); err == nil {
			t.Error("state.json.tmp was left behind")
		}
		got := readFile(t, path)
		want := "{\n  \"schemaVersion\": 2,\n  \"runId\": \"r1\",\n  \"startedAt\": \"" + store.Run().StartedAt +
			"\",\n  \"planPath\": \"kalfa.plan.json\",\n  \"tasks\": {\n    \"T1\": {\n      \"id\": \"T1\",\n" +
			"      \"status\": \"running\",\n      \"attempts\": [],\n      \"costUsd\": 0,\n      \"durationMs\": 0\n    }\n  }\n}"
		if got != want {
			t.Errorf("state.json =\n%s\nwant\n%s", got, want)
		}
	})

	t.Run("re-creates the state directory before writing", func(t *testing.T) {
		dir := t.TempDir()
		store := openStore(t, dir, "r1")
		must(t, os.RemoveAll(filepath.Join(dir, ".kalfa")))
		must(t, store.SetRunMeta(RunMeta{}))
		readFile(t, filepath.Join(dir, ".kalfa", "state.json"))
		readFile(t, filepath.Join(dir, ".kalfa", ".gitignore"))
	})

	t.Run("a fresh record is stamped, empty and ISO-timed", func(t *testing.T) {
		store := openStore(t, t.TempDir(), "r1")
		r := store.Run()
		if r.SchemaVersion != 2 || r.RunID != "r1" || r.PlanPath != "kalfa.plan.json" || r.Tasks.Len() != 0 {
			t.Errorf("record = %+v", r)
		}
		if _, err := time.Parse("2006-01-02T15:04:05.000Z", r.StartedAt); err != nil {
			t.Errorf("StartedAt %q: %v", r.StartedAt, err)
		}
	})
}

func TestStoreReplacingAnotherRun(t *testing.T) {
	t.Run("copies the other run's state to its run directory", func(t *testing.T) {
		dir := t.TempDir()
		old := openStore(t, dir, "old-run")
		must(t, old.AddTaskCost("T1", 0.25))
		before := readFile(t, filepath.Join(dir, ".kalfa", "state.json"))

		next := openStore(t, dir, "new-run")
		if got := readFile(t, filepath.Join(dir, ".kalfa", "runs", "old-run", "state.json")); got != before {
			t.Errorf("archived copy differs from the old state")
		}
		if next.Run().RunID != "new-run" || next.Run().Tasks.Len() != 0 {
			t.Errorf("new store took over the old record: %+v", next.Run())
		}
	})

	t.Run("restores an archived run when asked", func(t *testing.T) {
		dir := t.TempDir()
		old := openStore(t, dir, "old-run")
		must(t, old.SetStatus("T1", TaskDone, func(r *TaskRecord) { r.Commit = ptr("abc") }))
		must(t, openStore(t, dir, "new-run").SetRunMeta(RunMeta{}))

		without := openStore(t, dir, "old-run")
		if without.Run().Tasks.Len() != 0 {
			t.Error("restored the archive without RestoreArchived")
		}
		restored, err := NewStateStore(dir, "old-run", "kalfa.plan.json", "", StoreOptions{RestoreArchived: true})
		must(t, err)
		if !restored.IsDone("T1") {
			t.Error("archived run not restored")
		}
	})

	t.Run("refuses an archive that names another run", func(t *testing.T) {
		dir := t.TempDir()
		archive := filepath.Join(dir, ".kalfa", "runs", "wanted", "state.json")
		mkdirAll(t, filepath.Dir(archive))
		writeFile(t, archive, `{"schemaVersion":2,"runId":"other","startedAt":"x","planPath":"p","tasks":{},"replans":[]}`)
		_, err := NewStateStore(dir, "wanted", "kalfa.plan.json", "", StoreOptions{RestoreArchived: true})
		want := archive + " belongs to run other, expected wanted"
		if err == nil || err.Error() != want {
			t.Errorf("err = %v, want %q", err, want)
		}
	})
}

func TestStoreMutations(t *testing.T) {
	t.Run("AddAttempt adds agent and review cost and duration", func(t *testing.T) {
		dir := t.TempDir()
		store := openStore(t, dir, "r1")
		must(t, store.AddAttempt("T1", AttemptRecord{Attempt: 1, AgentCostUsd: 0.1, ReviewCostUsd: 0.2, DurationMs: 5, Outcome: "passed"}))
		must(t, store.AddAttempt("T1", AttemptRecord{Attempt: 2, AgentCostUsd: 1, ReviewCostUsd: 0, DurationMs: 7, Outcome: "passed"}))
		rec := task(t, mustRead(t, filepath.Join(dir, ".kalfa", "state.json")).Record, "T1")
		if len(rec.Attempts) != 2 || rec.CostUsd != (0.1+0.2)+1 || rec.DurationMs != 12 {
			t.Errorf("task = %+v", rec)
		}
	})

	t.Run("AddTaskCost of 0 does not write", func(t *testing.T) {
		dir := t.TempDir()
		store := openStore(t, dir, "r1")
		must(t, store.AddTaskCost("T1", 0))
		if _, err := os.Stat(filepath.Join(dir, ".kalfa", "state.json")); err == nil {
			t.Error("AddTaskCost(0) wrote state")
		}
		must(t, store.AddTaskCost("T1", 0.5))
		if got := task(t, mustRead(t, filepath.Join(dir, ".kalfa", "state.json")).Record, "T1").CostUsd; got != 0.5 {
			t.Errorf("CostUsd = %v", got)
		}
	})

	t.Run("SetStatus applies the patch, Unset drops only the allowed keys", func(t *testing.T) {
		dir := t.TempDir()
		store := openStore(t, dir, "r1")
		must(t, store.SetStatus("T1", TaskBlocked, func(r *TaskRecord) {
			r.Worktree = ptr("wt")
			r.BlockedBranch = ptr("b")
			r.StashRef = ptr("stash@{0}")
			r.Reason = ptr("why")
		}))
		if err := store.Unset("T1", "reason"); err == nil {
			t.Error("Unset(reason) succeeded")
		}
		must(t, store.Unset("T1", "worktree", "stashRef"))
		rec := task(t, mustRead(t, filepath.Join(dir, ".kalfa", "state.json")).Record, "T1")
		if rec.Status != TaskBlocked || rec.Worktree != nil || rec.StashRef != nil ||
			rec.BlockedBranch == nil || rec.Reason == nil {
			t.Errorf("task = %+v", rec)
		}
	})

	t.Run("Reopen clears finishedAt and stoppedEarly, and writes only when they were set", func(t *testing.T) {
		dir := t.TempDir()
		store := openStore(t, dir, "r1")
		must(t, store.Reopen())
		if _, err := os.Stat(filepath.Join(dir, ".kalfa", "state.json")); err == nil {
			t.Error("Reopen of an open run wrote state")
		}
		must(t, store.SetRunMeta(RunMeta{FinishedAt: ptr("t"), StoppedEarly: ptr("budget")}))
		must(t, store.Reopen())
		r := mustRead(t, filepath.Join(dir, ".kalfa", "state.json")).Record
		if r.FinishedAt != nil || r.StoppedEarly != nil {
			t.Errorf("FinishedAt = %v, StoppedEarly = %v", r.FinishedAt, r.StoppedEarly)
		}
	})

	t.Run("SetRunMeta leaves nil fields as they are", func(t *testing.T) {
		store := openStore(t, t.TempDir(), "r1")
		must(t, store.SetRunMeta(RunMeta{Branch: ptr("b"), Parallel: ptr(2), ParentRunID: ptr("p"), CostIncomplete: ptr(true)}))
		must(t, store.SetRunMeta(RunMeta{BaseCommit: ptr("c")}))
		r := store.Run()
		if *r.Branch != "b" || *r.Parallel != 2 || *r.ParentRunID != "p" || !*r.CostIncomplete || *r.BaseCommit != "c" {
			t.Errorf("record = %+v", r)
		}
	})

	t.Run("Counts has every status", func(t *testing.T) {
		store := openStore(t, t.TempDir(), "r1")
		store.Task("A")
		must(t, store.SetStatus("B", TaskDone, nil))
		must(t, store.SetStatus("C", TaskSkipped, nil))
		want := map[TaskStatus]int{TaskPending: 1, TaskRunning: 0, TaskDone: 1, TaskBlocked: 0, TaskSkipped: 1}
		if got := store.Counts(); !reflect.DeepEqual(got, want) {
			t.Errorf("Counts = %v, want %v", got, want)
		}
	})

	t.Run("TotalCostUsd sums tasks in record order, then replans", func(t *testing.T) {
		store := openStore(t, t.TempDir(), "r1")
		for _, c := range []struct {
			id   string
			cost float64
		}{{"A", 1.1}, {"B", 2.2}} {
			must(t, store.AddTaskCost(c.id, c.cost))
		}
		must(t, store.AddReplan(ReplanRecord{Outcome: "failed", CostUsd: 0.1}, nil))
		// JavaScript: (0 + 1.1 + 2.2) + (0 + 0.1) at run time, not as an
		// exact constant expression.
		if got, want := store.TotalCostUsd(), 3.4000000000000004; got != want {
			t.Errorf("TotalCostUsd = %v, want %v", got, want)
		}
		if store.Run().ActivePlan != nil {
			t.Error("AddReplan without an active plan set one")
		}
	})
}

func TestReadRunRecord(t *testing.T) {
	dir := t.TempDir()
	record, err := ReadRunRecord(dir, "")
	if record != nil || err != nil {
		t.Errorf("no state: %v, %v", record, err)
	}
	writeFile(t, filepath.Join(mkdirAllRet(t, filepath.Join(dir, ".kalfa")), "state.json"), `{"runId": "r1", "tas`)
	_, err = ReadRunRecord(dir, "")
	if err == nil || !strings.Contains(err.Error(), "not valid JSON") {
		t.Errorf("truncated state: %v", err)
	}
	var se *StateError
	if !errors.As(err, &se) {
		t.Errorf("error %T is not a *StateError", err)
	}
}

func TestMakeRunId(t *testing.T) {
	now := time.Date(2026, 3, 4, 5, 6, 7, 999_000_000, time.Local)
	if got := MakeRunId(now); got != "20260304-050607" {
		t.Errorf("MakeRunId = %q", got)
	}
	// The local time, whatever zone the time value carries.
	if got := MakeRunId(now.UTC()); got != "20260304-050607" {
		t.Errorf("MakeRunId(UTC) = %q", got)
	}
}

func mkdirAllRet(t *testing.T, path string) string {
	t.Helper()
	mkdirAll(t, path)
	return path
}

// "is idempotent: migrating an already-current record changes nothing", seen
// through the store: the parseState half is in schema_test.go. A current
// record is neither backed up nor rewritten on open, and writing it back and
// opening it again gives the same record and the same text.
func TestStoreIdempotentOnCurrentState(t *testing.T) {
	dir := t.TempDir()
	path := writeState(t, dir, with(legacyState(), "schemaVersion", float64(StateSchemaVersion)))
	before := readFile(t, path)
	first := openStore(t, dir, legacyRunID)
	if readFile(t, path) != before {
		t.Error("opening a current record rewrote it")
	}
	if baks := backups(t, dir, isBak); len(baks) != 0 {
		t.Errorf("backups = %v", baks)
	}
	must(t, first.SetRunMeta(RunMeta{}))
	written := readFile(t, path)
	second := openStore(t, dir, legacyRunID)
	if !reflect.DeepEqual(second.Run(), first.Run()) {
		t.Errorf("reopened record differs:\n%+v\n%+v", second.Run(), first.Run())
	}
	must(t, second.SetRunMeta(RunMeta{}))
	if readFile(t, path) != written {
		t.Error("a second write of the same record changed the text")
	}
}
