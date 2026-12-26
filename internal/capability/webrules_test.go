package capability

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/plan"
)

func TestWithHostRules(t *testing.T) {
	list := func(entries ...string) []string { return entries }
	for _, tc := range []struct {
		name                    string
		allowed, denied         []string
		webAllow, webDeny       []string
		wantAllowed, wantDenied []string
	}{
		{name: "no lists", allowed: list("Read,WebFetch"), denied: list("Bash"),
			wantAllowed: list("Read,WebFetch"), wantDenied: list("Bash")},
		{name: "nothing to add keeps absent lists absent"},
		{name: "allow replaces in place and in order", allowed: list("WebSearch", "WebFetch", "Read"), webAllow: list("b.com", "*.a.org"),
			wantAllowed: list("WebSearch", "WebFetch(domain:b.com)", "WebFetch(domain:*.a.org)", "Read")},
		{name: "several rules in an entry", allowed: list("Read,WebFetch Edit(a b/**)", "Grep, Glob"), webAllow: list("a.com"),
			wantAllowed: list("Read", "WebFetch(domain:a.com)", "Edit(a b/**)", "Grep, Glob")},
		{name: "WebFetch(*)", allowed: list("WebFetch(*)"), webAllow: list("a.com"), wantAllowed: list("WebFetch(domain:a.com)")},
		{name: "WebFetch(**)", allowed: list("WebFetch(**)"), webAllow: list("a.com"), wantAllowed: list("WebFetch(domain:a.com)")},
		{name: "WebFetch(domain:*)", allowed: list("WebFetch(domain:*)"), webAllow: list("a.com"), wantAllowed: list("WebFetch(domain:a.com)")},
		{name: "a narrower rule is kept", allowed: list("WebFetch(domain:docs.python.org)", "WebFetch"), webAllow: list("a.com"),
			wantAllowed: list("WebFetch(domain:docs.python.org)", "WebFetch(domain:a.com)")},
		{name: "no WebFetch, none added", allowed: list("Read", "WebSearch"), webAllow: list("a.com"), wantAllowed: list("Read", "WebSearch")},
		{name: "no allowed_tools, none added", webAllow: list("a.com")},
		{name: "an empty allowed_tools stays empty", allowed: []string{}, webAllow: list("a.com"), wantAllowed: []string{}},
		{name: "deny is appended", allowed: list("WebFetch"), denied: list("Bash"), webDeny: list("c.com", "*.d.org"),
			wantAllowed: list("WebFetch"), wantDenied: list("Bash", "WebFetch(domain:c.com)", "WebFetch(domain:*.d.org)")},
		{name: "deny without disallowed_tools", webDeny: list("c.com"), wantDenied: list("WebFetch(domain:c.com)")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := config.Policy{WebAllow: tc.webAllow, WebDeny: tc.webDeny}
			got := withHostRules(config.Agent{Provider: "claude", AllowedTools: tc.allowed, DisallowedTools: tc.denied}, policy)
			want := config.Agent{Provider: "claude", AllowedTools: tc.wantAllowed, DisallowedTools: tc.wantDenied}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("got  %+v\nwant %+v", got, want)
			}

			codex := config.Agent{Provider: "codex", AllowedTools: tc.allowed, DisallowedTools: tc.denied}
			if got := withHostRules(codex, policy); !reflect.DeepEqual(got, codex) {
				t.Errorf("codex: got %+v, want %+v", got, codex)
			}
		})
	}
}

func TestWithHostRulesSharesNoSlice(t *testing.T) {
	limits := config.Policy{WebAllow: []string{"a.com"}, WebDeny: []string{"c.com"}}
	for _, tc := range []struct {
		provider string
		policy   config.Policy
	}{{"claude", config.Policy{}}, {"claude", limits}, {"codex", limits}} {
		// Spare capacity is what an append to the original would write into.
		spare := func(entry string) []string { return append(make([]string, 0, 8), entry) }
		agent := config.Agent{Provider: tc.provider, Tools: spare("Read"), AllowedTools: spare("Read"),
			DisallowedTools: spare("Bash"), AddDirs: spare("dir"), Capabilities: spare("web")}
		got := withHostRules(agent, tc.policy)
		for name, pair := range map[string][2][]string{
			"tools":            {agent.Tools, got.Tools},
			"allowed_tools":    {agent.AllowedTools, got.AllowedTools},
			"disallowed_tools": {agent.DisallowedTools, got.DisallowedTools},
			"add_dirs":         {agent.AddDirs, got.AddDirs},
			"capabilities":     {agent.Capabilities, got.Capabilities},
		} {
			if &pair[0][0] == &pair[1][0] || pair[0][:2][1] != "" {
				t.Errorf("%s: %s shares its array with the original", tc.provider, name)
			}
		}
	}
}

// researcherArgv is the argv of the researcher Pick chooses under the two
// lists, and that of the researcher as configured.
func researcherArgv(t *testing.T, researcher m, allow, deny []any) (picked, configured []string) {
	t.Helper()
	policy := m{"web": true}
	if allow != nil {
		policy["web_allow"] = allow
	}
	if deny != nil {
		policy["web_deny"] = deny
	}
	raw := m{"builder": m{"provider": "claude"}, "reviewer": m{"provider": "codex"}, "researcher": researcher}
	cfg, untouched := parsedPolicy(t, raw, policy), parsedPolicy(t, raw, policy)
	choice, err := Pick(cfg, Detect(context.Background(), cfg, healthy), task("T1", plan.KindResearch))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg, untouched) {
		t.Errorf("Pick changed the config: %+v", cfg.Agents.Researcher)
	}
	return agents.ClaudeArgs(choice.Producer, agents.ClaudeArgExtras{}),
		agents.ClaudeArgs(*cfg.Agents.Researcher, agents.ClaudeArgExtras{})
}

// flagValues are the arguments from the flag up to the next one.
func flagValues(argv []string, flag string) []string {
	rest := argv[slices.Index(argv, flag)+1:]
	if end := slices.IndexFunc(rest, func(arg string) bool { return arg[:1] == "-" }); end >= 0 {
		rest = rest[:end]
	}
	return rest
}

func TestTheResearchersArgvHasTheHostRules(t *testing.T) {
	claude := m{"provider": "claude"}
	check := func(t *testing.T, argv []string, flag string, want ...string) {
		t.Helper()
		if got := flagValues(argv, flag); !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", flag, got, want)
		}
	}

	t.Run("both lists", func(t *testing.T) {
		argv, _ := researcherArgv(t, claude, []any{"a.com", "*.b.org"}, []any{"c.com"})
		check(t, argv, "--tools", "WebSearch,WebFetch,Read,Grep,Glob,Write,Edit")
		check(t, argv, "--allowed-tools", "WebSearch", "WebFetch(domain:a.com)", "WebFetch(domain:*.b.org)",
			"Read", "Grep", "Glob", "Write(docs/research/**)", "Edit(docs/research/**)")
		check(t, argv, "--disallowed-tools", "Bash", "PowerShell", "MultiEdit", "NotebookEdit", "WebFetch(domain:c.com)")
	})
	t.Run("no lists", func(t *testing.T) {
		for _, empty := range [][]any{nil, {}} {
			argv, configured := researcherArgv(t, claude, empty, empty)
			if !slices.Equal(argv, configured) {
				t.Errorf("got  %q\nwant %q", argv, configured)
			}
			check(t, argv, "--tools", "WebSearch,WebFetch,Read,Grep,Glob,Write,Edit")
			check(t, argv, "--allowed-tools", config.ClaudeResearcherAllowedTools...)
			check(t, argv, "--disallowed-tools", config.ClaudeResearcherDisallowedTools...)
		}
	})
	t.Run("several rules in an entry", func(t *testing.T) {
		argv, _ := researcherArgv(t, m{"provider": "claude", "allowed_tools": []any{"Read,WebFetch"}}, []any{"a.com"}, nil)
		check(t, argv, "--allowed-tools", "Read", "WebFetch(domain:a.com)")
	})
	// web is judged on the agent as configured: a deny list that covers every
	// host must not read as a researcher without WebFetch.
	t.Run("web_deny of every host", func(t *testing.T) {
		argv, _ := researcherArgv(t, claude, nil, []any{"*"})
		check(t, argv, "--disallowed-tools", "Bash", "PowerShell", "MultiEdit", "NotebookEdit", "WebFetch(domain:*)")
	})
}
