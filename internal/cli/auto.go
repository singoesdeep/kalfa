package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/auto"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/queue"
	"github.com/singoesdeep/kalfa/internal/runner"
	"github.com/singoesdeep/kalfa/internal/state"
)

// This file ports the action of src/cli/auto.ts.

// autoExitCode is EXIT_CODE: the exit code of each chain end reason.
var autoExitCode = map[state.EndReason]int{
	state.EndConverged:           0,
	state.EndMaxRounds:           0,
	state.EndStalled:             0,
	state.EndCost:                0,
	state.EndFollowupFailed:      1,
	state.EndProviderUnavailable: 1,
	state.EndRunStopped:          1,
	state.EndInterrupted:         130,
}

// autoIsAlive is the pid check --if-needed judges holders with. Test seam;
// nil is the real check.
var autoIsAlive func(pid int) bool

// queueExitCode is QUEUE_EXIT_CODE: the exit code of each queue reason.
var queueExitCode = map[string]int{
	"no_pending":           0,
	"max_goals":            0,
	"cost":                 0,
	"blocked":              1,
	"provider_unavailable": 1,
	"interrupted":          130,
}

// newRunInvoker is a test seam, the TypeScript tests' spy on
// AgentInvoker.prototype.invoke: when not nil, every run `kalfa auto` and
// `kalfa run` start builds its agents through it. Production leaves it nil,
// which keeps the runner's real subprocess invokers (ADR 0264).
var newRunInvoker func(role string, run runner.Options) agents.Invoker

// withTestInvoker routes run's agents through newRunInvoker when a test set
// it.
func withTestInvoker(run runner.Options) runner.Options {
	if build := newRunInvoker; build != nil {
		run.MakeInvoker = func(role string) agents.Invoker { return build(role, run) }
	}
	return run
}

// autoOptions are the parsed options of `kalfa auto`. A nil pointer is an
// option that was not given.
type autoOptions struct {
	config      string
	plan        string
	resume      bool
	ifNeeded    bool
	fresh       bool
	maxRounds   *int
	fixSeverity *string
	maxCost     *float64
	verbose     bool
	jsonl       bool
	queue       bool
	maxGoals    *int
}

func autoOptionsOf(inv *Invocation) autoOptions {
	opts := autoOptions{
		resume:   inv.Bool("resume"),
		ifNeeded: inv.Bool("ifNeeded"),
		fresh:    inv.Bool("new"),
		verbose:  inv.Bool("verbose"),
		jsonl:    inv.Bool("jsonl"),
		queue:    inv.Bool("queue"),
	}
	opts.config, _ = inv.String("config")
	opts.plan, _ = inv.String("plan")
	if v, ok := inv.Value("maxRounds"); ok {
		if n, ok := v.(int); ok {
			opts.maxRounds = &n
		}
	}
	if v, ok := inv.String("fixSeverity"); ok {
		opts.fixSeverity = &v
	}
	if v, ok := inv.Value("maxCost"); ok {
		if n, ok := v.(float64); ok {
			opts.maxCost = &n
		}
	}
	if v, ok := inv.Value("maxGoals"); ok {
		if n, ok := v.(int); ok {
			opts.maxGoals = &n
		}
	}
	return opts
}

// pendingClose is one round's closing lines, waiting to learn whether its
// worktree was kept.
type pendingClose struct {
	runID   string
	workDir string
	print   func(kept bool)
}

// autoAction is the action of `kalfa auto`.
func autoAction(ctx context.Context, env *Env, opts autoOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	cwd := env.Cwd
	var mu sync.Mutex
	stdout := lockedWriter{&mu, env.Stdout}.write
	write := stdout
	if opts.jsonl {
		write = lockedWriter{&mu, env.Stderr}.write
	}

	// The first signal stops autopilot after the current step; the relay
	// then stops, so a second gets the default handling (ADR 0256).
	chainCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	signals := make(chan os.Signal, 1)
	stopSignals := env.NotifySignals(signals)
	var stopOnce sync.Once
	stopRelay := func() { stopOnce.Do(stopSignals) }
	defer stopRelay()
	finished := make(chan struct{})
	defer close(finished)
	go func() {
		select {
		case <-signals:
		case <-finished:
			return
		}
		stopRelay()
		write("\nstopping autopilot after the current step\n")
		cancel()
	}()

	if opts.maxGoals != nil && !opts.queue {
		return errors.New("--max-goals needs --queue")
	}
	if opts.ifNeeded && !opts.resume {
		return errors.New("--if-needed needs --resume")
	}
	cfg, _, err := config.LoadConfig(cwd, opts.config)
	if err != nil {
		var configErr *config.ConfigError
		if errors.As(err, &configErr) {
			return errors.New(configErr.Message)
		}
		return err
	}
	// --if-needed: resume the latest chain or queue only when it crashed or
	// stopped resumably; otherwise say why and exit 0 (ADR 0319).
	resumeChainID := ""
	if opts.ifNeeded {
		recovery, err := auto.JudgeRecovery(cwd, opts.queue, state.HolderOptions{IsAlive: autoIsAlive})
		if err != nil {
			return err
		}
		redactor := state.NewRedactor(cfg.Observability.RedactPatterns, os.Environ())
		if err := auto.JournalRecovery(cwd, recovery, redactor, nil); err != nil {
			return err
		}
		write(recovery.Message + "\n")
		if !recovery.Resume {
			return nil
		}
		if recovery.Kind == "queue" {
			opts.queue = true
		} else {
			resumeChainID = recovery.ID
		}
	}
	// Each round reloads the config from the same file (ADR 0142).
	settings := &auto.Settings{MaxRounds: opts.maxRounds, FixSeverity: opts.fixSeverity}
	// With --queue, --max-cost is the whole queue's budget; the queue hands
	// each chain what is left.
	if opts.maxCost != nil && !opts.queue {
		settings.MaxCostUsd = opts.maxCost
		settings.MaxCostUsdSet = true
	}
	// The same preflight warnings `kalfa run` gives: every round's worktree
	// starts from a commit, so uncommitted edits here never reach the agents.
	if cfg.Isolation.Mode == "worktree" && git.IsRepo(cwd) && git.HasCommits(cwd) {
		changes, err := runner.UncommittedChanges(cwd)
		if err != nil {
			return err
		}
		if len(changes) > 0 {
			write(runner.UncommittedWarning(changes))
		}
	}
	setupWarned := false

	// A round's closing lines say where its files are, which depends on
	// whether autopilot's cleanup removed its worktree. They wait for
	// autopilot to report that, or for the chain to return. The order is
	// the TypeScript Map's: insertion order.
	var closeMu sync.Mutex
	var closing []pendingClose
	settle := func(runID string, kept bool) {
		closeMu.Lock()
		var round *pendingClose
		for i := range closing {
			if closing[i].runID == runID {
				found := closing[i]
				round = &found
				closing = append(closing[:i], closing[i+1:]...)
				break
			}
		}
		closeMu.Unlock()
		if round != nil {
			round.print(kept)
		}
	}
	closingLines := func(run runner.Options, summary runner.RunSummary) func(bool) {
		return func(kept bool) {
			for _, line := range runner.ReviewHints(run.Store.Run(), runner.ReviewHintsOptions{Kept: &kept}) {
				write(line + "\n")
			}
			workDir := run.WorkDir
			if workDir == "" {
				workDir = cwd
			}
			inWork := func(path string) string {
				if kept {
					return filepath.Join(workDir, path)
				}
				return "git show " + run.Config.Policy.Branch + ":" + path
			}
			if summary.StoppedEarly != "" && !strings.HasPrefix(summary.StoppedEarly, agents.ProviderUnavailablePrefix) {
				write("stopped early: " + summary.StoppedEarly + "\n")
			}
			counts := summary.Counts
			if counts[state.TaskBlocked] > 0 || counts[state.TaskSkipped] > 0 || counts[state.TaskRunning] > 0 {
				write("read " + inWork("BLOCKED.md") + " for what needs you\n")
			}
			write("read " + inWork("docs/adr/README.md") + " for what it decided instead of asking\n")
			if run.Artifacts != nil {
				write("every attempt's full evidence is in " + run.Artifacts.Rel(run.Artifacts.Dir) + "/artifacts/\n")
			}
		}
	}
	// --jsonl: every chain event on stdout, as JSON.stringify of its line.
	var onChainLine func(string)
	if opts.jsonl {
		onChainLine = func(line string) {
			text, err := jsstr.Stringify(json.RawMessage(line))
			if err != nil {
				return
			}
			stdout(text + "\n")
		}
	}
	onChainEvent := func(event map[string]any) {
		if event["type"] == "auto_end" {
			// describe() returning undefined prints "undefined".
			line, ok := journal.Describe(event)
			if !ok {
				line = "undefined"
			}
			write(line + "\n")
		}
	}
	// One renderer for the whole invocation, as the TypeScript's.
	onEvent := createRenderer(renderOptions{verbose: opts.verbose, jsonl: opts.jsonl, write: stdout})
	rendering := func(o auto.Options) auto.Options {
		o.Write = write
		o.OnEvent = onEvent
		o.OnChainEvent = onChainEvent
		o.OnChainLine = onChainLine
		o.OnRoundStart = func(run runner.Options, workspace runner.Workspace) error {
			if !setupWarned {
				if missing := runner.SetupWarning(run.Config.Isolation.Setup, workspace.WorkDir); missing != "" {
					setupWarned = true
					write(missing)
				}
			}
			if !opts.jsonl {
				writeRunStart(write, run, workspace)
			}
			return nil
		}
		o.OnWorktreeSettled = settle
		o.CapabilityProbe = env.CapabilityProbe
		o.Version = Version
		o.Run = func(runCtx context.Context, run runner.Options) (runner.RunSummary, error) {
			startedAt := time.Now()
			summary, err := runner.New(withTestInvoker(run)).Run(runCtx)
			if err != nil {
				return summary, err
			}
			writeRunTotals(write, summary, run.Store.Run(), startedAt, time.Now())
			workDir := run.WorkDir
			if workDir == "" {
				workDir = cwd
			}
			closeMu.Lock()
			closing = append(closing, pendingClose{runID: run.RunID, workDir: workDir, print: closingLines(run, summary)})
			closeMu.Unlock()
			return summary, nil
		}
		if opts.config != "" {
			o.ConfigPath = opts.config
		}
		return o
	}
	// A round autopilot did not report on: what is on disk now is final.
	defer func() {
		closeMu.Lock()
		rest := append([]pendingClose(nil), closing...)
		closeMu.Unlock()
		for _, round := range rest {
			settle(round.runID, pathExists(round.workDir))
		}
	}()

	if opts.queue {
		result, err := queue.RunQueue(chainCtx, queue.QueueOptions{
			Cwd: cwd, Config: cfg, Settings: settings, Resume: opts.resume, New: opts.fresh, Write: write,
			ConfigPath: opts.config, MaxGoals: opts.maxGoals, MaxCostUsd: opts.maxCost,
			CapabilityProbe: env.CapabilityProbe,
			Version:         Version,
			RunChain: func(runCtx context.Context, chain auto.Options) (auto.AutoSummary, error) {
				own := chain.OnChainEvent
				ownLine := chain.OnChainLine
				o := rendering(chain)
				o.OnChainEvent = func(event map[string]any) {
					if own != nil {
						own(event)
					}
					onChainEvent(event)
				}
				o.OnChainLine = func(line string) {
					if ownLine != nil {
						ownLine(line)
					}
					if onChainLine != nil {
						onChainLine(line)
					}
				}
				return auto.RunAutopilot(runCtx, o)
			},
		})
		if err != nil {
			return err
		}
		return exitWith(queueExitCode[result.Reason])
	}
	result, err := auto.RunAutopilot(chainCtx, rendering(auto.Options{
		Cwd: cwd, Config: cfg, Settings: settings, Resume: opts.resume, PlanPath: opts.plan,
		ResumeChainID: resumeChainID, New: opts.fresh,
	}))
	if err != nil {
		return err
	}
	return exitWith(autoExitCode[result.Reason])
}

// exitWith is process.exitCode = code: nil for 0.
func exitWith(code int) error {
	if code == 0 {
		return nil
	}
	return &ExitError{Code: code}
}
