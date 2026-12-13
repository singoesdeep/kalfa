package state

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// StoreOptions are the constructor options of StateStore.
type StoreOptions struct {
	// RestoreArchived loads the run's archived record from
	// <stateDir>/runs/<runId>/state.json when state.json holds another run.
	RestoreArchived bool
}

// RunMeta is the run-level fields SetRunMeta may change. A nil field leaves
// the record's value as it is.
type RunMeta struct {
	Branch           *string
	BaseCommit       *string
	FinishedAt       *string
	CostIncomplete   *bool
	RunDir           *string
	StoppedEarly     *string
	Isolation        *string
	Worktree         *string
	BaseBranch       *string
	SetupCompletedAt *string
	CostEstimated    *bool
	Parallel         *int
	ParentRunID      *string
}

// StateStore is run state, so a run that dies at 3am can be resumed at 9am
// without redoing the work that already passed and committed: the
// StateStore of src/state/store.ts.
//
// Written atomically: a half-written state file after a crash would be worse
// than none, because resume would silently skip tasks.
//
// Every mutation writes the whole record and returns the write's error
// (ADR 0190). The methods are safe to call from several goroutines; the
// pointers Run and Task return are not, and must not be changed while
// another goroutine calls a method (ADR 0191).
type StateStore struct {
	mu       sync.Mutex
	cwd      string
	stateDir string
	dir      string
	path     string
	record   *RunRecord
}

// NewStateStore opens the state of run runID in <cwd>/<stateDir>, ".kalfa"
// when stateDir is empty.
//
//   - State of the same run id is loaded. If it had to be migrated, the file
//     on disk is first copied to state.json.v<diskVersion>.<stamp>.bak and the
//     migrated record is written back.
//   - With opts.RestoreArchived, the run's archived record in
//     runs/<runID>/state.json is used; an archive naming another run is an
//     error.
//   - State of another run is copied to runs/<thatRunId>/state.json, so a
//     follow-up chain can still add up what it spent, before it is replaced.
//   - Otherwise the record starts empty. Nothing is written until the first
//     mutation.
//
// Existing state that cannot be read, is structurally invalid, or was written
// by a newer Kalfa is a *StateError: a reader that shrugs and starts over
// spends money to redo work that is sitting right there on disk.
func NewStateStore(cwd, runID, planPath, stateDir string, opts StoreOptions) (*StateStore, error) {
	if stateDir == "" {
		stateDir = StateDir
	}
	dir, err := EnsureStateDir(cwd, stateDir)
	if err != nil {
		return nil, err
	}
	s := &StateStore{cwd: cwd, stateDir: stateDir, dir: dir, path: filepath.Join(dir, "state.json")}

	existing, err := ReadStateFile(s.path)
	if err != nil {
		return nil, err
	}
	if existing != nil && existing.Record.RunID == runID {
		s.record = &existing.Record
		if existing.Migrated {
			// Keep the original. A migration is code, code has bugs, and the
			// only copy of an interrupted run's provenance is not the place to
			// find out.
			stamp := strings.NewReplacer(":", "-", ".", "-").Replace(jsstr.ISOString(time.Now()))
			backup := fmt.Sprintf("%s.v%d.%s.bak", s.path, existing.DiskVersion, stamp)
			if err := copyFile(s.path, backup); err != nil {
				return nil, err
			}
			if err := s.flush(); err != nil {
				return nil, err
			}
		}
		return s, nil
	}

	archivePath := filepath.Join(dir, "runs", runID, "state.json")
	var archived *LoadedState
	if opts.RestoreArchived {
		archived, err = ReadStateFile(archivePath)
		if err != nil {
			return nil, err
		}
	}
	if archived != nil && archived.Record.RunID != runID {
		return nil, fmt.Errorf("%s belongs to run %s, expected %s", archivePath, archived.Record.RunID, runID)
	}
	if existing != nil {
		// Another run is about to replace the current run's state. Keep its
		// record where its run directory is, so a follow-up chain can still
		// add up what it spent (SPEC W6, ADR 0014).
		keep := filepath.Join(dir, "runs", existing.Record.RunID)
		if err := os.MkdirAll(keep, 0o777); err != nil {
			return nil, err
		}
		if err := copyFile(s.path, filepath.Join(keep, "state.json")); err != nil {
			return nil, err
		}
	}

	if archived != nil {
		s.record = &archived.Record
	} else {
		s.record = &RunRecord{
			SchemaVersion: StateSchemaVersion,
			RunID:         runID,
			StartedAt:     jsstr.ISOString(time.Now()),
			PlanPath:      planPath,
		}
	}
	return s, nil
}

// copyFile is copyFileSync: dst is created or truncated.
func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o666)
}

// Run is the record. Change it only through the store's methods.
func (s *StateStore) Run() *RunRecord { return s.record }

// View calls fn with the record under the store's lock, so a reader that
// walks it (the board) never meets a write from another goroutine halfway:
// parallel lanes change the record while one of them renders it. fn must
// not call a StateStore method.
func (s *StateStore) View(fn func(*RunRecord)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(s.record)
}

// flush writes the record as JSON.stringify(record, null, 2), with no
// trailing newline, to state.json.tmp and renames it over state.json. The
// caller holds mu (or is the constructor).
func (s *StateStore) flush() error {
	// Re-assert the directory: an agent running loose in the repo can delete
	// it, and losing run state mid-run costs more than an extra syscall.
	if _, err := EnsureStateDir(s.cwd, s.stateDir); err != nil {
		return err
	}
	minified, err := s.record.Stringify()
	if err != nil {
		return err
	}
	text, err := jsstr.StringifyIndent(json.RawMessage(minified), "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, []byte(text), 0o666); err != nil {
		return err
	}
	// os.Rename replaces an existing target on Windows too.
	return os.Rename(tmp, s.path)
}

// SetRunMeta sets every non-nil field of meta on the record and writes it,
// even when meta is empty.
func (s *StateStore) SetRunMeta(meta RunMeta) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.record
	setIf(&r.Branch, meta.Branch)
	setIf(&r.BaseCommit, meta.BaseCommit)
	setIf(&r.FinishedAt, meta.FinishedAt)
	setIf(&r.CostIncomplete, meta.CostIncomplete)
	setIf(&r.RunDir, meta.RunDir)
	setIf(&r.StoppedEarly, meta.StoppedEarly)
	setIf(&r.Isolation, meta.Isolation)
	setIf(&r.Worktree, meta.Worktree)
	setIf(&r.BaseBranch, meta.BaseBranch)
	setIf(&r.SetupCompletedAt, meta.SetupCompletedAt)
	setIf(&r.CostEstimated, meta.CostEstimated)
	setIf(&r.Parallel, meta.Parallel)
	setIf(&r.ParentRunID, meta.ParentRunID)
	return s.flush()
}

func setIf[T any](dst **T, v *T) {
	if v != nil {
		c := *v
		*dst = &c
	}
}

// Reopen clears what marks the run as over, for a resume. A resumed run that
// kept its old finishedAt read as finished to every watcher, so
// `status --watch` exited at once and left the run going unobserved. It
// writes only when there was something to clear.
func (s *StateStore) Reopen() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.record.FinishedAt == nil && s.record.StoppedEarly == nil {
		return nil
	}
	s.record.FinishedAt = nil
	s.record.StoppedEarly = nil
	return s.flush()
}

// Abandon marks the run as left unfinished on purpose, now, and writes it:
// `kalfa auto --new` starting a chain over it. It changes nothing else, so
// the record still says how far the run got.
func (s *StateStore) Abandon() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := jsstr.ISOString(time.Now())
	s.record.AbandonedAt = &now
	return s.flush()
}

// Task returns the task's record, adding a pending one when there is none.
// Adding one does not write.
func (s *StateStore) Task(id string) *TaskRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.task(id)
}

func (s *StateStore) task(id string) *TaskRecord {
	if rec, ok := s.record.Tasks.Get(id); ok && rec != nil {
		return rec
	}
	rec := &TaskRecord{ID: id, Status: TaskPending, Attempts: []AttemptRecord{}}
	s.record.Tasks.Set(id, rec)
	return rec
}

// SetStatus sets the task's status, then applies patch (when not nil) to its
// record, and writes. patch runs under the store's lock and must not call
// a StateStore method.
func (s *StateStore) SetStatus(id string, status TaskStatus, patch func(*TaskRecord)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.task(id)
	rec.Status = status
	if patch != nil {
		patch(rec)
	}
	return s.flush()
}

// unsettableTaskKeys are the keys Unset may drop.
var unsettableTaskKeys = []string{"worktree", "blockedBranch", "stashRef"}

// Unset drops fields from a task's record, e.g. a worktree that no longer
// exists, and writes. Only "worktree", "blockedBranch" and "stashRef" may be
// dropped; any other key is an error, and nothing changes.
func (s *StateStore) Unset(id string, keys ...string) error {
	for _, k := range keys {
		if !contains(unsettableTaskKeys, k) {
			return fmt.Errorf("state: Unset cannot drop task key %q", k)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.task(id)
	for _, k := range keys {
		switch k {
		case "worktree":
			rec.Worktree = nil
		case "blockedBranch":
			rec.BlockedBranch = nil
		case "stashRef":
			rec.StashRef = nil
		}
	}
	return s.flush()
}

// AddAttempt appends the attempt to the task, adds its agent and review cost
// to the task's cost and its duration to the task's, and writes.
func (s *StateStore) AddAttempt(id string, attempt AttemptRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.task(id)
	rec.Attempts = append(rec.Attempts, attempt)
	rec.CostUsd += attempt.AgentCostUsd + attempt.ReviewCostUsd
	rec.DurationMs += attempt.DurationMs
	return s.flush()
}

// AddTaskCost adds spend from a provider call that did not produce a task
// attempt. A cost of 0 changes and writes nothing.
func (s *StateStore) AddTaskCost(id string, costUsd float64) error {
	if costUsd == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.task(id).CostUsd += costUsd
	return s.flush()
}

// AddReplan records that the planner was consulted and, when it produced a
// plan the run will now follow (activePlan not nil), which revision a resume
// must load.
//
// One write for both, so a crash between them can never leave a run whose
// history says "revised" while its resume still loads the old plan.
func (s *StateStore) AddReplan(replan ReplanRecord, activePlan *ActivePlan) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	replans := make([]ReplanRecord, 0, len(s.record.Replans)+1)
	replans = append(replans, s.record.Replans...)
	s.record.Replans = append(replans, replan)
	if activePlan != nil {
		ap := *activePlan
		s.record.ActivePlan = &ap
	}
	return s.flush()
}

// ReplanCount is the planner consultations so far in this run, failed ones
// included.
func (s *StateStore) ReplanCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.record.Replans)
}

// IsDone reports a task already finished by an earlier run of the same run id.
func (s *StateStore) IsDone(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.record.Tasks.Get(id)
	return ok && rec != nil && rec.Status == TaskDone
}

// TotalCostUsd is every task's spend plus every mid-run planner
// consultation's, summed as RecordCostUsd sums them.
func (s *StateStore) TotalCostUsd() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return RecordCostUsd(s.record)
}

// Counts is the number of tasks in each status; every status is present.
func (s *StateStore) Counts() map[TaskStatus]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	counts := make(map[TaskStatus]int, len(TaskStatuses))
	for _, st := range TaskStatuses {
		counts[st] = 0
	}
	for _, t := range s.record.Tasks.Values() {
		counts[t.Status]++
	}
	return counts
}

// ReadRunRecord reads the current run record without claiming it: nil, nil
// when there is no state at all.
//
// StateStore discards state belonging to a different run id, which is right
// for writing and wrong for reading: `kalfa status` wants to report whatever
// run last touched this repository, whichever it was. Migration happens in
// memory only; a reader is not an owner. State that exists but cannot be read
// as this build's shape is a *StateError.
func ReadRunRecord(cwd, stateDir string) (*RunRecord, error) {
	if stateDir == "" {
		stateDir = StateDir
	}
	loaded, err := ReadStateFile(filepath.Join(cwd, stateDir, "state.json"))
	if err != nil || loaded == nil {
		return nil, err
	}
	return &loaded.Record, nil
}

// MakeRunId is a stable, sortable, human-typable run id derived from the
// clock: now's local time as yyyyMMdd-HHmmss.
func MakeRunId(now time.Time) string {
	return now.Local().Format("20060102-150405")
}
