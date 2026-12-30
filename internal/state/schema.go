package state

// The on-disk contract for `.kalfa/state.json` (src/state/schema.ts).
//
// Run state is the one file Kalfa reads back after an upgrade. An interrupted
// run is resumed by a CLI that may be newer than the one that wrote it, and
// the failure mode of guessing is expensive rather than noisy: tasks already
// paid for get run again, or a blocked task's stash ref and provenance are
// quietly dropped. Config and plan files have been validated at the boundary
// since the beginning; this gives run state the same treatment, plus the
// version stamp and ordered migrations that a resumable file needs.

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"os"
	"strconv"

	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// StateSchemaVersion is STATE_SCHEMA_VERSION.
const StateSchemaVersion = 2

// StateProblem is what went wrong, for callers that phrase their own advice.
type StateProblem string

// The state problems.
const (
	// ProblemUnreadable: the file is not JSON at all.
	ProblemUnreadable StateProblem = "unreadable"
	// ProblemInvalid: valid JSON, wrong shape for any version Kalfa knows.
	ProblemInvalid StateProblem = "invalid"
	// ProblemTooNew: written by a newer Kalfa than the one reading it.
	ProblemTooNew StateProblem = "too_new"
)

// StateError is a state file this build cannot use.
type StateError struct {
	Message string
	Problem StateProblem
	Path    string
}

func (e *StateError) Error() string { return e.Message }

// LoadedState is a parsed, migrated state file.
type LoadedState struct {
	Record RunRecord
	// The version as found on disk, before migration. 0 means unstamped.
	DiskVersion int
	// True when the record had to be migrated to be readable by this build.
	Migrated bool
}

// object is a decoded JSON object that remembers what a Go map forgets: its
// keys in JavaScript's own-property order and each value's JSON text, which
// is what a passed-through key is written back from.
type object struct {
	keys   []string
	values map[string]any
	raw    map[string]json.RawMessage
}

// set is `{ ...obj, [key]: value }`: an existing key keeps its place.
func (o *object) set(key string, value any, raw string) {
	if _, ok := o.values[key]; !ok {
		o.keys = jsKeyOrder(append(o.keys, key))
	}
	o.values[key] = value
	o.raw[key] = json.RawMessage(raw)
}

func (o *object) clone() *object {
	out := &object{
		keys:   append([]string(nil), o.keys...),
		values: make(map[string]any, len(o.values)+1),
		raw:    make(map[string]json.RawMessage, len(o.raw)+1),
	}
	for k, v := range o.values {
		out.values[k] = v
	}
	for k, v := range o.raw {
		out.raw[k] = v
	}
	return out
}

// decodeJSON is JSON.parse for state: objects become *object, arrays []any,
// numbers float64 (one too large for a float64 is ±Inf, as in JavaScript). A
// repeated key keeps its first position and its last value, as JSON.parse
// does. A lone surrogate becomes U+FFFD, which a Go string cannot avoid.
func decodeJSON(data []byte) (any, error) {
	if !json.Valid(data) {
		// Unmarshalling into a RawMessage only checks the syntax, and says
		// where it broke.
		var probe json.RawMessage
		if err := json.Unmarshal(data, &probe); err != nil {
			return nil, err
		}
		return nil, errors.New("invalid JSON")
	}
	return decodeValue(bytes.TrimSpace(data))
}

func decodeValue(raw []byte) (any, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, errors.New("empty JSON value")
	}
	switch raw[0] {
	case '{':
		dec := json.NewDecoder(bytes.NewReader(raw))
		if _, err := dec.Token(); err != nil {
			return nil, err
		}
		obj := &object{values: map[string]any{}, raw: map[string]json.RawMessage{}}
		var inserted []string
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
			child, err := decodeValue(val)
			if err != nil {
				return nil, err
			}
			if _, seen := obj.values[key]; !seen {
				inserted = append(inserted, key)
			}
			obj.values[key] = child
			obj.raw[key] = val
		}
		obj.keys = jsKeyOrder(inserted)
		return obj, nil
	case '[':
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil {
			return nil, err
		}
		out := make([]any, len(items))
		for i, item := range items {
			v, err := decodeValue(item)
			if err != nil {
				return nil, err
			}
			out[i] = v
		}
		return out, nil
	case '"', 't', 'f', 'n':
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		return v, nil
	}
	f, err := strconv.ParseFloat(string(raw), 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return nil, err
	}
	return f, nil
}

// kind is validation.Kind for a decoded state value.
func kind(v any) string {
	if _, ok := v.(*object); ok {
		return "object"
	}
	return validation.Kind(v)
}

type migration struct {
	from, to int
	// Pure: takes a record of the from shape, returns one of the to shape.
	migrate func(state *object) *object
}

// migrations are ordered and contiguous: v0 -> v1 -> v2 -> ... Each step is
// applied in turn, so a state file from any released version reaches the
// current shape by replaying the same steps every other reader replays.
var migrations = []migration{
	{
		// Kalfa 0.1.0 wrote no version stamp. Its shape is exactly v1's, so
		// this only stamps the record — nothing is rewritten, renamed or
		// dropped, which is what lets a 0.1.0 run resume without repeating a
		// task it finished.
		from: 0, to: 1,
		migrate: func(state *object) *object {
			out := state.clone()
			out.set("schemaVersion", float64(1), "1")
			return out
		},
	},
	{
		// v2 adds replanning: replans (the planner consulted mid-run) and
		// activePlan (the revision a resume must load instead of the plan
		// file). A v1 run never replanned, so it gets an empty history and no
		// active revision — it resumes against its plan file exactly as
		// before.
		//
		// The bump itself is the point. A v1 reader resuming a v2 run would
		// load the original plan and re-run the task a replan retired;
		// refusing it as "too new" is the correct failure.
		from: 1, to: 2,
		migrate: func(state *object) *object {
			out := state.clone()
			// `state['replans'] ?? []`: null is replaced as well as absent.
			if v, ok := out.values["replans"]; !ok || v == nil {
				out.set("replans", []any{}, "[]")
			}
			out.set("schemaVersion", float64(2), "2")
			return out
		},
	},
}

// formatIssues turns schema issues into something readable without a stack
// trace: formatIssues in src/state/schema.ts, whose header differs from
// validation.FormatIssues'.
func formatIssues(issues []validation.Issue, path string) string {
	return path + " is not valid run state:\n" + validation.FormatIssueLines(issues)
}

// stringifyRaw is JSON.stringify of a value read from the document.
func stringifyRaw(raw json.RawMessage) string {
	s, err := jsstr.Stringify(raw)
	if err != nil {
		return string(raw)
	}
	return s
}

// stateVersion is the version stamp on a parsed state document.
//
// An absent stamp is version 0 — the unversioned shape Kalfa 0.1.0 wrote —
// rather than an error, because those files exist in real repositories with
// real interrupted runs in them.
func stateVersion(state *object, path string) (float64, error) {
	raw, ok := state.values["schemaVersion"]
	if !ok {
		return 0, nil
	}
	f, isNum := raw.(float64)
	if !isNum || math.IsInf(f, 0) || f != math.Trunc(f) || f < 1 {
		return 0, &StateError{
			Message: path + " has an unreadable schemaVersion (" + stringifyRaw(state.raw["schemaVersion"]) + ") — expected a whole number",
			Problem: ProblemInvalid,
			Path:    path,
		}
	}
	return f, nil
}

// ParseState validates and, if needed, migrates a parsed state document:
// parseState. raw is any Go value that encodes to the document — a decoded
// JSON value, a map, a RunRecord or *RunRecord. It is encoded and decoded
// again, so the keys of a Go map come in sorted order, as Go encodes them.
//
// Pure: the caller decides whether a migrated record is worth writing back.
// Fails rather than falling back to an empty run — a resume that silently
// starts from nothing is the expensive failure this whole module exists to
// prevent. The error is always a *StateError.
func ParseState(raw any, path string) (*LoadedState, error) {
	notObject := &StateError{Message: path + " is not a run state object", Problem: ProblemInvalid, Path: path}
	data, err := encodeJSON(raw)
	if err != nil {
		return nil, notObject
	}
	doc, err := decodeJSON(data)
	if err != nil {
		return nil, notObject
	}
	return parseState(doc, path)
}

func parseState(doc any, path string) (*LoadedState, error) {
	state, ok := doc.(*object)
	if !ok {
		return nil, &StateError{Message: path + " is not a run state object", Problem: ProblemInvalid, Path: path}
	}

	disk, err := stateVersion(state, path)
	if err != nil {
		return nil, err
	}
	if disk > StateSchemaVersion {
		return nil, &StateError{
			Message: path + " was written by a newer kalfa (state schema v" + validation.FormatNumber(disk) +
				"; this build reads v" + validation.FormatNumber(StateSchemaVersion) + ")",
			Problem: ProblemTooNew,
			Path:    path,
		}
	}
	diskVersion := int(disk)

	version := diskVersion
	for _, m := range migrations {
		if m.from < version {
			continue
		}
		state = m.migrate(state)
		version = m.to
	}

	p := &stateParser{}
	record := p.runRecord(state)
	if len(p.issues) > 0 {
		return nil, &StateError{Message: formatIssues(p.issues, path), Problem: ProblemInvalid, Path: path}
	}
	return &LoadedState{Record: record, DiskVersion: diskVersion, Migrated: diskVersion != StateSchemaVersion}, nil
}

// ReadStateFile reads state.json, or returns nil, nil when there is none:
// readStateFile.
//
// Absent state is a fact ("nothing has run here"); malformed state is a
// problem, and the difference matters enough to be carried in the type. As
// existsSync does, any failure to stat the path counts as absent. The text
// after "is not valid JSON: " is Go's own error text (ADR 0188, after ADR
// 0158).
func ReadStateFile(path string) (*LoadedState, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, &StateError{Message: path + " is not valid JSON: " + err.Error(), Problem: ProblemUnreadable, Path: path}
	}
	doc, err := decodeJSON(data)
	if err != nil {
		return nil, &StateError{Message: path + " is not valid JSON: " + err.Error(), Problem: ProblemUnreadable, Path: path}
	}
	return parseState(doc, path)
}

// RemedyFor says what the operator should do about a broken or unreadable
// state file.
func RemedyFor(problem StateProblem) string {
	switch problem {
	case ProblemTooNew:
		return "upgrade kalfa to the version that wrote this run, or start a fresh run in a clean checkout"
	case ProblemUnreadable:
		return "the file was likely truncated by a crash — move it aside and start a new run with `kalfa run --new`"
	case ProblemInvalid:
		return "move `.kalfa/state.json` aside and start a new run with `kalfa run --new` — kalfa will not guess at what the run had already done"
	}
	return ""
}

// stateParser is RunRecordSchema written by hand. It reports zod's issues in
// zod's order: an object's keys in schema declaration order, a record's keys
// in object order. Every object is passthrough except landedOverReview.
type stateParser struct {
	issues []validation.Issue
}

func (p *stateParser) add(issue validation.Issue) { p.issues = append(p.issues, issue) }

func (p *stateParser) object(v any, path []string) (*object, bool) {
	obj, ok := v.(*object)
	if !ok {
		p.add(validation.InvalidType(path, "object", kind(v)))
	}
	return obj, ok
}

func (p *stateParser) str(obj *object, key string, path []string, minLen int) string {
	v, ok := obj.values[key]
	at := validation.Join(path, key)
	if !ok {
		p.add(validation.Required(at))
		return ""
	}
	s, isStr := v.(string)
	if !isStr {
		p.add(validation.InvalidType(at, "string", kind(v)))
		return ""
	}
	if minLen > 0 && validation.StringLength(s) < minLen {
		p.add(validation.StringTooShort(at, minLen))
	}
	return s
}

// strDefault is z.string().default(def).
func (p *stateParser) strDefault(obj *object, key string, path []string, def string) string {
	if _, ok := obj.values[key]; !ok {
		return def
	}
	return p.str(obj, key, path, 0)
}

func (p *stateParser) optStr(obj *object, key string, path []string, minLen int) *string {
	if _, ok := obj.values[key]; !ok {
		return nil
	}
	s := p.str(obj, key, path, minLen)
	return &s
}

func (p *stateParser) number(v any, path []string) float64 {
	f, ok := v.(float64)
	if !ok {
		p.add(validation.InvalidType(path, "number", kind(v)))
		return 0
	}
	return f
}

// num is z.number() with an optional default: def nil means required.
func (p *stateParser) num(obj *object, key string, path []string, def *float64) float64 {
	v, ok := obj.values[key]
	if !ok {
		if def != nil {
			return *def
		}
		p.add(validation.Required(validation.Join(path, key)))
		return 0
	}
	return p.number(v, validation.Join(path, key))
}

var zero = new(float64)

func (p *stateParser) optNum(obj *object, key string, path []string) *float64 {
	v, ok := obj.values[key]
	if !ok {
		return nil
	}
	f := p.number(v, validation.Join(path, key))
	return &f
}

// integer is z.number().int().min(minimum).
func (p *stateParser) integer(v any, path []string, minimum float64) int {
	f, ok := v.(float64)
	if !ok {
		p.add(validation.InvalidType(path, "number", kind(v)))
		return 0
	}
	if f != math.Trunc(f) || math.IsInf(f, 0) {
		p.add(validation.NotInteger(path))
	}
	if f < minimum {
		p.add(validation.NumberTooSmall(path, minimum, true))
	}
	return int(f)
}

func (p *stateParser) intField(obj *object, key string, path []string, minimum float64) int {
	v, ok := obj.values[key]
	if !ok {
		p.add(validation.Required(validation.Join(path, key)))
		return 0
	}
	return p.integer(v, validation.Join(path, key), minimum)
}

func (p *stateParser) boolean(obj *object, key string, path []string) bool {
	v, ok := obj.values[key]
	at := validation.Join(path, key)
	if !ok {
		p.add(validation.Required(at))
		return false
	}
	b, isBool := v.(bool)
	if !isBool {
		p.add(validation.InvalidType(at, "boolean", kind(v)))
	}
	return b
}

func (p *stateParser) optBool(obj *object, key string, path []string) *bool {
	if _, ok := obj.values[key]; !ok {
		return nil
	}
	b := p.boolean(obj, key, path)
	return &b
}

func (p *stateParser) enum(obj *object, key string, path []string, options []string) string {
	v, ok := obj.values[key]
	at := validation.Join(path, key)
	if !ok {
		p.add(validation.Required(at))
		return ""
	}
	if s, isStr := v.(string); isStr {
		for _, o := range options {
			if s == o {
				return s
			}
		}
	}
	// validation.Kind does not know the decoded *object; any map reads as
	// "object" to it.
	if _, isObj := v.(*object); isObj {
		v = map[string]any{}
	}
	p.add(validation.InvalidEnum(at, options, v))
	return ""
}

func (p *stateParser) optEnum(obj *object, key string, path []string, options []string) *string {
	if _, ok := obj.values[key]; !ok {
		return nil
	}
	s := p.enum(obj, key, path, options)
	return &s
}

// array is z.array(): absent is nil, and the caller applies a default.
func (p *stateParser) array(obj *object, key string, path []string) ([]any, bool) {
	v, ok := obj.values[key]
	if !ok {
		return nil, false
	}
	items, isArr := v.([]any)
	if !isArr {
		p.add(validation.InvalidType(validation.Join(path, key), "array", kind(v)))
		return nil, false
	}
	return items, true
}

// strings is z.array(z.string()); required says whether absence is an issue.
func (p *stateParser) strings(obj *object, key string, path []string, required bool) []string {
	items, ok := p.array(obj, key, path)
	if !ok {
		if _, present := obj.values[key]; !present && required {
			p.add(validation.Required(validation.Join(path, key)))
		}
		return nil
	}
	out := make([]string, 0, len(items))
	for i, item := range items {
		s, isStr := item.(string)
		if !isStr {
			p.add(validation.InvalidType(validation.Join(path, key, validation.Index(i)), "string", kind(item)))
		}
		out = append(out, s)
	}
	return out
}

// extra collects a passthrough object's keys that are not in its schema, in
// document order. typed, when given, stores a key in a typed field and
// reports whether it did; the key still keeps its place in the order. zod
// never copies a `__proto__` key into its output, so neither does this.
func extra(obj *object, known []string, typed func(key string, v any) bool) Extra {
	var out Extra
	for _, k := range obj.keys {
		if k == "__proto__" || contains(known, k) {
			continue
		}
		if typed != nil && typed(k, obj.values[k]) {
			out.note(k)
			continue
		}
		// Kept as JSON.stringify writes it, so a record that is written and
		// read again holds the same text.
		raw := obj.raw[k]
		if s, err := jsstr.Stringify(raw); err == nil {
			raw = json.RawMessage(s)
		}
		out.setRaw(k, raw)
	}
	return out
}

func (p *stateParser) gate(v any, path []string) GateRecord {
	obj, ok := p.object(v, path)
	if !ok {
		return GateRecord{}
	}
	var g GateRecord
	g.Name = p.str(obj, "name", path, 0)
	g.Ok = p.boolean(obj, "ok", path)
	// z.number().default(0), held in an int (ADR 0162): a fraction, which
	// no producer writes, is refused rather than truncated (ADR 0188).
	if ev, has := obj.values["exitCode"]; has {
		g.ExitCode = p.integer(ev, validation.Join(path, "exitCode"), math.Inf(-1))
	}
	g.Output = p.strDefault(obj, "output", path, "")
	g.DurationMs = p.num(obj, "durationMs", path, zero)
	// The rest of GateResult is not in the schema and passes through; it is
	// typed here when it has the type the TypeScript code writes, and kept in
	// Extra as it is otherwise.
	g.Extra = extra(obj, gateKeys, func(k string, v any) bool {
		s, isStr := v.(string)
		b, isBool := v.(bool)
		switch {
		case k == "skipped" && isBool:
			g.Skipped = &b
		case k == "truncated" && isBool:
			g.Truncated = &b
		case k == "command" && isStr:
			g.Command = &s
		case k == "stdoutPath" && isStr:
			g.StdoutPath = &s
		case k == "stderrPath" && isStr:
			g.StderrPath = &s
		case k == "serveLogPath" && isStr:
			g.ServeLogPath = &s
		case k == "startedUnderLoad" && isStr:
			g.StartedUnderLoad = &s
		case k == "outputs":
			g.Outputs = stringList(v)
			return g.Outputs != nil
		case k == "skippedOutputs":
			g.SkippedOutputs = stringList(v)
			return g.SkippedOutputs != nil
		default:
			return false
		}
		return true
	})
	return g
}

// stringList is v as a list when it is an array of strings only, and nil
// otherwise. An empty array is nil too: the typed field would leave it out
// when the record is written back, and Extra keeps it.
func stringList(v any) []string {
	items, _ := v.([]any)
	var out []string
	for _, item := range items {
		s, isStr := item.(string)
		if !isStr {
			return nil
		}
		out = append(out, s)
	}
	return out
}

var attemptOutcomes = []string{"passed", "gate_failed", "review_failed", "agent_failed"}

func (p *stateParser) attempt(v any, path []string) AttemptRecord {
	obj, ok := p.object(v, path)
	if !ok {
		return AttemptRecord{}
	}
	a := AttemptRecord{
		Attempt:       p.num(obj, "attempt", path, nil),
		AgentCostUsd:  p.num(obj, "agentCostUsd", path, zero),
		ReviewCostUsd: p.num(obj, "reviewCostUsd", path, zero),
		DurationMs:    p.num(obj, "durationMs", path, zero),
		Gates:         []GateRecord{},
	}
	if items, ok := p.array(obj, "gates", path); ok {
		for i, item := range items {
			a.Gates = append(a.Gates, p.gate(item, validation.Join(path, "gates", validation.Index(i))))
		}
	}
	a.ReviewFindings = p.num(obj, "reviewFindings", path, zero)
	a.BlockingFindings = p.num(obj, "blockingFindings", path, zero)
	a.Outcome = AttemptOutcome(p.enum(obj, "outcome", path, attemptOutcomes))
	a.ArtifactsDir = p.optStr(obj, "artifactsDir", path, 0)
	a.Landing = p.optEnum(obj, "landing", path, []string{"conflict", "reverted"})
	a.Producer = p.optStr(obj, "producer", path, 0)
	a.Extra = extra(obj, attemptKeys, func(k string, v any) bool {
		if k != "stoppedBy" {
			return false
		}
		s, ok := v.(string)
		if ok {
			a.StoppedBy = &s
		}
		return ok
	})
	return a
}

var taskStatusValues = []string{"pending", "running", "done", "blocked", "skipped"}

func (p *stateParser) task(v any, path []string) *TaskRecord {
	obj, ok := p.object(v, path)
	if !ok {
		return &TaskRecord{}
	}
	t := &TaskRecord{
		ID:       p.str(obj, "id", path, 1),
		Status:   TaskStatus(p.enum(obj, "status", path, taskStatusValues)),
		Attempts: []AttemptRecord{},
	}
	if items, ok := p.array(obj, "attempts", path); ok {
		for i, item := range items {
			t.Attempts = append(t.Attempts, p.attempt(item, validation.Join(path, "attempts", validation.Index(i))))
		}
	}
	t.Commit = p.optStr(obj, "commit", path, 0)
	t.Reason = p.optStr(obj, "reason", path, 0)
	t.StashRef = p.optStr(obj, "stashRef", path, 0)
	t.BlockedBranch = p.optStr(obj, "blockedBranch", path, 0)
	t.Worktree = p.optStr(obj, "worktree", path, 0)
	t.ProtectedPaths = p.strings(obj, "protectedPaths", path, false)
	t.DiscardedFindings = p.strings(obj, "discardedFindings", path, false)
	if lv, has := obj.values["landedOverReview"]; has {
		t.LandedOverReview = p.landedOverReview(lv, validation.Join(path, "landedOverReview"))
	}
	t.AdrsWritten = p.optNum(obj, "adrsWritten", path)
	t.Kind = p.optStr(obj, "kind", path, 0)
	t.Checked = p.optStr(obj, "checked", path, 0)
	if items, ok := p.array(obj, "criteria", path); ok {
		t.Criteria = []CriterionRecord{}
		for i, item := range items {
			t.Criteria = append(t.Criteria, p.criterion(item, validation.Join(path, "criteria", validation.Index(i))))
		}
	}
	t.Products = p.strings(obj, "products", path, false)
	t.CostUsd = p.num(obj, "costUsd", path, zero)
	t.DurationMs = p.num(obj, "durationMs", path, zero)
	t.Extra = extra(obj, taskKeys, nil)
	return t
}

// criterion does not hold the verdict to the ones this build knows: a newer
// one is no reason to refuse to resume.
func (p *stateParser) criterion(v any, path []string) CriterionRecord {
	obj, ok := p.object(v, path)
	if !ok {
		return CriterionRecord{}
	}
	var c CriterionRecord
	c.Criterion = p.str(obj, "criterion", path, 0)
	c.Verdict = p.str(obj, "verdict", path, 0)
	c.Saw = p.strDefault(obj, "saw", path, "")
	c.Files = p.strings(obj, "files", path, false)
	c.Extra = extra(obj, criterionKeys, nil)
	return c
}

// landedOverReview is the one object in RunRecordSchema that is not
// passthrough: zod strips its unknown keys.
//
// TODO(port): schema.ts says "Passthrough everywhere, deliberately" and then
// leaves this object stripping, so a field a newer Kalfa adds here is deleted
// by the first older write. Ported as written; see ADR 0189.
func (p *stateParser) landedOverReview(v any, path []string) *LandedOverReview {
	obj, ok := p.object(v, path)
	if !ok {
		return nil
	}
	l := &LandedOverReview{}
	l.Attempts = p.intField(obj, "attempts", path, 2)
	l.BlockingSeverity = p.enum(obj, "blockingSeverity", path, []string{"blocker", "major", "minor"})
	l.Findings = p.strings(obj, "findings", path, true)
	if l.Findings == nil {
		l.Findings = []string{}
	}
	l.EvidenceDir = p.str(obj, "evidenceDir", path, 0)
	return l
}

var (
	changeKinds     = []string{"rewrite", "split", "drop", "edit", "remove_dep", "add"}
	isolationValues = []string{"worktree", "none"}
)

func (p *stateParser) replan(v any, path []string) ReplanRecord {
	obj, ok := p.object(v, path)
	if !ok {
		return ReplanRecord{}
	}
	r := ReplanRecord{
		Revision: p.intField(obj, "revision", path, 1),
		At:       p.str(obj, "at", path, 0),
	}
	triggerPath := validation.Join(path, "trigger")
	if tv, has := obj.values["trigger"]; !has {
		p.add(validation.Required(triggerPath))
	} else if tobj, ok := p.object(tv, triggerPath); ok {
		r.Trigger = ReplanTrigger{
			ID:     p.str(tobj, "id", triggerPath, 0),
			Title:  p.str(tobj, "title", triggerPath, 0),
			Reason: p.optStr(tobj, "reason", triggerPath, 0),
			Extra:  extra(tobj, triggerKeys, nil),
		}
	}
	r.Outcome = p.enum(obj, "outcome", path, []string{"revised", "failed"})
	r.Summary = p.optStr(obj, "summary", path, 0)
	r.Changes = []ReplanChange{}
	if items, ok := p.array(obj, "changes", path); ok {
		for i, item := range items {
			cp := validation.Join(path, "changes", validation.Index(i))
			cobj, ok := p.object(item, cp)
			if !ok {
				r.Changes = append(r.Changes, ReplanChange{})
				continue
			}
			r.Changes = append(r.Changes, ReplanChange{
				Kind:  p.enum(cobj, "kind", cp, changeKinds),
				Task:  p.str(cobj, "task", cp, 0),
				Into:  p.strings(cobj, "into", cp, false),
				Dep:   p.optStr(cobj, "dep", cp, 0),
				Why:   p.str(cobj, "why", cp, 0),
				Extra: extra(cobj, changeKeys, nil),
			})
		}
	}
	if items, ok := p.array(obj, "retired", path); ok {
		r.Retired = []RetiredTask{}
		for i, item := range items {
			rp := validation.Join(path, "retired", validation.Index(i))
			robj, ok := p.object(item, rp)
			if !ok {
				r.Retired = append(r.Retired, RetiredTask{})
				continue
			}
			r.Retired = append(r.Retired, RetiredTask{
				ID:    p.str(robj, "id", rp, 0),
				Title: p.str(robj, "title", rp, 0),
				Extra: extra(robj, retiredKeys, nil),
			})
		}
	}
	r.Warnings = p.strings(obj, "warnings", path, false)
	r.PlanFile = p.optStr(obj, "planFile", path, 0)
	r.RationaleFile = p.optStr(obj, "rationaleFile", path, 0)
	r.Error = p.optStr(obj, "error", path, 0)
	r.Tries = p.num(obj, "tries", path, zero)
	r.CostUsd = p.num(obj, "costUsd", path, zero)
	r.Extra = extra(obj, replanKeys, nil)
	return r
}

func (p *stateParser) runRecord(obj *object) RunRecord {
	var r RunRecord
	if v, ok := obj.values["schemaVersion"]; !ok {
		p.add(validation.Required([]string{"schemaVersion"}))
	} else if f, isNum := v.(float64); !isNum || f != StateSchemaVersion {
		p.add(validation.InvalidLiteral([]string{"schemaVersion"}, StateSchemaVersion))
	} else {
		r.SchemaVersion = StateSchemaVersion
	}
	r.RunID = p.str(obj, "runId", nil, 1)
	r.CostIncomplete = p.optBool(obj, "costIncomplete", nil)
	r.CostEstimated = p.optBool(obj, "costEstimated", nil)
	r.StartedAt = p.str(obj, "startedAt", nil, 1)
	r.FinishedAt = p.optStr(obj, "finishedAt", nil, 0)
	r.PlanPath = p.str(obj, "planPath", nil, 0)
	r.Branch = p.optStr(obj, "branch", nil, 0)
	r.BaseCommit = p.optStr(obj, "baseCommit", nil, 0)
	r.RunDir = p.optStr(obj, "runDir", nil, 0)
	r.StoppedEarly = p.optStr(obj, "stoppedEarly", nil, 0)
	r.AbandonedAt = p.optStr(obj, "abandonedAt", nil, 0)
	r.Isolation = p.optEnum(obj, "isolation", nil, isolationValues)
	r.Worktree = p.optStr(obj, "worktree", nil, 0)
	r.BaseBranch = p.optStr(obj, "baseBranch", nil, 0)
	r.SetupCompletedAt = p.optStr(obj, "setupCompletedAt", nil, 0)
	if v, ok := obj.values["parallel"]; ok {
		n := p.integer(v, []string{"parallel"}, 1)
		r.Parallel = &n
	}
	r.ParentRunID = p.optStr(obj, "parentRunId", nil, 1)

	if tv, ok := obj.values["tasks"]; ok {
		if tasks, ok := p.object(tv, []string{"tasks"}); ok {
			// z.record validates every key in object order; zod's output
			// never carries a `__proto__` key.
			for _, id := range tasks.keys {
				rec := p.task(tasks.values[id], []string{"tasks", id})
				if id != "__proto__" {
					r.Tasks.Set(id, rec)
				}
			}
		}
	}

	if av, ok := obj.values["activePlan"]; ok {
		ap := []string{"activePlan"}
		if aobj, ok := p.object(av, ap); ok {
			r.ActivePlan = &ActivePlan{
				Path:     p.str(aobj, "path", ap, 1),
				Revision: p.intField(aobj, "revision", ap, 0),
				Extra:    extra(aobj, activePlanKeys, nil),
			}
		}
	}

	r.Replans = []ReplanRecord{}
	if items, ok := p.array(obj, "replans", nil); ok {
		for i, item := range items {
			r.Replans = append(r.Replans, p.replan(item, []string{"replans", validation.Index(i)}))
		}
	}
	r.Extra = extra(obj, runKeys, nil)
	return r
}
