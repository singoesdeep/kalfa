// Package stop ports src/runner/stop.ts: `kalfa stop`.
//
// The interrupted tohum run was stopped by killing more than 30 processes by
// hand, and the lock went on naming the dead pid. StopRun ends the process
// that holds the lock and everything under it, journals that it did, and
// leaves the run resumable: it never sets finishedAt.
//
// The lock's pid is trusted exactly as AcquireLock and status liveness trust
// it (ADR 0005). Killing sits behind TreeKill so tests never touch a real
// process; what the real killer does is built by pure functions below so it
// can be checked without executing anything.
//
// It is its own package, not part of internal/runner, because it reuses
// internal/auto's stop requests and internal/auto imports internal/runner
// (ADR 0252).
package stop

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/singoesdeep/kalfa/internal/auto"
	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/process"
	"github.com/singoesdeep/kalfa/internal/state"
)

// Kinds of KillStep.
const (
	KindExec   = "exec"
	KindSignal = "signal"
	KindWait   = "wait"
)

// Signals a KillStep of kind "signal" sends.
const (
	SIGTERM = "SIGTERM"
	SIGKILL = "SIGKILL"
)

// KillStep is one step of a tree kill, as data. Kind says which fields are
// set: Command and Args for "exec", Pids and Signal for "signal", Ms for
// "wait".
type KillStep struct {
	Kind    string
	Command string
	Args    []string
	Pids    []int
	Signal  string
	Ms      int
}

// DefaultGraceMs is the default time a POSIX tree gets between SIGTERM and
// SIGKILL.
const DefaultGraceMs = 5000

// WindowsKillPlan is the Windows plan: one taskkill takes the whole tree,
// forcibly.
func WindowsKillPlan(pid int) []KillStep {
	return []KillStep{{Kind: KindExec, Command: "taskkill", Args: []string{"/PID", strconv.Itoa(pid), "/T", "/F"}}}
}

// PosixKillPlan is the POSIX plan: SIGTERM to the root and each descendant,
// a grace period, then SIGKILL to the same set. Descendants are signalled
// deepest first so a parent cannot respawn a child it has not yet been told
// to stop for.
func PosixKillPlan(pid int, descendants []int, graceMs int) []KillStep {
	pids := make([]int, 0, len(descendants)+1)
	for i := len(descendants) - 1; i >= 0; i-- {
		if descendants[i] != pid {
			pids = append(pids, descendants[i])
		}
	}
	pids = append(pids, pid)
	return []KillStep{
		{Kind: KindSignal, Pids: pids, Signal: SIGTERM},
		{Kind: KindWait, Ms: graceMs},
		{Kind: KindSignal, Pids: pids, Signal: SIGKILL},
	}
}

// TreeKillPlan is the plan for goos (a runtime.GOOS value; "windows" is
// TypeScript's 'win32'). descendants is ignored on Windows.
func TreeKillPlan(pid int, goos string, descendants []int, graceMs int) []KillStep {
	if goos == "windows" {
		return WindowsKillPlan(pid)
	}
	return PosixKillPlan(pid, descendants, graceMs)
}

// ParseProcessTable parses `ps -A -o pid=,ppid=` output into [pid, ppid]
// pairs, dropping malformed lines and non-positive pids. It is
// process.ParseProcessTable, which owns the code (ADR 0163).
func ParseProcessTable(text string) [][2]int { return process.ParseProcessTable(text) }

// DescendantsOf returns every descendant of root in a process table, breadth
// first. It is process.DescendantsOf (ADR 0163).
func DescendantsOf(root int, table [][2]int) []int { return process.DescendantsOf(root, table) }

// TreeKill ends a process and all of its descendants. Kill fails when any
// part of the tree could not be signalled or listed, after attempting the
// rest of it.
type TreeKill interface {
	Kill(pid int) error
}

// ExecResult is what running a command reported: its exit status (nil when
// it had none, as Node's null), or why it never ran (Error non-nil).
type ExecResult struct {
	Status *int
	Error  *string
	Stderr string
}

// Outcomes of one signal: delivered, or the process was already gone.
const (
	SignalSent = "sent"
	SignalGone = "gone"
)

// KillEffects are the side effects a kill plan needs; injected so the
// executor is testable. An error from Exec is a command that could not run.
// Signal returns SignalGone for a process that no longer exists (ESRCH) and
// an error for anything else (EPERM, ...): a real failure to signal it.
type KillEffects struct {
	Exec   func(command string, args []string) (ExecResult, error)
	Signal func(pid int, signal string) (string, error)
	Sleep  func(ms int)
}

// TreeKillError is a tree kill that ran every step it could but did not
// fully succeed.
type TreeKillError struct {
	Failures []string
}

func (e *TreeKillError) Error() string {
	return "tree kill incomplete: " + strings.Join(e.Failures, "; ")
}

// ExecuteKillPlan runs every step, continuing past individual failures so
// one unsignallable process does not spare the rest of the tree. It returns
// what failed.
func ExecuteKillPlan(steps []KillStep, effects KillEffects) []string {
	failures := []string{}
	for _, step := range steps {
		switch step.Kind {
		case KindWait:
			effects.Sleep(step.Ms)
		case KindExec:
			line := strings.Join(append([]string{step.Command}, step.Args...), " ")
			result, err := effects.Exec(step.Command, step.Args)
			if err != nil {
				text := err.Error()
				result = ExecResult{Error: &text}
			}
			if result.Error != nil {
				failures = append(failures, line+" could not run: "+*result.Error)
			} else if result.Status == nil || *result.Status != 0 {
				status := "null"
				if result.Status != nil {
					status = strconv.Itoa(*result.Status)
				}
				msg := line + " exited with status " + status
				if detail := jsstr.Trim(result.Stderr); detail != "" {
					msg += ": " + detail
				}
				failures = append(failures, msg)
			}
		default:
			for _, pid := range step.Pids {
				if _, err := effects.Signal(pid, step.Signal); err != nil {
					failures = append(failures, step.Signal+" to pid "+strconv.Itoa(pid)+" failed: "+err.Error())
				}
			}
		}
	}
	return failures
}

// RealEffects are the effects SystemTreeKill uses when none are injected:
// a synchronous exec that captures stderr, a real signal, and time.Sleep.
func RealEffects() KillEffects {
	return KillEffects{Exec: realExec, Signal: realSignal, Sleep: realSleep}
}

func realSleep(ms int) { time.Sleep(time.Duration(ms) * time.Millisecond) }

// Inject replaces SystemTreeKill's effects and process listing. A nil field
// keeps the real one.
type Inject struct {
	Effects *KillEffects
	List    func() (string, error)
}

type systemKill struct {
	goos    string
	graceMs int
	effects KillEffects
	list    func() (string, error)
}

// SystemTreeKill is the real tree kill for goos ("" means runtime.GOOS).
// Tests inject effects and the listing so they can check what it would do
// without touching a process. A failed process listing is reported, not
// hidden: the root is still signalled, then Kill fails.
func SystemTreeKill(goos string, graceMs int, inject Inject) TreeKill {
	if goos == "" {
		goos = runtime.GOOS
	}
	effects := RealEffects()
	if inject.Effects != nil {
		effects = *inject.Effects
	}
	list := inject.List
	if list == nil {
		list = process.ListProcesses
	}
	return &systemKill{goos: goos, graceMs: graceMs, effects: effects, list: list}
}

func (k *systemKill) Kill(pid int) error {
	failures := []string{}
	var descendants []int
	if k.goos != "windows" {
		text, err := k.list()
		if err != nil {
			failures = append(failures, "could not list descendants of pid "+strconv.Itoa(pid)+
				", so only it was signalled: "+err.Error())
		} else {
			descendants = process.DescendantsOf(pid, process.ParseProcessTable(text))
		}
	}
	failures = append(failures, ExecuteKillPlan(TreeKillPlan(pid, k.goos, descendants, k.graceMs), k.effects)...)
	if len(failures) > 0 {
		return &TreeKillError{Failures: failures}
	}
	return nil
}

// Options are StopRun's options.
type Options struct {
	Cwd string
	// StateDir is the state directory, ".kalfa" when empty.
	StateDir string
	Write    func(text string)
	// TreeKill is required: there is no fallback to the system killer.
	TreeKill TreeKill
	// IsAlive is an injection seam for tests; state.IsProcessAlive when nil.
	IsAlive func(pid int) bool
	// Now is the clock; time.Now when nil.
	Now func() time.Time
	// Sleep waits ms milliseconds; time.Sleep when nil.
	Sleep func(ms int)
	// ConfirmAttempts is how many times to check that the pid died after the
	// kill: 10 when zero, at least 1.
	ConfirmAttempts int
	// ConfirmIntervalMs is the wait between those checks: 200 when zero.
	ConfirmIntervalMs int
}

// StopRun is `kalfa stop`. It returns the process exit code: 0 when nothing
// was running, or when the runner is confirmed dead and the tree kill
// reported no failure. An error is what the TypeScript throws: the journal
// or the autopilot stop request could not be written (ADR 0253).
func StopRun(opts Options) (int, error) {
	cwd, write := opts.Cwd, opts.Write
	stateDir := opts.StateDir
	if stateDir == "" {
		stateDir = ".kalfa"
	}
	isAlive := opts.IsAlive
	if isAlive == nil {
		isAlive = state.IsProcessAlive
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	sleep := opts.Sleep
	if sleep == nil {
		sleep = realSleep
	}

	lock := state.ReadLock(cwd, stateDir)
	if lock == nil {
		write("nothing is running: no run lock in this repository\n")
		return 0, nil
	}
	pid := strconv.Itoa(lock.Pid)
	isAuto := lock.Command == "kalfa auto"
	resume := "kalfa run --run-id " + lock.RunID
	if isAuto {
		resume = "kalfa auto --resume"
	}
	if !isAlive(lock.Pid) {
		if isAuto {
			// A dead autopilot owner's lock says nothing about its chain: it
			// may have saved a terminal result before dying. Only its
			// acknowledgement proves a resumable interruption was saved (ADR
			// 0085, 0096).
			if auto.ReadAutoStopAck(cwd, stateDir, *lock) {
				write("nothing is running: autopilot (pid " + pid + ") recorded an interruption but left its lock behind\n" +
					"resume with: " + resume + "\n")
				return 0, nil
			}
			write("stale lock: autopilot run " + lock.RunID + "'s lock names pid " + pid + ", which is not alive, " +
				"and it recorded no interruption: the chain may have ended, or its checkpoint may not have been saved\n" +
				"see: kalfa status\n")
			return 1, nil
		}
		write("nothing is running: run " + lock.RunID + "'s lock names pid " + pid + ", which is not alive\n" +
			"resume with: " + resume + "\n")
		return 0, nil
	}

	if isAuto {
		if err := auto.RequestAutoStop(cwd, stateDir, *lock, now()); err != nil {
			return 1, err
		}
		// The owner writes the interruption report before releasing the
		// lock. Its run id can change while the stop request is being
		// delivered.
		for attempt := 0; attempt < auto.AutoStopWaitAttempts; attempt++ {
			sleep(auto.AutoStopPollMs)
			current := state.ReadLock(cwd, stateDir)
			if current == nil || current.Pid != lock.Pid || current.StartedAt != lock.StartedAt {
				// A released lock alone is not a stop: the chain may have
				// ended on its own, or failed to save its checkpoint, and
				// then cannot be resumed. The acknowledgement is shared by
				// every stop waiting on this owner.
				if auto.ReadAutoStopAck(cwd, stateDir, *lock) {
					write("stopped autopilot (pid " + pid + ")\nresume with: " + resume + "\n")
					return 0, nil
				}
				write("autopilot (pid " + pid + ") released its lock without recording an interruption: " +
					"the chain may have ended, or its checkpoint could not be saved\n" +
					"see: kalfa status\n")
				return 1, nil
			}
			if !isAlive(lock.Pid) {
				write("autopilot exited before releasing its lock\nresume with: " + resume + "\n")
				return 1, nil
			}
		}
		write("autopilot stop requested for pid " + pid + "; still waiting for its checkpoint\n")
		return 1, nil
	}

	killErr := opts.TreeKill.Kill(lock.Pid)
	killError := ""
	if killErr != nil {
		killError = killErr.Error()
	}

	attempts := opts.ConfirmAttempts
	if attempts == 0 {
		attempts = 10
	}
	attempts = max(1, attempts)
	interval := opts.ConfirmIntervalMs
	if interval == 0 {
		interval = 200
	}
	dead := !isAlive(lock.Pid)
	for i := 1; i < attempts && !dead; i++ {
		sleep(interval)
		dead = !isAlive(lock.Pid)
	}

	// Same best-effort ownership check as AcquireLock's release: only drop
	// the lock if it still names what we read, so a run that took over keeps
	// it.
	lockRemoved := false
	var lockNote string
	if !dead {
		lockNote = "pid " + pid + " is still alive — the lock was left in place"
	} else {
		current := state.ReadLock(cwd, stateDir)
		switch {
		case current == nil:
			lockNote = "the lock was already released"
		case current.Pid == lock.Pid && current.RunID == lock.RunID:
			if err := os.Remove(filepath.Join(cwd, stateDir, "run.lock")); err != nil {
				lockNote = "the lock could not be removed (" + err.Error() + ") — it was left in place"
			} else {
				lockRemoved = true
				lockNote = "lock removed"
			}
		default:
			lockNote = "the lock changed after the stop began — it was left in place"
		}
	}

	interrupted, known := interruptedTasks(cwd, stateDir, lock.RunID)

	j, err := journal.New(cwd, lock.RunID, stateDir, nil, nil)
	if err != nil {
		return 1, err
	}
	fields := []journal.Field{
		{Key: "at", Value: jsstr.ISOString(now())},
		{Key: "pid", Value: lock.Pid},
		{Key: "confirmedDead", Value: dead},
		{Key: "lockRemoved", Value: lockRemoved},
		{Key: "interrupted", Value: interrupted},
	}
	if killError != "" {
		fields = append(fields, journal.Field{Key: "killError", Value: killError})
	}
	if err := j.Event("run_stopped", fields...); err != nil {
		return 1, err
	}

	if dead {
		write("stopped run " + lock.RunID + " (pid " + pid + ")\n")
	} else {
		write("could not stop run " + lock.RunID + ": pid " + pid + " is still alive after the kill\n")
	}
	if killError != "" {
		write("the tree kill did not fully succeed, so some processes may still be running: " + killError + "\n")
	}
	write(lockNote + "\n")
	if !known {
		write("interrupted tasks: unknown (no readable run state for this run)\n")
	} else {
		line := strconv.Itoa(len(interrupted)) + " task(s) interrupted"
		if len(interrupted) > 0 {
			line += ": " + strings.Join(interrupted, ", ")
		}
		write(line + "\n")
	}
	write("resume with: " + resume + "\n")
	// Lock cleanup above follows the root's liveness alone; the exit code
	// also reflects whether the rest of the tree was reached.
	if dead && killErr == nil {
		return 0, nil
	}
	return 1, nil
}

// interruptedTasks returns the tasks the run left running, with false when
// its state cannot be read. The slice is never nil, so it journals as [].
func interruptedTasks(cwd, stateDir, runID string) ([]string, bool) {
	out := []string{}
	run, err := state.ReadRunRecord(cwd, stateDir)
	if err != nil || run == nil || run.RunID != runID {
		return out, false
	}
	for _, id := range run.Tasks.Keys() {
		if task, ok := run.Tasks.Get(id); ok && task != nil && task.Status == state.TaskRunning {
			out = append(out, id)
		}
	}
	return out, true
}
