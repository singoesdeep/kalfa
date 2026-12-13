package planning

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/spec"
	"github.com/singoesdeep/kalfa/internal/state"
)

// ReplanHost is what the runner lends a replan. Kept narrow so the runner's
// hook stays small. The TypeScript signal is the ctx argument of
// ReplanAfterBlock.
type ReplanHost struct {
	// The tree the run works in: the worktree when isolated.
	Cwd string
	// Where `.kalfa/` lives — the user's checkout. Empty means Cwd.
	// Revisions and their rationale are run state and go here; the plan file
	// itself is on the run branch and goes in Cwd.
	StateDir string
	RunID    string
	Config   config.Config
	// The plan file the run was started from; the revision is written over
	// it.
	PlanPath string
	Plan     plan.Plan
	Store    *state.StateStore
	Journal  *journal.Journal
	// The planner, built on first use. A nil result means none is available.
	Planner func() agents.Invoker
	Trigger plan.Task
	Reason  string
	// Empty means absent.
	Detail string
	// Ids that already ran in this invocation and did not finish.
	Settled []string
	// Ids in flight in other parallel lanes: immutable, but may be depended
	// on.
	Running []string
	// Adopt the revised plan and re-render the board, before the commit.
	Adopt             func(plan.Plan)
	CommitBookkeeping func(message string)
}

// ReplanOutcome is the result of ReplanAfterBlock. Kind is "revised",
// "failed" or "skipped". Plan is set when revised, Record when revised or
// failed, and Reason when skipped.
type ReplanOutcome struct {
	Kind   string
	Plan   plan.Plan
	Record state.ReplanRecord
	Reason string
}

// The ReplanOutcome kinds.
const (
	ReplanRevised = "revised"
	ReplanFailed  = "failed"
	ReplanSkipped = "skipped"
)

var boldMarks = regexp.MustCompile(`\*\*`)

// nodeRelative is node's path.relative: "" for the same path, and the
// absolute target where there is no relative form.
func nodeRelative(from, to string) string {
	rel, err := filepath.Rel(from, to)
	if err != nil {
		return to
	}
	if rel == "." {
		return ""
	}
	return rel
}

// isLocal is a relative path that stays inside the directory it is
// relative to.
func isLocal(path string) bool {
	sep := string(filepath.Separator)
	return path != "" && path != ".." && !strings.HasPrefix(path, ".."+sep) && !filepath.IsAbs(path)
}

// ReplanAfterBlock is replanAfterBlock: it consults the planner after a
// block, and leaves a trace of the result everywhere the morning reader
// looks: state, journal, BLOCKED.md, the run's state directory, and — when
// the plan changed — the plan file, committed.
//
// ctx is the TypeScript AbortSignal (ADR 0170); nil is no signal. An error
// is what the TypeScript throws. See ADR 0213.
func ReplanAfterBlock(ctx context.Context, host ReplanHost) (ReplanOutcome, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cwd, store, j, trigger := host.Cwd, host.Store, host.Journal, host.Trigger
	stateDir := host.StateDir
	if stateDir == "" {
		stateDir = cwd
	}

	skip := ReplanSkipReason(ctx, host.Config, store, host.Reason)
	var planner agents.Invoker
	if skip == "" && host.Planner != nil {
		planner = host.Planner()
	}
	if skip != "" || planner == nil {
		reason := skip
		if reason == "" {
			reason = "no planner available"
		}
		if err := j.Event("replan_skipped", f("taskId", trigger.ID), f("reason", reason)); err != nil {
			return ReplanOutcome{}, err
		}
		// Limits the operator set are worth a line in the report: they are
		// why the dependents were skipped rather than replanned.
		if skip != "" && (strings.HasPrefix(skip, "max_replans") || strings.HasPrefix(skip, "run cost ceiling")) {
			md := "\n### Not replanned after " + trigger.ID + "\n- " + skip + ". Its dependents are skipped.\n"
			if err := j.AppendBlocked(md, cwd); err != nil {
				return ReplanOutcome{}, err
			}
		}
		return ReplanOutcome{Kind: ReplanSkipped, Reason: reason}, nil
	}

	revision := store.ReplanCount() + 1
	at := jsstr.ISOString(time.Now())
	// Read under the store's lock: lanes still running may insert task
	// records meanwhile (ADR 0326).
	retiredBefore := []string{}
	var taskIDs []string
	store.View(func(run *state.RunRecord) {
		for _, r := range run.Replans {
			for _, t := range r.Retired {
				retiredBefore = append(retiredBefore, t.ID)
			}
		}
		taskIDs = append(taskIDs, run.Tasks.Keys()...)
	})
	input := ReplanInput{
		Plan:    host.Plan,
		Trigger: trigger,
		Reason:  host.Reason,
		Detail:  host.Detail,
		Done:    []DoneTask{},
		Settled: []string{},
	}
	for _, t := range plan.TopoOrder(host.Plan) {
		if !store.IsDone(t.ID) {
			continue
		}
		done := DoneTask{ID: t.ID, Title: t.Title}
		if c := store.Task(t.ID).Commit; c != nil {
			done.Commit = *c
		}
		input.Done = append(input.Done, done)
	}
	for _, id := range host.Settled {
		if id != trigger.ID && !store.IsDone(id) {
			input.Settled = append(input.Settled, id)
		}
	}
	if len(host.Running) > 0 {
		input.Running = []string{}
		for _, id := range host.Running {
			if id != trigger.ID && !store.IsDone(id) {
				input.Running = append(input.Running, id)
			}
		}
	}
	input.UsedIDs = uniqueStrings(append(taskIDs, retiredBefore...))
	if text, ok := spec.ReadSpec(cwd); ok && text != "" {
		if nonGoals, ok := ExtractNonGoals(text); ok {
			input.NonGoals = nonGoals
		}
	}

	if err := j.Event("replan_start", f("taskId", trigger.ID), f("revision", revision), f("reason", host.Reason),
		f("planner", planner.Label())); err != nil {
		return ReplanOutcome{}, err
	}
	// Compared before and after, rather than "is the tree clean": with
	// commit_per_task off, the board and BLOCKED.md are legitimately dirty
	// here.
	headBefore, err := git.HeadSha(cwd)
	if err != nil {
		return ReplanOutcome{}, err
	}
	statusBefore, err := statusText(cwd)
	if err != nil {
		return ReplanOutcome{}, err
	}
	result, err := RequestRevision(ctx, planner, input, RequestOptions{
		Cwd: cwd,
		OnTry: func(attempt int, errs *string) error {
			fs := []journal.Field{f("taskId", trigger.ID), f("revision", revision), f("attempt", attempt)}
			if errs != nil {
				fs = append(fs, f("errors", *errs))
			}
			return j.Event("replan_try", fs...)
		},
	})
	if err != nil {
		return ReplanOutcome{}, err
	}
	if !result.CostKnown {
		yes := true
		if err := store.SetRunMeta(state.RunMeta{CostIncomplete: &yes}); err != nil {
			return ReplanOutcome{}, err
		}
	}

	// Ctrl-C while the planner ran is not the planner failing. It does not
	// use up a replan or write a failure note; its spend is put on the
	// blocked task so the total stays honest.
	if ctx.Err() != nil && result.Revision == nil {
		blocked := store.Task(trigger.ID)
		status, cost := blocked.Status, blocked.CostUsd+result.CostUsd
		if err := store.SetStatus(trigger.ID, status, func(t *state.TaskRecord) { t.CostUsd = cost }); err != nil {
			return ReplanOutcome{}, err
		}
		if err := j.Event("replan_skipped", f("taskId", trigger.ID), f("reason", "aborted by user"),
			f("costUsd", result.CostUsd)); err != nil {
			return ReplanOutcome{}, err
		}
		return ReplanOutcome{Kind: ReplanSkipped, Reason: "aborted by user"}, nil
	}

	// The planner is read-only by configuration. Checked anyway: the next
	// commit is `git add --all`, and it must not carry anything the planner
	// left.
	errText := result.Error
	hasError := result.Error != ""
	headAfter, err := git.HeadSha(cwd)
	if err != nil {
		return ReplanOutcome{}, err
	}
	statusAfter, err := statusText(cwd)
	if err != nil {
		return ReplanOutcome{}, err
	}
	if headAfter != headBefore || statusAfter != statusBefore {
		// Only parked when the tree was clean before, so a stash can never
		// take Kalfa's own uncommitted bookkeeping with it.
		stash := ""
		if statusBefore == "" {
			clean, err := git.IsClean(cwd)
			if err != nil {
				return ReplanOutcome{}, err
			}
			if !clean {
				stash, err = git.StashAll(cwd, "kalfa "+host.RunID+" replan after "+trigger.ID+" left changes")
				if err != nil {
					return ReplanOutcome{}, err
				}
			}
		}
		errText = "the planner changed the repository, which it must not do"
		if stash != "" {
			errText += " (parked in stash " + jsstr.Slice(stash, 0, 8) + ")"
		}
		hasError = true
	}

	if result.Paused {
		if err := store.AddTaskCost(trigger.ID, result.CostUsd); err != nil {
			return ReplanOutcome{}, err
		}
		reason := errText
		if !hasError {
			reason = "provider paused"
		}
		if err := j.Event("replan_skipped", f("taskId", trigger.ID), f("reason", reason),
			f("costUsd", result.CostUsd)); err != nil {
			return ReplanOutcome{}, err
		}
		// Not a failed replan: the run stops on it (docs/AUTOPILOT.md A0),
		// so no replan is used up and no dependent is skipped. But the
		// morning reader should see that the planner, not the plan, is what
		// stopped it.
		if result.PlannerUnavailable && errText == result.Error {
			note := "- " + reason + ". The run stopped; its dependents were left pending."
			if err := j.AppendBlocked("\n### Not replanned after "+trigger.ID+"\n"+note+"\n", cwd); err != nil {
				return ReplanOutcome{}, err
			}
		}
		return ReplanOutcome{Kind: ReplanSkipped, Reason: reason}, nil
	}

	triggerReason := host.Reason
	base := state.ReplanRecord{
		Revision: revision,
		At:       at,
		Trigger:  state.ReplanTrigger{ID: trigger.ID, Title: trigger.Title, Reason: &triggerReason},
		Outcome:  "failed",
		Changes:  []state.ReplanChange{},
		Tries:    float64(result.Tries),
		CostUsd:  result.CostUsd,
	}

	if hasError || result.Revision == nil {
		record := base
		message := errText
		if !hasError {
			message = "no revision"
		}
		record.Error = &message
		if err := store.AddReplan(record, nil); err != nil {
			return ReplanOutcome{}, err
		}
		if err := j.Event("replan_failed", f("taskId", trigger.ID), f("revision", revision), f("error", message),
			f("tries", result.Tries), f("costUsd", result.CostUsd)); err != nil {
			return ReplanOutcome{}, err
		}
		md := strings.Join([]string{
			"",
			"### Replanning after " + trigger.ID + " failed",
			"- " + strings.Split(message, "\n")[0],
			"- Fell back to skipping its dependents, as Kalfa did before replanning existed.",
			"",
		}, "\n")
		if err := j.AppendBlocked(md, cwd); err != nil {
			return ReplanOutcome{}, err
		}
		return ReplanOutcome{Kind: ReplanFailed, Record: record}, nil
	}

	revised := *result.Revision
	source := resolvePath(stateDir, host.PlanPath)
	planOutput := source
	if stateDir != cwd {
		fromWorktree := nodeRelative(absPath(cwd), source)
		fromState := nodeRelative(absPath(stateDir), source)
		local := filepath.Base(source)
		if isLocal(fromWorktree) {
			local = fromWorktree
		} else if isLocal(fromState) {
			local = fromState
		}
		planOutput, err = git.CheckedTreePath(cwd, local, "file")
		if err != nil {
			return ReplanOutcome{}, err
		}
		if err := os.MkdirAll(filepath.Dir(planOutput), 0o777); err != nil {
			return ReplanOutcome{}, err
		}
	}
	dir, err := state.RunDir(stateDir, host.RunID, state.StateDir)
	if err != nil {
		return ReplanOutcome{}, err
	}
	rationale := RenderRationale(RationaleInput{Revision: revision, Trigger: trigger, Reason: host.Reason, Result: revised, At: at})
	paths, err := WriteRevision(dir, revision, revised.Plan, rationale, host.Plan)
	if err != nil {
		return ReplanOutcome{}, err
	}
	planFile := state.RepoRelative(stateDir, paths.Plan)
	rationaleFile := state.RepoRelative(stateDir, paths.Rationale)
	record := base
	record.Outcome = "revised"
	if revised.Summary != "" {
		summary := revised.Summary
		record.Summary = &summary
	}
	record.Changes = nonNil(revised.Changes)
	record.Retired = nonNil(revised.Retired)
	record.Warnings = nonNil(revised.Warnings)
	record.PlanFile = &planFile
	record.RationaleFile = &rationaleFile
	// State first: from here a resume follows the revision, never the
	// original.
	if err := store.AddReplan(record, &state.ActivePlan{Path: planFile, Revision: revision}); err != nil {
		return ReplanOutcome{}, err
	}

	// The plan file on the run branch is the revision too, so `git log`
	// shows the plan changing in the commit that changed it.
	target := planOutput
	if stateDir != cwd {
		target, err = git.CheckedTreePath(cwd, planOutput, "file")
		if err != nil {
			return ReplanOutcome{}, err
		}
	}
	if err := os.WriteFile(target, []byte(jsonText(revised.Plan, "  ")+"\n"), 0o666); err != nil {
		return ReplanOutcome{}, err
	}

	order := []string{}
	for _, t := range plan.TopoOrder(revised.Plan) {
		order = append(order, t.ID)
	}
	if err := j.Event("plan_revised",
		f("taskId", trigger.ID),
		f("revision", revision),
		f("summary", revised.Summary),
		f("changes", record.Changes),
		f("retired", record.Retired),
		f("warnings", record.Warnings),
		f("planFile", planFile),
		f("rationaleFile", rationaleFile),
		f("order", order),
		f("tries", result.Tries),
		f("costUsd", result.CostUsd),
	); err != nil {
		return ReplanOutcome{}, err
	}
	blocked := []string{"", "### Replanned after " + trigger.ID + " (revision " + strconv.Itoa(revision) + ")"}
	if revised.Summary != "" {
		blocked = append(blocked, "- **Decided:** "+revised.Summary)
	}
	for _, c := range revised.Changes {
		blocked = append(blocked, "- "+DescribeChange(c))
	}
	blocked = append(blocked,
		"- **Revised plan:** committed as `kalfa: replan after "+trigger.ID+"`; rationale in `"+rationaleFile+"`", "")
	if err := j.AppendBlocked(strings.Join(blocked, "\n"), cwd); err != nil {
		return ReplanOutcome{}, err
	}

	if host.Adopt != nil {
		host.Adopt(revised.Plan)
	}
	message := []string{"kalfa: replan after " + trigger.ID, ""}
	if revised.Summary != "" {
		message = append(message, revised.Summary, "")
	}
	for _, c := range revised.Changes {
		message = append(message, boldMarks.ReplaceAllString(DescribeChange(c), ""))
	}
	message = append(message, "", "kalfa-run: "+host.RunID, "kalfa-plan-revision: "+strconv.Itoa(revision))
	if host.CommitBookkeeping != nil {
		host.CommitBookkeeping(strings.Join(message, "\n"))
	}
	return ReplanOutcome{Kind: ReplanRevised, Plan: revised.Plan, Record: record}, nil
}

// f is a journal.Field literal.
func f(key string, value any) journal.Field { return journal.Field{Key: key, Value: value} }

// statusText is git.statusLines(cwd).join('\n').
func statusText(cwd string) (string, error) {
	lines, err := git.StatusLines(cwd)
	if err != nil {
		return "", err
	}
	return strings.Join(lines, "\n"), nil
}

// absPath is filepath.Abs, falling back to the path as given.
func absPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

// nonNil returns s, or an empty slice where s is nil, so it is written as
// [] rather than left out or written as null.
func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
