package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"sort"
	"strconv"

	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/types"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// The run record types from src/types.ts. See ADR 0188 for the data model.
// In short: JSON is written as JSON.stringify writes the record zod parsed —
// the keys RunRecordSchema knows in schema order, then the keys it passed
// through in the order the document had them (integer-like keys first, as
// JavaScript orders them). Optional fields are nil pointers or nil slices
// and are omitted when absent, and a list the TypeScript type requires is
// written as [] when nil, never as null.
//
// The shapes shared with the rest of the port (CostQuality, GateResult) come
// from internal/types, as ADR 0162 requires; state only wraps GateResult to
// keep the keys the schema passes through.

// TaskStatus is a task's place in the run.
type TaskStatus string

// The task statuses, in TaskRecordSchema's enum order.
const (
	TaskPending TaskStatus = "pending"
	TaskRunning TaskStatus = "running"
	TaskDone    TaskStatus = "done"
	TaskBlocked TaskStatus = "blocked"
	TaskSkipped TaskStatus = "skipped"
)

// TaskStatuses lists every TaskStatus in schema order.
var TaskStatuses = []TaskStatus{TaskPending, TaskRunning, TaskDone, TaskBlocked, TaskSkipped}

// Phase is what the run is doing right now.
//
// A live run used to be legible only in retrospect: `builder ok`, `gate pass`,
// `review 2 blocking`, and between those lines minutes of silence in which the
// operator could not tell working from stalled. Naming the phase is what makes
// "which process is running, on what" answerable at any instant.
type Phase string

// The phases.
const (
	PhasePreparing      Phase = "preparing"
	PhaseBuilder        Phase = "builder"
	PhaseCollectingDiff Phase = "collecting_diff"
	PhaseGate           Phase = "gate"
	PhaseReview         Phase = "review"
	PhaseSecondOpinion  Phase = "second_opinion"
	PhaseRetry          Phase = "retry"
	PhaseCommit         Phase = "commit"
	PhaseStash          Phase = "stash"
	PhaseBlocked        Phase = "blocked"
	// PhaseWorktree is parallel lanes: cutting the task's own worktree and
	// running setup in it.
	PhaseWorktree Phase = "worktree"
	// PhaseLanding is parallel lanes: rebasing onto the run branch, landing,
	// re-running gates.
	PhaseLanding Phase = "landing"
)

// PhaseLabel is PHASE_LABEL: how each phase reads in status output.
var PhaseLabel = map[Phase]string{
	PhaseWorktree:       "preparing its worktree",
	PhaseLanding:        "landing on the run branch",
	PhasePreparing:      "preparing prompt",
	PhaseBuilder:        "builder running",
	PhaseCollectingDiff: "collecting diff",
	PhaseGate:           "running gate",
	PhaseReview:         "reviewer running",
	PhaseSecondOpinion:  "reviewer running (second opinion)",
	PhaseRetry:          "persisting retry",
	PhaseCommit:         "committing",
	PhaseStash:          "stashing abandoned work",
	PhaseBlocked:        "writing block report",
}

// CostQuality is types.CostQuality (ADR 0162); use types.CostQualityOf to
// derive one.
type CostQuality = types.CostQuality

// AttemptOutcome is how an attempt ended.
type AttemptOutcome string

// The attempt outcomes.
const (
	OutcomePassed       AttemptOutcome = "passed"
	OutcomeGateFailed   AttemptOutcome = "gate_failed"
	OutcomeReviewFailed AttemptOutcome = "review_failed"
	OutcomeAgentFailed  AttemptOutcome = "agent_failed"
)

// Extra holds the keys a passthrough schema kept without knowing them.
//
// It remembers the order the document had them in, and every value as the
// JSON text it was read from, so they are written back exactly as
// JSON.stringify would write them. Its key order also covers the keys that
// are not in the schema but have a typed field (GateResult.Command,
// AttemptRecord.StoppedBy, ...), so those come back where they were too. The
// zero value is empty and ready to use.
type Extra struct {
	// order is every passed-through key in document order, including those
	// held in a typed field rather than in values.
	order []string
	// values holds the keys that have no typed field.
	values map[string]json.RawMessage
}

// Keys returns the keys Extra holds a value for, in document order.
func (e Extra) Keys() []string {
	var out []string
	for _, k := range e.order {
		if _, ok := e.values[k]; ok {
			out = append(out, k)
		}
	}
	return out
}

// Len is the number of keys Extra holds a value for.
func (e Extra) Len() int { return len(e.values) }

// Raw returns a key's value as JSON text.
func (e Extra) Raw(key string) (json.RawMessage, bool) {
	v, ok := e.values[key]
	return v, ok
}

// Get returns a key's value decoded as encoding/json decodes into any.
func (e Extra) Get(key string) (any, bool) {
	raw, ok := e.values[key]
	if !ok {
		return nil, false
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, false
	}
	return v, true
}

// Set stores value, encoded as JSON, under key. A new key goes last; an
// existing one keeps its place.
func (e *Extra) Set(key string, value any) error {
	raw, err := encodeJSON(value)
	if err != nil {
		return err
	}
	raw, err = normalize(raw)
	if err != nil {
		return err
	}
	e.setRaw(key, raw)
	return nil
}

// Delete removes key.
func (e *Extra) Delete(key string) {
	if _, ok := e.values[key]; !ok {
		return
	}
	delete(e.values, key)
	for i, k := range e.order {
		if k == key {
			e.order = append(e.order[:i:i], e.order[i+1:]...)
			break
		}
	}
}

func (e *Extra) setRaw(key string, raw json.RawMessage) {
	if e.values == nil {
		e.values = map[string]json.RawMessage{}
	}
	if _, ok := e.values[key]; !ok {
		e.note(key)
	}
	e.values[key] = raw
}

// note records key's position without a value: a passed-through key that a
// typed field holds.
func (e *Extra) note(key string) {
	for _, k := range e.order {
		if k == key {
			return
		}
	}
	e.order = append(e.order, key)
}

// GateRecord is a types.GateResult as the state file holds it: the shared
// shape plus the keys GateResultSchema passes through without knowing them
// (ADR 0162). Only name, ok, exitCode, output and durationMs are in the
// schema; the other fields of GateResult pass through and are typed when they
// have the type Kalfa writes.
type GateRecord struct {
	types.GateResult
	Extra Extra `json:"-"`
}

// AttemptRecord is one attempt at a task.
type AttemptRecord struct {
	Attempt          float64        `json:"attempt"`
	AgentCostUsd     float64        `json:"agentCostUsd"`
	ReviewCostUsd    float64        `json:"reviewCostUsd"`
	DurationMs       float64        `json:"durationMs"`
	Gates            []GateRecord   `json:"gates"`
	ReviewFindings   float64        `json:"reviewFindings"`
	BlockingFindings float64        `json:"blockingFindings"`
	Outcome          AttemptOutcome `json:"outcome"`
	// Where this attempt's complete evidence lives, repo-relative.
	ArtifactsDir *string `json:"artifactsDir,omitempty"`
	// Parallel lanes: "conflict" or "reverted" when the attempt passed its own
	// gates and review, then failed to land.
	Landing *string `json:"landing,omitempty"`
	// "cost_ceiling" when a cost ceiling ended the attempt before its review
	// ran. Not in the schema: passed through.
	StoppedBy *string `json:"stoppedBy,omitempty"`
	// Who made a non-build task's product, e.g. "codex:gpt-5". Absent on a
	// build task.
	Producer *string `json:"producer,omitempty"`
	Extra    Extra   `json:"-"`
}

// CheckedByReview is TaskRecord.Checked of a product that landed: no test
// stands behind it.
const CheckedByReview = "reviewed, not tested"

// CriterionRecord is a types.CriterionVerdict as the state file holds it,
// with the keys passed through without knowing them.
type CriterionRecord struct {
	types.CriterionVerdict
	Extra Extra `json:"-"`
}

// LandedOverReview records a task that landed although review still had
// blocking findings. Its schema strips unknown keys (ADR 0189).
type LandedOverReview struct {
	Attempts         int      `json:"attempts"`
	BlockingSeverity string   `json:"blockingSeverity"`
	Findings         []string `json:"findings"`
	EvidenceDir      string   `json:"evidenceDir"`
}

// TaskRecord is one task's record in the run.
type TaskRecord struct {
	ID       string          `json:"id"`
	Status   TaskStatus      `json:"status"`
	Attempts []AttemptRecord `json:"attempts"`
	Commit   *string         `json:"commit,omitempty"`
	// Set when status is blocked or skipped.
	Reason *string `json:"reason,omitempty"`
	// Stash ref holding the abandoned work, when a blocked task was stashed.
	StashRef *string `json:"stashRef,omitempty"`
	// Parallel lanes: the branch a blocked task's abandoned work was
	// committed to, instead of a stash.
	BlockedBranch *string `json:"blockedBranch,omitempty"`
	// Parallel lanes: the task's own worktree, while it is running.
	Worktree *string `json:"worktree,omitempty"`
	// Test or check files this task modified. Surfaced for human review.
	ProtectedPaths []string `json:"protectedPaths,omitzero"`
	// Review findings git refuted, one line each.
	DiscardedFindings []string          `json:"discardedFindings,omitzero"`
	LandedOverReview  *LandedOverReview `json:"landedOverReview,omitempty"`
	// Decision records this task produced.
	AdrsWritten *float64 `json:"adrsWritten,omitempty"`
	// The next four are only on a non-build task. Its plan kind.
	Kind *string `json:"kind,omitempty"`
	// CheckedByReview once the task is done.
	Checked *string `json:"checked,omitempty"`
	// What the latest review decided about each criterion.
	Criteria []CriterionRecord `json:"criteria,omitzero"`
	// The repository paths of the product's files, once the task is done.
	Products   []string `json:"products,omitzero"`
	CostUsd    float64  `json:"costUsd"`
	DurationMs float64  `json:"durationMs"`
	Extra      Extra    `json:"-"`
}

// ActivePlan is the plan revision a run is executing after a replan.
type ActivePlan struct {
	Path     string `json:"path"`
	Revision int    `json:"revision"`
	Extra    Extra  `json:"-"`
}

// ReplanTrigger is the task whose block caused a replan.
type ReplanTrigger struct {
	ID     string  `json:"id"`
	Title  string  `json:"title"`
	Reason *string `json:"reason,omitempty"`
	Extra  Extra   `json:"-"`
}

// ReplanChange is one line of a revision: what the planner changed and its
// stated reason.
type ReplanChange struct {
	// rewrite, split, drop, edit, remove_dep or add.
	Kind string `json:"kind"`
	// The task the change is about, as it was named before the revision.
	Task string `json:"task"`
	// For rewrite/split/add: the ids that replace or are added.
	Into []string `json:"into,omitzero"`
	// For remove_dep: the dependency edge that was removed.
	Dep   *string `json:"dep,omitempty"`
	Why   string  `json:"why"`
	Extra Extra   `json:"-"`
}

// RetiredTask is a task taken out of the plan by a revision.
type RetiredTask struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Extra Extra  `json:"-"`
}

// ReplanRecord is the planner being consulted after a task blocked.
type ReplanRecord struct {
	// 1-based; the plan file written is plan.rev-<revision>.json.
	Revision int           `json:"revision"`
	At       string        `json:"at"`
	Trigger  ReplanTrigger `json:"trigger"`
	// revised or failed.
	Outcome string `json:"outcome"`
	// One sentence from the planner on what it decided.
	Summary *string        `json:"summary,omitempty"`
	Changes []ReplanChange `json:"changes"`
	// Tasks taken out of the plan by this revision, with titles for the board.
	Retired []RetiredTask `json:"retired,omitzero"`
	// Dependency-shape warnings on the revised plan.
	Warnings []string `json:"warnings,omitzero"`
	// Repo-relative path of the revised plan in the run's state directory.
	PlanFile *string `json:"planFile,omitempty"`
	// Repo-relative path of the human-readable rationale beside it.
	RationaleFile *string `json:"rationaleFile,omitempty"`
	// Why the replan failed, when it did.
	Error *string `json:"error,omitempty"`
	// Planner tries, including the repair rounds.
	Tries   float64 `json:"tries"`
	CostUsd float64 `json:"costUsd"`
	Extra   Extra   `json:"-"`
}

// RunRecord is the record of one run: the content of state.json.
type RunRecord struct {
	// The shape this record was written in — see StateSchemaVersion.
	SchemaVersion int    `json:"schemaVersion"`
	RunID         string `json:"runId"`
	// True when some agent could not report its cost, so totals are a floor.
	CostIncomplete *bool `json:"costIncomplete,omitempty"`
	// True when some cost in the totals is an estimate from token counts
	// rather than a figure the vendor reported.
	CostEstimated *bool   `json:"costEstimated,omitempty"`
	StartedAt     string  `json:"startedAt"`
	FinishedAt    *string `json:"finishedAt,omitempty"`
	PlanPath      string  `json:"planPath"`
	Branch        *string `json:"branch,omitempty"`
	BaseCommit    *string `json:"baseCommit,omitempty"`
	// Repo-relative run directory holding this run's artifacts.
	RunDir *string `json:"runDir,omitempty"`
	// Set when the run stopped before finishing the plan, with the reason.
	StoppedEarly *string `json:"stoppedEarly,omitempty"`
	// Set when the run was left unfinished on purpose, by `kalfa auto
	// --new`: when it was abandoned. Autopilot no longer counts it as
	// unfinished; it is kept as a record, not cleared on resume (ADR 0320).
	AbandonedAt *string `json:"abandonedAt,omitempty"`
	// "worktree" or "none". Absent means none: in the main checkout.
	Isolation *string `json:"isolation,omitempty"`
	// Absolute path of the run's worktree, when Isolation is worktree.
	Worktree *string `json:"worktree,omitempty"`
	// The branch the run started from.
	BaseBranch *string `json:"baseBranch,omitempty"`
	// When isolation.setup last completed in the current worktree.
	SetupCompletedAt *string `json:"setupCompletedAt,omitempty"`
	// policy.parallel as this run used it, when more than one.
	Parallel *int `json:"parallel,omitempty"`
	// The run this one follows up.
	ParentRunID *string `json:"parentRunId,omitempty"`
	// The run's tasks, in the order Object.values(record.tasks) lists them.
	Tasks Tasks `json:"tasks"`
	// The plan this run is executing, when a replan has replaced the one it
	// started with.
	ActivePlan *ActivePlan `json:"activePlan,omitempty"`
	// Every time the planner was consulted mid-run, in order. nil (absent)
	// on a record that was never parsed; a parsed record has [] at least.
	Replans []ReplanRecord `json:"replans,omitzero"`
	Extra   Extra          `json:"-"`
}

// Tasks is the run's task map with its order: record.tasks.
//
// It keeps JavaScript's own-property order — integer-like ids ascending, then
// the rest in insertion order, which for a record read from disk is the
// order the file had them in. Object.values(record.tasks) lists tasks in that
// order, and both status output and cost sums iterate it (a floating-point
// sum depends on its order), so a Go map alone would not do. Use Keys or
// Values to iterate; never range over a map of tasks. The zero value is empty
// and ready to use.
type Tasks struct {
	order []string
	byID  map[string]*TaskRecord
}

// Get returns the task with this id.
func (t *Tasks) Get(id string) (*TaskRecord, bool) {
	rec, ok := t.byID[id]
	return rec, ok
}

// Set stores rec under id. A new id goes last (or among the integer-like
// ids, as JavaScript places it); an existing one keeps its place.
func (t *Tasks) Set(id string, rec *TaskRecord) {
	if t.byID == nil {
		t.byID = map[string]*TaskRecord{}
	}
	if _, ok := t.byID[id]; !ok {
		t.order = append(t.order, id)
	}
	t.byID[id] = rec
}

// Delete removes the task with this id.
func (t *Tasks) Delete(id string) {
	if _, ok := t.byID[id]; !ok {
		return
	}
	delete(t.byID, id)
	for i, k := range t.order {
		if k == id {
			t.order = append(t.order[:i:i], t.order[i+1:]...)
			break
		}
	}
}

// Len is the number of tasks.
func (t *Tasks) Len() int { return len(t.order) }

// Keys returns the task ids in Object.keys(record.tasks) order.
func (t *Tasks) Keys() []string { return jsKeyOrder(t.order) }

// Values returns the tasks in Keys order: Object.values(record.tasks).
func (t *Tasks) Values() []*TaskRecord {
	keys := t.Keys()
	out := make([]*TaskRecord, len(keys))
	for i, k := range keys {
		out[i] = t.byID[k]
	}
	return out
}

// jsKeyOrder orders keys given in insertion order as JavaScript enumerates an
// object's own properties: integer-like keys ascending, then the rest in
// insertion order.
func jsKeyOrder(keys []string) []string {
	var ints, rest []string
	for _, k := range keys {
		if validation.IsArrayIndex(k) {
			ints = append(ints, k)
		} else {
			rest = append(rest, k)
		}
	}
	sort.SliceStable(ints, func(i, j int) bool {
		a, _ := strconv.ParseUint(ints[i], 10, 64)
		b, _ := strconv.ParseUint(ints[j], 10, 64)
		return a < b
	})
	return append(ints, rest...)
}

// MarshalJSON writes the tasks as an object in Keys order.
func (t Tasks) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, k := range t.Keys() {
		if i > 0 {
			b.WriteByte(',')
		}
		key, err := encodeJSON(k)
		if err != nil {
			return nil, err
		}
		val, err := encodeJSON(t.byID[k])
		if err != nil {
			return nil, err
		}
		b.Write(key)
		b.WriteByte(':')
		b.Write(val)
	}
	b.WriteByte('}')
	return normalize(b.Bytes())
}

// encodeJSON is json.Marshal without HTML escaping, as JSON.stringify writes
// `<`, `>` and `&`. A Marshaler's output is compacted by the outer encoder
// with the outer encoder's setting, so this must not escape either (ADR 0156).
//
// A Marshaler is called directly: Go's encoder escapes U+2028 and U+2029 in
// whatever a Marshaler returns, which JSON.stringify does not.
func encodeJSON(v any) ([]byte, error) {
	if m, ok := v.(json.Marshaler); ok {
		if rv := reflect.ValueOf(v); rv.Kind() == reflect.Pointer && rv.IsNil() {
			return []byte("null"), nil
		}
		return m.MarshalJSON()
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// normalize rewrites JSON text as JSON.stringify would write it: integer-like
// keys first, numbers in JavaScript's form, U+2028 and U+2029 unescaped.
func normalize(data []byte) ([]byte, error) {
	s, err := jsstr.Stringify(data)
	if err != nil {
		return nil, err
	}
	return []byte(s), nil
}

// field is one key of an encoded object.
type field struct {
	key string
	val json.RawMessage
}

// objectFields splits an encoded JSON object into its keys, in order.
func objectFields(data []byte) ([]field, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil {
		return nil, err
	} else if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, errors.New("state: not a JSON object")
	}
	var out []field
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, _ := tok.(string)
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return nil, err
		}
		out = append(out, field{key, val})
	}
	return out, nil
}

// marshalObject writes a passthrough object as zod's output, stringified:
// first the schema's keys (schemaKeys) in struct order, then the passed-
// through keys in extra's order, whether a typed field or extra holds them,
// then any typed non-schema field extra has never seen (set by Go code), then
// normalize puts integer-like keys first. known is a struct with no
// MarshalJSON of its own.
func marshalObject(known any, schemaKeys []string, extra Extra) ([]byte, error) {
	base, err := encodeJSON(known)
	if err != nil {
		return nil, err
	}
	fields, err := objectFields(base)
	if err != nil {
		return nil, err
	}
	typed := map[string]json.RawMessage{}
	var b bytes.Buffer
	b.WriteByte('{')
	first := true
	write := func(key string, val json.RawMessage) error {
		k, err := encodeJSON(key)
		if err != nil {
			return err
		}
		if !first {
			b.WriteByte(',')
		}
		first = false
		b.Write(k)
		b.WriteByte(':')
		b.Write(val)
		return nil
	}
	for _, f := range fields {
		if contains(schemaKeys, f.key) {
			if err := write(f.key, f.val); err != nil {
				return nil, err
			}
		} else {
			typed[f.key] = f.val
		}
	}
	done := map[string]bool{}
	for _, k := range extra.order {
		if val, ok := typed[k]; ok {
			done[k] = true
			if err := write(k, val); err != nil {
				return nil, err
			}
		} else if val, ok := extra.values[k]; ok {
			if err := write(k, val); err != nil {
				return nil, err
			}
		}
	}
	for _, f := range fields {
		if _, isTyped := typed[f.key]; isTyped && !done[f.key] {
			if err := write(f.key, f.val); err != nil {
				return nil, err
			}
		}
	}
	b.WriteByte('}')
	return normalize(b.Bytes())
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// The keys each schema object declares, in declaration order.
var (
	gateKeys       = []string{"name", "ok", "exitCode", "output", "durationMs"}
	attemptKeys    = []string{"attempt", "agentCostUsd", "reviewCostUsd", "durationMs", "gates", "reviewFindings", "blockingFindings", "outcome", "artifactsDir", "landing", "producer"}
	taskKeys       = []string{"id", "status", "attempts", "commit", "reason", "stashRef", "blockedBranch", "worktree", "protectedPaths", "discardedFindings", "landedOverReview", "adrsWritten", "kind", "checked", "criteria", "products", "costUsd", "durationMs"}
	criterionKeys  = []string{"criterion", "verdict", "saw", "files"}
	activePlanKeys = []string{"path", "revision"}
	triggerKeys    = []string{"id", "title", "reason"}
	changeKeys     = []string{"kind", "task", "into", "dep", "why"}
	retiredKeys    = []string{"id", "title"}
	replanKeys     = []string{"revision", "at", "trigger", "outcome", "summary", "changes", "retired", "warnings", "planFile", "rationaleFile", "error", "tries", "costUsd"}
	runKeys        = []string{"schemaVersion", "runId", "costIncomplete", "costEstimated", "startedAt", "finishedAt", "planPath", "branch", "baseCommit", "runDir", "stoppedEarly", "abandonedAt", "isolation", "worktree", "baseBranch", "setupCompletedAt", "parallel", "parentRunId", "tasks", "activePlan", "replans"}
)

// MarshalJSON writes the gate result with its passed-through keys.
func (g GateRecord) MarshalJSON() ([]byte, error) {
	return marshalObject(g.GateResult, gateKeys, g.Extra)
}

// MarshalJSON writes the verdict with its passed-through keys. nil Files is
// written as [].
func (c CriterionRecord) MarshalJSON() ([]byte, error) {
	if c.Files == nil {
		c.Files = []string{}
	}
	return marshalObject(c.CriterionVerdict, criterionKeys, c.Extra)
}

// MarshalJSON writes the attempt with its passed-through keys. nil Gates is
// written as [].
func (a AttemptRecord) MarshalJSON() ([]byte, error) {
	type plain AttemptRecord
	if a.Gates == nil {
		a.Gates = []GateRecord{}
	}
	return marshalObject(plain(a), attemptKeys, a.Extra)
}

// MarshalJSON writes the landing record. nil Findings is written as [].
func (l LandedOverReview) MarshalJSON() ([]byte, error) {
	type plain LandedOverReview
	if l.Findings == nil {
		l.Findings = []string{}
	}
	b, err := encodeJSON(plain(l))
	if err != nil {
		return nil, err
	}
	return normalize(b)
}

// MarshalJSON writes the task with its passed-through keys. nil Attempts is
// written as [].
func (t TaskRecord) MarshalJSON() ([]byte, error) {
	type plain TaskRecord
	if t.Attempts == nil {
		t.Attempts = []AttemptRecord{}
	}
	return marshalObject(plain(t), taskKeys, t.Extra)
}

// MarshalJSON writes the active plan with its passed-through keys.
func (a ActivePlan) MarshalJSON() ([]byte, error) {
	type plain ActivePlan
	return marshalObject(plain(a), activePlanKeys, a.Extra)
}

// MarshalJSON writes the trigger with its passed-through keys.
func (r ReplanTrigger) MarshalJSON() ([]byte, error) {
	type plain ReplanTrigger
	return marshalObject(plain(r), triggerKeys, r.Extra)
}

// MarshalJSON writes the change with its passed-through keys.
func (c ReplanChange) MarshalJSON() ([]byte, error) {
	type plain ReplanChange
	return marshalObject(plain(c), changeKeys, c.Extra)
}

// MarshalJSON writes the retired task with its passed-through keys.
func (r RetiredTask) MarshalJSON() ([]byte, error) {
	type plain RetiredTask
	return marshalObject(plain(r), retiredKeys, r.Extra)
}

// MarshalJSON writes the replan with its passed-through keys. nil Changes is
// written as [].
func (r ReplanRecord) MarshalJSON() ([]byte, error) {
	type plain ReplanRecord
	if r.Changes == nil {
		r.Changes = []ReplanChange{}
	}
	return marshalObject(plain(r), replanKeys, r.Extra)
}

// MarshalJSON writes the run record with its passed-through keys, as
// JSON.stringify(record) writes the record RunRecordSchema returned. Go's own
// encoder, wrapping it, escapes <, > and & unless told not to, and U+2028 and
// U+2029 always; the value is the same, but the text is not. Use Stringify
// to get JSON.stringify's text.
func (r RunRecord) MarshalJSON() ([]byte, error) {
	type plain RunRecord
	return marshalObject(plain(r), runKeys, r.Extra)
}

// Stringify is JSON.stringify(record): the record as minified JSON text.
func (r RunRecord) Stringify() (string, error) {
	b, err := encodeJSON(r)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
