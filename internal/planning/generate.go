// Package planning ports src/plan/replan.ts and the planner helpers of
// src/plan/generate.ts: the read-only planner agent, recovering JSON from a
// model's reply, and replanning a run after a task blocks.
//
// It is not internal/plan because internal/config and internal/state import
// internal/plan, and planning needs both (ADR 0204). G4's plan generation
// (the planner, the interview) belongs here too.
package planning

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/types"
)

// plannerDeniedTools is PLANNER_DENIED_TOOLS: the tools a claude planner is
// never given, because they would let it change the tree.
var plannerDeniedTools = []string{"Edit", "Write", "NotebookEdit", "MultiEdit"}

// PlannerAgent is plannerAgent: a read-only agent that inspects the
// repository and must not modify it. An empty model is the TypeScript's
// absent (or empty) one: no model is set.
func PlannerAgent(model string) config.Agent {
	raw := map[string]any{"provider": "claude"}
	if model != "" {
		raw["model"] = model
	}
	raw["permission_mode"] = "acceptEdits"
	// Enforced by the CLI, not by asking nicely. A planner that edits code has
	// started the work before you have agreed to it.
	raw["disallowed_tools"] = []any{"Edit", "Write", "NotebookEdit", "MultiEdit"}
	raw["max_turns"] = 40
	raw["timeout_ms"] = 15 * 60 * 1000
	return mustAgent(raw)
}

func mustAgent(raw map[string]any) config.Agent {
	agent, issues := config.ParseAgent(raw)
	if len(issues) > 0 {
		// AgentSchema.parse throws; every input here is built to be valid.
		panic("planning: invalid planner agent: " + issues[0].Message)
	}
	return agent
}

// ConfiguredPlannerAgent is configuredPlannerAgent: the planner kalfa.yaml
// asks for, held read-only whatever it says. cfg nil is the TypeScript's
// undefined config; model nil is an omitted --model flag, and a non-nil
// empty model is an explicit empty --model flag.
//
// Without `agents.planner` this is exactly PlannerAgent(model). With it, the
// configured agent is used, model (even an empty one) replaces its model,
// and the write tools are denied: a claude planner gets `acceptEdits` and the
// four edit tools in `disallowed_tools`, a codex planner the `read-only`
// sandbox. bypassPermissions, or a writable sandbox, would let it start the
// work before anyone agreed to it.
func ConfiguredPlannerAgent(cfg *config.Config, model *string) config.Agent {
	if cfg == nil || cfg.Agents.Planner == nil {
		m := ""
		if model != nil {
			m = *model
		}
		return PlannerAgent(m)
	}
	override := *cfg.Agents.Planner
	agent := override
	agent.AllowedTools = cloneStrings(override.AllowedTools)
	agent.Tools = cloneStrings(override.Tools)
	agent.AddDirs = cloneStrings(override.AddDirs)
	// An explicit empty `--model ''` still replaces the configured model: the
	// provider adapters then omit their own --model flag, so the provider's
	// default model is used. Only an omitted flag keeps the configured one.
	if model != nil {
		m := *model
		agent.Model = &m
	} else if override.Model != nil {
		m := *override.Model
		agent.Model = &m
	}
	agent.DisallowedTools = uniqueStrings(append(cloneStrings(override.DisallowedTools), plannerDeniedTools...))
	if override.Provider == "claude" {
		agent.PermissionMode = "acceptEdits"
	} else {
		agent.Sandbox = "read-only"
	}
	return agent
}

func cloneStrings(s []string) []string {
	if s == nil {
		return nil
	}
	return append([]string{}, s...)
}

// uniqueStrings is [...new Set(s)]: first occurrences, in order.
func uniqueStrings(s []string) []string {
	out := make([]string, 0, len(s))
	seen := map[string]bool{}
	for _, v := range s {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// fencedJSON is /```(?:json)?\s*([\s\S]*?)```/. RE2's \s is narrower than
// JavaScript's, which only changes what leading white space the group
// starts with; the candidate is trimmed with JavaScript's trim either way.
var fencedJSON = regexp.MustCompile("```" + `(?:json)?\s*([\s\S]*?)` + "```")

// ExtractJSON is extractJson. Models wrap JSON in prose or fences even when
// told not to. Same recovery ladder as the review parser: strict, then
// fenced, then outermost braces. ok is false where the TypeScript returns
// undefined; a reply that is JSON null is (nil, true).
//
// The value is decoded by encoding/json (objects as map[string]any, numbers
// as float64), the form plan.ParsePlan and ParseRevisionPayload take.
func ExtractJSON(text string) (value any, ok bool) {
	candidates := []string{jsstr.Trim(text)}

	if m := fencedJSON.FindStringSubmatch(text); m != nil && m[1] != "" {
		candidates = append(candidates, jsstr.Trim(m[1]))
	}

	first := strings.Index(text, "{")
	last := strings.LastIndex(text, "}")
	if first != -1 && last > first {
		candidates = append(candidates, text[first:last+1])
	}

	for _, candidate := range candidates {
		var v any
		if err := json.Unmarshal([]byte(candidate), &v); err == nil {
			return v, true
		}
		// Try the next shape.
	}
	return nil, false
}

// PlannerUnavailableMessage is plannerUnavailableMessage: the one line that
// says the planner's provider, not the plan, is the problem.
func PlannerUnavailableMessage(provider string, failure types.ProviderFailure) string {
	return "planner unavailable: " + provider + ": " + failure.Message
}
