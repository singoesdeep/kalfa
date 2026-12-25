package cli

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/board"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/followup"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/planning"
	"github.com/singoesdeep/kalfa/internal/runner"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// statusOptions are the options of showStatus (src/cli/status.ts).
type statusOptions struct {
	Cwd string
	// PlanPath is the plan file, relative to Cwd.
	PlanPath string
	// PlanExplicit is true when the user passed --plan. It makes PlanPath
	// the only plan source (ADR 0303); false keeps the default order.
	PlanExplicit bool
	JSON         bool
	Write        func(text string)
	// StateDir is ".kalfa" when empty.
	StateDir string
	// IsAlive is the injection seam for tests; the real pid check when nil.
	IsAlive func(pid int) bool
}

func statusUsd(n float64) string { return "$" + jsstr.ToFixed(n, 4) }

// truthy is JavaScript truthiness for an optional string.
func truthy(s *string) bool { return s != nil && *s != "" }

// queueStatus is QueueStatus, in the key order unfinishedQueue builds it.
type queueStatus struct {
	QueueID string  `json:"queueId"`
	GoalID  *string `json:"goalId,omitempty"`
	// Position is the goal's 1-based position among the queue's goals.
	Position *int   `json:"position,omitempty"`
	Total    int    `json:"total"`
	Phase    string `json:"phase"`
	// CostUsd is the queue's spend.
	CostUsd  float64              `json:"costUsd"`
	LastStop *state.QueueLastStop `json:"lastStop,omitempty"`
	// Crashed: unfinished, no recorded stop, and no live process holds it
	// (ADR 0318). Written only when true.
	Crashed bool `json:"crashed,omitempty"`
}

// autopilotStatus is the autopilot object of showStatus.
type autopilotStatus struct {
	ChainID   string           `json:"chainId"`
	Round     int              `json:"round"`
	MaxRounds int              `json:"maxRounds"`
	Phase     state.ChainPhase `json:"phase"`
	EndReason *state.EndReason `json:"endReason,omitempty"`
	LastStop  *string          `json:"lastStop,omitempty"`
	// Crashed: unfinished, no recorded stop, and no live process holds it
	// (ADR 0318). Written only when true.
	Crashed bool `json:"crashed,omitempty"`
}

// newestUnfinishedQueue is the saved state of the newest queue with no
// endReason, including one stopped and resumable with `kalfa auto --queue
// --resume` (ADR 0135); nil, nil when there is none. `kalfa status` and
// `kalfa queue list` share it (ADR 0304).
func newestUnfinishedQueue(cwd string) (*state.QueueState, error) {
	queues, err := state.ReadQueues(cwd)
	if err != nil {
		return nil, err
	}
	for i := range queues {
		if queues[i].EndReason == nil || *queues[i].EndReason == "" {
			return &queues[i], nil
		}
	}
	return nil, nil
}

// unfinishedQueue is the newest queue with no endReason: the one `kalfa auto
// --queue --resume` would continue (ADR 0135). Between goals, or after a
// stop that sent its goal back to pending, the goal shown is the next
// pending one. nil when there is none.
func unfinishedQueue(cwd string, isAlive func(pid int) bool) (*queueStatus, error) {
	queue, err := newestUnfinishedQueue(cwd)
	if err != nil || queue == nil {
		return nil, err
	}
	goalID := ""
	if queue.Current != nil {
		goalID = queue.Current.GoalID
	} else {
		for _, goal := range queue.Goals {
			if goal.Status == plan.GoalPending {
				goalID = goal.ID
				break
			}
		}
	}
	index := -1
	if goalID != "" {
		for i, goal := range queue.Goals {
			if goal.ID == goalID {
				index = i
				break
			}
		}
	}
	phase := "pending"
	if queue.Current != nil {
		phase = queue.Current.Phase
	}
	out := &queueStatus{QueueID: queue.QueueID, Total: len(queue.Goals), Phase: phase, CostUsd: queue.CostUsd, LastStop: queue.LastStop}
	out.Crashed = state.QueueCondition(cwd, *queue, state.HolderOptions{IsAlive: isAlive}) == state.ConditionCrashed
	if goalID != "" {
		out.GoalID = &goalID
	}
	if index >= 0 {
		position := index + 1
		out.Position = &position
	}
	return out, nil
}

// renderQueueStatus is the queue line of `kalfa status`.
func renderQueueStatus(queue *queueStatus) string {
	if queue.Crashed {
		return state.CrashedQueueLine(queue.QueueID) + "\n"
	}
	goal := ""
	if truthy(queue.GoalID) {
		position := "undefined"
		if queue.Position != nil {
			position = strconv.Itoa(*queue.Position)
		}
		goal = " · goal " + *queue.GoalID + " (" + position + " of " + strconv.Itoa(queue.Total) + ")"
	}
	stop := ""
	if queue.LastStop != nil {
		stop = " · stopped (" + string(queue.LastStop.Reason) + "), continue with kalfa auto --queue --resume"
	}
	return "queue " + queue.QueueID + goal + " · " + queue.Phase + stop + "\n"
}

// showStatus is `kalfa status`, once. It returns the process exit code and
// writes everything, errors included. An error is where the TypeScript
// throws past showStatus.
//
// A run with no finishedAt is only "in progress" if a live process still
// holds its lock (ADR 0003).
func showStatus(opts statusOptions) (int, error) {
	cwd, write := opts.Cwd, opts.Write
	stateDir := opts.StateDir
	if stateDir == "" {
		stateDir = state.StateDir
	}
	fail := func(message string) int {
		write("kalfa: " + message + "\n")
		return 1
	}

	queue, err := unfinishedQueue(cwd, opts.IsAlive)
	if err != nil {
		// An unreadable queue file must not hide the run's status.
		queue = nil
		if !opts.JSON {
			write("kalfa: " + err.Error() + "\n")
		}
	}

	run, err := state.ReadRunRecord(cwd, stateDir)
	if err != nil {
		var stateErr *state.StateError
		if errors.As(err, &stateErr) {
			return fail(stateErr.Message + "\n  " + state.RemedyFor(stateErr.Problem)), nil
		}
		return 1, err
	}
	if run == nil {
		// A queue planning its first goal has started no run yet.
		if queue != nil {
			if opts.JSON {
				obj := jsstr.NewObject()
				q, err := jsstr.FromGo(queue)
				if err != nil {
					return 1, err
				}
				obj.Set("queue", q)
				write(stringifyObject(obj))
			} else {
				write(renderQueueStatus(queue))
			}
			return 0, nil
		}
		return fail("no run state found — nothing has been run in this repository yet"), nil
	}

	// A finished run is not live whatever holds the lock; an unfinished one is
	// live only while its own process holds it.
	live := !truthy(run.FinishedAt) &&
		state.IsRunLive(cwd, run.RunID, state.LiveOptions{StateDir: stateDir, IsAlive: opts.IsAlive})

	// Only a follow-up run has a chain worth showing (SPEC W6).
	var ancestors *state.ChainCost
	if truthy(run.ParentRunID) {
		cost := state.AncestorCost(cwd, *run.ParentRunID, stateDir)
		ancestors = &cost
	}
	chains, err := state.ReadChains(cwd, stateDir)
	if err != nil {
		return 1, err
	}
	var chainState *state.ChainState
	roundIndex := -1
	for i := range chains {
		for j, round := range chains[i].Runs {
			if round.RunID == run.RunID {
				chainState, roundIndex = &chains[i], j
				break
			}
		}
		if chainState != nil {
			break
		}
	}
	var autopilot *autopilotStatus
	if chainState != nil {
		// An older version's provider_unavailable end is resumable (ADR 0316).
		reopened := *chainState
		reopened.ReopenLegacyProviderStop()
		chainState = &reopened
		autopilot = &autopilotStatus{
			ChainID:   chainState.ChainID,
			Round:     roundIndex,
			MaxRounds: chainState.Settings.MaxRounds,
			Phase:     chainState.Phase,
		}
		if chainState.EndReason != nil && *chainState.EndReason != "" {
			autopilot.EndReason = chainState.EndReason
		}
		if truthy(chainState.LastStop) {
			autopilot.LastStop = chainState.LastStop
		}
		autopilot.Crashed = state.ChainCondition(cwd, *chainState,
			state.HolderOptions{StateDir: stateDir, IsAlive: opts.IsAlive}) == state.ConditionCrashed
	}

	if opts.JSON {
		obj, err := jsstr.FromGo(run)
		if err != nil {
			return 1, err
		}
		record, ok := obj.(*jsstr.Object)
		if !ok {
			return 1, errors.New("status: the run record is not an object")
		}
		record.Set("live", live)
		if ancestors != nil {
			record.Set("chainCostUsd", state.RecordCostUsd(run)+ancestors.CostUsd)
		}
		if autopilot != nil {
			v, err := jsstr.FromGo(autopilot)
			if err != nil {
				return 1, err
			}
			record.Set("autopilot", v)
		}
		if queue != nil {
			v, err := jsstr.FromGo(queue)
			if err != nil {
				return 1, err
			}
			record.Set("queue", v)
		}
		write(stringifyObject(record))
		return 0, nil
	}

	var round *state.AutoRound
	if autopilot != nil {
		round = &chainState.Runs[autopilot.Round]
	}
	p, err := statusPlan(cwd, opts.PlanPath, opts.PlanExplicit, run, round, chainState)
	if err != nil {
		return fail("run " + run.RunID + " exists but " + opts.PlanPath + " could not be read — pass --plan"), nil
	}

	resume := ""
	if autopilot != nil && autopilot.EndReason == nil {
		resume = "kalfa auto --resume"
	}
	write(renderStatus(p, run, live, ancestors, resume))
	if live {
		// Lanes waiting for one of policy.gate_slots are not stuck: say so
		// (ADR 0312). An unreadable journal only loses this line.
		journalPath := filepath.Join(cwd, stateDir, "journal.jsonl")
		waits, _ := journal.SlotWaits(journalPath, run.RunID)
		write(renderSlotWaits(waits))
		// Nor are heavy gates waiting for a slot another Kalfa process on
		// this machine holds (ADR 0331); the line names that holder.
		machineWaits, _ := journal.MachineSlotWaits(journalPath, run.RunID)
		write(renderMachineSlotWaits(machineWaits))
		// Nor are lanes and gates held on the machine's load (ADR 0314).
		loadWaits, _ := journal.LoadWaits(journalPath, run.RunID)
		write(renderLoadWaits(loadWaits))
	}
	if autopilot != nil && autopilot.Crashed {
		// Not "· run" as if it were still going (ADR 0318).
		write(state.CrashedChainLine(autopilot.ChainID, chainResume(cwd, queue, autopilot.ChainID)) + "\n")
	} else if autopilot != nil {
		write("autopilot " + autopilot.ChainID + " · round " + strconv.Itoa(autopilot.Round) +
			" of at most " + strconv.Itoa(autopilot.MaxRounds) + " · " + string(autopilot.Phase) + "\n")
	}
	if queue != nil {
		write(renderQueueStatus(queue))
	}
	return 0, nil
}

// chainResume is the command that resumes a crashed chain: through its queue
// when the unfinished queue ran it, so the queue goes on after it.
func chainResume(cwd string, queue *queueStatus, chainID string) string {
	if queue != nil && queueOf(cwd, chainID) == queue.QueueID && queue.QueueID != "" {
		return "kalfa auto --queue --resume"
	}
	return "kalfa auto --resume"
}

// queueGoalPlanPrefix starts the subject of the commit in which the queue
// commits a goal's plan (internal/queue's "kalfa: plan goal <goalId>").
const queueGoalPlanPrefix = "kalfa: plan goal "

// statusPlan is the plan a run is reported against. A replanned run is
// reported against the plan it is following, which is not necessarily the
// plan file on whatever branch is checked out. In order:
//   - an explicit --plan (planExplicit) is the only source: planPath is read
//     and its error returned, with no fallback;
//   - the run's active plan revision;
//   - for a follow-up round, kalfa.plan.json at the round's start point;
//   - for a chain's run, the chain's plan path, and when that cannot be read
//     and the chain's base commit is a queue goal's plan commit (subject
//     "kalfa: plan goal <id>"), kalfa.plan.json in that commit. When that
//     fallback fails for any reason the plan path's own error is returned;
//   - otherwise planPath.
//
// The two queue-goal rules diverge from the TypeScript (ADR 0303).
func statusPlan(cwd, planPath string, planExplicit bool, run *state.RunRecord, round *state.AutoRound, chain *state.ChainState) (plan.Plan, error) {
	if planExplicit {
		p, _, err := config.LoadPlan(cwd, planPath)
		return p, err
	}
	if run.ActivePlan != nil {
		return planning.LoadRevision(cwd, run.ActivePlan.Path)
	}
	if round != nil && truthy(round.ParentRunID) {
		return committedPlan(cwd, round.StartPoint)
	}
	if chain == nil {
		p, _, err := config.LoadPlan(cwd, planPath)
		return p, err
	}
	p, _, err := config.LoadPlan(cwd, chain.PlanPath)
	if err == nil {
		return p, nil
	}
	// A queue goal's chain names the planning worktree's plan, which the
	// queue removes; the plan commit the chain started from still has it.
	subject, subjectErr := git.CommitSubject(cwd, chain.BaseCommit)
	if subjectErr != nil || !strings.HasPrefix(subject, queueGoalPlanPrefix) {
		return plan.Plan{}, err
	}
	committed, commitErr := committedPlan(cwd, chain.BaseCommit)
	if commitErr != nil {
		return plan.Plan{}, err
	}
	return committed, nil
}

// committedPlan is kalfa.plan.json as committed at rev, parsed and validated.
func committedPlan(cwd, rev string) (plan.Plan, error) {
	text, err := git.ShowHeadAt(cwd, rev, followup.PlanFile)
	if err != nil {
		return plan.Plan{}, err
	}
	var raw any
	if err := json.Unmarshal([]byte(text), &raw); err != nil {
		return plan.Plan{}, err
	}
	p, issues := plan.ParsePlan(raw)
	if len(issues) > 0 {
		return plan.Plan{}, errors.New(validation.FormatValidationErrors(issues))
	}
	return p, nil
}

// stringifyObject is `${JSON.stringify(obj, null, 2)}\n`.
func stringifyObject(obj *jsstr.Object) string {
	text, err := jsstr.StringifyIndent([]byte(jsstr.Encode(obj)), "  ")
	if err != nil {
		// Encode writes valid JSON; StringifyIndent re-reads it.
		panic(err)
	}
	return text + "\n"
}

// renderSlotWaits names the lanes waiting for a gate slot, one line each,
// or nothing when none is (ADR 0312).
func renderSlotWaits(waits []journal.SlotWait) string {
	if len(waits) == 0 {
		return ""
	}
	var out strings.Builder
	out.WriteString("\nwaiting for a gate slot (policy.gate_slots):\n")
	for _, w := range waits {
		out.WriteString("  " + w.TaskID + "/" + strconv.Itoa(w.Attempt) + "  " + w.Gate + "  since " + w.Since + "\n")
	}
	return out.String()
}

// renderMachineSlotWaits names the heavy gates waiting for a machine-wide
// gate slot and who holds it, or nothing when none is (ADR 0331).
func renderMachineSlotWaits(waits []journal.MachineSlotWait) string {
	if len(waits) == 0 {
		return ""
	}
	var out strings.Builder
	out.WriteString("\nwaiting for a machine-wide gate slot (policy.machine_gate_slots):\n")
	for _, w := range waits {
		heldBy := w.HeldBy
		if heldBy == "" {
			heldBy = "an unknown holder"
		}
		out.WriteString("  " + w.TaskID + "/" + strconv.Itoa(w.Attempt) + "  " + w.Gate + "  since " + w.Since +
			" — held by " + heldBy + "\n")
	}
	return out.String()
}

// renderLoadWaits names the lanes and gates held while the machine has no
// room for them, with the numbers that held them, or nothing when none is
// (ADR 0314).
func renderLoadWaits(waits []journal.LoadWait) string {
	if len(waits) == 0 {
		return ""
	}
	var out strings.Builder
	out.WriteString("\nwaiting for the machine (policy.min_free_memory_mb, policy.max_cpu_busy):\n")
	for _, w := range waits {
		what := "new lane"
		where := w.TaskID
		if w.Kind == "gate" {
			what = w.Gate
			where += "/" + strconv.Itoa(w.Attempt)
		}
		out.WriteString("  " + where + "  " + what + "  since " + w.Since + " — " + w.Reason + "\n")
	}
	return out.String()
}

// renderGateOutputs lists the files each attempt's gates left in the
// artifacts and the ones a cap kept out, for the tasks in shown, or nothing
// when no attempt has any.
func renderGateOutputs(shown []plan.Task, run *state.RunRecord) string {
	var out strings.Builder
	for _, task := range shown {
		record, ok := run.Tasks.Get(task.ID)
		if !ok || record == nil {
			continue
		}
		for _, attempt := range record.Attempts {
			for _, gate := range attempt.Gates {
				prefix := "  " + task.ID + "/" + strconv.Itoa(int(attempt.Attempt)) + "  " + gate.Name + "  "
				for _, path := range gate.Outputs {
					out.WriteString(prefix + path + "\n")
				}
				if n := len(gate.SkippedOutputs); n > 0 {
					out.WriteString(prefix + strconv.Itoa(n) + " over the cap, not kept: " +
						strings.Join(gate.SkippedOutputs, ", ") + "\n")
				}
			}
		}
	}
	if out.Len() == 0 {
		return ""
	}
	return "\ngate outputs:\n" + out.String()
}

// renderStatus is the human-readable report, for a run whose liveness is
// already known. ancestors is nil for no chain, and an empty resume is the
// TypeScript's default, `kalfa run --run-id <id>`.
func renderStatus(p plan.Plan, run *state.RunRecord, live bool, ancestors *state.ChainCost, resume string) string {
	if resume == "" {
		resume = "kalfa run --run-id " + run.RunID
	}
	var out strings.Builder
	write := func(text string) { out.WriteString(text) }

	status := func(id string) state.TaskStatus {
		if task, ok := run.Tasks.Get(id); ok && task != nil {
			return task.Status
		}
		return state.TaskPending
	}
	counts := map[state.TaskStatus]int{}
	// A replan takes the task that blocked out of the plan; it still counts.
	shown := append(append([]plan.Task{}, p.Tasks...), board.RetiredWithHistory(p, run)...)
	for _, task := range shown {
		counts[status(task.ID)]++
	}
	cost := state.RecordCostUsd(run)

	// `running` means running only while something is: after the run ended, or
	// after its process died, those tasks are interrupted and a resume restarts them.
	interrupted := !live
	finished := truthy(run.FinishedAt)
	runState := "interrupted"
	if finished {
		runState = "finished"
	} else if live {
		runState = "in progress"
	}

	write("run " + run.RunID)
	if truthy(run.Branch) {
		write("  branch " + *run.Branch)
	}
	write("  " + runState + "\n")
	write(p.Goal + "\n\n")
	write(board.RenderBoardPlain(p, run, board.PlainOptions{Interrupted: interrupted}) + "\n\n")
	line := strconv.Itoa(counts[state.TaskDone]) + "/" + strconv.Itoa(len(shown)) + " done"
	if n := counts[state.TaskBlocked]; n > 0 {
		line += ", " + strconv.Itoa(n) + " blocked"
	}
	if n := counts[state.TaskSkipped]; n > 0 {
		line += ", " + strconv.Itoa(n) + " skipped"
	}
	if n := counts[state.TaskRunning]; n > 0 {
		if interrupted {
			line += ", " + strconv.Itoa(n) + " interrupted (a resume restarts them)"
		} else {
			line += ", " + strconv.Itoa(n) + " running"
		}
	}
	write(line + "  ·  " + board.CostLabel(cost, run, statusUsd) + "\n")
	if summary := state.ReviewedSummary(run.ReviewedCount()); summary != "" {
		write(summary + "\n")
	}
	if truthy(run.ParentRunID) && ancestors != nil {
		chain := "chain total " + statusUsd(cost+ancestors.CostUsd) + " over " + strconv.Itoa(1+len(ancestors.Found)) +
			" run(s), following up " + *run.ParentRunID
		if len(ancestors.Missing) > 0 {
			chain += " — no readable state for " + strings.Join(ancestors.Missing, ", ") + ", counted as $0"
		}
		write(chain + "\n")
	}
	if caveat, ok := board.CostCaveat(run); ok {
		write(caveat + "\n")
	}
	if truthy(run.StoppedEarly) {
		write("stopped early: " + *run.StoppedEarly + "\n")
	}

	if !finished && !live {
		var stuck []string
		for _, task := range shown {
			if status(task.ID) == state.TaskRunning {
				stuck = append(stuck, task.ID)
			}
		}
		write("\nno live process holds this run's lock — it was stopped, killed or crashed.\n")
		if len(stuck) > 0 {
			write("interrupted: " + strings.Join(stuck, ", ") + "\n")
		}
	}

	protected := func(id string) []string {
		if task, ok := run.Tasks.Get(id); ok && task != nil {
			return task.ProtectedPaths
		}
		return nil
	}
	var withTests []plan.Task
	for _, task := range p.Tasks {
		if len(protected(task.ID)) > 0 {
			withTests = append(withTests, task)
		}
	}
	if len(withTests) > 0 {
		write("\n" + strconv.Itoa(len(withTests)) + " task(s) modified tests or checks — read those diffs first:\n")
		for _, task := range withTests {
			write("  " + task.ID + "  " + strings.Join(protected(task.ID), ", ") + "\n")
		}
	}
	if hints := runner.ReviewHints(run, runner.ReviewHintsOptions{}); len(hints) > 0 {
		write("\n" + strings.Join(hints, "\n") + "\n")
	}
	write(renderGateOutputs(shown, run))
	if truthy(run.RunDir) {
		write("\nfull evidence per attempt in " + *run.RunDir + "/artifacts/\n")
	}
	if live {
		write("follow it with: kalfa status --watch\n")
	}
	resumable := counts[state.TaskBlocked] + counts[state.TaskSkipped] + counts[state.TaskPending]
	if interrupted {
		resumable += counts[state.TaskRunning]
	}
	if resumable > 0 || (!finished && !live) {
		write("\nresume with: " + resume + "\n")
		where := ""
		if truthy(run.Worktree) {
			where = " in the worktree"
		}
		write("details in TASKS.md and BLOCKED.md" + where + "\n")
	}
	return out.String()
}
