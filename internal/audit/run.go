package audit

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/doctor"
	"github.com/singoesdeep/kalfa/internal/gates"
	"github.com/singoesdeep/kalfa/internal/process"
)

// Outcome is how a check went.
type Outcome string

const (
	OutcomePassed   Outcome = "passed"
	OutcomeFailed   Outcome = "failed"
	OutcomeTimedOut Outcome = "timed-out"
	// OutcomeFlaky is a check that passed and then failed.
	OutcomeFlaky Outcome = "flaky"
	// OutcomeMissingTool is a check that was not run: its program is not
	// installed.
	OutcomeMissingTool Outcome = "missing-tool"
	// OutcomeNeedsSetup is a check that failed where the project's
	// dependencies are not installed, which says nothing about the project.
	OutcomeNeedsSetup Outcome = "needs-setup"
)

const (
	// DefaultTimeout is how long a check may take.
	DefaultTimeout = 20 * time.Minute

	setupTimeout   = 30 * time.Minute
	rerunLimit     = 10 * time.Minute
	maxOutputChars = 4000
)

// CheckResult is what running a candidate showed (ADR 0356).
type CheckResult struct {
	Candidate Candidate `json:"candidate"`
	Outcome   Outcome   `json:"outcome"`
	// -1 when the command was not started or has no exit code. A flaky
	// check has the exit code and the tail of the run that failed.
	ExitCode   int   `json:"exitCode"`
	DurationMs int64 `json:"durationMs"`
	// 0 when unknown.
	PeakMemoryBytes uint64 `json:"peakMemoryBytes,omitempty"`
	Tail            string `json:"tail"`
	// The program that is not installed, for OutcomeMissingTool.
	Tool string `json:"tool,omitempty"`
	// Whether the check passed and was run again to see if it is flaky.
	Rerun bool `json:"rerun,omitempty"`
	// The tests that failed in the failing run, for OutcomeFlaky, when its
	// output names them.
	FlakyTests []string `json:"flakyTests"`
	LogPaths   []string `json:"logPaths"`
}

// RunOptions are the options of RunChecks.
type RunOptions struct {
	// Dir is the worktree the checks run in.
	Dir string
	// LogDir is where the full output goes; "" for nowhere.
	LogDir string
	// Timeout is per check; 0 means DefaultTimeout.
	Timeout time.Duration
	// Flaky runs a passing test command that is not too slow a second time.
	Flaky bool
	// Install are the project's install commands. They run only with Setup;
	// without it nothing is installed or fetched.
	Install []string
	Setup   bool
	// Machine is the machine-wide slot pool (ADR 0331); nil takes no slot.
	Machine *process.MachineGateSlots
	// Repo is the repository named to others waiting for the slot.
	Repo string
	// Redact masks secrets in tails and logs.
	Redact func(string) string
	// Progress receives a line for a person at each step.
	Progress func(string)
}

// SetupResult is what became of the install commands.
type SetupResult struct {
	// The project's install commands, also when they were not run.
	Commands []string `json:"commands"`
	Ran      bool     `json:"ran"`
	// Ok is whether all of them ran and succeeded.
	Ok bool `json:"ok"`
	// Tail is the output of the last command that ran.
	Tail string `json:"tail"`
}

// offlineEnv keeps package managers from fetching what is not installed.
var offlineEnv = []string{
	"GOPROXY=off",
	"GOTOOLCHAIN=local",
	"CARGO_NET_OFFLINE=true",
	"npm_config_offline=true",
	"UV_OFFLINE=1",
	"PIP_NO_INDEX=1",
}

// shellBuiltins need no program on PATH.
var shellBuiltins = []string{"cd", "echo", "exit", "true", "false", "test", "[", ":"}

// setupTools are the programs that commonly fail when the project's
// dependencies are not installed.
var setupTools = []string{"npm", "pnpm", "yarn", "bun", "npx", "bunx", "node", "uv", "make", "just"}

// RunChecks runs the candidates one at a time in opts.Dir, after the
// install commands when opts.Setup is set. A failing check, and a failing
// setup, is a result. The error is only ctx's, and then the results are
// those of the checks that had finished.
func RunChecks(ctx context.Context, candidates []Candidate, opts RunOptions) ([]CheckResult, SetupResult, error) {
	results := []CheckResult{}
	setup, err := runSetup(ctx, opts)
	if err != nil {
		return results, setup, err
	}
	for i, c := range candidates {
		if err := ctx.Err(); err != nil {
			return results, setup, err
		}
		result, err := runCheck(ctx, i+1, c, setup, opts)
		if err != nil {
			return results, setup, err
		}
		results = append(results, result)
	}
	return results, setup, nil
}

func runSetup(ctx context.Context, opts RunOptions) (SetupResult, error) {
	setup := SetupResult{Commands: append([]string{}, opts.Install...)}
	if !opts.Setup || len(opts.Install) == 0 {
		return setup, ctx.Err()
	}
	for i, command := range opts.Install {
		if err := ctx.Err(); err != nil {
			return setup, err
		}
		opts.progress("installing dependencies: " + command)
		setup.Ran = true
		// Setup is not a gate: no slot (ADR 0331).
		r := execute(ctx, fmt.Sprintf("setup-%d", i+1), command, setupTimeout, gates.Lane{}, "", opts)
		if err := ctx.Err(); err != nil {
			return setup, err
		}
		setup.Tail = r.tail(opts)
		if !r.ok {
			return setup, nil
		}
	}
	setup.Ok = true
	return setup, nil
}

func runCheck(ctx context.Context, number int, c Candidate, setup SetupResult, opts RunOptions) (CheckResult, error) {
	result := CheckResult{Candidate: c, ExitCode: -1, FlakyTests: []string{}, LogPaths: []string{}}
	token, known := doctor.HeadToken(c.Run)
	if known && !slices.Contains(shellBuiltins, token) && !toolExists(token, filepath.Join(opts.Dir, filepath.FromSlash(c.Dir))) {
		result.Outcome, result.Tool = OutcomeMissingTool, token
		return result, nil
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	run := func(suffix string) (execution, error) {
		logName := fmt.Sprintf("%02d-%s%s", number, c.Kind, suffix)
		r := execute(ctx, string(c.Kind), c.Command(), timeout, opts.lane(), logName, opts)
		return r, ctx.Err()
	}

	opts.progress(fmt.Sprintf("running %s: %s", c.Kind, c.Command()))
	first, err := run("")
	if err != nil {
		return result, err
	}
	result.record(first, opts)
	switch {
	case first.exit.TimedOut:
		result.Outcome = OutcomeTimedOut
	case first.ok:
		result.Outcome = OutcomePassed
	case known && len(opts.Install) > 0 && !setup.Ok && slices.Contains(setupTools, token):
		result.Outcome = OutcomeNeedsSetup
	default:
		result.Outcome = OutcomeFailed
	}
	if !shouldRerun(c.Kind, result.Outcome == OutcomePassed, time.Duration(first.durationMs)*time.Millisecond, opts.Flaky) {
		return result, nil
	}

	opts.progress(fmt.Sprintf("running %s again, to see whether it is flaky: %s", c.Kind, c.Command()))
	second, err := run("-rerun")
	if err != nil {
		return result, err
	}
	result.Rerun = true
	if second.ok {
		// Keeps the first run's tail and exit code.
		result.measure(second)
		return result, nil
	}
	result.record(second, opts)
	result.Outcome = OutcomeFlaky
	result.FlakyTests = failedTests(second.output)
	return result, nil
}

// record takes over a run's exit code, tail and measurements.
func (r *CheckResult) record(e execution, opts RunOptions) {
	r.ExitCode = e.exitCode
	r.Tail = e.tail(opts)
	r.measure(e)
}

// measure adds a run's logs, and its duration and memory when larger.
func (r *CheckResult) measure(e execution) {
	r.DurationMs = max(r.DurationMs, e.durationMs)
	r.PeakMemoryBytes = max(r.PeakMemoryBytes, e.exit.PeakMemoryBytes)
	r.LogPaths = append(r.LogPaths, e.logPaths...)
}

// shouldRerun is whether a check is run a second time to see if it is flaky.
func shouldRerun(kind Kind, passed bool, d time.Duration, enabled bool) bool {
	return enabled && kind == KindTest && passed && d < rerunLimit
}

// toolExists is whether a command run in dir finds the program token.
func toolExists(token, dir string) bool {
	if _, ok := doctor.ResolveExecutable(token, dir); ok {
		return true
	}
	if runtime.GOOS != "windows" || strings.ContainsAny(token, `/\:`) {
		return false
	}
	// cmd.exe also looks in the current directory: `gradlew test`.
	for _, ext := range []string{".com", ".exe", ".bat", ".cmd"} {
		if _, ok := doctor.ResolveExecutable("./"+token+ext, dir); ok {
			return true
		}
	}
	return false
}

func (o RunOptions) progress(line string) {
	if o.Progress != nil {
		o.Progress(line)
	}
}

func (o RunOptions) redact(text string) string {
	if o.Redact == nil {
		return text
	}
	return o.Redact(text)
}

// lane is the lane the checks run in.
func (o RunOptions) lane() gates.Lane {
	lane := gates.Lane{
		Parallel: 1,
		Machine:  o.Machine,
		Holder:   process.GateSlotHolder{PID: os.Getpid(), Repo: o.Repo, RunID: "audit"},
		OnMachineWait: func(gate config.Gate, holders []process.GateSlotHolder, _ int) {
			o.progress(gate.Name + " waits for a machine-wide gate slot held by " + process.DescribeGateSlotHolders(holders))
		},
	}
	if !o.Setup {
		lane.Env = offlineEnv
	}
	return lane
}

// execution is one run of a command.
type execution struct {
	ok         bool
	exitCode   int
	durationMs int64
	exit       gates.GateExit
	// Both streams, redacted line by line.
	output   string
	logPaths []string
}

// tail is the end of the output. The whole output is redacted again before
// it is cut, for secrets of several lines.
func (e execution) tail(opts RunOptions) string {
	return gates.TrimOutput(opts.redact(e.output), maxOutputChars)
}

// execute runs a command in opts.Dir. Its streams go to <logName>.stdout.log
// and .stderr.log in opts.LogDir, unless either is empty.
func execute(ctx context.Context, name, command string, timeout time.Duration, lane gates.Lane, logName string, opts RunOptions) execution {
	var e execution
	var merged strings.Builder
	streams := map[string]*lineWriter{}
	for _, stream := range []string{"stdout", "stderr"} {
		w := &lineWriter{redact: opts.redact, merged: &merged}
		if opts.LogDir != "" && logName != "" {
			file, err := createLog(opts.LogDir, logName+"."+stream+".log")
			if err != nil {
				// A check is worth running without its log.
				opts.progress("could not write a log: " + err.Error())
			} else {
				defer file.Close()
				w.file = file
				e.logPaths = append(e.logPaths, file.Name())
			}
		}
		streams[stream] = w
	}

	ended := false
	gate := config.Gate{
		Name:           name,
		Run:            command,
		Required:       true,
		TimeoutMs:      int(max(timeout.Milliseconds(), 1)),
		MaxOutputChars: maxOutputChars,
	}
	result := gates.RunGateIn(ctx, gate, opts.Dir, &gates.GateObserver{
		OnOutput: func(_ config.Gate, stream, chunk string) { streams[stream].write(chunk) },
		OnExit:   func(_ config.Gate, exit gates.GateExit) { ended, e.exit = true, exit },
	}, lane)
	streams["stdout"].flush()
	streams["stderr"].flush()

	e.ok, e.exitCode, e.durationMs = result.Ok, result.ExitCode, int64(result.DurationMs)
	e.output = merged.String()
	if !ended {
		// Never started: the result says why.
		e.output = opts.redact(result.Output)
	}
	return e
}

func createLog(dir, name string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return nil, err
	}
	return os.Create(filepath.Join(dir, name))
}

// lineWriter redacts one stream line by line, so a secret split over two
// chunks is still masked, and passes the lines on to the stream's log and to
// the output of both streams.
type lineWriter struct {
	redact func(string) string
	merged *strings.Builder
	// Nil for no log.
	file    *os.File
	pending strings.Builder
}

func (w *lineWriter) write(chunk string) {
	for {
		line, rest, found := strings.Cut(chunk, "\n")
		w.pending.WriteString(line)
		if !found {
			return
		}
		w.emit("\n")
		chunk = rest
	}
}

// flush passes on a last line without a newline.
func (w *lineWriter) flush() {
	if w.pending.Len() > 0 {
		w.emit("")
	}
}

func (w *lineWriter) emit(end string) {
	line := w.redact(w.pending.String()) + end
	w.pending.Reset()
	w.merged.WriteString(line)
	if w.file != nil {
		// Losing a log is no reason to lose the audit.
		_, _ = w.file.WriteString(line)
	}
}

var ansiCode = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)

// failedTestLines find a failed test's name in a line of output.
var failedTestLines = []*regexp.Regexp{
	// go test, subtests indented.
	regexp.MustCompile(`^\s*--- FAIL: (\S+)`),
	// pytest's summary, which may go on with " - <message>".
	regexp.MustCompile(`^FAILED (\S+?::.+?)(?: - .*)?$`),
	// cargo test.
	regexp.MustCompile(`^test (.+) \.\.\. FAILED$`),
	// vitest: file > suite > name.
	regexp.MustCompile(`^\s*FAIL\s+(\S.* > .+)$`),
}

// failedTests is the names of the tests that output says failed, sorted.
func failedTests(output string) []string {
	names := []string{}
	for _, line := range strings.Split(ansiCode.ReplaceAllString(output, ""), "\n") {
		line = strings.TrimRight(line, " \t\r")
		for _, re := range failedTestLines {
			if m := re.FindStringSubmatch(line); m != nil {
				names = append(names, m[1])
				break
			}
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}
