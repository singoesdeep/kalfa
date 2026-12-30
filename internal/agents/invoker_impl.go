package agents

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/types"
)

// AgentInvoker is AgentInvoker: the Invoker that runs the claude or codex
// CLI, or the user's own command, as a subprocess.
type AgentInvoker struct {
	agent   config.Agent
	pricing map[string]config.Price
}

var _ Invoker = (*AgentInvoker)(nil)

// NewAgentInvoker makes the invoker for agent. pricing is the config's
// `pricing` table, for providers that report tokens rather than dollars;
// built-in estimates fill whatever it omits. Nil is an empty table.
func NewAgentInvoker(agent config.Agent, pricing map[string]config.Price) *AgentInvoker {
	return &AgentInvoker{agent: agent, pricing: pricing}
}

// Provider is the agent's provider.
func (a *AgentInvoker) Provider() string { return a.agent.Provider }

// Label is provider:model, or the provider alone when there is no model.
func (a *AgentInvoker) Label() string {
	if a.agent.Model != nil && *a.agent.Model != "" {
		return a.agent.Provider + ":" + *a.agent.Model
	}
	return a.agent.Provider
}

// Invoke runs prompt with the claude CLI when the provider is claude, with
// the agent's command when it is command, and with codex otherwise. A CLI that is not installed is a failed run with a
// fatal provider failure, not an error, as long as opts.Cwd exists.
func (a *AgentInvoker) Invoke(ctx context.Context, prompt string, opts InvokeOptions) (types.AgentRun, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	started := time.Now()
	var run types.AgentRun
	var err error
	switch a.agent.Provider {
	case "claude":
		run, err = a.invokeClaude(ctx, prompt, opts, started)
	case config.ProviderCommand:
		// Its shell is always there: a missing program is the shell's exit
		// code, not the missing CLI handled below.
		return a.invokeCommand(ctx, prompt, opts, started)
	default:
		run, err = a.invokeCodex(ctx, prompt, opts, started)
	}
	if err == nil {
		return run, nil
	}
	var execErr *exec.Error
	if !errors.As(err, &execErr) || !errors.Is(execErr.Err, exec.ErrNotFound) || execErr.Name != a.Provider() {
		return types.AgentRun{}, err
	}
	// LookPath also says not found for a PATH entry that exists but cannot
	// be executed; Node's spawn reports that as EACCES, which the
	// TypeScript rethrows (ADR 0289).
	if onPathButNotExecutable(a.Provider()) {
		return types.AgentRun{}, err
	}
	if _, statErr := os.Stat(opts.Cwd); statErr != nil {
		return types.AgentRun{}, err
	}
	// Node's message for the same failure, which MissingProviderCli knows.
	message := "spawn " + a.Provider() + " ENOENT"
	failure := MissingProviderCli(message)
	if failure == nil {
		return types.AgentRun{}, err
	}
	return types.AgentRun{
		Text: "", Ok: false, CostUsd: 0, CostKnown: ptr(true), DurationMs: msSince(started),
		ToolEventsSupported: false, Error: ptr(message), ProviderFailure: failure,
	}, nil
}

// onPathButNotExecutable reports whether some PATH directory holds an entry
// named name. It is asked only after exec.LookPath failed, so such an entry
// is one LookPath skipped as not executable (or a directory): libuv's
// execvp tries it, gets EACCES, and reports EACCES rather than ENOENT. An
// entry that cannot be stat'ed for lack of rights counts too, as execve
// would also fail with EACCES there. Empty entries are ".", as in LookPath.
func onPathButNotExecutable(name string) bool {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			dir = "."
		}
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil || errors.Is(err, fs.ErrPermission) {
			return true
		}
	}
	return false
}

func ptr[T any](v T) *T { return &v }

// msSince is Date.now() - started.
func msSince(started time.Time) float64 {
	return float64(time.Since(started).Milliseconds())
}

// codeText is a nullable exit code as a template literal prints it.
func codeText(code *int) string {
	if code == nil {
		return "null"
	}
	return strconv.Itoa(*code)
}

// stringifyIndented is JSON.stringify(v, null, 2): two-space indent, no
// trailing newline, no HTML escaping, U+2028 and U+2029 raw. A
// json.RawMessage keeps its key order.
func stringifyIndented(v any) (string, error) {
	return jsstr.MarshalIndent(v, "  ")
}

func (a *AgentInvoker) timeout() time.Duration {
	return time.Duration(a.agent.TimeoutMs) * time.Millisecond
}

func (a *AgentInvoker) invokeClaude(ctx context.Context, prompt string, opts InvokeOptions, started time.Time) (types.AgentRun, error) {
	// The system prompt and the deny settings travel as files. Both are
	// content rather than flags, and content does not survive cmd.exe.
	deny := opts.DenyCommands
	needsDir := opts.SystemPrompt != "" || len(deny) > 0
	dir := ""
	if needsDir {
		d, err := os.MkdirTemp(os.TempDir(), "kalfa-")
		if err != nil {
			return types.AgentRun{}, err
		}
		dir = d
		defer RemoveScratch(dir, os.RemoveAll)
	}

	extras := ClaudeArgExtras{}
	if dir != "" && opts.SystemPrompt != "" {
		extras.SystemPromptFile = filepath.Join(dir, "system-prompt.md")
		if err := os.WriteFile(extras.SystemPromptFile, []byte(opts.SystemPrompt), 0o666); err != nil {
			return types.AgentRun{}, err
		}
	}
	if dir != "" && len(deny) > 0 {
		extras.SettingsFile = filepath.Join(dir, "settings.json")
		text, err := stringifyIndented(DenySettings(deny))
		if err != nil {
			return types.AgentRun{}, err
		}
		if err := os.WriteFile(extras.SettingsFile, []byte(text), 0o666); err != nil {
			return types.AgentRun{}, err
		}
	}
	if opts.OutputSchema != nil {
		extras.JSONSchema = opts.OutputSchema
	}
	if opts.MaxBudgetUsd != nil {
		extras.MaxBudgetUsd = opts.MaxBudgetUsd
	}

	extras.AddDirs = claudeReadDirs(opts.Cwd, opts.Images, opts.ReadDirs)

	args := ClaudeArgs(a.agent, extras)
	runOpts := RunOptions{
		Cwd:      opts.Cwd,
		Timeout:  a.timeout(),
		OnSpawn:  opts.OnSpawn,
		OnOutput: opts.OnOutput,
		Env:      opts.Env,
	}
	if opts.OnToolEvent != nil {
		runOpts.OnLine = func(line string) {
			for _, event := range ToolEventsFromLine(line) {
				opts.OnToolEvent(event)
			}
		}
	}
	res, err := RunProcess(ctx, "claude", args, prompt, runOpts)
	if err != nil {
		return types.AgentRun{}, err
	}

	parsed := ParseClaudeStream(res.Stdout)
	durationMs := msSince(started)
	exitedZero := res.Code != nil && *res.Code == 0
	ok := exitedZero && !res.TimedOut && !parsed.Aborted
	// No result object: the CLI never reported a cost, so 0 is not a cost.
	costKnown := parsed.Subtype != "unparseable"
	// On Windows a missing executable is reported by cmd.exe on stderr.
	var shellFailure *types.ProviderFailure
	if !costKnown && !exitedZero {
		shellFailure = MissingProviderCli(res.Stderr)
	}
	var providerFailure *types.ProviderFailure
	if ctx.Err() == nil && !parsed.BudgetExceeded {
		providerFailure = parsed.ProviderFailure
		if providerFailure == nil {
			providerFailure = shellFailure
		}
	}

	var errText string
	switch {
	case res.TimedOut:
		errText = "timed out after " + strconv.Itoa(a.agent.TimeoutMs) + "ms"
	case parsed.Aborted && (costKnown || exitedZero):
		errText = DescribeAbort(parsed.Subtype)
	default:
		errText = "claude exited " + codeText(res.Code) + ": " + jsstr.SliceFrom(jsstr.Trim(res.Stderr), -2000)
	}

	quality := types.CostUnknown
	if costKnown {
		quality = types.CostReported
	}
	run := types.AgentRun{
		Text:                parsed.Text,
		Ok:                  ok,
		ProviderFailure:     providerFailure,
		CostUsd:             parsed.CostUsd,
		CostQuality:         &quality,
		CostKnown:           ptr(costKnown),
		DurationMs:          durationMs,
		ToolEventsSupported: true,
		CommandLine:         ptr(res.CommandLine),
		Pid:                 ptr(res.Pid),
	}
	if parsed.BudgetExceeded {
		run.BudgetExceeded = ptr(true)
	}
	if res.LastOutputAt != "" {
		run.LastOutputAt = ptr(res.LastOutputAt)
	}
	if parsed.SessionID != "" {
		run.SessionID = ptr(parsed.SessionID)
	}
	if !ok {
		if providerFailure != nil {
			run.Error = ptr(providerFailure.Message)
		} else {
			run.Error = ptr(errText)
		}
	}
	return run, nil
}

func (a *AgentInvoker) invokeCodex(ctx context.Context, prompt string, opts InvokeOptions, started time.Time) (types.AgentRun, error) {
	// --output-schema and --output-last-message both want real files.
	dir, err := os.MkdirTemp(os.TempDir(), "kalfa-")
	if err != nil {
		return types.AgentRun{}, err
	}
	lastMessagePath := filepath.Join(dir, "last-message.txt")
	// TODO(port): ADR 0178. The schema is written before the removal is
	// armed, as in the TypeScript, so a failed write leaves dir behind.
	schemaPath := ""
	if opts.OutputSchema != nil {
		schemaPath = filepath.Join(dir, "schema.json")
		text, err := stringifyIndented(opts.OutputSchema)
		if err != nil {
			return types.AgentRun{}, err
		}
		if err := os.WriteFile(schemaPath, []byte(text), 0o666); err != nil {
			return types.AgentRun{}, err
		}
	}
	defer RemoveScratch(dir, os.RemoveAll)

	args := CodexArgs(a.agent, schemaPath)
	if opts.ImageFlag {
		args = append(args, codexImageArgs(opts.Images)...)
	}
	args = codexSearchArgs(args, opts.CodexSearch)
	args = append(args, "--output-last-message", lastMessagePath)
	// Codex has no --append-system-prompt; the contract rides in the prompt.
	fullPrompt := prompt
	if opts.SystemPrompt != "" {
		fullPrompt = opts.SystemPrompt + "\n\n---\n\n" + prompt
	}

	// Codex reports tokens, not dollars. The running estimate is what lets a
	// ceiling apply to it at all — but usage arrives when a turn completes,
	// so killing on it is a backstop rather than a meter.
	usage := &CodexUsage{}
	price, hasPrice := PriceFor(a.agent, a.pricing)
	estimate := func() (float64, bool) {
		if usage.Seen() && hasPrice {
			return EstimateCostUsd(usage.Total(), price), true
		}
		return 0, false
	}
	// The killer is its own controller, as in the TypeScript: ctx only
	// forwards to it, and a listener added to an already-aborted signal
	// never fires (ADR 0178), so a budget kill works either way.
	killCtx, kill := context.WithCancel(context.WithoutCancel(ctx))
	defer kill()
	if ctx.Err() == nil {
		stopForward := context.AfterFunc(ctx, kill)
		defer stopForward()
	}
	var budgetKill *BudgetKill

	res, err := RunProcess(killCtx, "codex", args, fullPrompt, RunOptions{
		Cwd:      opts.Cwd,
		Timeout:  a.timeout(),
		OnSpawn:  opts.OnSpawn,
		OnOutput: opts.OnOutput,
		Env:      opts.Env,
		OnLine: func(line string) {
			usage.Add(line)
			spent, ok := estimate()
			if budgetKill == nil && opts.MaxBudgetUsd != nil && ok && spent > *opts.MaxBudgetUsd {
				budgetKill = &BudgetKill{EstimateUsd: spent, BudgetUsd: *opts.MaxBudgetUsd}
				kill()
			}
		},
	})
	if err != nil {
		return types.AgentRun{}, err
	}

	var answerFile *string
	if data, err := os.ReadFile(lastMessagePath); err == nil {
		// No file at all: the outcome falls back to stdout, which carries
		// no evidence of having finished.
		text := decodeUTF8(data)
		answerFile = &text
	}

	// stdout is a JSONL event log under --json; the fallback answer is the
	// last agent message in it, not the log itself.
	stdout := res.Stdout
	if message, found := CodexMessageFromJsonl(res.Stdout); found {
		stdout = message
	}
	outcome := CodexOutcome(CodexOutcomeInput{
		AnswerFile: answerFile,
		Stdout:     stdout,
		Code:       res.Code,
		TimedOut:   res.TimedOut,
		TimeoutMs:  a.agent.TimeoutMs,
		Stderr:     res.Stderr,
		BudgetKill: budgetKill,
	})
	var providerFailure *types.ProviderFailure
	if ctx.Err() == nil && !outcome.BudgetExceeded {
		providerFailure = CodexCause(CodexProviderFailure(res.Stdout, res.Stderr), res.Stderr, res.Code)
	}
	estimated, known := estimate()
	quality := types.CostUnknown
	if known {
		quality = types.CostEstimated
	}
	run := types.AgentRun{
		Text:            outcome.Text,
		Ok:              outcome.OK && providerFailure == nil,
		ProviderFailure: providerFailure,
		// An estimate from token counts and a price table, labelled as such
		// everywhere it is shown. With no usage reported, or no price for
		// the model, it is 0 and unknown — a floor, never a guess.
		CostUsd:     estimated,
		CostQuality: &quality,
		CostKnown:   ptr(quality != types.CostUnknown),
		DurationMs:  msSince(started),
		// `codex exec` reports no per-turn tool activity on stdout.
		ToolEventsSupported: false,
		CommandLine:         ptr(res.CommandLine),
		Pid:                 ptr(res.Pid),
	}
	if outcome.BudgetExceeded {
		run.BudgetExceeded = ptr(true)
	}
	if res.LastOutputAt != "" {
		run.LastOutputAt = ptr(res.LastOutputAt)
	}
	if outcome.Note != "" {
		run.Note = ptr(outcome.Note)
	}
	if providerFailure != nil {
		run.Error = ptr(providerFailure.Message)
	} else if outcome.Error != "" {
		run.Error = ptr(outcome.Error)
	}
	return run, nil
}
