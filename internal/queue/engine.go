package queue

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/singoesdeep/kalfa/internal/auto"
	"github.com/singoesdeep/kalfa/internal/capability"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/followup"
	"github.com/singoesdeep/kalfa/internal/gc"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/notify"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/runner"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// engine.go is src/queue/engine.ts, `kalfa auto --queue` (docs/QUEUE.md
// Q2): plan each pending goal in a detached worktree of the branch it stacks
// on, commit the plan there, and run it as an autopilot chain from that
// commit. The user's checkout, its kalfa.queue.json and its branches are
// never edited. ADR 0241 maps the TypeScript's signal, throws and optional
// values to Go.

// QueueEventType is the type of a queue event.
type QueueEventType string

const (
	QueueEventStart QueueEventType = "queue_start"
	QueueEventGoal  QueueEventType = "queue_goal"
	QueueEventEnd   QueueEventType = "queue_end"
	QueueEventStop  QueueEventType = "queue_stop"
)

// QueueOptions is QueueOptions. The TypeScript signal is the ctx passed to
// RunQueue.
type QueueOptions struct {
	Cwd        string
	Config     config.Config
	ConfigPath string
	Resume     bool
	// New starts a new queue even though one is unfinished: that queue
	// ends abandoned, its goals and chains left as they are (ADR 0334). A
	// queue a live process still runs is never abandoned.
	New bool
	// nil is absent.
	MaxGoals   *int
	MaxCostUsd *float64
	// Per-chain settings (`--max-rounds`, `--fix-severity`). nil is absent.
	Settings *auto.Settings
	// nil means os.Stdout.
	Write func(string)
	// Every queue event, with its fields in the TypeScript's key order. All
	// but `queue_stop` and a goal's return to `pending` are also journaled;
	// `queue_end` carries a stop's reason.
	OnQueueEvent func(typ QueueEventType, fields []journal.Field)
	// Test seam. nil means auto.RunAutopilot.
	RunChain func(ctx context.Context, opts auto.Options) (auto.AutoSummary, error)
	// Test seam. nil means PlanGoal.
	PlanGoal func(ctx context.Context, opts PlanGoalOptions) (GoalPlanOutcome, error)
	// CapabilityProbe asks the CLIs what the agents can do, for a plan with
	// non-build tasks and for planning with a screenshot gate. nil means capability.ProbeCLI.
	CapabilityProbe capability.Probe
	// Version is passed on to auto.Options.
	Version string
	// Test seam: the queue-end collection of `isolation.gc.auto`. nil means
	// gc.CollectGarbage.
	CollectGarbage func(cwd string, isolation config.Isolation, opts gc.Options) (gc.GcTotals, error)
}

// QueueSummary is QueueSummary. Reason is a state.QueueEndReason or a
// state.QueueStopReason.
type QueueSummary struct {
	QueueID string
	Reason  string
	// True when the queue stopped and `kalfa auto --queue --resume`
	// continues it.
	Resumable   bool
	CostUsd     float64
	FinalBranch *string
	Detail      *string
}

// ownerFile is the marker in a planning worktree's git admin dir that proves
// the queue created it.
const ownerFile = "kalfa-queue-owner"

// doneReasons are the chain end reasons that count as a done goal; anything
// else fails it.
var doneReasons = map[state.EndReason]bool{
	state.EndConverged: true, state.EndMaxRounds: true, state.EndStalled: true, state.EndCost: true,
}

// chainResult is Pick<AutoSummary, 'chainId' | 'reason' | 'costUsd' |
// 'finalBranch'>.
type chainResult struct {
	chainID     string
	reason      state.EndReason
	costUsd     float64
	finalBranch *string
	// The tasks the chain's last round left blocked or skipped.
	unfinished []string
}

func resultOf(summary auto.AutoSummary) chainResult {
	return chainResult{chainID: summary.ChainID, reason: summary.Reason, costUsd: summary.CostUsd, finalBranch: summary.FinalBranch,
		unfinished: summary.Unfinished}
}

// incomplete reports whether a chain that ended as a done goal does would
// leave its final branch missing tasks: the queue then ends instead of
// stacking the next goal on that branch (ADR 0322).
func (r chainResult) incomplete() bool {
	return doneReasons[r.reason] && len(r.unfinished) > 0
}

// unfinishedText names a chain's unfinished tasks for a goal's reason.
func (r chainResult) unfinishedText() string {
	return "chain " + r.chainID + " ended " + string(r.reason) + " with " + strconv.Itoa(len(r.unfinished)) +
		" task(s) still blocked or skipped: " + strings.Join(r.unfinished, ", ")
}

// normalized is JSON.parse(JSON.stringify(value)).
func normalized(value any) (any, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// lexists is lstatSync(path, { throwIfNoEntry: false }) !== undefined: any
// error but a missing entry is returned, as lstatSync throws it.
func lexists(path string) (bool, error) {
	if _, err := os.Lstat(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// hasUnrunPlan reports whether kalfa.plan.json holds a plan no saved chain
// started with.
func hasUnrunPlan(cwd string) (bool, error) {
	if !fileExists(filepath.Join(cwd, followup.PlanFile)) {
		return false, nil
	}
	loaded, _, err := config.LoadPlan(cwd, followup.PlanFile)
	if err != nil {
		return false, err
	}
	want, err := normalized(loaded)
	if err != nil {
		return false, err
	}
	chains, err := state.ReadChains(cwd, state.StateDir)
	if err != nil {
		return false, err
	}
	for _, chain := range chains {
		if chain.Plan == nil {
			continue
		}
		got, err := normalized(chain.Plan)
		if err != nil {
			return false, err
		}
		if reflect.DeepEqual(got, want) {
			return false, nil
		}
	}
	return true, nil
}

// chainSummary is what a saved chain amounts to, for a chain that ended
// while no queue was watching.
func chainSummary(cwd string, chain state.ChainState) chainResult {
	result := chainResult{chainID: chain.ChainID, reason: state.EndInterrupted}
	if chain.Ended() {
		result.reason = *chain.EndReason
	}
	result.unfinished = chain.LastRoundUnfinished()
	for _, run := range chain.Runs {
		result.costUsd += run.CostUsd
	}
	for i := len(chain.Runs) - 1; i >= 0; i-- {
		if git.BranchExists(cwd, chain.Runs[i].Branch) {
			branch := chain.Runs[i].Branch
			result.finalBranch = &branch
			break
		}
	}
	return result
}

// randomUUID is crypto.randomUUID(): a random version 4 UUID.
func randomUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32], nil
}

// queueCopy is `${JSON.stringify(QueueSchema.parse({ version: 1, goals }),
// null, 2)}\n`. A queue that does not validate is an error, as parse
// throws; its text is internal/validation's, not zod's (ADR 0241).
// TODO(port): ADR 0241 — the error text after the prefix is not zod's.
func queueCopy(goals []plan.Goal) (string, error) {
	raw, err := json.Marshal(plan.Queue{Version: 1, Goals: goals})
	if err != nil {
		return "", err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return "", err
	}
	valid, issues := plan.ParseQueue(doc)
	if len(issues) > 0 {
		return "", errors.New(validation.FormatValidationErrors(issues))
	}
	minified, err := json.Marshal(valid)
	if err != nil {
		return "", err
	}
	text, err := jsstr.StringifyIndent(minified, "  ")
	if err != nil {
		return "", err
	}
	return text + "\n", nil
}

// planText is `${JSON.stringify(plan, null, 2)}\n`.
func planText(p *plan.Plan) (string, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	text, err := jsstr.StringifyIndent(raw, "  ")
	if err != nil {
		return "", err
	}
	return text + "\n", nil
}

func nowISO() string { return jsstr.ISOString(time.Now()) }

func strPtr(s string) *string { return &s }

// queueRun is one RunQueue invocation: the closures of runQueue as methods.
type queueRun struct {
	ctx      context.Context
	opts     QueueOptions
	cwd      string
	write    func(string)
	runChain func(context.Context, auto.Options) (auto.AutoSummary, error)
	plan     func(context.Context, PlanGoalOptions) (GoalPlanOutcome, error)
	journal  *journal.Journal
	cfg      config.Config
	st       *state.QueueState
	checkout string
	// concluded is set once conclude has run.
	concluded bool
}

func (q *queueRun) aborted() bool { return q.ctx.Err() != nil }

func (q *queueRun) save() error { return state.SaveQueueState(q.cwd, *q.st) }

func (q *queueRun) emit(typ QueueEventType, fields ...journal.Field) error {
	// A goal sent back to pending (a fatal planner outage) is not a journal
	// phase: the queue's own queue_end, with reason provider_unavailable,
	// says why it stopped.
	pending := false
	for _, f := range fields {
		if f.Key == "phase" && f.Value == "pending" {
			pending = true
		}
	}
	if typ != QueueEventStop && !pending && q.journal != nil {
		if err := q.journal.Event(string(typ), fields...); err != nil {
			return err
		}
	}
	if q.opts.OnQueueEvent != nil {
		q.opts.OnQueueEvent(typ, fields)
	}
	return nil
}

func (q *queueRun) planWorktree(goalID string) (string, error) {
	path := filepath.Join(runner.WorktreeRoot(q.cwd, q.cfg.Isolation), q.st.QueueID+"-"+goalID+"-plan")
	inside, err := runner.IsInside(q.checkout, path)
	if err != nil {
		return "", err
	}
	if !inside {
		if inside, err = runner.IsInside(path, q.checkout); err != nil {
			return "", err
		}
	}
	if inside {
		return "", errors.New("kalfa auto --queue requires an isolation.dir outside the user checkout")
	}
	return path, nil
}

// samePath is isInside(a, b) && isInside(b, a).
func samePath(a, b string) (bool, error) {
	inside, err := runner.IsInside(a, b)
	if err != nil || !inside {
		return false, err
	}
	return runner.IsInside(b, a)
}

// isRegisteredWorktree reports whether path is a worktree git has
// registered for this repository.
func (q *queueRun) isRegisteredWorktree(path string) (bool, error) {
	entries, err := git.WorktreeList(q.cwd)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		same, err := samePath(entry.Path, path)
		if err != nil {
			return false, err
		}
		if same {
			return true, nil
		}
	}
	return false, nil
}

// ownsPlanWorktree reports whether the worktree at path is the planning
// worktree this queue created for the current goal. Git must list it, it
// must be the path recorded in current.planWorktree, and its git admin dir
// must carry the recorded token. A user's own worktree at the same path,
// even one git names the same way, carries no token and is never removed or
// reused.
func (q *queueRun) ownsPlanWorktree(path string) (bool, error) {
	if q.st.Current == nil || q.st.Current.PlanWorktree == nil {
		return false, nil
	}
	recorded := *q.st.Current.PlanWorktree
	if same, err := samePath(recorded.Path, path); err != nil || !same {
		return false, err
	}
	if registered, err := q.isRegisteredWorktree(path); err != nil || !registered {
		return false, err
	}
	gitDir, err := git.AbsoluteGitDir(path)
	if err != nil {
		return false, nil
	}
	data, err := os.ReadFile(filepath.Join(gitDir, ownerFile))
	if err != nil {
		return false, nil
	}
	return jsstr.Trim(string(data)) == recorded.Token, nil
}

func (q *queueRun) prune() {
	if err := git.PruneWorktrees(q.cwd); err != nil {
		q.write("kalfa: git worktree prune failed: " + err.Error() + "\n")
	}
}

// removePlanWorktree removes the planning worktree this queue created.
// Anything else at that path, including a linked worktree of this
// repository the queue did not create, is left alone.
func (q *queueRun) removePlanWorktree(path string) error {
	q.prune()
	owns, err := q.ownsPlanWorktree(path)
	if err != nil {
		return err
	}
	if owns {
		if err := git.RemoveWorktreeForce(q.cwd, path); err != nil {
			q.write("kalfa: kept the planning worktree at " + path + ": " + err.Error() + "\n")
		}
		q.prune()
	} else if present, err := lexists(path); err != nil {
		return err
	} else if present {
		q.write("kalfa: left " + path + " alone: it is not a planning worktree this queue created\n")
	}
	if q.st.Current != nil && q.st.Current.PlanWorktree != nil {
		present, err := lexists(path)
		if err != nil {
			return err
		}
		if !present {
			q.st.Current.PlanWorktree = nil
		}
	}
	return nil
}

// addPlanWorktree creates a fresh detached planning worktree, refusing a
// path something else occupies.
func (q *queueRun) addPlanWorktree(path, startPoint string) error {
	if err := q.removePlanWorktree(path); err != nil {
		return err
	}
	if present, err := lexists(path); err != nil {
		return err
	} else if present {
		return errors.New("refusing to create the planning worktree at " + path + ": the path is occupied by something " +
			"that is not a worktree this queue created; move it away and run kalfa auto --queue --resume")
	}
	// The token is saved before the worktree exists, so a crash can never
	// leave a worktree whose token the queue has forgotten.
	uuid, err := randomUUID()
	if err != nil {
		return err
	}
	token := q.st.QueueID + "-" + uuid
	q.st.Current.PlanWorktree = &state.QueuePlanWorktree{Path: path, Token: token}
	if err := q.save(); err != nil {
		return err
	}
	if err := git.AddWorktreeDetached(q.cwd, path, startPoint); err != nil {
		return err
	}
	gitDir, err := git.AbsoluteGitDir(path)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(gitDir, ownerFile), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return err
	}
	_, werr := f.WriteString(token + "\n")
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

func (q *queueRun) existingBranch(branch *string) string {
	if branch != nil && *branch != "" && git.BranchExists(q.cwd, *branch) {
		return *branch
	}
	return ""
}

// base is where goal builds: the latest earlier-started goal's branch that
// still exists, else the initial plan's, else the queue's base.
func (q *queueRun) base(goal *plan.Goal) (sha, branch string) {
	var earlier []*plan.Goal
	for _, other := range StartedGoals(q.st) {
		// `other.startedAt! <= goal.startedAt!`: a comparison with undefined
		// is false.
		if other.ID != goal.ID && goal.StartedAt != nil && *other.StartedAt <= *goal.StartedAt {
			earlier = append(earlier, other)
		}
	}
	for i := len(earlier) - 1; i >= 0 && branch == ""; i-- {
		branch = q.existingBranch(earlier[i].FinalBranch)
	}
	if branch == "" && q.st.InitialPlan != nil {
		branch = q.existingBranch(q.st.InitialPlan.FinalBranch)
	}
	if branch != "" {
		return branch, branch
	}
	return q.st.BaseSha, q.st.BaseBranch
}

func (q *queueRun) chainSettings() *auto.Settings {
	var settings auto.Settings
	if q.opts.Settings != nil {
		settings = *q.opts.Settings
	}
	if q.st.MaxCostUsd != nil {
		remaining := max(0, *q.st.MaxCostUsd-q.st.CostUsd)
		limit := settings.MaxCostUsd
		if limit == nil {
			limit = q.cfg.Autopilot.MaxCostUsd
		}
		if limit == nil {
			limit = q.cfg.Policy.MaxChainCostUsd
		}
		value := remaining
		if limit != nil {
			value = min(*limit, remaining)
		}
		settings.MaxCostUsd = &value
		settings.MaxCostUsdSet = true
	}
	return &settings
}

func (q *queueRun) summary(reason string, resumable bool, detail string) QueueSummary {
	s := QueueSummary{QueueID: q.st.QueueID, Reason: reason, Resumable: resumable, CostUsd: q.st.CostUsd}
	if q.st.FinalBranch != nil && *q.st.FinalBranch != "" {
		s.FinalBranch = strPtr(*q.st.FinalBranch)
	}
	if detail != "" {
		s.Detail = strPtr(detail)
	}
	return s
}

func (q *queueRun) stopResumable(reason state.QueueStopReason, detail string) (*QueueSummary, error) {
	q.st.LastStop = &state.QueueLastStop{Reason: reason, Detail: detail}
	if err := q.save(); err != nil {
		return nil, err
	}
	if err := q.emit(QueueEventStop, journal.Field{Key: "queueId", Value: q.st.QueueID},
		journal.Field{Key: "reason", Value: string(reason)}, journal.Field{Key: "detail", Value: detail}); err != nil {
		return nil, err
	}
	q.write("queue " + q.st.QueueID + " stopped (" + string(reason) + "): " + detail + "; continue it with kalfa auto --queue --resume\n")
	s := q.summary(string(reason), true, detail)
	return &s, nil
}

func (q *queueRun) finish(reason state.QueueEndReason) (*QueueSummary, error) {
	final := QueueFinalBranch(q.cwd, q.st)
	q.st.EndReason = &reason
	q.st.FinishedAt = strPtr(nowISO())
	if final != "" {
		q.st.FinalBranch = strPtr(final)
	}
	q.st.Current = nil
	if err := q.save(); err != nil {
		return nil, err
	}
	counts := GoalCounts(q.st)
	if reason == state.QueueEndNoPending {
		q.write("queue: no pending goals\n")
	}
	finalText := ""
	if final != "" {
		finalText = " · final branch " + final
	}
	q.write("queue " + q.st.QueueID + " ended · " + string(reason) + " · " + strconv.Itoa(counts.Done) + " done, " +
		strconv.Itoa(counts.Failed) + " failed" + finalText + "\n")
	s := q.summary(string(reason), false, "")
	return &s, nil
}

func (q *queueRun) reloadConfig() {
	cfg, _, err := config.LoadConfig(q.cwd, q.opts.ConfigPath)
	if err != nil {
		q.write("kalfa.yaml no longer loads: " + err.Error() + "; keeping the configuration the chain started with\n")
		return
	}
	q.cfg = cfg
}

// chainWatch is watchChainStart: it records a chain's id on the queue as
// soon as the chain exists, so a resume can find it. The TypeScript record
// throws out of the chain's journal write; the Go callback cannot, so the
// first error is held and returned once the chain returns (ADR 0241).
// TODO(port): ADR 0241 — the TypeScript throw aborts the chain at that write.
type chainWatch struct {
	mu     sync.Mutex
	record func(chainID string) error
	err    error
}

func (w *chainWatch) onEvent(event map[string]any) {
	if event["type"] != "auto_start" {
		return
	}
	chainID, ok := event["chainId"].(string)
	if !ok {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err == nil {
		w.err = w.record(chainID)
	}
}

func (w *chainWatch) held() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}

// settleInitialPlan settles the hand-made plan's chain.
func (q *queueRun) settleInitialPlan(result chainResult) (*QueueSummary, error) {
	previous := 0.0
	if q.st.InitialPlan != nil && q.st.InitialPlan.CostUsd != nil {
		previous = *q.st.InitialPlan.CostUsd
	}
	q.st.CostUsd += result.costUsd - previous
	cost := result.costUsd
	q.st.InitialPlan = &state.QueueInitialPlan{ChainID: result.chainID, EndReason: string(result.reason), CostUsd: &cost}
	if result.finalBranch != nil && *result.finalBranch != "" {
		q.st.InitialPlan.FinalBranch = strPtr(*result.finalBranch)
	}
	if err := q.save(); err != nil {
		return nil, err
	}
	if result.reason == state.EndInterrupted || result.reason == state.EndProviderUnavailable {
		return q.stopResumable(state.QueueStopReason(result.reason),
			"the initial plan's chain "+result.chainID+" ended "+string(result.reason))
	}
	if result.incomplete() {
		q.write("queue: the initial plan's " + result.unfinishedText() + "; not planning the next goal on it\n")
		return q.finish(state.QueueEndBlocked)
	}
	return nil, nil
}

// runInitial runs (or resumes) the hand-made plan in kalfa.plan.json as an
// ordinary chain before the goals.
func (q *queueRun) runInitial(resume bool) (*QueueSummary, error) {
	if resume {
		chains, err := state.ReadChains(q.cwd, state.StateDir)
		if err != nil {
			return nil, err
		}
		for _, chain := range chains {
			if chain.ChainID == q.st.InitialPlan.ChainID {
				if chain.Ended() {
					return q.settleInitialPlan(chainSummary(q.cwd, chain))
				}
				break
			}
		}
		// `kalfa auto --resume` continues the newest unfinished chain; it
		// must be the initial plan's, as runGoalChain checks for a goal's.
		next := "none"
		for _, chain := range chains {
			if !chain.Ended() {
				next = chain.ChainID
				break
			}
		}
		if next != q.st.InitialPlan.ChainID {
			return nil, errors.New("the plan in " + followup.PlanFile + " runs chain " + q.st.InitialPlan.ChainID +
				", but the chain a resume would continue is " + next)
		}
	}
	verb := "running"
	if resume {
		verb = "resuming"
	}
	q.write("queue " + q.st.QueueID + " · " + verb + " the plan in " + followup.PlanFile + " first\n")
	watch := &chainWatch{record: func(chainID string) error {
		if q.st.InitialPlan != nil {
			return nil
		}
		zero := 0.0
		q.st.InitialPlan = &state.QueueInitialPlan{ChainID: chainID, EndReason: string(state.EndInterrupted), CostUsd: &zero}
		return q.save()
	}}
	result, err := q.runChain(q.ctx, auto.Options{
		Cwd: q.cwd, Config: q.cfg, Settings: q.chainSettings(), Resume: resume, OnChainEvent: watch.onEvent,
		CapabilityProbe: q.opts.CapabilityProbe, Version: q.opts.Version,
	})
	if err != nil {
		return nil, err
	}
	if err := watch.held(); err != nil {
		return nil, err
	}
	return q.settleInitialPlan(resultOf(result))
}

// settleGoal records one goal's chain, and what its end means for the goal
// and the queue.
func (q *queueRun) settleGoal(goal *plan.Goal, result chainResult) (*QueueSummary, error) {
	current := q.st.Current
	planCost := 0.0
	if current.PlanCostUsd != nil {
		planCost = *current.PlanCostUsd
	}
	goalCost := planCost
	if goal.CostUSD != nil {
		goalCost = *goal.CostUSD
	}
	q.st.CostUsd += result.costUsd - (goalCost - planCost)
	goal.ChainID = strPtr(result.chainID)
	total := planCost + result.costUsd
	goal.CostUSD = &total
	goal.EndReason = strPtr(string(result.reason))
	if result.finalBranch != nil && *result.finalBranch != "" {
		goal.FinalBranch = strPtr(*result.finalBranch)
	} else {
		goal.FinalBranch = nil
	}
	current.ChainID = strPtr(result.chainID)
	if state.ResumableStop(result.reason) {
		// The chain itself is resumable; the goal stays running with it, and
		// so does a goal whose chain a provider outage stopped (ADR 0316).
		if err := q.save(); err != nil {
			return nil, err
		}
		if result.reason == state.EndProviderUnavailable {
			return q.stopResumable(state.QueueStopProviderUnavailable,
				"goal "+goal.ID+"'s chain "+result.chainID+" stopped provider_unavailable")
		}
		return q.stopResumable(state.QueueStopInterrupted, "goal "+goal.ID+"'s chain "+result.chainID+" was interrupted")
	}
	incomplete := result.incomplete()
	if incomplete {
		goal.Status = plan.GoalStatus("failed")
		goal.Reason = strPtr(result.unfinishedText())
	} else if doneReasons[result.reason] {
		goal.Status = plan.GoalStatus("done")
	} else {
		goal.Status = plan.GoalStatus("failed")
		goal.Reason = strPtr("chain ended " + string(result.reason))
	}
	goal.FinishedAt = strPtr(nowISO())
	if err := q.save(); err != nil {
		return nil, err
	}
	if err := q.emit(QueueEventGoal, journal.Field{Key: "queueId", Value: q.st.QueueID},
		journal.Field{Key: "goalId", Value: goal.ID}, journal.Field{Key: "phase", Value: string(goal.Status)},
		journal.Field{Key: "chainId", Value: result.chainID}); err != nil {
		return nil, err
	}
	branchText := ""
	if result.finalBranch != nil && *result.finalBranch != "" {
		branchText = " · " + *result.finalBranch
	}
	q.write("goal " + goal.ID + " " + string(goal.Status) + " · chain " + result.chainID + " ended " + string(result.reason) + branchText + "\n")
	worktree, err := q.planWorktree(goal.ID)
	if err != nil {
		return nil, err
	}
	if err := q.removePlanWorktree(worktree); err != nil {
		return nil, err
	}
	q.st.Current = nil
	if incomplete {
		q.write("queue: goal " + goal.ID + "'s " + result.unfinishedText() + "; not planning the next goal on it\n")
		return q.finish(state.QueueEndBlocked)
	}
	return nil, q.save()
}

// optText is `${value}` for an optional string: "undefined" when absent.
func optText(value *string) string {
	if value == nil {
		return "undefined"
	}
	return *value
}

func (q *queueRun) runGoalChain(goal *plan.Goal, resume bool) (*QueueSummary, error) {
	current := q.st.Current
	worktree, err := q.planWorktree(goal.ID)
	if err != nil {
		return nil, err
	}
	watch := &chainWatch{record: func(chainID string) error {
		if q.st.Current != nil && q.st.Current.ChainID != nil && *q.st.Current.ChainID == chainID {
			return nil
		}
		if q.st.Current == nil {
			// `state.current!.chainId = chainId` on undefined throws.
			return errors.New("Cannot set properties of undefined (setting 'chainId')")
		}
		q.st.Current.ChainID = strPtr(chainID)
		goal.ChainID = strPtr(chainID)
		return q.save()
	}}
	var result auto.AutoSummary
	if resume {
		// `kalfa auto --resume` continues the newest unfinished chain; it must
		// be this goal's.
		chains, err := state.ReadChains(q.cwd, state.StateDir)
		if err != nil {
			return nil, err
		}
		var next *string
		for _, chain := range chains {
			if !chain.Ended() {
				next = strPtr(chain.ChainID)
				break
			}
		}
		if (next == nil) != (current.ChainID == nil) || (next != nil && *next != *current.ChainID) {
			nextText := "none"
			if next != nil {
				nextText = *next
			}
			return nil, errors.New("goal " + goal.ID + " runs chain " + optText(current.ChainID) +
				", but the chain a resume would continue is " + nextText)
		}
		result, err = q.runChain(q.ctx, auto.Options{Cwd: q.cwd, Config: q.cfg, Resume: true, OnChainEvent: watch.onEvent,
			CapabilityProbe: q.opts.CapabilityProbe, Version: q.opts.Version})
		if err != nil {
			return nil, err
		}
	} else {
		owns, err := q.ownsPlanWorktree(worktree)
		if err != nil {
			return nil, err
		}
		if !owns || !fileExists(filepath.Join(worktree, followup.PlanFile)) {
			if err := q.addPlanWorktree(worktree, *current.PlanCommit); err != nil {
				return nil, err
			}
		}
		_, baseBranch := q.base(goal)
		result, err = q.runChain(q.ctx, auto.Options{
			Cwd: q.cwd, Config: q.cfg, PlanPath: filepath.Join(worktree, followup.PlanFile),
			StartPoint: &auto.StartPoint{Sha: *current.PlanCommit, BaseBranch: baseBranch},
			Settings:   q.chainSettings(), OnChainEvent: watch.onEvent,
			CapabilityProbe: q.opts.CapabilityProbe, Version: q.opts.Version,
		})
		if err != nil {
			return nil, err
		}
	}
	if err := watch.held(); err != nil {
		return nil, err
	}
	return q.settleGoal(goal, resultOf(result))
}

func (q *queueRun) planAndRun(goal *plan.Goal) (*QueueSummary, error) {
	current := q.st.Current
	worktree, err := q.planWorktree(goal.ID)
	if err != nil {
		return nil, err
	}
	fromSha, fromBranch := q.base(goal)
	q.write("queue " + q.st.QueueID + " · goal " + goal.ID + " · planning on " + fromBranch + "\n")
	if err := q.addPlanWorktree(worktree, fromSha); err != nil {
		return nil, err
	}
	// The commit the plan must sit on directly; the planner is read-only.
	baseCommit, err := git.HeadSha(worktree)
	if err != nil {
		return nil, err
	}
	interrupted := func() (*QueueSummary, error) {
		if err := q.removePlanWorktree(worktree); err != nil {
			return nil, err
		}
		if err := q.save(); err != nil {
			return nil, err
		}
		return q.stopResumable(state.QueueStopInterrupted, "planning goal "+goal.ID+" was interrupted")
	}
	cfg := q.cfg
	outcome, err := q.plan(q.ctx, PlanGoalOptions{
		Goal: *goal, Cwd: worktree, Config: &cfg, CapabilityProbe: q.opts.CapabilityProbe,
	})
	if err != nil {
		if q.aborted() {
			return interrupted()
		}
		return nil, err
	}
	q.st.CostUsd += outcome.CostUsd
	planCost := outcome.CostUsd
	if current.PlanCostUsd != nil {
		planCost += *current.PlanCostUsd
	}
	current.PlanCostUsd = &planCost
	goalCost := planCost
	goal.CostUSD = &goalCost
	// An abort mid-planning leaves the goal in planning, so a resume plans it
	// again.
	if q.aborted() {
		return interrupted()
	}

	if outcome.Kind == OutcomeUnavailable && outcome.Fatal {
		goal.Status = plan.GoalStatus("pending")
		goal.StartedAt = nil
		if err := q.removePlanWorktree(worktree); err != nil {
			return nil, err
		}
		q.st.Current = nil
		if err := q.save(); err != nil {
			return nil, err
		}
		if err := q.emit(QueueEventGoal, journal.Field{Key: "queueId", Value: q.st.QueueID},
			journal.Field{Key: "goalId", Value: goal.ID}, journal.Field{Key: "phase", Value: "pending"}); err != nil {
			return nil, err
		}
		return q.stopResumable(state.QueueStopProviderUnavailable, outcome.Reason)
	}
	var unable error
	if outcome.Kind == OutcomePlanned {
		_, unable = capability.Require(q.ctx, q.cfg, q.opts.CapabilityProbe, *outcome.Plan)
		if q.aborted() {
			return interrupted()
		}
	}
	refused := ""
	isRefused := false
	plannedOnCommit, plannedOnBranch := baseCommit, "HEAD"
	if outcome.Kind == OutcomePlanned {
		if plannedOnCommit, err = git.HeadSha(worktree); err != nil {
			return nil, err
		}
		if plannedOnBranch, err = git.CurrentBranch(worktree); err != nil {
			return nil, err
		}
	}
	switch {
	case plannedOnCommit != baseCommit:
		// A commit the planner made would land under the plan commit and
		// break the stack: the goal's chain must start from its base plus
		// the plan only.
		refused, isRefused = "the planner moved HEAD of the planning worktree from "+baseCommit+" to "+plannedOnCommit+"; "+
			"the plan was not committed", true
	case plannedOnBranch != "HEAD":
		// HEAD must still be detached: committing on a branch the planner
		// checked out would advance that branch, which may be the user's.
		refused, isRefused = "the planner checked out "+plannedOnBranch+" in the planning worktree instead of leaving HEAD "+
			"detached at "+baseCommit+"; the plan was not committed", true
	case unable != nil:
		// Resuming would meet the same plan, so the goal fails and the next
		// one runs (ADR 0346).
		refused, isRefused = unable.Error(), true
	case outcome.Kind == OutcomePlanned:
		// The planner worked in this tree, so either path may now be a link
		// that leads elsewhere, even into the user's checkout. WriteAtomic
		// refuses a link (or a hard-linked file) on the path and otherwise
		// writes a new sibling file and renames it into place, so nothing is
		// written through.
		writeErr := func() error {
			text, err := planText(outcome.Plan)
			if err != nil {
				return err
			}
			if err := state.WriteAtomic(worktree, filepath.Join(worktree, followup.PlanFile), text); err != nil {
				return err
			}
			text, err = queueCopy(q.st.Goals)
			if err != nil {
				return err
			}
			return state.WriteAtomic(worktree, filepath.Join(worktree, plan.QueueFile), text)
		}()
		if writeErr != nil {
			refused, isRefused = "could not write the plan into the planning worktree: "+writeErr.Error(), true
		}
	}
	if outcome.Kind != OutcomePlanned || isRefused {
		reason := outcome.Reason
		if isRefused {
			reason = refused
		}
		goal.Status = plan.GoalStatus("failed")
		goal.Reason = strPtr(reason)
		goal.FinishedAt = strPtr(nowISO())
		if err := q.removePlanWorktree(worktree); err != nil {
			return nil, err
		}
		q.st.Current = nil
		if err := q.save(); err != nil {
			return nil, err
		}
		if err := q.emit(QueueEventGoal, journal.Field{Key: "queueId", Value: q.st.QueueID},
			journal.Field{Key: "goalId", Value: goal.ID}, journal.Field{Key: "phase", Value: "failed"},
			journal.Field{Key: "reason", Value: reason}); err != nil {
			return nil, err
		}
		q.write("goal " + goal.ID + " failed: " + reason + "\n")
		return nil, nil
	}

	planCommit, err := git.CommitFiles(worktree, []string{followup.PlanFile, plan.QueueFile}, "kalfa: plan goal "+goal.ID)
	if err != nil {
		return nil, err
	}
	current.PlanCommit = &planCommit
	current.Phase = "running"
	if err := q.save(); err != nil {
		return nil, err
	}
	if err := q.emit(QueueEventGoal, journal.Field{Key: "queueId", Value: q.st.QueueID},
		journal.Field{Key: "goalId", Value: goal.ID}, journal.Field{Key: "phase", Value: "running"},
		journal.Field{Key: "planCommit", Value: planCommit}); err != nil {
		return nil, err
	}
	return q.runGoalChain(goal, false)
}

func (q *queueRun) goalByID(id string) *plan.Goal {
	for i := range q.st.Goals {
		if q.st.Goals[i].ID == id {
			return &q.st.Goals[i]
		}
	}
	return nil
}

// continueCurrent continues the goal a previous invocation left in current.
func (q *queueRun) continueCurrent() (*QueueSummary, error) {
	current := q.st.Current
	goal := q.goalByID(current.GoalID)
	if goal == nil {
		return nil, errors.New("queue " + q.st.QueueID + " has no goal " + current.GoalID)
	}
	if current.Phase == "planning" {
		q.reloadConfig()
		return q.planAndRun(goal)
	}
	if reopenLegacyProviderGoal(goal) {
		// An older version failed this goal when its chain stopped
		// provider_unavailable; the chain is resumable, so is the goal (ADR 0316).
		if err := q.save(); err != nil {
			return nil, err
		}
	}
	if goal.Status != plan.GoalStatus("running") {
		// Already settled; move on.
		worktree, err := q.planWorktree(goal.ID)
		if err != nil {
			return nil, err
		}
		if err := q.removePlanWorktree(worktree); err != nil {
			return nil, err
		}
		q.st.Current = nil
		return nil, q.save()
	}
	chains, err := state.ReadChains(q.cwd, state.StateDir)
	if err != nil {
		return nil, err
	}
	var chain *state.ChainState
	for i := range chains {
		candidate := &chains[i]
		var match bool
		if current.ChainID != nil && *current.ChainID != "" {
			match = candidate.ChainID == *current.ChainID
		} else {
			match = current.PlanCommit != nil && candidate.BaseCommit == *current.PlanCommit
		}
		if match {
			chain = candidate
			break
		}
	}
	if chain != nil && chain.Ended() {
		current.ChainID = strPtr(chain.ChainID)
		return q.settleGoal(goal, chainSummary(q.cwd, *chain))
	}
	if chain != nil && (current.ChainID == nil || *current.ChainID != chain.ChainID) {
		// Found by plan commit: a resumed chain emits no auto_start, so save
		// the id now, or chain-end gc (which reads the state from disk) would
		// not see it.
		current.ChainID = strPtr(chain.ChainID)
		goal.ChainID = strPtr(chain.ChainID)
		if err := q.save(); err != nil {
			return nil, err
		}
	}
	return q.runGoalChain(goal, chain != nil)
}

// reopenLegacyProviderGoal puts back to running a goal an older version
// marked failed because its chain ended provider_unavailable, and reports
// whether it did. Its chain id and cost are kept; settleGoal replaces the
// cost when the resumed chain stops.
func reopenLegacyProviderGoal(goal *plan.Goal) bool {
	if goal.Status != plan.GoalStatus("failed") || goal.EndReason == nil ||
		*goal.EndReason != string(state.EndProviderUnavailable) {
		return false
	}
	goal.Status = plan.GoalStatus("running")
	goal.Reason = nil
	goal.FinishedAt = nil
	return true
}

// conclude runs once per invocation, when the queue ends or stops
// resumably: the report, `queue_end` in the journal, then `notify.command`
// with event `queue_end`.
func (q *queueRun) conclude(reason string) error {
	if q.concluded {
		return nil
	}
	q.concluded = true
	reportPath, err := WriteQueueReport(q.cwd, *q.st)
	if err != nil {
		return err
	}
	finalBranch := ""
	if q.st.FinalBranch != nil {
		finalBranch = *q.st.FinalBranch
	} else {
		finalBranch = QueueFinalBranch(q.cwd, q.st)
	}
	counts := GoalCounts(q.st)
	fields := []journal.Field{
		{Key: "queueId", Value: q.st.QueueID}, {Key: "reason", Value: reason},
		{Key: "done", Value: counts.Done}, {Key: "failed", Value: counts.Failed},
		{Key: "costUsd", Value: q.st.CostUsd},
	}
	// JSON.stringify drops an undefined finalBranch.
	if q.st.FinalBranch != nil || finalBranch != "" {
		fields = append(fields, journal.Field{Key: "finalBranch", Value: finalBranch})
	}
	if err := q.emit(QueueEventEnd, fields...); err != nil {
		return err
	}
	payload := jsstr.NewObject()
	payload.Set("event", "queue_end")
	payload.Set("runId", q.st.QueueID)
	payload.Set("queueId", q.st.QueueID)
	payload.Set("reason", reason)
	payload.Set("done", counts.Done)
	payload.Set("failed", counts.Failed)
	payload.Set("costUsd", q.st.CostUsd)
	payload.Set("reportPath", reportPath)
	paths := jsstr.NewObject()
	if finalBranch != "" {
		payload.Set("finalBranch", finalBranch)
		payload.Set("branch", finalBranch)
		paths.Set("tasks", finalBranch+":TASKS.md")
		paths.Set("blocked", finalBranch+":BLOCKED.md")
		paths.Set("adrs", finalBranch+":docs/adr/README.md")
	} else {
		paths.Set("tasks", "TASKS.md")
		paths.Set("blocked", "BLOCKED.md")
		paths.Set("adrs", "docs/adr/README.md")
	}
	paths.Set("journal", state.RepoRelative(q.cwd, q.journal.Path()))
	payload.Set("paths", paths)
	body, err := jsstr.StringifyIndent(json.RawMessage(jsstr.Encode(payload)), "  ")
	if err != nil {
		return err
	}
	// The payload has no counts object: KALFA_DONE and the rest are 0, as
	// notify.ts reads payload.counts.
	env := notify.Env{Event: "queue_end", RunID: q.st.QueueID, Branch: finalBranch, CostUsd: q.st.CostUsd}
	if warning := notify.Notify(q.cfg.Notify, env, body, q.cwd); warning != "" {
		q.write("kalfa: " + warning + "\n")
	}
	// isolation.gc.auto: once the queue has really ended (not a resumable
	// stop), collect as `kalfa gc --yes` would. Its runs and planning
	// worktrees are no longer protected now. A failure is a warning only, as
	// at chain end.
	if q.st.EndReason != nil && q.cfg.Isolation.GC != nil && q.cfg.Isolation.GC.Auto {
		collect := q.opts.CollectGarbage
		if collect == nil {
			collect = gc.CollectGarbage
		}
		totals, err := collect(q.cwd, q.cfg.Isolation, gc.Defaults(q.cfg.Isolation.GC))
		if err != nil {
			q.write("kalfa: warning: gc failed: " + err.Error() + "\n")
		} else {
			q.write("gc: removed " + strconv.Itoa(totals.Worktrees) + " worktrees, freed " + gc.FormatBytes(totals.FreedBytes) + "\n")
		}
	}
	q.write("Queue report: " + reportPath + "\n")
	return nil
}

func (q *queueRun) drive(runInitialPlan bool) (*QueueSummary, error) {
	// A resumed queue whose initial chain never started still runs it before
	// any goal.
	if q.opts.Resume && q.st.InitialPlan == nil && len(StartedGoals(q.st)) == 0 {
		var err error
		if runInitialPlan, err = hasUnrunPlan(q.cwd); err != nil {
			return nil, err
		}
	}
	if runInitialPlan {
		if stopped, err := q.runInitial(false); err != nil || stopped != nil {
			return stopped, err
		}
	} else if q.opts.Resume && q.st.InitialPlan != nil && state.ResumableStop(state.EndReason(q.st.InitialPlan.EndReason)) &&
		q.st.Current == nil && len(StartedGoals(q.st)) == 0 {
		// A provider-stopped initial plan resumes too (ADR 0316), but only
		// while no goal has started: an older version that stopped on it
		// moved on to the goals on its next resume and left the endReason
		// behind, and the goals already build on what it left.
		if stopped, err := q.runInitial(true); err != nil || stopped != nil {
			return stopped, err
		}
	}
	for {
		if q.aborted() {
			return q.stopResumable(state.QueueStopInterrupted, "interrupted before the next goal")
		}
		if q.st.Current != nil {
			if stopped, err := q.continueCurrent(); err != nil || stopped != nil {
				return stopped, err
			}
			continue
		}
		var goal *plan.Goal
		for i := range q.st.Goals {
			if q.st.Goals[i].Status == plan.GoalStatus("pending") {
				goal = &q.st.Goals[i]
				break
			}
		}
		if goal == nil {
			return q.finish(state.QueueEndNoPending)
		}
		if q.st.MaxGoals != nil && len(StartedGoals(q.st)) >= *q.st.MaxGoals {
			return q.finish(state.QueueEndMaxGoals)
		}
		if q.st.MaxCostUsd != nil && q.st.CostUsd >= *q.st.MaxCostUsd {
			return q.finish(state.QueueEndCost)
		}
		q.reloadConfig()
		goal.Status = plan.GoalStatus("running")
		goal.StartedAt = strPtr(nowISO())
		q.st.Current = &state.QueueCurrent{GoalID: goal.ID, Phase: "planning"}
		if err := q.save(); err != nil {
			return nil, err
		}
		if err := q.emit(QueueEventGoal, journal.Field{Key: "queueId", Value: q.st.QueueID},
			journal.Field{Key: "goalId", Value: goal.ID}, journal.Field{Key: "phase", Value: "planning"}); err != nil {
			return nil, err
		}
		if stopped, err := q.planAndRun(goal); err != nil || stopped != nil {
			return stopped, err
		}
	}
}

// RunQueue is runQueue: it runs or resumes the queue of kalfa.queue.json.
// ctx is the TypeScript AbortSignal. Where runQueue throws, RunQueue returns
// the error; once the queue is under way such an error still leaves the
// queue resumable, reported and notified first, as the TypeScript's catch
// does.
func RunQueue(ctx context.Context, opts QueueOptions) (QueueSummary, error) {
	cwd, err := filepath.Abs(opts.Cwd)
	if err != nil {
		return QueueSummary{}, err
	}
	q := &queueRun{ctx: ctx, opts: opts, cwd: cwd, write: opts.Write, runChain: opts.RunChain, plan: opts.PlanGoal, cfg: opts.Config}
	if q.write == nil {
		q.write = func(text string) { _, _ = os.Stdout.WriteString(text) }
	}
	if q.runChain == nil {
		q.runChain = auto.RunAutopilot
	}
	if q.plan == nil {
		q.plan = PlanGoal
	}
	if !git.HasCommits(cwd) {
		return QueueSummary{}, errors.New("kalfa auto --queue requires a git repository with an initial commit")
	}

	queues, err := state.ReadQueues(cwd)
	if err != nil {
		return QueueSummary{}, err
	}
	var unfinished *state.QueueState
	for i := range queues {
		if queues[i].EndReason == nil {
			unfinished = &queues[i]
			break
		}
	}
	var runInitialPlan bool
	if opts.Resume {
		if unfinished == nil {
			if len(queues) > 0 {
				latest := queues[0]
				return QueueSummary{}, errors.New("queue " + latest.QueueID + " already ended (" + string(*latest.EndReason) + ")")
			}
			return QueueSummary{}, errors.New("no queue to resume")
		}
		q.st = unfinished
		// A live process already running this queue is not resumed under it.
		owner, err := state.ClaimQueue(cwd, q.st.QueueID, state.HolderOptions{})
		if err != nil {
			return QueueSummary{}, err
		}
		defer owner.Release()
		stopText := ""
		if q.st.LastStop != nil {
			stopText = ", last stopped: " + string(q.st.LastStop.Reason)
		}
		q.write("resuming queue " + q.st.QueueID + stopText + "\n")
		q.st.LastStop = nil
		runInitialPlan = false
	} else {
		if unfinished != nil && !opts.New {
			return QueueSummary{}, errors.New("queue " + unfinished.QueueID + " is unfinished; continue it with kalfa auto --queue --resume, or start a new queue with kalfa auto --queue --new")
		}
		// Read and checked before anything is saved or abandoned, so a plan
		// file that is broken or cannot be carried out leaves no queue behind
		// and ends none.
		if runInitialPlan, err = hasUnrunPlan(cwd); err != nil {
			return QueueSummary{}, err
		}
		if runInitialPlan {
			initial, _, err := config.LoadPlan(cwd, followup.PlanFile)
			if err != nil {
				return QueueSummary{}, err
			}
			if _, err := capability.Require(ctx, q.cfg, opts.CapabilityProbe, initial); err != nil {
				return QueueSummary{}, err
			}
		}
		if unfinished != nil {
			if err := abandonQueue(cwd, unfinished); err != nil {
				return QueueSummary{}, err
			}
			q.write("queue " + unfinished.QueueID + " abandoned; its goals and chains are left as they are\n")
		}
		file, err := plan.ReadQueue(cwd)
		if err != nil {
			return QueueSummary{}, err
		}
		queueID := state.NewQueueId(cwd, time.Now())
		startedAt := nowISO()
		baseSha, err := git.HeadSha(cwd)
		if err != nil {
			return QueueSummary{}, err
		}
		baseBranch, err := git.CurrentBranch(cwd)
		if err != nil {
			return QueueSummary{}, err
		}
		q.st = &state.QueueState{
			Version: 1, QueueID: queueID, StartedAt: startedAt, BaseSha: baseSha, BaseBranch: baseBranch,
			Goals: file.Goals, CostUsd: 0, MaxGoals: opts.MaxGoals, MaxCostUsd: opts.MaxCostUsd,
		}
		// The owner file says a live process runs this queue, through its
		// planning as well as its chains: without it the queue reads as
		// crashed (ADR 0318).
		owner, err := state.ClaimQueue(cwd, queueID, state.HolderOptions{})
		if err != nil {
			return QueueSummary{}, err
		}
		defer owner.Release()
	}
	if err := q.save(); err != nil {
		return QueueSummary{}, err
	}
	q.journal, err = journal.New(cwd, q.st.QueueID, state.StateDir,
		state.NewRedactor(q.cfg.Observability.RedactPatterns, os.Environ()), nil)
	if err != nil {
		return QueueSummary{}, err
	}
	if !opts.Resume {
		pending := 0
		for _, g := range q.st.Goals {
			if g.Status == plan.GoalStatus("pending") {
				pending++
			}
		}
		if err := q.emit(QueueEventStart, journal.Field{Key: "queueId", Value: q.st.QueueID},
			journal.Field{Key: "baseSha", Value: q.st.BaseSha}, journal.Field{Key: "goals", Value: pending}); err != nil {
			return QueueSummary{}, err
		}
	}
	if q.checkout, err = git.TopLevel(cwd); err != nil {
		return QueueSummary{}, err
	}

	result, err := q.drive(runInitialPlan)
	if err != nil {
		// Whatever refused or broke mid-goal, the queue stays resumable from
		// where it was.
		if q.st.EndReason == nil {
			q.st.LastStop = &state.QueueLastStop{Reason: state.QueueStopInterrupted, Detail: err.Error()}
			if saveErr := q.save(); saveErr != nil {
				return QueueSummary{}, saveErr
			}
		}
		reason := string(state.QueueStopInterrupted)
		if q.st.EndReason != nil {
			reason = string(*q.st.EndReason)
		}
		if reportErr := q.conclude(reason); reportErr != nil {
			q.write("kalfa: could not report the queue's stop: " + reportErr.Error() + "\n")
		}
		return QueueSummary{}, err
	}
	if err := q.conclude(result.Reason); err != nil {
		return QueueSummary{}, err
	}
	return *result, nil
}

// abandonQueue ends an unfinished queue as abandoned (ADR 0334), under its
// owner claim so a live process running it refuses the abandon instead of
// having its state ended under it. Its goals, chains and branches are left
// as they are: only its end reason changes.
func abandonQueue(cwd string, st *state.QueueState) error {
	owner, err := state.ClaimQueue(cwd, st.QueueID, state.HolderOptions{})
	if err != nil {
		return err
	}
	defer owner.Release()
	reason := state.QueueEndAbandoned
	st.EndReason = &reason
	st.LastStop = nil
	return state.SaveQueueState(cwd, *st)
}
