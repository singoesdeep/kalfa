package panel

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/singoesdeep/kalfa/internal/board"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/followup"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/planning"
	"github.com/singoesdeep/kalfa/internal/state"
)

// overview.go ports the overview, planReport, config and findings helpers
// inside src/panel/data.ts.

// resolvePath is path.resolve(cwd, p).
func resolvePath(cwd, p string) string {
	if !filepath.IsAbs(p) {
		p = filepath.Join(cwd, p)
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return filepath.Clean(p)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// loadedPlan is { path, plan }.
type loadedPlan struct {
	path string
	plan plan.Plan
}

var revisionName = regexp.MustCompile(`^plan\.rev-\d+\.json$`)

// planFor is the plan the current run follows: its active revision, else
// the plan file.
func planFor(cwd, stateDir string, run Field[state.RunRecord]) Field[loadedPlan] {
	if run.Value != nil && run.Value.ActivePlan != nil {
		path := run.Value.ActivePlan.Path
		file := revisionFile(cwd, stateDir, run.Value.RunID, path)
		if file.Value == nil {
			return problemField[loadedPlan](file.Problem)
		}
		return attempt(func() (*loadedPlan, error) {
			p, err := planning.LoadRevision(cwd, *file.Value)
			if err != nil {
				return nil, err
			}
			return &loadedPlan{path: path, plan: p}, nil
		})
	}
	if !exists(resolvePath(cwd, followup.PlanFile)) {
		return Field[loadedPlan]{}
	}
	return attempt(func() (*loadedPlan, error) {
		p, path, err := config.LoadPlan(cwd, followup.PlanFile)
		if err != nil {
			return nil, err
		}
		return &loadedPlan{path: path, plan: p}, nil
	})
}

// revisionFile is where the state says the run's active revision is,
// confined to the run's own directory (ADR 0041): the absolute path of a
// plan.rev-<n>.json that is a regular file directly in
// <stateDir>/runs/<runId>/, also after realpath; null when there is none
// there; a problem when the state names a file anywhere else, which is
// never read.
func revisionFile(cwd, stateDir, runID, path string) Field[string] {
	refused := problemField[string](problemText(
		"the run's active plan " + path + " is not a plan revision in " + stateDir + "/runs/" + runID + "/"))
	dir := filepath.Join(runsRoot(cwd, stateDir), runID)
	abs := resolvePath(cwd, path)
	if !inside(dir, abs) {
		return refused
	}
	rel, err := filepath.Rel(dir, abs)
	if err != nil || !revisionName.MatchString(rel) {
		return refused
	}
	// Where a revision belongs, and not there: missing, as when the run's
	// directory is gone.
	if !exists(abs) {
		return Field[string]{}
	}
	ids, err := listRunIds(cwd, stateDir)
	if err != nil || !slices.Contains(ids, runID) {
		return refused
	}
	file, ok := confine(dir, rel)
	if !ok {
		return refused
	}
	return fieldOf(&file)
}

// lockView is the lock's pid and start time: its other contents are not
// served.
type lockView struct {
	Pid       int    `json:"pid"`
	StartedAt string `json:"startedAt"`
}

// overviewTask is a plan task joined to its state: { ...task, record }.
type overviewTask struct {
	plan.Task
	Record *state.TaskRecord `json:"record"`
}

type overviewPlan struct {
	Path  string         `json:"path"`
	Goal  string         `json:"goal"`
	Tasks []overviewTask `json:"tasks"`
}

type overviewChain struct {
	CostUsd     float64  `json:"costUsd"`
	ParentRunID *string  `json:"parentRunId"`
	Runs        int      `json:"runs"`
	Missing     []string `json:"missing"`
}

type overviewRepo struct {
	Name   string  `json:"name"`
	Branch *string `json:"branch"`
	Head   *string `json:"head"`
}

// overviewBody is GET /api/overview.
type overviewBody struct {
	Run            Field[state.RunRecord] `json:"run"`
	Live           bool                   `json:"live"`
	Lock           Field[lockView]        `json:"lock"`
	Plan           Field[overviewPlan]    `json:"plan"`
	Counts         TaskCounts             `json:"counts"`
	CostUsd        *float64               `json:"costUsd"`
	CostEstimated  bool                   `json:"costEstimated"`
	CostIncomplete bool                   `json:"costIncomplete"`
	Autopilot      *autopilotView         `json:"autopilot"`
	Chain          *overviewChain         `json:"chain"`
	Worktree       *string                `json:"worktree"`
	Branch         *string                `json:"branch"`
	Repo           overviewRepo           `json:"repo"`
}

func overview(r repo, isAlive func(pid int) bool) overviewBody {
	cwd, stateDir := r.cwd, r.stateDir
	run := currentRun(cwd, stateDir)
	record := run.Value

	// The lock's contents beyond pid and start time are not served. A lock
	// that exists but is not one is a problem, not the same null as no
	// lock.
	lock := attempt(func() (*lockView, error) {
		held, err := state.ReadLockStrict(cwd, stateDir)
		if err != nil || held == nil {
			return nil, err
		}
		return &lockView{Pid: held.Pid, StartedAt: held.StartedAt}, nil
	})
	live := record != nil && record.FinishedAt == nil &&
		state.IsRunLive(cwd, record.RunID, state.LiveOptions{StateDir: stateDir, IsAlive: isAlive})

	loaded := planFor(cwd, stateDir, run)
	var shown []plan.Task
	if loaded.Value != nil {
		p := loaded.Value.plan
		shown = plan.TopoOrder(p)
		if record != nil {
			shown = append(shown, board.RetiredWithHistory(p, record)...)
		}
	}
	recordOf := func(id string) *state.TaskRecord {
		if record == nil {
			return nil
		}
		t, _ := record.Tasks.Get(id)
		return t
	}

	body := overviewBody{Run: run, Live: live, Lock: lock}
	if loaded.Value != nil {
		tasks := make([]overviewTask, 0, len(shown))
		records := make([]*state.TaskRecord, 0, len(shown))
		for _, task := range shown {
			tasks = append(tasks, overviewTask{Task: task, Record: recordOf(task.ID)})
			records = append(records, recordOf(task.ID))
		}
		body.Plan = fieldOf(&overviewPlan{Path: loaded.Value.path, Goal: loaded.Value.plan.Goal, Tasks: tasks})
		body.Counts = countTasks(records)
	} else {
		body.Plan = problemField[overviewPlan](loaded.Problem)
		if record != nil {
			body.Counts = countTasks(record.Tasks.Values())
		}
	}

	if record != nil {
		cost := state.RecordCostUsd(record)
		body.CostUsd = &cost
		body.CostEstimated = record.CostEstimated != nil && *record.CostEstimated
		body.CostIncomplete = record.CostIncomplete != nil && *record.CostIncomplete
		body.Autopilot = autopilotForRun(r, record.RunID, isAlive)
		if record.ParentRunID != nil && *record.ParentRunID != "" {
			ancestors := state.AncestorCost(cwd, *record.ParentRunID, stateDir)
			body.Chain = &overviewChain{
				CostUsd:     cost + ancestors.CostUsd,
				ParentRunID: record.ParentRunID,
				Runs:        1 + len(ancestors.Found),
				Missing:     ancestors.Missing,
			}
		}
		body.Worktree = record.Worktree
		body.Branch = record.Branch
	}

	name := cwd
	if top := optional(func() (string, error) { return git.TopLevel(cwd) }); top != nil {
		name = *top
	}
	body.Repo = overviewRepo{Name: filepath.Base(name)}
	if git.IsRepo(cwd) {
		body.Repo.Branch = optional(func() (string, error) { return git.CurrentBranch(cwd) })
		body.Repo.Head = optional(func() (string, error) { return git.HeadSha(cwd) })
	}
	return body
}

// planDeps is the dependency analysis of GET /api/plan.
type planDeps struct {
	IsChain  bool              `json:"isChain"`
	Worst    *planWorst        `json:"worst"`
	Unshared []planUnsharedDep `json:"unshared"`
}

type planWorst struct {
	TaskID string `json:"taskId"`
	Count  int    `json:"count"`
}

type planUnsharedDep struct {
	TaskID   string   `json:"taskId"`
	Dep      string   `json:"dep"`
	Files    []string `json:"files"`
	DepFiles []string `json:"depFiles"`
}

type planWaves struct {
	Parallel int        `json:"parallel"`
	Waves    [][]string `json:"waves"`
	Lines    []string   `json:"lines"`
}

// planBody is GET /api/plan. Every field after plan is null unless the
// plan reads.
type planBody struct {
	Path        string           `json:"path"`
	Plan        Field[plan.Plan] `json:"plan"`
	Order       []string         `json:"order"`
	BlastRadius *jsstr.Object    `json:"blastRadius"`
	Deps        *planDeps        `json:"deps"`
	Warnings    []string         `json:"warnings"`
	Waves       *planWaves       `json:"waves"`
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func planReport(cwd string) planBody {
	path := resolvePath(cwd, followup.PlanFile)
	var loaded Field[plan.Plan]
	if exists(path) {
		loaded = attempt(func() (*plan.Plan, error) {
			p, _, err := config.LoadPlan(cwd, followup.PlanFile)
			if err != nil {
				return nil, err
			}
			return &p, nil
		})
	}
	if loaded.Value == nil {
		return planBody{Path: path, Plan: loaded}
	}
	p := *loaded.Value
	analysis := plan.AnalyseDeps(p)
	// The schedule header depends on policy.parallel; without a readable
	// config it is 1, as `run` would default.
	parallel := 1
	if cfg := optional(func() (config.Config, error) {
		c, _, err := config.LoadConfig(cwd, "")
		return c, err
	}); cfg != nil {
		parallel = cfg.Policy.Parallel
	}

	order := []string{}
	for _, t := range plan.TopoOrder(p) {
		order = append(order, t.ID)
	}
	blast := jsstr.NewObject()
	for _, t := range p.Tasks {
		blast.Set(t.ID, analysis.Cascade[t.ID])
	}
	deps := &planDeps{IsChain: analysis.IsChain, Unshared: []planUnsharedDep{}}
	if analysis.Worst != nil {
		deps.Worst = &planWorst{TaskID: analysis.Worst.TaskID, Count: analysis.Worst.Count}
	}
	for _, u := range analysis.Unshared {
		deps.Unshared = append(deps.Unshared, planUnsharedDep{TaskID: u.TaskID, Dep: u.Dep, Files: nonNil(u.Files), DepFiles: nonNil(u.DepFiles)})
	}
	waves := plan.Waves(p)
	if waves == nil {
		waves = [][]string{}
	}
	return planBody{
		Path:        path,
		Plan:        loaded,
		Order:       order,
		BlastRadius: blast,
		Deps:        deps,
		Warnings:    nonNil(plan.FormatDepWarnings(p, "")),
		Waves:       &planWaves{Parallel: parallel, Waves: waves, Lines: nonNil(plan.FormatWaves(p, parallel, ""))},
	}
}

// configBody is GET /api/config.
type configBody struct {
	Path   string               `json:"path"`
	Config Field[config.Config] `json:"config"`
	Raw    Field[string]        `json:"raw"`
}

func configReport(cwd string) configBody {
	path := config.FindConfigPath(cwd, "")
	if !exists(path) {
		return configBody{Path: path}
	}
	return configBody{
		Path: path,
		Config: attempt(func() (*config.Config, error) {
			c, _, err := config.LoadConfig(cwd, "")
			if err != nil {
				return nil, err
			}
			return &c, nil
		}),
		Raw: attempt(func() (*string, error) {
			data, err := os.ReadFile(path)
			if err != nil {
				return nil, err
			}
			text := decodeUTF8(data)
			return &text, nil
		}),
	}
}

// ledgerJSON is a parsed ledger as JSON.stringify writes it.
type ledgerJSON struct {
	ledger plan.Ledger
}

func (l ledgerJSON) MarshalJSON() ([]byte, error) {
	return []byte(plan.RenderLedger(l.ledger)), nil
}

// trendJSON is one round of the trend; costUsd is absent when any run's
// cost is unknown.
type trendJSON struct {
	Round    int      `json:"round"`
	Findings int      `json:"findings"`
	CostUsd  *float64 `json:"costUsd,omitempty"`
}

// findingsBody is GET /api/findings.
type findingsBody struct {
	Ledger  Field[ledgerJSON]  `json:"ledger"`
	Trend   Field[[]trendJSON] `json:"trend"`
	Reviews []DocEntry         `json:"reviews"`
}

func findingsReport(cwd, stateDir string) (findingsBody, error) {
	var ledger Field[ledgerJSON]
	if exists(plan.LedgerPath(cwd)) {
		ledger = attempt(func() (*ledgerJSON, error) {
			l, err := plan.ReadLedger(cwd)
			if err != nil {
				return nil, err
			}
			return &ledgerJSON{ledger: l}, nil
		})
	}
	trend := fieldOf(&[]trendJSON{})
	if ledger.Value != nil {
		trend = attempt(func() (*[]trendJSON, error) {
			rounds, err := followup.RoundTrends(cwd, stateDir, ledger.Value.ledger.Findings, nil)
			if err != nil {
				return nil, err
			}
			out := make([]trendJSON, 0, len(rounds))
			for _, round := range rounds {
				out = append(out, trendJSON{Round: round.Round, Findings: round.Findings, CostUsd: round.CostUsd})
			}
			return &out, nil
		})
	}
	docs, err := listDocs(cwd, Field[state.RunRecord]{})
	if err != nil {
		return findingsBody{}, err
	}
	reviews := []DocEntry{}
	for _, d := range docs {
		if d.Kind == "review" {
			reviews = append(reviews, d)
		}
	}
	return findingsBody{Ledger: ledger, Trend: trend, Reviews: reviews}, nil
}
