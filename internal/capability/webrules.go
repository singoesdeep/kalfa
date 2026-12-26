package capability

import (
	"slices"
	"strings"

	"github.com/singoesdeep/kalfa/internal/config"
)

const webFetch = "WebFetch"

// withHostRules is a copy of the agent that shares no slice with it, for a
// claude agent with policy.web_allow and policy.web_deny as WebFetch permission
// rules. The globs are passed through as written. Any other provider has no
// such rules, and its copy is unchanged.
func withHostRules(agent config.Agent, policy config.Policy) config.Agent {
	agent.Tools = slices.Clone(agent.Tools)
	agent.AddDirs = slices.Clone(agent.AddDirs)
	agent.Capabilities = slices.Clone(agent.Capabilities)
	agent.AllowedTools = slices.Clone(agent.AllowedTools)
	agent.DisallowedTools = slices.Clone(agent.DisallowedTools)
	if agent.Provider != "claude" {
		return agent
	}
	agent.AllowedTools = limitWebFetch(agent.AllowedTools, hostRules(policy.WebAllow))
	agent.DisallowedTools = append(agent.DisallowedTools, hostRules(policy.WebDeny)...)
	return agent
}

func hostRules(globs []string) []string {
	var rules []string
	for _, glob := range globs {
		rules = append(rules, webFetch+"(domain:"+glob+")")
	}
	return rules
}

// limitWebFetch is an `allowed_tools` list with every rule that
// allows all of WebFetch replaced by the given rules. No rules is no limit. An
// entry without such a rule is kept as it is written; one with it is split.
func limitWebFetch(allowed, rules []string) []string {
	if len(rules) == 0 {
		return allowed
	}
	isBare := func(rule string) bool {
		name, whole := wholeTool(rule)
		return whole && name == webFetch
	}
	out := slices.Clone(allowed[:0]) // an empty list stays empty, not absent
	for _, entry := range allowed {
		split := splitRules(entry)
		if !slices.ContainsFunc(split, isBare) {
			out = append(out, entry)
			continue
		}
		for _, rule := range split {
			if isBare(rule) {
				out = append(out, rules...)
			} else {
				out = append(out, rule)
			}
		}
	}
	return out
}

// wholeTool is the tool a permission rule names, and whether the rule covers
// every use of it: WebFetch(domain:example.com) does not.
func wholeTool(rule string) (name string, whole bool) {
	name, uses, _ := strings.Cut(rule, "(")
	switch strings.TrimSuffix(uses, ")") {
	case "", "*", "**", "domain:*":
		return name, true
	}
	return name, false
}
