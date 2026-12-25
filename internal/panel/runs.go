package panel

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/state"
)

// runs.go is the port of src/panel/data/runs.ts: run history,
// .kalfa/runs/<run-id>/ and what each run's own state says.
//
// A run's state is in one of two places (ADR 0014): .kalfa/state.json while
// it is the current run, and .kalfa/runs/<id>/state.json once a later run
// replaced it. The current file wins when it names the run.

// ARTIFACT_LIMIT is how much of an artifact file is served: whole up to this
// size; past it, the first this-many bytes.
const ARTIFACT_LIMIT = 2 * 1024 * 1024

// ArtifactKind is how the UI shows an artifact file.
type ArtifactKind string

// The artifact kinds.
const (
	ArtifactDiff     ArtifactKind = "diff"
	ArtifactMarkdown ArtifactKind = "markdown"
	ArtifactJSONL    ArtifactKind = "jsonl"
	ArtifactFindings ArtifactKind = "findings"
	ArtifactDecision ArtifactKind = "decision"
	ArtifactGate     ArtifactKind = "gate"
	ArtifactJSON     ArtifactKind = "json"
	ArtifactText     ArtifactKind = "text"
)

// ArtifactFile is one listed file of a run.
type ArtifactFile struct {
	// Path is relative to the run directory, /-separated: what the artifact
	// route takes.
	Path string       `json:"path"`
	Size int64        `json:"size"`
	Kind ArtifactKind `json:"kind"`
}

func runsRoot(cwd, stateDir string) string {
	return filepath.Join(cwd, stateDir, "runs")
}

// listRunIds is every run directory's name, newest first (run ids are
// clock-derived and sort by time). An error is where readdirSync throws.
func listRunIds(cwd, stateDir string) ([]string, error) {
	root := runsRoot(cwd, stateDir)
	if !isDir(root) {
		return []string{}, nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for _, e := range entries {
		if e.IsDir() {
			ids = append(ids, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(ids)))
	return ids, nil
}

// requireRunId is the run id as the client sent it, if — and only if — it
// is the name of a directory under .kalfa/runs/. Membership, not a stat:
// .., a/b and anything else that is not literally one of those names is a
// 404. An absent id is the empty string.
func requireRunId(cwd, stateDir, runID string) (string, error) {
	if runID != "" {
		ids, err := listRunIds(cwd, stateDir)
		if err != nil {
			return "", err
		}
		for _, id := range ids {
			if id == runID {
				return runID, nil
			}
		}
	}
	return "", notFound("no run directory named " + jsstr.Encode(runID) + " under " + stateDir + "/runs")
}

// currentRun is the current run, from .kalfa/state.json.
func currentRun(cwd, stateDir string) Field[state.RunRecord] {
	return attempt(func() (*state.RunRecord, error) { return state.ReadRunRecord(cwd, stateDir) })
}

// runState is one run's state, wherever it is kept. current is the current
// run when the caller has read it already; nil (or null, as `??` treats it)
// reads it again.
func runState(cwd, stateDir, runID string, current *Field[state.RunRecord]) Field[state.RunRecord] {
	var now Field[state.RunRecord]
	if current != nil && !current.IsNull() {
		now = *current
	} else {
		now = currentRun(cwd, stateDir)
	}
	if now.Value != nil && now.Value.RunID == runID {
		return now
	}
	kept := attempt(func() (*state.RunRecord, error) {
		loaded, err := state.ReadStateFile(filepath.Join(runsRoot(cwd, stateDir), runID, "state.json"))
		if err != nil || loaded == nil {
			return nil, err
		}
		return &loaded.Record, nil
	})
	if kept.Value != nil && kept.Value.RunID != runID {
		return problemField[state.RunRecord](problemText(
			stateDir + "/runs/" + runID + "/state.json belongs to run " + kept.Value.RunID))
	}
	if kept.IsNull() && now.IsProblem() {
		// The current state file is unreadable and might be this run's.
		return now
	}
	return kept
}

// TaskCounts is Record<TaskStatus, number>, in the order countTasks builds
// it.
type TaskCounts struct {
	Pending int `json:"pending"`
	Running int `json:"running"`
	Done    int `json:"done"`
	Blocked int `json:"blocked"`
	Skipped int `json:"skipped"`
}

// countTasks counts tasks by status; a nil task counts as pending.
func countTasks(tasks []*state.TaskRecord) TaskCounts {
	var c TaskCounts
	for _, t := range tasks {
		status := state.TaskPending
		if t != nil {
			status = t.Status
		}
		switch status {
		case state.TaskPending:
			c.Pending++
		case state.TaskRunning:
			c.Running++
		case state.TaskDone:
			c.Done++
		case state.TaskBlocked:
			c.Blocked++
		case state.TaskSkipped:
			c.Skipped++
		}
	}
	return c
}

// RunSummary is what the run list shows of a run's state.
type RunSummary struct {
	Counts         TaskCounts `json:"counts"`
	CostUsd        float64    `json:"costUsd"`
	CostEstimated  bool       `json:"costEstimated"`
	CostIncomplete bool       `json:"costIncomplete"`
	StartedAt      string     `json:"startedAt"`
	FinishedAt     *string    `json:"finishedAt"`
	Branch         *string    `json:"branch"`
	ParentRunID    *string    `json:"parentRunId"`
}

func summarise(run *state.RunRecord) *RunSummary {
	return &RunSummary{
		Counts:         countTasks(run.Tasks.Values()),
		CostUsd:        state.RecordCostUsd(run),
		CostEstimated:  run.CostEstimated != nil && *run.CostEstimated,
		CostIncomplete: run.CostIncomplete != nil && *run.CostIncomplete,
		StartedAt:      run.StartedAt,
		FinishedAt:     run.FinishedAt,
		Branch:         run.Branch,
		ParentRunID:    run.ParentRunID,
	}
}

// RunListEntry is one run of GET /api/runs.
type RunListEntry struct {
	RunID string `json:"runId"`
	// Current is true for the run .kalfa/state.json holds.
	Current bool `json:"current"`
	// Goal is from the run's latest run_start journal event; null when the
	// journal has none.
	Goal  *string           `json:"goal"`
	State Field[RunSummary] `json:"state"`
}

func listRuns(cwd, stateDir string) ([]RunListEntry, error) {
	current := currentRun(cwd, stateDir)
	goals := goalsByRun(readJournal(cwd, stateDir).Events)
	ids, err := listRunIds(cwd, stateDir)
	if err != nil {
		return nil, err
	}
	out := make([]RunListEntry, 0, len(ids))
	for _, runID := range ids {
		st := runState(cwd, stateDir, runID, &current)
		entry := RunListEntry{
			RunID:   runID,
			Current: current.Value != nil && current.Value.RunID == runID,
			Goal:    goalOf(goals, runID),
		}
		if st.Value != nil {
			entry.State = fieldOf(summarise(st.Value))
		} else {
			entry.State = problemField[RunSummary](st.Problem)
		}
		out = append(out, entry)
	}
	return out, nil
}

func goalOf(goals map[string]string, runID string) *string {
	if goal, ok := goals[runID]; ok {
		return &goal
	}
	return nil
}

// extname is Node's path.extname of a base name: from the last dot, unless
// that dot starts the name or the name is "..".
func extname(name string) string {
	i := strings.LastIndexByte(name, '.')
	if i <= 0 || name == ".." {
		return ""
	}
	return name[i:]
}

func kindOf(pathInAttempt string) ArtifactKind {
	parts := strings.Split(pathInAttempt, "/")
	first, name := parts[0], parts[len(parts)-1]
	if first == "gates" || first == "landing-gates" || first == "setup" {
		return ArtifactGate
	}
	if name == "review.findings.json" {
		return ArtifactFindings
	}
	if name == "decision.json" {
		return ArtifactDecision
	}
	switch strings.ToLower(extname(name)) {
	case ".patch", ".diff":
		return ArtifactDiff
	case ".md":
		return ArtifactMarkdown
	case ".jsonl":
		return ArtifactJSONL
	case ".json":
		return ArtifactJSON
	}
	return ArtifactText
}

var (
	attemptDirName = regexp.MustCompile(`^\d+$`)
	setupLogName   = regexp.MustCompile(`(?i)\.log$`)
	planRevName    = regexp.MustCompile(`^plan\.rev-\d+\.(json|md)$`)
	attemptFile    = regexp.MustCompile(`^(?:builder\.(?:stdout\.log|stderr\.log|tools\.jsonl|prompt\.md|report\.md)|review(?:\.second)?\.(?:stdout\.log|stderr\.log|raw\.txt|findings\.json|request\.json)|diff\.patch|diff\.stat\.txt|decision\.json|landing\.conflict\.txt)$`)
	attemptSetup   = regexp.MustCompile(`^setup-[1-9]\d*\.(?:stdout|stderr)\.log$`)
	gateLogName    = regexp.MustCompile(`^.+\.(?:stdout|stderr)\.log$`)
)

// isServableArtifact says which files of a run directory the panel lists
// and serves (ADR 0040, which supersedes ADR 0032).
//
// Only the names and layouts Kalfa's own writers produce there:
//
//	artifacts/<task>/<attempt>/<file>   ArtifactStore, redacted on the way to disk:
//	  builder.{stdout.log,stderr.log,tools.jsonl,prompt.md,report.md}
//	  review[.second].{stdout.log,stderr.log,raw.txt,findings.json,request.json}
//	  diff.patch  diff.stat.txt  decision.json  landing.conflict.txt
//	  {gates,landing-gates}/.../<name>.{stdout,stderr}.log
//	  {gates,landing-gates}/.../<name>/serve.log, but not below an outputs
//	  directory, which holds a gate's declared outputs
//	  setup/setup-<positive integer>.{stdout,stderr}.log
//	setup/<name>.log                    ArtifactStore.RunSink, redacted the same way
//	plan.rev-<n>.json / plan.rev-<n>.md plan revisions and their rationale
//
// <task> is any name ArtifactStore can give a task directory — Safe of a
// task id, which may start with a dot. Every other segment is refused when
// it starts with a dot, so no .env or anything like it is served at any
// depth. Not the run's state.json (the runs routes already serve what it
// says), and not a file an agent or a person dropped beside the real ones.
//
// The test is applied to the path the client asked for and again to the
// canonical path after realpath, so a link inside the allowed area cannot
// point at a disallowed file of the same run.
func isServableArtifact(rel string) bool {
	segments := strings.Split(rel, "/")
	for _, s := range segments {
		if s == "" || s == "." || s == ".." {
			return false
		}
	}
	first := segments[0]
	if first == "artifacts" {
		// artifacts/<task>/<attempt>/<file...>
		task, att := "", ""
		if len(segments) > 1 {
			task = segments[1]
		}
		if len(segments) > 2 {
			att = segments[2]
		}
		var file []string
		if len(segments) > 3 {
			file = segments[3:]
		}
		return isTaskDirName(task) && attemptDirName.MatchString(att) && isAttemptFile(file)
	}
	for _, s := range segments {
		if strings.HasPrefix(s, ".") {
			return false
		}
	}
	if first == "setup" {
		return len(segments) == 2 && setupLogName.MatchString(segments[1])
	}
	return len(segments) == 1 && planRevName.MatchString(first)
}

// isTaskDirName reports whether ArtifactStore could have given a task's
// directory this name: Safe leaves it as it is.
func isTaskDirName(name string) bool {
	return name != "" && name != "." && state.Safe(name) == name
}

// isAttemptFile checks the part of an artifact path below
// artifacts/<task>/<attempt>/.
func isAttemptFile(file []string) bool {
	if len(file) == 0 {
		return false
	}
	for _, s := range file {
		if strings.HasPrefix(s, ".") || state.Safe(s) != s {
			return false
		}
	}
	if len(file) == 1 {
		return attemptFile.MatchString(file[0])
	}
	folder, rest := file[0], file[1:]
	if folder == "setup" {
		return len(rest) == 1 && attemptSetup.MatchString(rest[0])
	}
	// gates/<name>.stdout.log; a gate name with a / in it nests, as the
	// store writes it.
	if folder != "gates" && folder != "landing-gates" {
		return false
	}
	dirs, name := rest[:len(rest)-1], rest[len(rest)-1]
	return gateLogName.MatchString(name) || name == "serve.log" && isServeLogDir(dirs)
}

// isServeLogDir reports whether dirs, the path below gates/ or
// landing-gates/, can be the directory of a gate with its server's log. A
// declared output may be called serve.log too, so nothing below an outputs
// directory counts, in any case: a filesystem that ignores case would open
// OUTPUTS/serve.log as the output.
func isServeLogDir(dirs []string) bool {
	return len(dirs) > 0 && !slices.ContainsFunc(dirs, func(s string) bool { return strings.EqualFold(s, "outputs") })
}

// walk lists the regular files under dir, recursively and sorted. Links
// and junctions are not followed or listed.
func walk(dir string, skip func(abs string) bool) []string {
	out := []string{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	for _, entry := range entries {
		abs := filepath.Join(dir, entry.Name())
		if skip != nil && skip(abs) {
			continue
		}
		if entry.IsDir() {
			out = append(out, walk(abs, skip)...)
		} else if entry.Type().IsRegular() {
			out = append(out, abs)
		}
	}
	sort.Strings(out)
	return out
}

func fileEntry(runDir, abs, kindFrom string) ArtifactFile {
	var size int64
	if info, err := os.Stat(abs); err == nil {
		size = info.Size()
	}
	// Gone between the listing and the stat: listed with no size.
	return ArtifactFile{Path: posixRel(runDir, abs), Size: size, Kind: kindOf(kindFrom)}
}

// AttemptDetail is one attempt of a task.
type AttemptDetail struct {
	Attempt float64 `json:"attempt"`
	// Record is what the state file recorded for this attempt; null when it
	// recorded nothing.
	Record *state.AttemptRecord `json:"record"`
	Files  []ArtifactFile       `json:"files"`
}

// TaskDetail is one task of a run.
type TaskDetail struct {
	ID       string            `json:"id"`
	Record   *state.TaskRecord `json:"record"`
	Attempts []AttemptDetail   `json:"attempts"`
}

// RunDetail is GET /api/runs/:runId.
type RunDetail struct {
	RunID string                 `json:"runId"`
	Goal  *string                `json:"goal"`
	State Field[state.RunRecord] `json:"state"`
	Tasks []TaskDetail           `json:"tasks"`
	// Files of the run that belong to no task attempt (setup logs, plan
	// revisions).
	Files []ArtifactFile `json:"files"`
}

// servableFiles lists the servable files under root, relative to the run
// directory, each of a kind taken from its path below kindRoot.
func servableFiles(runDir, kindRoot string, paths []string) []ArtifactFile {
	files := []ArtifactFile{}
	for _, abs := range paths {
		if isServableArtifact(posixRel(runDir, abs)) {
			files = append(files, fileEntry(runDir, abs, posixRel(kindRoot, abs)))
		}
	}
	return files
}

// runDetail is one run with its tasks and their attempts' files. An error
// is where readdirSync throws.
func runDetail(cwd, stateDir, runID string) (RunDetail, error) {
	dir := filepath.Join(runsRoot(cwd, stateDir), runID)
	artifacts := filepath.Join(dir, "artifacts")
	st := runState(cwd, stateDir, runID, nil)
	record := st.Value

	taskDirs := []string{}
	if isDir(artifacts) {
		entries, err := os.ReadDir(artifacts)
		if err != nil {
			return RunDetail{}, err
		}
		for _, e := range entries {
			if e.IsDir() {
				taskDirs = append(taskDirs, e.Name())
			}
		}
	}

	// Tasks the state knows, in its order, then artifact directories it
	// does not.
	ids := []string{}
	if record != nil {
		ids = append(ids, record.Tasks.Keys()...)
	}
	claimed := map[string]bool{}
	for _, id := range ids {
		claimed[state.Safe(id)] = true
	}
	sort.Strings(taskDirs)
	for _, name := range taskDirs {
		if !claimed[name] {
			ids = append(ids, name)
		}
	}

	tasks := make([]TaskDetail, 0, len(ids))
	for _, id := range ids {
		var taskRecord *state.TaskRecord
		if record != nil {
			taskRecord, _ = record.Tasks.Get(id)
		}
		taskDir := filepath.Join(artifacts, state.Safe(id))
		var order []float64
		attempts := map[float64]*AttemptDetail{}
		slot := func(n float64) *AttemptDetail {
			if a, ok := attempts[n]; ok {
				return a
			}
			a := &AttemptDetail{Attempt: n, Files: []ArtifactFile{}}
			attempts[n] = a
			order = append(order, n)
			return a
		}
		if taskRecord != nil {
			for i := range taskRecord.Attempts {
				a := &taskRecord.Attempts[i]
				s := slot(a.Attempt)
				s.Record, s.Files = a, []ArtifactFile{}
			}
		}
		if isDir(taskDir) {
			entries, err := os.ReadDir(taskDir)
			if err != nil {
				return RunDetail{}, err
			}
			for _, d := range entries {
				if !d.IsDir() || !attemptDirName.MatchString(d.Name()) {
					continue
				}
				attemptDir := filepath.Join(taskDir, d.Name())
				slot(jsstr.Number(d.Name())).Files = servableFiles(dir, attemptDir, walk(attemptDir, nil))
			}
		}
		sort.Float64s(order)
		details := make([]AttemptDetail, 0, len(order))
		for _, n := range order {
			details = append(details, *attempts[n])
		}
		tasks = append(tasks, TaskDetail{ID: id, Record: taskRecord, Attempts: details})
	}

	files := servableFiles(dir, dir, walk(dir, func(abs string) bool { return abs == artifacts }))
	goal := goalOf(goalsByRun(readJournal(cwd, stateDir).Events), runID)
	return RunDetail{RunID: runID, Goal: goal, State: st, Tasks: tasks, Files: files}, nil
}

// ArtifactBody is one artifact file as text.
type ArtifactBody struct {
	Path string `json:"path"`
	TextFile
}

// readArtifact is one artifact file of a run: allowed by isServableArtifact
// as asked, confined to the run's directory after realpath, and allowed
// again as the file it really is. An absent path is the empty string.
func readArtifact(cwd, stateDir, runID, rel string) (ArtifactBody, error) {
	dir := filepath.Join(runsRoot(cwd, stateDir), runID)
	missing := notFound("no such artifact in run " + runID)
	if rel == "" || !isServableArtifact(rel) {
		return ArtifactBody{}, missing
	}
	file, ok := confine(dir, rel)
	if !ok {
		return ArtifactBody{}, missing
	}
	realDir, err := realpath(dir)
	if err != nil {
		return ArtifactBody{}, missing
	}
	if !isServableArtifact(posixRel(realDir, file)) {
		return ArtifactBody{}, missing
	}
	text, err := readTextCapped(file, ARTIFACT_LIMIT)
	if err != nil {
		return ArtifactBody{}, err
	}
	return ArtifactBody{Path: rel, TextFile: text}, nil
}
