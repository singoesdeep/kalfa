package agents

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/process"
	"github.com/singoesdeep/kalfa/internal/types"
)

// invokeCommand runs the agent's command template under the platform's
// shell, as a gate's command is run. The prompt goes in a file the command is
// given the path of, never on the command line (ADR 0341).
func (a *AgentInvoker) invokeCommand(ctx context.Context, prompt string, opts InvokeOptions, started time.Time) (types.AgentRun, error) {
	failed := func(message string) types.AgentRun {
		run := commandRun(started)
		run.Error = &message
		return run
	}
	if a.agent.Command == nil {
		return failed("the command agent has no command"), nil
	}
	if opts.OutputDir == "" {
		return failed("the command agent was given no output directory"), nil
	}
	// Before anything is started: a generator may charge from its first second.
	if ctx.Err() != nil {
		return failed("aborted before the command started"), nil
	}
	// Creating the output directory must not create a missing worktree.
	if opts.Cwd != "" {
		if _, err := os.Stat(opts.Cwd); err != nil {
			return types.AgentRun{}, err
		}
	}
	outputDir := opts.OutputDir
	if !filepath.IsAbs(outputDir) {
		outputDir = filepath.Join(opts.Cwd, outputDir)
	}
	// Absolute, and without a trailing separator.
	outputDir, err := filepath.Abs(outputDir)
	if err != nil {
		return types.AgentRun{}, err
	}
	if err := os.MkdirAll(outputDir, 0o777); err != nil {
		return failed("cannot create the output directory: " + err.Error()), nil
	}

	dir, err := os.MkdirTemp(os.TempDir(), "kalfa-")
	if err != nil {
		return types.AgentRun{}, err
	}
	defer RemoveScratch(dir, os.RemoveAll)
	fullPrompt := prompt
	if opts.SystemPrompt != "" {
		fullPrompt = opts.SystemPrompt + "\n\n---\n\n" + prompt
	}
	promptFile := filepath.Join(dir, "prompt.txt")
	if err := os.WriteFile(promptFile, []byte(fullPrompt), 0o666); err != nil {
		return types.AgentRun{}, err
	}

	quote := quoteForSh
	if runtime.GOOS == "windows" {
		quote = quotePathForCmd
	}
	values := map[string]string{
		"prompt_file": quote(promptFile),
		"output_dir":  quote(outputDir),
		"width":       strconv.Itoa(opts.Width),
		"height":      strconv.Itoa(opts.Height),
	}
	commandLine := config.ExpandCommand(*a.agent.Command, func(name string) string { return values[name] })

	// Stdin is left nil, the null device: a command that reads it sees its
	// end. The kill takes the whole tree, as a gate's does: the generator is
	// the shell's child.
	res, err := runCmd(ctx, process.ShellCommand(commandLine), commandLine, RunOptions{
		Cwd:      opts.Cwd,
		Timeout:  a.timeout(),
		OnSpawn:  opts.OnSpawn,
		OnOutput: opts.OnOutput,
		Env:      opts.Env,
	}, process.KillTreeOptions{Descendants: true, Fallback: true}, true)
	if err != nil {
		return types.AgentRun{}, err
	}

	// A command that exits 0 before the kill lands is still not a success.
	aborted := ctx.Err() != nil
	run := commandRun(started)
	run.Text = res.Stdout
	run.Ok = res.Code != nil && *res.Code == 0 && !res.TimedOut && !aborted
	run.CommandLine = ptr(res.CommandLine)
	run.Pid = ptr(res.Pid)
	if res.LastOutputAt != "" {
		run.LastOutputAt = ptr(res.LastOutputAt)
	}
	if run.Ok {
		return run, nil
	}
	var message string
	switch {
	case res.TimedOut:
		message = "timed out after " + strconv.Itoa(a.agent.TimeoutMs) + "ms"
	case aborted:
		message = "aborted"
	default:
		message = "command exited " + codeText(res.Code)
	}
	if tail := jsstr.SliceFrom(jsstr.Trim(res.Stderr), -2000); tail != "" {
		message += ": " + tail
	}
	run.Error = &message
	return run, nil
}

// commandRun is a command agent's run before its outcome is known. What a
// command spends is never known, so its cost is not a known 0 even when it
// failed.
func commandRun(started time.Time) types.AgentRun {
	return types.AgentRun{
		CostQuality: ptr(types.CostUnknown),
		CostKnown:   ptr(false),
		DurationMs:  msSince(started),
	}
}

// quoteForSh quotes s as one word for /bin/sh.
func quoteForSh(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// quotePathForCmd quotes a path, which on Windows holds no quote, as one
// argument on a cmd.exe command line.
//
// cmd.exe expands %NAME% inside quotes too, and has no escape for it there.
// Each percent sign therefore stands outside the quotes behind a caret:
// cmd.exe then looks for a variable whose name ends in a caret, finds none,
// leaves the text alone and drops the caret. A backslash run before a closing
// quote is doubled, or the program would read an escaped quote.
func quotePathForCmd(path string) string {
	parts := strings.Split(path, "%")
	for i, part := range parts {
		trailing := len(part) - len(strings.TrimRight(part, `\`))
		parts[i] = `"` + part + strings.Repeat(`\`, trailing) + `"`
	}
	return strings.Join(parts, "^%")
}
