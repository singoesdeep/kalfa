package runner

import (
	"context"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/singoesdeep/kalfa/internal/adr"
	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/capability"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/gates"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/planning"
	"github.com/singoesdeep/kalfa/internal/process"
	"github.com/singoesdeep/kalfa/internal/prompts"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

// Options is RunnerOptions of src/runner/runner.ts. The TypeScript
// AbortSignal is the context passed to Run. See ADR 0211.
type Options struct {
	// The user's checkout. Kalfa's own state — .kalfa/ — lives here, through
	// the store, journal and artifacts below.
	Cwd string
	// Where the work happens: every git command, gate, agent, TASKS.md,
	// BLOCKED.md and docs/adr. Empty means Cwd (isolation mode none).
	WorkDir string
	// Commands to run once in WorkDir before the first task, e.g. `npm ci`.
	// A failure returns a *SetupError before any agent is spent.
	Setup []string
	// Per-command ceiling for Setup; 0 means 30 minutes.
	SetupTimeoutMs int
	Config         config.Config
	Plan           plan.Plan
	PlanPath       string
	RunID          string
	Store          *state.StateStore
	Journal        *journal.Journal
	// Where per-attempt evidence is written. Nil — as tests do — the runner
	// still runs and simply cites nothing.
	Artifacts *state.ArtifactStore
	// Progress reporting. The CLI renders these; tests ignore them.
	OnEvent func(Event)
	// Injection seam for tests: role is "builder" or "reviewer", or for a
	// non-build task one of the capability.Role constants. Nil means
	// the real subprocess invoker.
	MakeInvoker func(role string) agents.Invoker
	// CapabilityProbe asks the installed CLIs what they can do, to choose who
	// makes and who reviews a non-build task. It is used only when the plan has
	// one. Nil means capability.ProbeCLI.
	CapabilityProbe capability.Probe
	// Version is Kalfa's version, for the User-Agent it fetches the sources of
	// research tasks with. Empty means "dev".
	Version string
	// Clock used only for provider retry deadlines and sleeps.
	ProviderClock agents.ProviderClock
	// Injection seam for the replanner (internal/planning). Nil means the
	// real planner when MakeInvoker is nil too, and no planner at all when
	// MakeInvoker is set, so a stubbed run never reaches a real CLI.
	MakePlanner func() agents.Invoker
	// MachineProbe reads the machine's memory and CPU (ADR 0314). Nil, as
	// tests leave it, reads nothing: no machine.json, no load note, and no
	// lane or gate is ever held on load. The CLI passes process.SystemProbe.
	MachineProbe process.Probe
	// MachineGateSlots is the machine-wide pool of policy.machine_gate_slots
	// every heavy gate takes one of, at any parallel (ADR 0331). Nil, as
	// tests leave it, takes none. The CLI passes
	// process.NewMachineGateSlots(policy.MachineSlots()).
	MachineGateSlots *process.MachineGateSlots
	// MachineSampleInterval is how often machine.json gets a sample; 0 is
	// DefaultMachineSampleInterval.
	MachineSampleInterval time.Duration
	// InsideGate says this run runs inside a heavy gate of another Kalfa
	// run (process.InsideGate): its own heavy gates then do not wait on the
	// machine's load at parallel 1, since the gate around them is the load
	// (ADR 0333). The CLI passes process.InsideGate().
	InsideGate bool
	// LoadRecheckInterval is how often a held lane or gate reads the machine
	// again; 0 is process.DefaultRecheck.
	LoadRecheckInterval time.Duration
	// LoadWatchInterval is how often the CPU is read while a gate runs; 0
	// is two seconds.
	LoadWatchInterval time.Duration
}

// RunSummary is what a run reports when it ends. Branch and StoppedEarly
// are empty when absent.
type RunSummary struct {
	Counts       map[state.TaskStatus]int
	CostUsd      float64
	Branch       string
	BaseCommit   string
	StoppedEarly string
}

// Runner is the unattended loop:
//
//	for each task in topological order:
//	  for attempt in 1..max_attempts:
//	    builder writes  ->  gates run  ->  reviewer reads the diff
//	    all green? commit and move on
//	    otherwise feed the failure back verbatim and try again
//	  attempts exhausted -> stash the work, log it, keep going
//
// Every branch of this loop ends in "keep going". Stopping the run is
// reserved for conditions where continuing would be destructive or
// pointless: a dependency that never landed, a cost ceiling, repeated blocks.
type Runner struct {
	opts Options
	// Built by Run, which is handed the context it watches. See ADR 0211.
	providerWait *agents.ProviderWait
	builder      agents.Invoker
	// Nil unless policy.review is set and agents.reviewer is configured.
	reviewer agents.Invoker

	// The plan being executed. Starts as Options.Plan. A replan replaces it
	// while other lanes read it, so past Run's start it is read and written
	// through currentPlan and setPlan, under planMu.
	plan   plan.Plan
	planMu sync.Mutex
	// See Options.WorkDir. Every git, gate, agent and report call uses this.
	workDir string
	// Set while tasks run in parallel lanes (lanes.go); nil one at a time.
	lanes *laneHost
	// emitMu keeps OnEvent to one caller at a time: lanes emit from their
	// own goroutines (ADR 0326).
	emitMu sync.Mutex
	// parallel is the effective lane count, set by Run; 0 before. Above 1,
	// gates and agents get process.LaneEnv and heavy gates take a slot.
	parallel int
	// gateSlots is the run's policy.gate_slots pool, shared by every lane:
	// the lane host must hand each lane this one pool (ADR 0312).
	gateSlots *gates.Slots
	// admission holds a new lane or a heavy gate while the machine has no
	// room for it; nil without Options.MachineProbe. Like gateSlots, the
	// lane host must hand every lane this one (ADR 0314).
	admission *process.Admission
	// What the runs before this one in its chain spent, read once at start
	// when policy.max_chain_cost_usd is set. A missing ancestor counts as $0.
	ancestorsUsd float64

	// What the configured agents can do, detected when the first non-build
	// task needs it. See capabilities.
	caps   []capability.AgentCaps
	capsMu sync.Mutex

	// holdPort is gates.HoldPort; a test may replace it.
	holdPort func() (port int, release func(), err error)

	// ctx is the context Run was called with: the TypeScript AbortSignal.
	ctx context.Context
}

// New builds a Runner.
func New(opts Options) *Runner {
	r := &Runner{opts: opts, plan: opts.Plan, workDir: opts.WorkDir, gateSlots: gates.NewSlots(opts.Config.Policy.Slots()),
		holdPort: gates.HoldPort}
	if r.workDir == "" {
		r.workDir = opts.Cwd
	}
	if opts.MachineProbe != nil {
		r.admission = process.NewAdmission(opts.MachineProbe, loadLimits(opts.Config.Policy), opts.LoadRecheckInterval)
		if !opts.InsideGate {
			// A heavy gate with no lane running waits on the machine too,
			// for at most policy.gate_load_wait_max_ms (ADR 0333).
			r.admission.SetSoloGateWait(opts.Config.Policy.GateLoadWaitMax())
		}
	}
	makeInvoker := opts.MakeInvoker
	if makeInvoker == nil {
		makeInvoker = func(role string) agents.Invoker {
			agent := opts.Config.Agents.Builder
			if role != "builder" {
				// Only asked for when agents.reviewer is configured; see below.
				agent = *opts.Config.Agents.Reviewer
			}
			return agents.NewAgentInvoker(agent, opts.Config.Pricing)
		}
	}
	r.builder = makeInvoker("builder")
	if opts.Config.Policy.Review && opts.Config.Agents.Reviewer != nil {
		r.reviewer = makeInvoker("reviewer")
	}
	return r
}

// newProviderWait is the constructor's ProviderWait, reporting each event to
// the journal and to OnEvent.
func (r *Runner) newProviderWait(ctx context.Context) *agents.ProviderWait {
	cfg := r.opts.Config
	report := func(e agents.ProviderEvent) {
		fs := fields{}.add("provider", e.Provider).add("taskId", e.TaskID)
		if e.Type == agents.ProviderWaitEvent {
			fs = fs.add("message", e.Message).add("waitMs", e.WaitMs).str("retryAt", e.RetryAt)
		} else {
			fs = fs.add("reason", e.Reason)
		}
		// The report has no way to fail; a journal that cannot be written
		// fails the next event the run writes. See ADR 0211.
		_ = r.event(e.Type, fs...)
		r.emit(Event{Type: e.Type, Fields: fs})
	}
	redactor := state.NewRedactor(cfg.Observability.RedactPatterns, os.Environ())
	return agents.NewProviderWait(cfg.Policy.ProviderWaitMinutes, report, redactor, r.opts.ProviderClock, ctx)
}

// providerInvoker wraps agent so it waits out a provider that is
// temporarily unavailable, charging what each failed call spent.
func (r *Runner) providerInvoker(agent agents.Invoker, taskID string) agents.Invoker {
	if env := process.LaneEnv(r.parallel); len(env) > 0 {
		agent = laneEnvInvoker{Invoker: agent, env: env}
	}
	return r.providerWait.Wrap(agent, taskID, func(run types.AgentRun) {
		// The charge has no way to fail; see ADR 0211.
		_ = r.noteCost(run.Quality())
		_ = r.opts.Store.AddTaskCost(taskID, run.CostUsd)
		if r.lanes != nil {
			r.lanes.spend(taskID, run.CostUsd)
		}
	})
}

// aborted is `this.opts.signal?.aborted`.
func (r *Runner) aborted() bool {
	return r.ctx.Err() != nil
}

// systemPrompt is the system prompt of an agent that does a task's work: the
// autonomy contract, and what the project appended to it.
func systemPrompt(agent config.Agent) string {
	extra := agent.SystemPromptAppend
	if extra != nil && *extra != "" {
		return prompts.AutonomyContract + "\n\n## Project-specific instructions\n\n" + *extra
	}
	return prompts.AutonomyContract
}

// currentPlan is the plan being executed.
func (r *Runner) currentPlan() plan.Plan {
	r.planMu.Lock()
	defer r.planMu.Unlock()
	return r.plan
}

// setPlan replaces the plan being executed: a replan adopting a revision.
func (r *Runner) setPlan(p plan.Plan) {
	r.planMu.Lock()
	defer r.planMu.Unlock()
	r.plan = p
}

// Run runs the plan to its end and reports what happened. ctx is the
// TypeScript AbortSignal: cancelling it stops the run as 'aborted by user'.
// An error is what the TypeScript throws.
func (r *Runner) Run(ctx context.Context) (RunSummary, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	r.ctx = ctx
	r.providerWait = r.newProviderWait(ctx)
	store := r.opts.Store
	cwd := r.workDir
	isolated := r.workDir != r.opts.Cwd

	// A resume of a run that finished (blocked, skipped or stopped early) is
	// running again: say so before any watcher reads the old end marker.
	if err := store.Reopen(); err != nil {
		return RunSummary{}, err
	}
	// A replanned run resumes on its revision. The plan it was started with
	// still names the task that revision retired.
	if active := store.Run().ActivePlan; active != nil {
		loaded, err := planning.LoadRevision(r.opts.Cwd, active.Path)
		if err != nil {
			return RunSummary{}, err
		}
		r.plan = loaded
		// Said out loud: a plan file edited since the replan is not followed.
		ignored, err := planDiffers(r.opts.Plan, r.plan)
		if err != nil {
			return RunSummary{}, err
		}
		if err := r.event("plan_resumed", field("revision", active.Revision), field("path", active.Path),
			field("planFileIgnored", ignored)); err != nil {
			return RunSummary{}, err
		}
	}
	p := r.plan
	tasks := plan.TopoOrder(p)

	// Copied once: a resume keeps the parent the run started with.
	if (store.Run().ParentRunID == nil || *store.Run().ParentRunID == "") && p.ParentRunID != "" {
		parent := p.ParentRunID
		if err := store.SetRunMeta(state.RunMeta{ParentRunID: &parent}); err != nil {
			return RunSummary{}, err
		}
	}
	if r.opts.Config.Policy.MaxChainCostUsd != nil {
		parent := ""
		if store.Run().ParentRunID != nil {
			parent = *store.Run().ParentRunID
		}
		ancestors := state.AncestorCost(r.opts.Cwd, parent, "")
		r.ancestorsUsd = ancestors.CostUsd
		for _, missing := range ancestors.Missing {
			if err := r.event("chain_ancestor_missing", field("ancestor", missing)); err != nil {
				return RunSummary{}, err
			}
			r.emit(Event{Type: "chain_ancestor_missing", Fields: fields{}.add("runId", missing)})
		}
	}

	// Where the run STARTED, kept across resumes.
	var baseCommit string
	if store.Run().BaseCommit != nil {
		baseCommit = *store.Run().BaseCommit
	} else {
		sha, err := git.HeadSha(cwd)
		if err != nil {
			return RunSummary{}, err
		}
		baseCommit = sha
	}
	// The branch the run is based on: in place, the one checked out before
	// the run's own is cut; with a worktree, the one the user's checkout is on.
	startDir := cwd
	if isolated {
		startDir = r.opts.Cwd
	}
	startBranch, err := git.CurrentBranch(startDir)
	if err != nil {
		return RunSummary{}, err
	}
	branch, err := r.setupBranch()
	if err != nil {
		return RunSummary{}, err
	}
	runDir := ""
	if r.opts.Artifacts != nil {
		runDir = r.opts.Artifacts.Rel(r.opts.Artifacts.Dir)
	}
	meta := state.RunMeta{BaseCommit: &baseCommit}
	if branch != "" {
		meta.Branch = &branch
	}
	if runDir != "" {
		meta.RunDir = &runDir
	}
	// Recorded once. On an in-place resume the checkout is already on the
	// run branch, which the last condition keeps from being taken as base.
	if base := store.Run().BaseBranch; (base == nil || *base == "") && startBranch != "HEAD" && startBranch != branch {
		meta.BaseBranch = &startBranch
	}
	if isolated {
		mode, worktree := "worktree", cwd
		meta.Isolation, meta.Worktree = &mode, &worktree
	} else {
		mode := "none"
		meta.Isolation = &mode
	}
	if err := store.SetRunMeta(meta); err != nil {
		return RunSummary{}, err
	}

	// Tasks an interrupted run left in flight in their own worktrees. Before
	// setup and before anything is committed, whatever `parallel` is now.
	if isolated && branch != "" {
		if err := r.recoverInterruptedLanes(branch); err != nil {
			return RunSummary{}, err
		}
	}

	parallel, err := r.effectiveParallel(isolated)
	if err != nil {
		return RunSummary{}, err
	}
	r.parallel = 1
	if parallel > 1 && branch != "" {
		r.lanes = newLaneHost(parallel, branch, cwd)
		r.parallel = parallel
		if err := store.SetRunMeta(state.RunMeta{Parallel: &parallel}); err != nil {
			return RunSummary{}, err
		}
	}

	// Memory used, sampled for as long as the run goes on (ADR 0314).
	sampler := r.startMachineSampler()
	defer sampler.stop()

	// Before anything is committed: a setup that leaves files git does not
	// ignore would otherwise have them swept into the first commit.
	if len(r.opts.Setup) > 0 {
		if err := r.runSetup(r.opts.Setup); err != nil {
			return RunSummary{}, err
		}
	}

	// Scaffold the decision record directory and its index before any task
	// runs, so the first worker has somewhere to write and something to read.
	if _, err := adr.RefreshAdrIndex(cwd); err != nil {
		return RunSummary{}, err
	}
	if err := r.refreshBoard(true); err != nil {
		return RunSummary{}, err
	}
	// Kalfa's own bookkeeping lands in its own commit, so the first task
	// starts from a clean tree.
	if err := r.commitBookkeeping("kalfa: begin run " + r.opts.RunID); err != nil {
		return RunSummary{}, err
	}
	order := make([]string, len(tasks))
	for i, t := range tasks {
		order[i] = t.ID
	}
	worktree := ""
	if isolated {
		worktree = cwd
	}
	start := fields{}.add("total", len(tasks)).str("branch", branch).add("baseCommit", baseCommit).
		add("goal", p.Goal).str("runDir", runDir).str("worktree", worktree).add("order", order)
	emitted := fields{}.add("total", len(tasks)).str("branch", branch).str("runDir", runDir).str("workDir", worktree)
	if r.lanes != nil {
		start = start.add("parallel", parallel)
		emitted = emitted.add("parallel", parallel)
	}
	if err := r.event("run_start", start...); err != nil {
		return RunSummary{}, err
	}
	r.emit(Event{Type: "run_start", Fields: emitted})

	var stop string
	if r.lanes != nil {
		stop, err = r.runLanes()
	} else {
		stop, err = r.runInOrder(tasks)
	}
	if err != nil {
		return RunSummary{}, err
	}
	// A signal during the final task can arrive after the scheduler's last
	// stop check. Persist the interruption so its caller can resume this run.
	stoppedEarly := r.providerWait.Reason()
	if stoppedEarly == "" {
		if r.aborted() {
			stoppedEarly = "aborted by user"
		} else {
			stoppedEarly = stop
		}
	}
	if r.providerWait.Reason() != "" {
		for _, task := range r.plan.Tasks {
			if _, ok := store.Run().Tasks.Get(task.ID); !ok {
				if err := store.SetStatus(task.ID, state.TaskPending, nil); err != nil {
					return RunSummary{}, err
				}
			}
		}
	}

	counts := store.Counts()
	costUsd := store.TotalCostUsd()
	finishedAt := jsstr.ISOString(time.Now())
	end := state.RunMeta{FinishedAt: &finishedAt}
	if stoppedEarly != "" {
		end.StoppedEarly = &stoppedEarly
	}
	if err := store.SetRunMeta(end); err != nil {
		return RunSummary{}, err
	}
	if err := r.refreshBoard(true); err != nil {
		return RunSummary{}, err
	}
	// Without this the final board is left uncommitted, and the NEXT run
	// refuses to start on a dirty tree.
	if err := r.commitBookkeeping("kalfa: finish run " + r.opts.RunID); err != nil {
		return RunSummary{}, err
	}
	if err := r.event("run_end", fields{}.add("counts", countsObject(counts)).add("costUsd", costUsd).
		str("stoppedEarly", stoppedEarly)...); err != nil {
		return RunSummary{}, err
	}
	r.emit(Event{Type: "run_end", Fields: fields{}.add("counts", countsObject(counts)).add("costUsd", costUsd)})

	return RunSummary{
		Counts:       counts,
		CostUsd:      costUsd,
		Branch:       branch,
		BaseCommit:   baseCommit,
		StoppedEarly: stoppedEarly,
	}, nil
}

// planDiffers is `JSON.stringify(a) !== JSON.stringify(b)`: both plans
// encoded as JavaScript writes them, keys in schema order and absent fields
// left out.
func planDiffers(a, b plan.Plan) (bool, error) {
	ja, err := jsstr.FromGo(a)
	if err != nil {
		return false, err
	}
	jb, err := jsstr.FromGo(b)
	if err != nil {
		return false, err
	}
	return jsstr.Encode(ja) != jsstr.Encode(jb), nil
}

// countsObject is the counts in the key order store.counts() builds them:
// pending, running, done, blocked, skipped.
func countsObject(counts map[state.TaskStatus]int) *jsstr.Object {
	o := jsstr.NewObject()
	for _, s := range state.TaskStatuses {
		o.Set(string(s), counts[s])
	}
	return o
}

// runInOrder runs one task at a time, in topological order — policy.parallel
// 1, and every run that is not in a worktree. It returns why the run stopped
// early, or "".
func (r *Runner) runInOrder(initial []plan.Task) (string, error) {
	store := r.opts.Store
	tasks := initial

	// A replan does NOT reset this. Only a task that lands resets it.
	consecutiveBlocks := 0
	stoppedEarly := ""
	// Tasks already dealt with in this invocation. After a replan the order
	// is recomputed and walked from the top; these are passed over,
	// everything else — new tasks, edited ones — is taken in the new order.
	handled := newHandledSet()

	for index := 0; index < len(tasks); index++ {
		task := tasks[index]
		if handled.has[task.ID] {
			continue
		}
		handled.add(task.ID)

		if r.aborted() {
			stoppedEarly = "aborted by user"
			break
		}

		if hit := r.runCeilingHit(); hit != "" {
			stoppedEarly = hit
			break
		}

		// Resume: a task committed by an earlier attempt at this run id is done.
		if store.IsDone(task.ID) {
			r.emit(Event{Type: "task_done", Fields: fields{}.add("taskId", task.ID).add("status", string(state.TaskDone))})
			continue
		}

		unmet := []string{}
		for _, dep := range task.Deps {
			if !store.IsDone(dep) {
				unmet = append(unmet, dep)
			}
		}
		if len(unmet) > 0 {
			if err := r.skipTask(task, unmet); err != nil {
				return "", err
			}
			continue
		}

		r.emit(Event{Type: "task_start", Fields: fields{}.add("task", task).add("index", index).add("total", len(tasks))})
		ctx := newTaskContext(r.workDir)
		status, err := r.runTask(task, ctx)
		if err != nil {
			return "", err
		}
		if status == state.TaskPending {
			if reason := r.providerWait.Reason(); reason != "" {
				return reason, nil
			}
			return "aborted by user", nil
		}

		// Checked here, not only at the top of the loop: a ceiling hit on the
		// last task would otherwise never be reported.
		if ctx.costStop != nil && ctx.costStop.scope == "run" {
			stoppedEarly = ctx.costStop.reason
			break
		}

		if status == state.TaskDone {
			consecutiveBlocks = 0
		} else {
			consecutiveBlocks++
			if consecutiveBlocks >= r.opts.Config.Policy.AbortAfterConsecutiveBlocks {
				stoppedEarly = strconv.Itoa(consecutiveBlocks) + " consecutive tasks blocked — stopping rather than burning budget"
				break
			}
			revised, err := r.replan(task, handled, ctx.blockDetail, nil)
			if err != nil {
				return "", err
			}
			if revised {
				tasks = plan.TopoOrder(r.currentPlan())
				index = -1
			}
			if reason := r.providerWait.Reason(); reason != "" {
				return reason, nil
			}
			if r.aborted() {
				return "aborted by user", nil
			}
		}
	}
	return stoppedEarly, nil
}

// effectiveParallel is how many tasks may run at once: policy.parallel,
// except that a run working in place runs one at a time.
func (r *Runner) effectiveParallel(isolated bool) (int, error) {
	wanted := r.opts.Config.Policy.Parallel
	if wanted <= 1 {
		return 1, nil
	}
	if !isolated {
		// Config validation refuses this for a new run; a resumed in-place
		// run from before parallel existed can still get here.
		err := r.event("parallel_unavailable", field("wanted", wanted),
			field("reason", "this run works in place (isolation none), so tasks run one at a time"))
		return 1, err
	}
	return wanted, nil
}
