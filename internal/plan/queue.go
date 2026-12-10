package plan

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// The goal queue, kalfa.queue.json, ported from src/queue/schema.ts and the
// file half of src/queue/file.ts. The commands that edit the queue belong to
// internal/queue (G4), which imports these types from here (ADR 0198). The
// queue lock they hold is in internal/state (ADR 0200).

// QueueFile is the queue file's name, at the root of the checkout, committed
// like the plan.
const QueueFile = "kalfa.queue.json"

// GoalStatus is a queued goal's status.
type GoalStatus string

// The five goal statuses.
const (
	GoalPending GoalStatus = "pending"
	GoalRunning GoalStatus = "running"
	GoalDone    GoalStatus = "done"
	GoalFailed  GoalStatus = "failed"
	GoalSkipped GoalStatus = "skipped"
)

var goalStatuses = []string{"pending", "running", "done", "failed", "skipped"}

// IsRepoRelativePath reports whether path is repository-relative: not
// absolute under either POSIX or win32 rules (a queue file written on Windows
// is read on Linux and vice versa), with no drive letter (`D:spec.md` is
// relative to the current directory of drive D, not to the repository), and
// with no `..` segment under either separator. Both rules are applied by
// hand, so the answer does not depend on the OS.
func IsRepoRelativePath(path string) bool {
	// posix.isAbsolute, and win32.isAbsolute's leading separator (which
	// includes UNC paths).
	if strings.HasPrefix(path, "/") || strings.HasPrefix(path, `\`) {
		return false
	}
	// win32.isAbsolute's `C:\` and `C:/` are covered by /^[A-Za-z]:/.
	if len(path) >= 2 && isASCIILetter(path[0]) && path[1] == ':' {
		return false
	}
	for _, segment := range strings.Split(strings.ReplaceAll(path, `\`, "/"), "/") {
		if segment == ".." {
			return false
		}
	}
	return true
}

func isASCIILetter(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

// Goal is one queued goal. Its JSON keys are in GoalSchema's declaration
// order; optional fields are nil when absent.
type Goal struct {
	ID          string     `json:"id"`
	Goal        string     `json:"goal"`
	Spec        *string    `json:"spec,omitempty"`
	Status      GoalStatus `json:"status"`
	ChainID     *string    `json:"chainId,omitempty"`
	FinalBranch *string    `json:"finalBranch,omitempty"`
	EndReason   *string    `json:"endReason,omitempty"`
	CostUSD     *float64   `json:"costUsd,omitempty"`
	StartedAt   *string    `json:"startedAt,omitempty"`
	FinishedAt  *string    `json:"finishedAt,omitempty"`
	Reason      *string    `json:"reason,omitempty"`
}

// Queue is the queue file.
type Queue struct {
	Version int    `json:"version"`
	Goals   []Goal `json:"goals"`
}

var goalKeys = []string{
	"id", "goal", "spec", "status", "chainId", "finalBranch", "endReason",
	"costUsd", "startedAt", "finishedAt", "reason",
}
var queueKeys = []string{"version", "goals"}

var goalIDPattern = regexp.MustCompile(`^G[1-9][0-9]*$`)

const (
	goalIDMessage    = "must be G followed by a number from 1, e.g. G1"
	notEmptyMessage  = "must not be empty"
	repoRelativeText = `must be a repository-relative path, not absolute and without ".."`
)

func (p *parser) goal(v any, path []string) (Goal, validation.Status) {
	obj, ok := validation.AsObject(v)
	if !ok {
		p.add(validation.InvalidType(path, "object", validation.Kind(v)))
		return Goal{}, validation.Aborted
	}
	var g Goal
	status := validation.Valid
	field := func(key string) (any, bool, []string) {
		val, present := obj[key]
		return val, present, validation.Join(path, key)
	}
	optStr := func(key string) *string {
		val, present, at := field(key)
		s, st := p.optString(val, present, at)
		status = status.Merge(st)
		return s
	}

	val, present, at := field("id")
	var st validation.Status
	g.ID, st = p.str(val, present, at, 0)
	status = status.Merge(st)
	if st != validation.Aborted && !goalIDPattern.MatchString(g.ID) {
		p.add(validation.Custom(at, goalIDMessage))
		status = status.Merge(validation.Dirty)
	}

	val, present, at = field("goal")
	g.Goal, st = p.str(val, present, at, 0)
	status = status.Merge(st)
	if st != validation.Aborted && validation.StringLength(g.Goal) < 1 {
		p.add(validation.Custom(at, notEmptyMessage))
		status = status.Merge(validation.Dirty)
	}

	if val, present, at := field("spec"); present {
		spec, st := p.str(val, true, at, 0)
		status = status.Merge(st)
		if st != validation.Aborted {
			if validation.StringLength(spec) < 1 {
				p.add(validation.Custom(at, notEmptyMessage))
				status = status.Merge(validation.Dirty)
			}
			// The refine runs on a dirty string too, as zod's ZodEffects does.
			if !IsRepoRelativePath(spec) {
				p.add(validation.Custom(at, repoRelativeText))
				status = status.Merge(validation.Dirty)
			}
			g.Spec = &spec
		}
	}

	val, present, at = field("status")
	s, st := p.enum(val, present, at, goalStatuses)
	g.Status = GoalStatus(s)
	status = status.Merge(st)

	g.ChainID = optStr("chainId")
	g.FinalBranch = optStr("finalBranch")
	g.EndReason = optStr("endReason")

	if val, present, at := field("costUsd"); present {
		if f, ok := numberOf(val); ok && math.IsNaN(f) {
			// zod's z.number() refuses NaN as a type, before .finite() runs.
			p.add(validation.InvalidType(at, "number", "nan"))
			status = status.Merge(validation.Aborted)
		} else if ok {
			if math.IsInf(f, 0) {
				p.add(validation.NumberNotFinite(at))
				status = status.Merge(validation.Dirty)
			}
			if f < 0 {
				p.add(validation.NumberTooSmall(at, 0, true))
				status = status.Merge(validation.Dirty)
			}
			g.CostUSD = &f
		} else {
			p.add(validation.InvalidType(at, "number", validation.Kind(val)))
			status = status.Merge(validation.Aborted)
		}
	}

	g.StartedAt = optStr("startedAt")
	g.FinishedAt = optStr("finishedAt")
	g.Reason = optStr("reason")

	status = status.Merge(p.unknownKeys(v, goalKeys, path))
	return g, status
}

func (p *parser) queue(v any) (Queue, validation.Status) {
	var path []string
	obj, ok := validation.AsObject(v)
	if !ok {
		p.add(validation.InvalidType(path, "object", validation.Kind(v)))
		return Queue{}, validation.Aborted
	}
	var q Queue
	status := validation.Valid
	if n, ok := numberOf(obj["version"]); ok && n == 1 {
		q.Version = 1
	} else {
		p.add(validation.InvalidLiteral([]string{"version"}, 1))
		status = validation.Aborted
	}

	goalsPath := []string{"goals"}
	goals, present := obj["goals"]
	if !present {
		p.add(validation.Required(goalsPath))
		status = validation.Aborted
	} else if arr, ok := goals.([]any); !ok {
		p.add(validation.InvalidType(goalsPath, "array", validation.Kind(goals)))
		status = validation.Aborted
	} else {
		q.Goals = make([]Goal, 0, len(arr))
		for i, el := range arr {
			g, st := p.goal(el, validation.Join(goalsPath, validation.Index(i)))
			status = status.Merge(st)
			q.Goals = append(q.Goals, g)
		}
	}

	status = status.Merge(p.unknownKeys(v, queueKeys, path))
	return q, status
}

// refineQueue is QueueSchema's superRefine.
func (p *parser) refineQueue(q Queue) {
	seen := map[string]bool{}
	for i, g := range q.Goals {
		at := validation.Join([]string{"goals"}, validation.Index(i))
		if seen[g.ID] {
			p.add(validation.Custom(validation.Join(at, "id"), "duplicate goal id "+g.ID))
		}
		seen[g.ID] = true
		if g.Status == GoalFailed && (g.Reason == nil || *g.Reason == "") {
			p.add(validation.Custom(validation.Join(at, "reason"), "a failed goal needs a reason"))
		}
	}
}

// ParseQueue validates a decoded JSON value as QueueSchema does. Numbers may
// be float64 or json.Number; a json.Number past float64's range is ±Inf, as
// JSON.parse reads it. Objects may be map[string]any or *jsstr.Object. It
// returns every issue zod would report, in zod's order; the queue is only
// meaningful when there are none.
func ParseQueue(raw any) (Queue, []validation.Issue) {
	p := &parser{}
	q, status := p.queue(plainValue(raw))
	// zod runs the superRefine only when the object did not abort.
	if status != validation.Aborted {
		p.refineQueue(q)
	}
	if len(p.issues) > 0 {
		return Queue{}, p.issues
	}
	return q, nil
}

// QueueFileError is a queue file that cannot be read or does not validate.
// It is never rewritten.
type QueueFileError struct {
	Message string
	Path    string
}

func (e *QueueFileError) Error() string { return e.Message }

// QueuePath is the queue file's absolute path under cwd.
func QueuePath(cwd string) string {
	path := filepath.Join(cwd, QueueFile)
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

// ReadQueue reads and validates the queue file. A missing file is an empty
// queue; anything else that goes wrong is a *QueueFileError.
func ReadQueue(cwd string) (Queue, error) {
	path := QueuePath(cwd)
	text, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Queue{Version: 1, Goals: []Goal{}}, nil
		}
		return Queue{}, &QueueFileError{Message: "cannot read " + path + ": " + err.Error(), Path: path}
	}
	raw, err := decodeJSONNumbers(text)
	if err != nil {
		// Go's decoder text, exempt from byte parity as ADR 0158 explains.
		return Queue{}, &QueueFileError{Message: path + " is not valid JSON: " + err.Error(), Path: path}
	}
	q, issues := ParseQueue(raw)
	if len(issues) > 0 {
		return Queue{}, &QueueFileError{
			Message: path + " is not a valid queue file:\n" + validation.FormatValidationErrors(issues),
			Path:    path,
		}
	}
	return q, nil
}

// decodeJSONNumbers is JSON.parse(text) with numbers kept as json.Number, so
// that 1e309 reaches the schema as +Inf instead of failing to decode.
func decodeJSONNumbers(text []byte) (any, error) {
	if err := jsonSyntaxError(text); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(text))
	dec.UseNumber()
	var raw any
	if err := dec.Decode(&raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// value is q as the decoded JSON ParseQueue takes, built by hand so that a
// non-finite cost reaches the schema's finite check instead of failing
// json.Marshal.
func (q Queue) value() any {
	goals := make([]any, len(q.Goals))
	for i, g := range q.Goals {
		obj := map[string]any{"id": g.ID, "goal": g.Goal, "status": string(g.Status)}
		set := func(key string, v *string) {
			if v != nil {
				obj[key] = *v
			}
		}
		set("spec", g.Spec)
		set("chainId", g.ChainID)
		set("finalBranch", g.FinalBranch)
		set("endReason", g.EndReason)
		if g.CostUSD != nil {
			obj["costUsd"] = *g.CostUSD
		}
		set("startedAt", g.StartedAt)
		set("finishedAt", g.FinishedAt)
		set("reason", g.Reason)
		goals[i] = obj
	}
	return map[string]any{"version": q.Version, "goals": goals}
}

// WriteQueue validates q, then writes it atomically: two-space JSON and a
// newline to kalfa.queue.json.<pid>.tmp in cwd, renamed over the queue file.
// The temp file is removed when the write or the rename fails. An invalid
// queue is refused with every issue and nothing is written.
func WriteQueue(cwd string, q Queue) error {
	path := QueuePath(cwd)
	valid, issues := ParseQueue(q.value())
	if len(issues) > 0 {
		return errors.New("refusing to write an invalid queue to " + path + ":\n" + validation.FormatValidationErrors(issues))
	}
	minified, err := json.Marshal(valid)
	if err != nil {
		return err
	}
	text, err := jsstr.StringifyIndent(minified, "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(cwd, QueueFile+"."+strconv.Itoa(os.Getpid())+".tmp")
	if err := os.WriteFile(tmp, []byte(text+"\n"), 0o644); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// NextGoalId is G plus one more than the highest existing goal number, or G1
// for an empty queue. The schema allows any number of digits, so the numbers
// are compared as big integers: a float64 loses precision above 2^53 and
// would repeat an id. An id that is not G and digits counts as 0.
func NextGoalId(q Queue) string {
	highest := new(big.Int)
	for _, g := range q.Goals {
		n, ok := new(big.Int).SetString(strings.TrimPrefix(g.ID, "G"), 10)
		if ok && n.Cmp(highest) > 0 {
			highest = n
		}
	}
	return "G" + highest.Add(highest, big.NewInt(1)).String()
}

// ParseGoal validates one decoded goal as GoalSchema does, reporting issues
// under path. It is the goal validation QueueSchema runs on each element,
// without QueueSchema's superRefine (duplicate ids, a failed goal's reason),
// for schemas that hold goals outside a queue file, such as internal/state's
// QueueState. Values are in ParseQueue's form. The goal is only meaningful
// when there are no issues.
func ParseGoal(v any, path []string) (Goal, []validation.Issue) {
	p := &parser{}
	g, _ := p.goal(plainValue(v), path)
	return g, p.issues
}
