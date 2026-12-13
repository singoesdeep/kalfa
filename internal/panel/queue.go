package panel

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"

	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
)

// queue.go is the port of src/panel/data/queue.ts: GET /api/queue
// (docs/QUEUE.md Q2, "Panel"), the newest goal queue's progress and the
// checkout's kalfa.queue.json, each a Field (ADR 0030).
//
// The state is served as a view built field by field (ADR 0136): the base
// commit, the initial plan and the planning worktree with its ownership
// token are resume state, not something the panel shows.

// QueueGoalView is one goal of the queue view.
type QueueGoalView struct {
	ID          string   `json:"id"`
	Goal        string   `json:"goal"`
	Status      string   `json:"status"`
	FinalBranch *string  `json:"finalBranch,omitempty"`
	CostUsd     *float64 `json:"costUsd,omitempty"`
	EndReason   *string  `json:"endReason,omitempty"`
	Reason      *string  `json:"reason,omitempty"`
	ChainID     *string  `json:"chainId,omitempty"`
	// ReportAvailable is whether GET /api/auto/<chainId>/report would
	// serve this goal's chain report.
	ReportAvailable bool `json:"reportAvailable"`
}

// QueueLastStopView is the view's lastStop.
type QueueLastStopView struct {
	Reason string `json:"reason"`
	Detail string `json:"detail"`
}

// QueueCurrentView is the view's current goal.
type QueueCurrentView struct {
	GoalID  string  `json:"goalId"`
	Phase   string  `json:"phase"`
	ChainID *string `json:"chainId,omitempty"`
}

// QueueView is the newest queue as the panel shows it.
type QueueView struct {
	QueueID     string             `json:"queueId"`
	EndReason   *string            `json:"endReason,omitempty"`
	LastStop    *QueueLastStopView `json:"lastStop,omitempty"`
	CostUsd     float64            `json:"costUsd"`
	FinalBranch *string            `json:"finalBranch,omitempty"`
	Current     *QueueCurrentView  `json:"current,omitempty"`
	Goals       []QueueGoalView    `json:"goals"`
	// Crashed: unfinished, no recorded stop, and no live process holds it,
	// as `kalfa status` says (ADR 0318). Written only when true.
	Crashed bool `json:"crashed,omitempty"`
}

var queueStateName = regexp.MustCompile(`^\d{8}-\d{6}\.json$`)

type queueStateFile struct {
	name string
	file string
}

// newestStateFile is the newest queue state file's name and absolute path:
// the greatest queue id (ids are start timestamps) among the regular files
// directly in <stateDir>/queue/, each confined to the repository. A queue
// directory that is itself a link, or resolves outside the repository, has
// none.
func newestStateFile(r repo) (*queueStateFile, error) {
	root, err := realpath(r.cwd)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	dir := filepath.Join(root, r.stateDir, "queue")
	if !inside(root, dir) {
		return nil, nil
	}
	real, err := realpath(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if real != dir {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	names := []string{}
	for _, entry := range entries {
		if entry.Type().IsRegular() && queueStateName.MatchString(entry.Name()) {
			names = append(names, entry.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	for _, name := range names {
		if file, ok := stateFile(r, "queue", name); ok {
			return &queueStateFile{name: name, file: file}, nil
		}
	}
	return nil, nil
}

func readQueueState(name, file, shown string) (state.QueueState, error) {
	text, err := readTextCapped(file, DOC_LIMIT)
	var raw any
	if err == nil {
		err = json.Unmarshal([]byte(text.Text), &raw)
	}
	if err != nil {
		// The text after the prefix is Go's, not JSON.parse's (ADR 0158).
		return state.QueueState{}, errors.New("invalid queue state at " + shown + ": " + err.Error())
	}
	parsed, issues := state.ParseQueueState(raw)
	if len(issues) > 0 || parsed.QueueID+".json" != name {
		return state.QueueState{}, errors.New("invalid queue state at " + shown)
	}
	return parsed, nil
}

func optionalString[T ~string](v *T) *string {
	if v == nil {
		return nil
	}
	s := string(*v)
	return &s
}

func queueView(r repo, st state.QueueState, isAlive func(pid int) bool) QueueView {
	view := QueueView{
		QueueID:     st.QueueID,
		EndReason:   optionalString(st.EndReason),
		CostUsd:     st.CostUsd,
		FinalBranch: st.FinalBranch,
		Goals:       make([]QueueGoalView, 0, len(st.Goals)),
	}
	view.Crashed = state.QueueCondition(r.cwd, st, state.HolderOptions{IsAlive: isAlive}) == state.ConditionCrashed
	if st.LastStop != nil {
		view.LastStop = &QueueLastStopView{Reason: string(st.LastStop.Reason), Detail: st.LastStop.Detail}
	}
	if st.Current != nil {
		view.Current = &QueueCurrentView{GoalID: st.Current.GoalID, Phase: st.Current.Phase, ChainID: st.Current.ChainID}
	}
	for _, goal := range st.Goals {
		view.Goals = append(view.Goals, QueueGoalView{
			ID:              goal.ID,
			Goal:            goal.Goal,
			Status:          string(goal.Status),
			FinalBranch:     goal.FinalBranch,
			CostUsd:         goal.CostUSD,
			EndReason:       goal.EndReason,
			Reason:          goal.Reason,
			ChainID:         goal.ChainID,
			ReportAvailable: goal.ChainID != nil && autoReportAvailable(r, *goal.ChainID),
		})
	}
	return view
}

// latestQueue is the newest queue's progress: null when no queue ever ran,
// a problem when its state does not read.
func latestQueue(r repo, isAlive func(pid int) bool) Field[QueueView] {
	found := attempt(func() (*queueStateFile, error) { return newestStateFile(r) })
	if found.Value == nil {
		return problemField[QueueView](found.Problem)
	}
	shown := r.stateDir + "/queue/" + found.Value.name
	return attempt(func() (*QueueView, error) {
		st, err := readQueueState(found.Value.name, found.Value.file, shown)
		if err != nil {
			return nil, err
		}
		view := queueView(r, st, isAlive)
		return &view, nil
	})
}

// queueFile is the checkout's kalfa.queue.json: null when there is none, a
// problem when it does not validate.
func queueFile(r repo) Field[plan.Queue] {
	if _, err := os.Stat(plan.QueuePath(r.cwd)); err != nil {
		return Field[plan.Queue]{}
	}
	return attempt(func() (*plan.Queue, error) {
		q, err := plan.ReadQueue(r.cwd)
		if err != nil {
			return nil, err
		}
		return &q, nil
	})
}
