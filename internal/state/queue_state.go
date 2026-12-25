package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// A queue's progress, .kalfa/queue/<queueId>.json, ported from
// src/queue/state.ts (docs/QUEUE.md Q2). The checkout's kalfa.queue.json is
// never written; Goals is the working copy.
//
// QueueStateSchema is a plain (non-strict) zod object, so keys it does not
// know are stripped, at every level: QueueState has no Extra, and a key read
// from disk that it does not know is gone after the next save.

// QueueEndReason is why a queue ended: no_pending, max_goals, cost,
// blocked when a chain ended with tasks still blocked or skipped (ADR 0322),
// or abandoned when `kalfa auto --queue --new` left it unfinished on purpose
// to start another (ADR 0334).
type QueueEndReason string

const (
	QueueEndNoPending QueueEndReason = "no_pending"
	QueueEndMaxGoals  QueueEndReason = "max_goals"
	QueueEndCost      QueueEndReason = "cost"
	QueueEndBlocked   QueueEndReason = "blocked"
	QueueEndAbandoned QueueEndReason = "abandoned"
)

// QueueStopReason is why a queue stopped short: provider_unavailable or
// interrupted.
type QueueStopReason string

const (
	QueueStopProviderUnavailable QueueStopReason = "provider_unavailable"
	QueueStopInterrupted         QueueStopReason = "interrupted"
)

var (
	queueEndReasons  = []string{"no_pending", "max_goals", "cost", "blocked", "abandoned"}
	queueStopReasons = []string{"provider_unavailable", "interrupted"}
	queuePhases      = []string{"planning", "running"}
)

// QueueInitialPlan is the chain a queue ran for the plan it started with.
type QueueInitialPlan struct {
	ChainID     string  `json:"chainId"`
	FinalBranch *string `json:"finalBranch,omitempty"`
	EndReason   string  `json:"endReason"`
	// What the chain has cost so far, so a resumed chain's total replaces it
	// rather than adding to it.
	CostUsd *float64 `json:"costUsd,omitempty"`
}

// QueuePlanWorktree is the planning worktree a queue created for a goal, and
// the nonce it wrote into that worktree's git admin dir. Only a worktree
// carrying this token is the queue's to remove or reuse.
type QueuePlanWorktree struct {
	Path  string `json:"path"`
	Token string `json:"token"`
}

// QueueCurrent is the goal a queue is working on.
type QueueCurrent struct {
	GoalID string `json:"goalId"`
	// "planning" or "running".
	Phase      string  `json:"phase"`
	ChainID    *string `json:"chainId,omitempty"`
	PlanCommit *string `json:"planCommit,omitempty"`
	// The planner's spend for this goal, so the goal's cost is planning plus
	// its chain's total.
	PlanCostUsd  *float64           `json:"planCostUsd,omitempty"`
	PlanWorktree *QueuePlanWorktree `json:"planWorktree,omitempty"`
}

// QueueLastStop is why a queue last stopped short.
type QueueLastStop struct {
	Reason QueueStopReason `json:"reason"`
	Detail string          `json:"detail"`
}

// QueueState is QueueStateSchema. Its fields are in the schema's declaration
// order, which is the order JSON.stringify writes a parsed state in.
type QueueState struct {
	// Always 1.
	Version     int               `json:"version"`
	QueueID     string            `json:"queueId"`
	StartedAt   string            `json:"startedAt"`
	BaseSha     string            `json:"baseSha"`
	BaseBranch  string            `json:"baseBranch"`
	Goals       []plan.Goal       `json:"goals"`
	InitialPlan *QueueInitialPlan `json:"initialPlan,omitempty"`
	Current     *QueueCurrent     `json:"current,omitempty"`
	CostUsd     float64           `json:"costUsd"`
	MaxGoals    *int              `json:"maxGoals,omitempty"`
	MaxCostUsd  *float64          `json:"maxCostUsd,omitempty"`
	EndReason   *QueueEndReason   `json:"endReason,omitempty"`
	LastStop    *QueueLastStop    `json:"lastStop,omitempty"`
	FinishedAt  *string           `json:"finishedAt,omitempty"`
	FinalBranch *string           `json:"finalBranch,omitempty"`
}

// QueueDir is where queue states live: <cwd>/.kalfa/queue.
func QueueDir(cwd string) string {
	return filepath.Join(cwd, StateDir, "queue")
}

// SaveQueueState validates state as QueueStateSchema.parse does, then writes
// the parsed state as two-space JSON and a newline to
// .kalfa/queue/<queueId>.json under cwd. An invalid state is an error listing
// every issue, and nothing is written.
func SaveQueueState(cwd string, state QueueState) error {
	if state.Goals == nil {
		state.Goals = []plan.Goal{}
	}
	raw, err := encodeJSON(state)
	if err != nil {
		return err
	}
	doc, err := decodeNumbers(raw)
	if err != nil {
		return err
	}
	valid, issues := ParseQueueState(doc)
	if len(issues) > 0 {
		return errors.New("refusing to save an invalid queue state:\n" + validation.FormatValidationErrors(issues))
	}
	if _, err := EnsureStateDir(cwd, StateDir); err != nil {
		return err
	}
	text, err := stringifyIndent2(valid)
	if err != nil {
		return err
	}
	return WriteAtomic(cwd, filepath.Join(QueueDir(cwd), valid.QueueID+".json"), text)
}

// NewQueueId is a queue id no saved queue uses yet: MakeRunId(now), moved on
// a second at a time.
func NewQueueId(cwd string, now time.Time) string {
	for offset := time.Duration(0); ; offset += time.Second {
		id := MakeRunId(now.Add(offset))
		if _, err := os.Stat(filepath.Join(QueueDir(cwd), id+".json")); err != nil {
			return id
		}
	}
}

// ReadQueues reads every saved queue, newest first: by startedAt, then
// queueId, both descending. A missing directory has none; only files named
// <run id>.json are read. A file that does not validate, or whose queueId is
// not its name, is `invalid queue state at <path>`; a file that is not JSON
// returns the decoder's error, as JSON.parse throws outside safeParse.
//
// The TypeScript sorts with localeCompare. Byte comparison gives the same
// order: startedAt is toISOString's fixed-width text and queueId is a run id
// (eight digits, a dash, six digits), so two values of the same shape first
// differ at a digit, and ICU collation orders the digits 0-9 as their bytes
// do.
func ReadQueues(cwd string) ([]QueueState, error) {
	dir := QueueDir(cwd)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return []QueueState{}, nil
		}
		return nil, err
	}
	queues := []QueueState{}
	for _, entry := range entries {
		name := entry.Name()
		if !autoRunFilePattern.MatchString(name) {
			continue
		}
		path := filepath.Join(dir, name)
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		doc, err := decodeNumbers(data)
		if err != nil {
			return nil, err
		}
		state, issues := ParseQueueState(doc)
		if len(issues) > 0 || state.QueueID+".json" != name {
			return nil, errors.New("invalid queue state at " + path)
		}
		queues = append(queues, state)
	}
	sort.SliceStable(queues, func(i, j int) bool {
		a, b := queues[i], queues[j]
		if c := strings.Compare(b.StartedAt, a.StartedAt); c != 0 {
			return c < 0
		}
		return strings.Compare(b.QueueID, a.QueueID) < 0
	})
	return queues, nil
}

// decodeNumbers is JSON.parse(text) with numbers kept as json.Number. Text
// that is not one JSON value returns encoding/json's error.
func decodeNumbers(text []byte) (any, error) {
	var probe json.RawMessage
	if err := json.Unmarshal(text, &probe); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(text))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

// ParseQueueState validates a decoded JSON value (map[string]any objects,
// json.Number or float64 numbers) as QueueStateSchema.safeParse does,
// returning every issue zod would report, in its order. Unknown keys are
// dropped. The state is only meaningful when there are no issues.
func ParseQueueState(raw any) (QueueState, []validation.Issue) {
	p := &queueParser{}
	s := p.state(raw)
	if len(p.issues) > 0 {
		return QueueState{}, p.issues
	}
	return s, nil
}

type queueParser struct {
	issues []validation.Issue
}

func (p *queueParser) add(issue validation.Issue) { p.issues = append(p.issues, issue) }

// object is z.object(...): a non-object is "Expected object, received ...".
func (p *queueParser) object(v any, present bool, path []string) (map[string]any, bool) {
	if !present {
		p.add(validation.Required(path))
		return nil, false
	}
	obj, ok := validation.AsObject(v)
	if !ok {
		p.add(validation.InvalidType(path, "object", validation.Kind(v)))
		return nil, false
	}
	return obj, true
}

func (p *queueParser) str(obj map[string]any, key string, path []string) string {
	at := validation.Join(path, key)
	v, present := obj[key]
	if !present {
		p.add(validation.Required(at))
		return ""
	}
	s, ok := v.(string)
	if !ok {
		p.add(validation.InvalidType(at, "string", validation.Kind(v)))
		return ""
	}
	return s
}

func (p *queueParser) optStr(obj map[string]any, key string, path []string) *string {
	if _, present := obj[key]; !present {
		return nil
	}
	s := p.str(obj, key, path)
	return &s
}

// num is z.number() with an optional .int(), an optional .min(0) and an
// optional .positive(), checked in that order as zod runs them.
func (p *queueParser) num(v any, at []string, integer, nonNegative, positive bool) float64 {
	f, ok := numberOf(v)
	if !ok {
		p.add(validation.InvalidType(at, "number", validation.Kind(v)))
		return 0
	}
	if math.IsNaN(f) {
		p.add(validation.InvalidType(at, "number", "nan"))
		return 0
	}
	if integer && (math.IsInf(f, 0) || f != math.Trunc(f)) {
		p.add(validation.NotInteger(at))
	}
	if nonNegative && f < 0 {
		p.add(validation.NumberTooSmall(at, 0, true))
	}
	if positive && f <= 0 {
		p.add(validation.NumberTooSmall(at, 0, false))
	}
	return f
}

func (p *queueParser) reqNum(obj map[string]any, key string, path []string) float64 {
	at := validation.Join(path, key)
	v, present := obj[key]
	if !present {
		p.add(validation.Required(at))
		return 0
	}
	return p.num(v, at, false, true, false)
}

func (p *queueParser) optNonNegative(obj map[string]any, key string, path []string) *float64 {
	v, present := obj[key]
	if !present {
		return nil
	}
	f := p.num(v, validation.Join(path, key), false, true, false)
	return &f
}

func (p *queueParser) enum(obj map[string]any, key string, path []string, options []string, required bool) *string {
	at := validation.Join(path, key)
	v, present := obj[key]
	if !present {
		if required {
			p.add(validation.Required(at))
		}
		return nil
	}
	s, ok := v.(string)
	if !ok || !contains(options, s) {
		p.add(validation.InvalidEnum(at, options, v))
		return nil
	}
	return &s
}

// numberOf is validation.Number, except that a json.Number past float64's
// range is ±Inf, as JSON.parse reads 1e309.
func numberOf(v any) (float64, bool) {
	if n, ok := v.(json.Number); ok {
		f, err := n.Float64()
		if err != nil && !math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	}
	return validation.Number(v)
}

func (p *queueParser) state(raw any) QueueState {
	var s QueueState
	obj, ok := p.object(raw, true, nil)
	if !ok {
		return s
	}
	if n, ok := numberOf(obj["version"]); ok && n == 1 {
		s.Version = 1
	} else {
		p.add(validation.InvalidLiteral([]string{"version"}, 1))
	}
	if v, present := obj["queueId"]; !present {
		p.add(validation.Required([]string{"queueId"}))
	} else if id, ok := v.(string); !ok {
		p.add(validation.InvalidType([]string{"queueId"}, "string", validation.Kind(v)))
	} else {
		if !autoRunIDPattern.MatchString(id) {
			// zod's default message for a failed .regex().
			p.add(validation.Custom([]string{"queueId"}, "Invalid"))
		}
		s.QueueID = id
	}
	s.StartedAt = p.str(obj, "startedAt", nil)
	s.BaseSha = p.str(obj, "baseSha", nil)
	s.BaseBranch = p.str(obj, "baseBranch", nil)

	goalsPath := []string{"goals"}
	if v, present := obj["goals"]; !present {
		p.add(validation.Required(goalsPath))
	} else if arr, ok := v.([]any); !ok {
		p.add(validation.InvalidType(goalsPath, "array", validation.Kind(v)))
	} else {
		s.Goals = make([]plan.Goal, 0, len(arr))
		for i, el := range arr {
			g, issues := plan.ParseGoal(el, validation.Join(goalsPath, validation.Index(i)))
			p.issues = append(p.issues, issues...)
			s.Goals = append(s.Goals, g)
		}
	}

	if v, present := obj["initialPlan"]; present {
		path := []string{"initialPlan"}
		if o, ok := p.object(v, true, path); ok {
			s.InitialPlan = &QueueInitialPlan{
				ChainID:     p.str(o, "chainId", path),
				FinalBranch: p.optStr(o, "finalBranch", path),
				EndReason:   p.str(o, "endReason", path),
				CostUsd:     p.optNonNegative(o, "costUsd", path),
			}
		}
	}

	if v, present := obj["current"]; present {
		path := []string{"current"}
		if o, ok := p.object(v, true, path); ok {
			c := &QueueCurrent{GoalID: p.str(o, "goalId", path)}
			if phase := p.enum(o, "phase", path, queuePhases, true); phase != nil {
				c.Phase = *phase
			}
			c.ChainID = p.optStr(o, "chainId", path)
			c.PlanCommit = p.optStr(o, "planCommit", path)
			c.PlanCostUsd = p.optNonNegative(o, "planCostUsd", path)
			if w, present := o["planWorktree"]; present {
				wPath := validation.Join(path, "planWorktree")
				if wo, ok := p.object(w, true, wPath); ok {
					c.PlanWorktree = &QueuePlanWorktree{Path: p.str(wo, "path", wPath), Token: p.str(wo, "token", wPath)}
				}
			}
			s.Current = c
		}
	}

	s.CostUsd = p.reqNum(obj, "costUsd", nil)
	if v, present := obj["maxGoals"]; present {
		n := int(p.num(v, []string{"maxGoals"}, true, false, true))
		s.MaxGoals = &n
	}
	s.MaxCostUsd = p.optNonNegative(obj, "maxCostUsd", nil)
	if r := p.enum(obj, "endReason", nil, queueEndReasons, false); r != nil {
		reason := QueueEndReason(*r)
		s.EndReason = &reason
	}
	if v, present := obj["lastStop"]; present {
		path := []string{"lastStop"}
		if o, ok := p.object(v, true, path); ok {
			stop := &QueueLastStop{}
			if r := p.enum(o, "reason", path, queueStopReasons, true); r != nil {
				stop.Reason = QueueStopReason(*r)
			}
			stop.Detail = p.str(o, "detail", path)
			s.LastStop = stop
		}
	}
	s.FinishedAt = p.optStr(obj, "finishedAt", nil)
	s.FinalBranch = p.optStr(obj, "finalBranch", nil)
	return s
}
