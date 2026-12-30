// Package agents ports src/agents: the provider seam every caller drives an
// agent through, and the classification of provider failures
// (src/agents/provider-failure.ts). See ADR 0170.
package agents

import (
	"context"

	"github.com/singoesdeep/kalfa/internal/types"
)

// SpawnInfo is what OnSpawn receives the moment the child exists: the
// command line, so an operator can reproduce it by hand, and the pid.
type SpawnInfo struct {
	CommandLine string
	// Pid is 0 when the pid is absent.
	Pid int
}

// InvokeOptions ports InvokeOptions in src/agents/provider.ts. The
// TypeScript AbortSignal is the ctx argument of Invoke.
type InvokeOptions struct {
	Cwd string
	// Appended after Kalfa's autonomy contract. Empty means absent.
	SystemPrompt string
	// Forces JSON output conforming to this schema: `--output-schema` for
	// codex, `--json-schema` for claude. Nil means absent; a
	// json.RawMessage is passed through as is.
	OutputSchema any
	// The most this one invocation may spend. claude gets it as
	// `--max-budget-usd`; codex is killed once its estimated cost passes it.
	// Nil means no ceiling.
	MaxBudgetUsd *float64
	// Claude Code permission rules to deny, e.g. `Bash(git push:*)`. Passed
	// as `permissions.deny` in a settings file, which holds even under
	// bypassPermissions. claude only; codex has no equivalent.
	DenyCommands []string
	// The command line and pid, the moment the child exists.
	OnSpawn func(SpawnInfo)
	// Raw output as it arrives, for persisting and for `--verbose`. stream
	// is "stdout" or "stderr".
	OnOutput func(stream, chunk string)
	// One tool call the agent made, when the vendor CLI reports them. Only
	// the claude provider can supply these today; see
	// AgentRun.ToolEventsSupported.
	OnToolEvent func(types.ToolEvent)
	// Env is added to Kalfa's own environment for the agent's process: the
	// KALFA_LANES and CPU share of a run with parallel lanes
	// (process.LaneEnv, ADR 0312). Nil inherits the environment unchanged.
	Env []string
	// OutputDir is where a `command` agent puts its files, relative to Cwd
	// unless absolute. It is created before the command starts, and a command
	// agent fails without one. Other providers ignore it.
	OutputDir string
	// Width and Height are the size in pixels a `command` agent is asked for;
	// the command gets them as they are. Other providers ignore them.
	Width, Height int
	// Images are the absolute paths of the images the prompt is about. claude
	// is allowed into the directories of those outside Cwd; codex gets them
	// attached when ImageFlag is set. The prompt has to name them too.
	Images []string
	// ImageFlag is whether the installed codex CLI takes images as arguments
	// (capability.AgentCaps.ImageFlag). Without it codex learns of the images
	// only from the prompt.
	ImageFlag bool
	// CodexSearch turns on codex's web search, by the flag at the place where
	// the installed CLI takes it (capability.AgentCaps.SearchFlag). Other
	// providers ignore it.
	CodexSearch types.CodexSearch
	// ReadDirs are more directories the agent has to read. claude only: codex
	// can read outside Cwd already, and its --add-dir would make them writable.
	ReadDirs []string
}

// Invoker is the seam between Kalfa and an agent CLI. The runner, the
// reviewer and the planner reach a provider only through it.
//
// A test stub is any value implementing Invoker: a struct whose Invoke
// returns a canned types.AgentRun (optionally calling the callbacks in opts
// first) stands in for claude or codex without spawning anything. The real
// subprocess-backed invoker is a separate implementation of the same
// interface.
type Invoker interface {
	// Provider is the provider name, "claude", "codex" or "command".
	Provider() string
	// Label names the agent in reports: "provider:model", or the provider
	// alone when no model is configured.
	Label() string
	// Invoke runs one prompt to completion. Cancelling ctx aborts the run.
	Invoke(ctx context.Context, prompt string, opts InvokeOptions) (types.AgentRun, error)
}
