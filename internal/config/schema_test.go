package config

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/singoesdeep/kalfa/internal/validation"
)

// decodeYAML decodes YAML text the way the loader will: yaml.v3 into an any.
func decodeYAML(t *testing.T, text string) any {
	t.Helper()
	var raw any
	if err := yaml.Unmarshal([]byte(text), &raw); err != nil {
		t.Fatalf("yaml: %v", err)
	}
	return raw
}

// decodeJSON decodes a JSON literal into the value Parse takes.
func decodeJSON(t *testing.T, text string) any {
	t.Helper()
	var raw any
	if err := json.Unmarshal([]byte(text), &raw); err != nil {
		t.Fatalf("json: %v", err)
	}
	return raw
}

func mustParse(t *testing.T, raw any) Config {
	t.Helper()
	c, issues := Parse(raw)
	if len(issues) > 0 {
		t.Fatalf("unexpected issues:\n%s", validation.FormatValidationErrors(issues))
	}
	return c
}

// marshal is json.Marshal without HTML escaping, as JSON.stringify writes.
func marshal(t *testing.T, v any) string {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

type goldenIssue struct {
	Path    []string `json:"path"`
	Message string   `json:"message"`
}

func issuesOf(issues []validation.Issue) []goldenIssue {
	out := []goldenIssue{}
	for _, i := range issues {
		path := i.Path
		if path == nil {
			path = []string{}
		}
		out = append(out, goldenIssue{Path: path, Message: i.Message})
	}
	return out
}

// TestSchemaGolden runs every input in testdata/schema.json, whose outputs
// ConfigSchema.safeParse produced: the parsed config byte for byte as
// JSON.stringify wrote it (every default, key order, absent optionals, [] and
// null), or the issues' paths and messages in order. Each input has at most
// one unknown key per object, since Go cannot list several in JavaScript's
// insertion order (ADR 0154).
func TestSchemaGolden(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	var golden struct {
		Cases []struct {
			Name   string          `json:"name"`
			Input  json.RawMessage `json:"input"`
			Config json.RawMessage `json:"config"`
			Issues []goldenIssue   `json:"issues"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &golden); err != nil {
		t.Fatal(err)
	}
	if len(golden.Cases) == 0 {
		t.Fatal("no cases")
	}
	for _, tc := range golden.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			c, issues := Parse(decodeJSON(t, string(tc.Input)))
			if tc.Config != nil {
				if len(issues) > 0 {
					t.Fatalf("unexpected issues:\n%s", validation.FormatValidationErrors(issues))
				}
				var want bytes.Buffer
				if err := json.Compact(&want, tc.Config); err != nil {
					t.Fatal(err)
				}
				if got := marshal(t, c); got != want.String() {
					t.Fatalf("config\n got: %s\nwant: %s", got, want.String())
				}
				return
			}
			if got := issuesOf(issues); !reflect.DeepEqual(got, tc.Issues) {
				t.Fatalf("issues\n got: %+v\nwant: %+v", got, tc.Issues)
			}
			if !reflect.DeepEqual(c, Config{}) {
				t.Fatalf("a failed parse returned a config: %+v", c)
			}
		})
	}
}

func expectIssues(t *testing.T, raw any, want ...goldenIssue) {
	t.Helper()
	_, issues := Parse(raw)
	if got := issuesOf(issues); !reflect.DeepEqual(got, want) {
		t.Fatalf("issues\n got: %+v\nwant: %+v", got, want)
	}
}

func issue(message string, path ...string) goldenIssue {
	if path == nil {
		path = []string{}
	}
	return goldenIssue{Path: path, Message: message}
}

// TestSchemaYAMLValues covers what only YAML can say: integers decoded as
// int, .inf and .nan, and integer-like keys. Expected issues are zod's for
// the same values (Infinity, -Infinity, NaN), printed with npx tsx.
func TestSchemaYAMLValues(t *testing.T) {
	head := "agents:\n  builder:\n    provider: claude\n"
	t.Run("YAML integers are numbers", func(t *testing.T) {
		c := mustParse(t, decodeYAML(t, head+"policy:\n  review: false\n  max_attempts: 5\n  max_run_cost_usd: 7\n"))
		if c.Policy.MaxAttempts != 5 || *c.Policy.MaxRunCostUsd != 7 {
			t.Fatalf("got %+v", c.Policy)
		}
	})
	t.Run("an integral float passes int()", func(t *testing.T) {
		c := mustParse(t, decodeYAML(t, head+"policy:\n  review: false\n  max_attempts: 4.0\n"))
		if c.Policy.MaxAttempts != 4 {
			t.Fatalf("got %d", c.Policy.MaxAttempts)
		}
	})
	t.Run("infinity is not finite", func(t *testing.T) {
		expectIssues(t, decodeYAML(t, head+"policy:\n  review: false\n  provider_wait_minutes: .inf\n"),
			issue("Number must be finite", "policy", "provider_wait_minutes"))
	})
	t.Run("NaN is not a number", func(t *testing.T) {
		expectIssues(t, decodeYAML(t, head+"policy:\n  review: false\nautopilot:\n  max_rounds: .nan\n"),
			issue("Expected number, received nan", "autopilot", "max_rounds"))
	})
	t.Run("negative infinity fails finite and nonnegative", func(t *testing.T) {
		expectIssues(t, decodeYAML(t, head+"policy:\n  review: false\nautopilot:\n  max_cost_usd: -.inf\n"),
			issue("Number must be finite", "autopilot", "max_cost_usd"),
			issue("Number must be greater than or equal to 0", "autopilot", "max_cost_usd"))
	})
	t.Run("an infinite parallel is not an integer, and the refinement prints Infinity", func(t *testing.T) {
		expectIssues(t, decodeYAML(t, head+"policy:\n  review: false\n  parallel: .inf\nisolation:\n  mode: none\n"),
			issue("Expected integer, received float", "policy", "parallel"),
			issue("policy.parallel: Infinity needs isolation.mode: worktree — every running task gets a worktree of its own, and in place there is only your checkout. Set parallel: 1 or mode: worktree"))
	})
	t.Run("unknown keys list integer-like keys first", func(t *testing.T) {
		// zod lists '2', '10', 'b', 'a' (insertion order after the integer
		// keys); a Go map has lost that order, so the rest are sorted (ADR 0154).
		expectIssues(t, decodeYAML(t, head+"policy:\n  review: false\nb: 1\n2: 1\na: 1\n10: 1\n"),
			issue("Unrecognized key(s) in object: '2', '10', 'a', 'b'"))
	})
	t.Run("an empty YAML document is null", func(t *testing.T) {
		expectIssues(t, decodeYAML(t, ""), issue("Expected object, received null"))
	})
	t.Run("an explicit null for a defaulted field is an error, not the default", func(t *testing.T) {
		expectIssues(t, decodeYAML(t, head+"policy:\n  review: false\n  branch:\n"),
			issue("Expected string, received null", "policy", "branch"))
	})
	t.Run("a null for a nullable field is null", func(t *testing.T) {
		c := mustParse(t, decodeYAML(t, head+"policy:\n  review: false\nisolation:\n  dir: null\nautopilot:\n  max_cost_usd: ~\n"))
		if c.Isolation.Dir != nil || c.Autopilot.MaxCostUsd != nil {
			t.Fatalf("got %+v %+v", c.Isolation, c.Autopilot)
		}
	})
}

// TestRepositoryConfig parses the repository's own kalfa.yaml.
func TestRepositoryConfig(t *testing.T) {
	text, err := os.ReadFile(filepath.Join("..", "..", "kalfa.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	c := mustParse(t, decodeYAML(t, string(text)))
	if c.Policy.Parallel != 1 {
		t.Errorf("parallel = %d, want 1", c.Policy.Parallel)
	}
	// The ceiling is an operating choice that changes with the work (200,
	// then 300 for the 19-task G5 plan), so only its presence is pinned.
	if c.Policy.MaxRunCostUsd == nil || *c.Policy.MaxRunCostUsd <= 0 {
		t.Errorf("max_run_cost_usd = %v, want a positive ceiling", c.Policy.MaxRunCostUsd)
	}
	if c.Policy.OnReviewChurn != "land" {
		t.Errorf("on_review_churn = %q, want land", c.Policy.OnReviewChurn)
	}
	if c.Agents.Reviewer == nil || c.Agents.Reviewer.Provider != "claude" {
		t.Errorf("reviewer = %+v", c.Agents.Reviewer)
	}
	if len(c.Gates) == 0 || c.Gates[0].Name != "gofmt" || !c.Gates[0].Required {
		t.Errorf("gates = %+v", c.Gates)
	}
}

// Ported it(...) cases. Only their schema-level assertions apply here; where
// a case also exercises code another package will own (the loader, claude
// arguments, priceFor), a comment says which part is left for it.

// tests/gc.test.ts, describe('isolation.gc').
func TestIsolationGC(t *testing.T) {
	t.Run("is optional: the repository kalfa.yaml and a config without it load, and absent means no auto collection", func(t *testing.T) {
		// loadConfig is not ported yet (a later task writes the loader), so
		// the files are decoded with yaml.v3 here, as the loader will.
		text, err := os.ReadFile(filepath.Join("..", "..", "kalfa.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		own := mustParse(t, decodeYAML(t, string(text)))
		if own.Isolation.GC != nil && own.Isolation.GC.Auto {
			t.Fatal("the repository config collects automatically")
		}

		minimal := "agents:\n  builder:\n    provider: claude\npolicy:\n  review: false\n"
		loaded := mustParse(t, decodeYAML(t, minimal))
		if loaded.Isolation.GC != nil {
			t.Fatalf("gc = %+v, want absent", loaded.Isolation.GC)
		}

		gc, issues := ParseIsolation(map[string]any{"gc": map[string]any{}})
		if len(issues) > 0 || marshal(t, gc.GC) != `{"auto":false}` {
			t.Fatalf("gc {} = %s %v", marshal(t, gc.GC), issues)
		}
		full, issues := ParseIsolation(map[string]any{"gc": map[string]any{"keep": 0, "older_than_days": 1.5, "artifacts": true, "auto": true}})
		if len(issues) > 0 || marshal(t, full.GC) != `{"keep":0,"older_than_days":1.5,"artifacts":true,"auto":true}` {
			t.Fatalf("gc = %s %v", marshal(t, full.GC), issues)
		}
		for _, bad := range []map[string]any{{"keep": 1.5}, {"keep": -1}, {"older_than_days": -1}, {"kep": 1}} {
			if _, issues := ParseIsolation(map[string]any{"gc": bad}); len(issues) == 0 {
				t.Errorf("gc %v parsed", bad)
			}
		}
	})
}

// tests/followup.test.ts.
func TestFollowupPolicy(t *testing.T) {
	t.Run("defaults policy.max_followup_rounds to 3", func(t *testing.T) {
		p, _ := ParsePolicy(map[string]any{})
		if p.MaxFollowupRounds != 3 {
			t.Fatalf("got %d", p.MaxFollowupRounds)
		}
		p, _ = ParsePolicy(map[string]any{"max_followup_rounds": 5})
		if p.MaxFollowupRounds != 5 {
			t.Fatalf("got %d", p.MaxFollowupRounds)
		}
		if _, issues := ParsePolicy(map[string]any{"max_followup_rounds": 0}); len(issues) == 0 {
			t.Fatal("max_followup_rounds: 0 parsed")
		}
	})
}

// tests/claude-args.test.ts, describe('a claude reviewer is read-only by
// default'). The claudeArgs halves belong to internal/agents.
func TestClaudeReviewerDefaults(t *testing.T) {
	reviewerOf := func(t *testing.T, raw map[string]any) Agent {
		t.Helper()
		c := mustParse(t, map[string]any{"agents": map[string]any{"builder": map[string]any{"provider": "claude"}, "reviewer": raw}})
		return *c.Agents.Reviewer
	}

	t.Run("gets the read-only tools and dontAsk when it names none", func(t *testing.T) {
		r := reviewerOf(t, map[string]any{"provider": "claude", "model": "opus"})
		if r.PermissionMode != "dontAsk" {
			t.Fatalf("permission_mode = %q", r.PermissionMode)
		}
		if !reflect.DeepEqual(r.DisallowedTools, []string{"Edit", "Write", "MultiEdit", "NotebookEdit"}) {
			t.Fatalf("disallowed_tools = %v", r.DisallowedTools)
		}
		if !slices.Contains(r.AllowedTools, "Bash(git diff:*)") || slices.Contains(r.AllowedTools, "Bash") {
			t.Fatalf("allowed_tools = %v", r.AllowedTools)
		}
	})

	t.Run("is offered only the read-only built-ins, and no MCP servers", func(t *testing.T) {
		r := reviewerOf(t, map[string]any{"provider": "claude"})
		if !reflect.DeepEqual(r.Tools, []string{"Read", "Grep", "Glob", "Bash"}) {
			t.Fatalf("tools = %v", r.Tools)
		}
		if r.StrictMCPConfig == nil || !*r.StrictMCPConfig {
			t.Fatalf("strict_mcp_config = %v", r.StrictMCPConfig)
		}
	})

	t.Run("never narrows the builder's tools, but keeps its MCP servers off", func(t *testing.T) {
		c := mustParse(t, map[string]any{"agents": map[string]any{"builder": map[string]any{"provider": "claude"}}, "policy": map[string]any{"review": false}})
		if c.Agents.Builder.Tools != nil || c.Agents.Builder.PermissionMode != "bypassPermissions" {
			t.Fatalf("builder = %+v", c.Agents.Builder)
		}
		if c.Agents.Builder.StrictMCPConfig == nil || !*c.Agents.Builder.StrictMCPConfig {
			t.Fatalf("builder strict_mcp_config = %v", c.Agents.Builder.StrictMCPConfig)
		}
	})

	t.Run("keeps a builder's explicit strict_mcp_config: false", func(t *testing.T) {
		c := mustParse(t, map[string]any{"agents": map[string]any{"builder": map[string]any{"provider": "claude", "strict_mcp_config": false}}, "policy": map[string]any{"review": false}})
		if c.Agents.Builder.StrictMCPConfig == nil || *c.Agents.Builder.StrictMCPConfig {
			t.Fatalf("builder strict_mcp_config = %v", c.Agents.Builder.StrictMCPConfig)
		}
	})

	t.Run("leaves a codex builder alone", func(t *testing.T) {
		c := mustParse(t, map[string]any{"agents": map[string]any{"builder": map[string]any{"provider": "codex"}}, "policy": map[string]any{"review": false}})
		if c.Agents.Builder.StrictMCPConfig != nil {
			t.Fatalf("builder strict_mcp_config = %v", *c.Agents.Builder.StrictMCPConfig)
		}
	})

	t.Run("never overrides a choice the config made", func(t *testing.T) {
		r := reviewerOf(t, map[string]any{"provider": "claude", "permission_mode": "acceptEdits", "disallowed_tools": []any{"Edit"}})
		if r.PermissionMode != "acceptEdits" {
			t.Fatalf("permission_mode = %q", r.PermissionMode)
		}
		if !reflect.DeepEqual(r.DisallowedTools, []string{"Edit"}) {
			t.Fatalf("disallowed_tools = %v", r.DisallowedTools)
		}
		if r.AllowedTools != nil {
			t.Fatalf("allowed_tools = %v", r.AllowedTools)
		}
	})

	t.Run("leaves a codex reviewer and the builder alone", func(t *testing.T) {
		c := mustParse(t, map[string]any{"agents": map[string]any{"builder": map[string]any{"provider": "claude"}, "reviewer": map[string]any{"provider": "codex"}}})
		if c.Agents.Reviewer.AllowedTools != nil {
			t.Fatalf("reviewer allowed_tools = %v", c.Agents.Reviewer.AllowedTools)
		}
		if c.Agents.Builder.PermissionMode != "bypassPermissions" {
			t.Fatalf("builder permission_mode = %q", c.Agents.Builder.PermissionMode)
		}
		if c.Agents.Builder.DisallowedTools != nil {
			t.Fatalf("builder disallowed_tools = %v", c.Agents.Builder.DisallowedTools)
		}
	})
}

// TestApplyReviewerDefaults covers the function on its own.
func TestApplyReviewerDefaults(t *testing.T) {
	t.Run("returns anything but a claude object unchanged", func(t *testing.T) {
		for _, raw := range []any{nil, false, 0, "claude", []any{"x"}, map[string]any{"provider": "codex"}, map[string]any{}} {
			if got := ApplyReviewerDefaults(raw); !reflect.DeepEqual(got, raw) {
				t.Errorf("%v became %v", raw, got)
			}
		}
	})
	t.Run("a key given as null counts as given", func(t *testing.T) {
		got := ApplyReviewerDefaults(map[string]any{"provider": "claude", "permission_mode": nil, "tools": nil}).(map[string]any)
		want := map[string]any{"provider": "claude", "permission_mode": nil, "tools": nil, "strict_mcp_config": true}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("fills every default and leaves its input alone", func(t *testing.T) {
		in := map[string]any{"provider": "claude"}
		got := ApplyReviewerDefaults(in).(map[string]any)
		if len(in) != 1 {
			t.Fatalf("input changed: %v", in)
		}
		want := map[string]any{
			"provider":          "claude",
			"permission_mode":   "dontAsk",
			"strict_mcp_config": true,
			"tools":             toAny(ClaudeReviewerTools),
			"allowed_tools":     toAny(ClaudeReviewerAllowedTools),
			"disallowed_tools":  toAny(ClaudeReviewerDisallowedTools),
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v", got)
		}
	})
}

// tests/claude-args.test.ts, describe('deny settings'). denySettings belongs
// to internal/agents.
func TestDenySettings(t *testing.T) {
	builderOnly := func(policy map[string]any) any {
		return map[string]any{"agents": map[string]any{"builder": map[string]any{"provider": "claude"}}, "policy": policy}
	}

	t.Run("defaults to the irreversible commands and can be switched off", func(t *testing.T) {
		on := mustParse(t, builderOnly(map[string]any{"review": false}))
		if !reflect.DeepEqual(on.Policy.DenyCommands, DefaultDenyCommands) {
			t.Fatalf("deny_commands = %v", on.Policy.DenyCommands)
		}
		for _, rule := range []string{"Bash(git push:*)", "Bash(git push)", "Bash(git reset --hard:*)", "Bash(rm -rf:*)", "Bash(npm publish:*)"} {
			if !slices.Contains(on.Policy.DenyCommands, rule) {
				t.Errorf("missing %s", rule)
			}
		}
		off := mustParse(t, builderOnly(map[string]any{"review": false, "deny_commands": []any{}}))
		if off.Policy.DenyCommands == nil || len(off.Policy.DenyCommands) != 0 {
			t.Fatalf("deny_commands = %v", off.Policy.DenyCommands)
		}
	})

	t.Run("denies every git and publish command through PowerShell too", func(t *testing.T) {
		for _, rule := range DefaultDenyCommands {
			if !strings.HasPrefix(rule, "Bash(") || rule == "Bash(rm -rf:*)" {
				continue
			}
			if ps := "PowerShell(" + strings.TrimPrefix(rule, "Bash("); !slices.Contains(DefaultDenyCommands, ps) {
				t.Errorf("missing %s", ps)
			}
		}
	})
}

// tests/reviewer-setup.test.ts, describe('config: pricing and ceilings').
func TestPricingAndCeilings(t *testing.T) {
	t.Run("accepts a pricing table and a task ceiling", func(t *testing.T) {
		c := mustParse(t, map[string]any{
			"agents":  map[string]any{"builder": map[string]any{"provider": "claude"}},
			"policy":  map[string]any{"review": false, "max_task_cost_usd": 2, "max_run_cost_usd": 10},
			"pricing": map[string]any{"gpt-5": map[string]any{"input_per_mtok": 1, "output_per_mtok": 4}},
		})
		if *c.Policy.MaxTaskCostUsd != 2 {
			t.Fatalf("max_task_cost_usd = %v", *c.Policy.MaxTaskCostUsd)
		}
		if c.Pricing["gpt-5"].OutputPerMtok != 4 {
			t.Fatalf("pricing = %+v", c.Pricing)
		}
	})

	t.Run("rejects a price row with a typo rather than ignoring it", func(t *testing.T) {
		expectIssues(t, map[string]any{
			"agents":  map[string]any{"builder": map[string]any{"provider": "claude"}},
			"policy":  map[string]any{"review": false},
			"pricing": map[string]any{"codex": map[string]any{"input_per_mtok": 1, "ouptut_per_mtok": 4}},
		},
			issue("Required", "pricing", "codex", "output_per_mtok"),
			issue("Unrecognized key(s) in object: 'ouptut_per_mtok'", "pricing", "codex"))
	})
}

// TestDefaultPricing pins DEFAULT_PRICING. tests/codex-cost.test.ts reaches
// it through priceFor, which internal/agents will port; the table itself is
// checked here.
func TestDefaultPricing(t *testing.T) {
	got := marshal(t, DefaultPricing)
	want := `{"codex":{"input_per_mtok":1.25,"cached_input_per_mtok":0.125,"output_per_mtok":10},` +
		`"gpt-5":{"input_per_mtok":1.25,"cached_input_per_mtok":0.125,"output_per_mtok":10},` +
		`"gpt-5-codex":{"input_per_mtok":1.25,"cached_input_per_mtok":0.125,"output_per_mtok":10},` +
		`"gpt-5-mini":{"input_per_mtok":0.25,"cached_input_per_mtok":0.025,"output_per_mtok":2}}`
	if got != want {
		t.Fatalf("got %s", got)
	}
	for key, price := range DefaultPricing {
		if _, issues := ParsePrice(decodeJSON(t, marshal(t, price))); len(issues) > 0 {
			t.Errorf("%s does not parse: %v", key, issues)
		}
	}
}

// TestConstants pins the remaining exported constants against
// src/config/schema.ts and src/gates/protected.ts.
func TestConstants(t *testing.T) {
	if want := []string{"**/*.test.*", "**/*.spec.*", "**/test/**", "**/tests/**", "**/__tests__/**", "**/check.*", "**/conftest.py"}; !reflect.DeepEqual(DefaultProtectedPaths, want) {
		t.Errorf("DefaultProtectedPaths = %v", DefaultProtectedPaths)
	}
	if len(DefaultDenyCommands) != 23 || DefaultDenyCommands[11] != "Bash(rm -rf:*)" || DefaultDenyCommands[12] != "PowerShell(git push)" {
		t.Errorf("DefaultDenyCommands = %v", DefaultDenyCommands)
	}
	if DefaultFollowupMaxFindingsPerTask != 6 {
		t.Errorf("DefaultFollowupMaxFindingsPerTask = %d", DefaultFollowupMaxFindingsPerTask)
	}
	if !reflect.DeepEqual(SeverityRank, map[string]int{"minor": 1, "major": 2, "blocker": 3}) {
		t.Errorf("SeverityRank = %v", SeverityRank)
	}
}

// Not ported, because nothing in them is schema-level: tests/ceiling.test.ts and
// tests/planner-config.test.ts call ConfigSchema.parse only to build fixtures
// for the runner, configuredPlannerAgent and replanAgent. A config with a
// planner is pinned in testdata/schema.json ("every default with reviewer and
// planner", "a bad planner sandbox"). The other cases in
// tests/reviewer-setup.test.ts (kalfa init, the same-vendor warning, doctor)
// belong to the init command (ADR 0155), internal/review and internal/doctor.
//
// tests/gates.test.ts and tests/notify.test.ts call GateSchema.parse and
// NotifySchema.parse only to build fixtures for runGates and the notify
// hook; their cases belong to internal/gates and internal/notify. The
// defaults those fixtures rely on are checked here.
func TestGateAndNotifyDefaults(t *testing.T) {
	g, issues := ParseGate(map[string]any{"name": "g", "run": "echo hi"})
	if len(issues) > 0 || marshal(t, g) != `{"name":"g","run":"echo hi","required":true,"timeout_ms":600000,"max_output_chars":6000}` {
		t.Fatalf("gate = %s %v", marshal(t, g), issues)
	}
	n, issues := ParseNotify(map[string]any{"command": "node hook.js"})
	if len(issues) > 0 || marshal(t, n) != `{"command":"node hook.js","on":["completed","blocked","failed"],"timeout_ms":30000}` {
		t.Fatalf("notify = %s %v", marshal(t, n), issues)
	}
	a, issues := ParseAgent(map[string]any{"provider": "codex", "timeout_ms": 45000})
	if len(issues) > 0 || a.TimeoutMs != 45000 || a.Sandbox != "workspace-write" {
		t.Fatalf("agent = %+v %v", a, issues)
	}
}

// tests/parallel.test.ts, describe('parallel: config').
func TestParallelConfig(t *testing.T) {
	parse := func(policy map[string]any) (Config, []validation.Issue) {
		p := map[string]any{"review": false}
		for k, v := range policy {
			p[k] = v
		}
		return Parse(map[string]any{"agents": map[string]any{"builder": map[string]any{"provider": "claude"}}, "policy": p})
	}

	t.Run("defaults to one at a time", func(t *testing.T) {
		c, _ := parse(map[string]any{})
		if c.Policy.Parallel != 1 {
			t.Fatalf("parallel = %d", c.Policy.Parallel)
		}
	})

	t.Run("rejects parallel > 1 without worktrees, and without a commit per task", func(t *testing.T) {
		_, issues := Parse(map[string]any{
			"agents":    map[string]any{"builder": map[string]any{"provider": "claude"}},
			"policy":    map[string]any{"review": false, "parallel": 2},
			"isolation": map[string]any{"mode": "none"},
		})
		if !strings.Contains(validation.FormatValidationErrors(issues), "parallel: 2 needs isolation.mode: worktree") {
			t.Fatalf("issues = %v", issues)
		}
		_, issues = parse(map[string]any{"parallel": 2, "commit_per_task": false})
		if !strings.Contains(validation.FormatValidationErrors(issues), "needs policy.commit_per_task: true") {
			t.Fatalf("issues = %v", issues)
		}
		if _, issues := parse(map[string]any{"parallel": 0}); len(issues) == 0 {
			t.Fatal("parallel: 0 parsed")
		}
		if c, _ := parse(map[string]any{"parallel": 3}); c.Policy.Parallel != 3 {
			t.Fatalf("parallel = %d", c.Policy.Parallel)
		}
	})
}

// tests/worktree.test.ts, describe('worktree: config and doctor').
func TestWorktreeConfig(t *testing.T) {
	config := func(over map[string]any) (Config, []validation.Issue) {
		raw := map[string]any{
			"agents": map[string]any{"builder": map[string]any{"provider": "claude"}},
			"gates":  []any{},
			"policy": map[string]any{"review": false},
		}
		for k, v := range over {
			raw[k] = v
		}
		return Parse(raw)
	}

	t.Run("is the default", func(t *testing.T) {
		c, _ := config(nil)
		if c.Isolation.Mode != "worktree" || c.Isolation.Dir != nil || len(c.Isolation.Setup) != 0 || !c.Isolation.Keep {
			t.Fatalf("isolation = %+v", c.Isolation)
		}
	})

	t.Run("rejects use_current_branch in worktree mode instead of failing at 3am", func(t *testing.T) {
		_, issues := config(map[string]any{"policy": map[string]any{"review": false, "use_current_branch": true}})
		if !strings.Contains(validation.FormatValidationErrors(issues), "use_current_branch needs isolation.mode: none") {
			t.Fatalf("issues = %v", issues)
		}
		_, issues = config(map[string]any{"policy": map[string]any{"review": false, "use_current_branch": true}, "isolation": map[string]any{"mode": "none"}})
		if len(issues) > 0 {
			t.Fatalf("issues = %v", issues)
		}
	})
}

// TestRegExpGolden checks CheckRegExp against testdata/regexp.json, what
// `new RegExp(pattern, 'g')` said for each pattern on the Node named in the
// file: the same verdict, and the same message.
func TestRegExpGolden(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "regexp.json"))
	if err != nil {
		t.Fatal(err)
	}
	var golden struct {
		Cases []struct {
			Pattern string  `json:"pattern"`
			Error   *string `json:"error"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &golden); err != nil {
		t.Fatal(err)
	}
	if len(golden.Cases) == 0 {
		t.Fatal("no cases")
	}
	for _, tc := range golden.Cases {
		err := CheckRegExp(tc.Pattern)
		switch {
		case tc.Error == nil && err != nil:
			t.Errorf("%q: V8 accepts it, got %q", tc.Pattern, err)
		case tc.Error != nil && err == nil:
			t.Errorf("%q: V8 says %q, got nil", tc.Pattern, *tc.Error)
		case tc.Error != nil && err.Error() != *tc.Error:
			t.Errorf("%q:\n got %q\nwant %q", tc.Pattern, err, *tc.Error)
		}
	}
}

func TestInvalidPatterns(t *testing.T) {
	got := InvalidPatterns([]string{"ok", "(", `\d+`, "[z-a]"})
	if !reflect.DeepEqual(got, []string{"(", "[z-a]"}) {
		t.Fatalf("got %v", got)
	}
}

// policy.gate_slots and a gate's heavy (ADR 0312): optional, and a config
// without them parses to exactly what it did before they existed.
func TestGateSlotsConfig(t *testing.T) {
	base := func(policy map[string]any, gate map[string]any) map[string]any {
		p := map[string]any{"review": false}
		for k, v := range policy {
			p[k] = v
		}
		g := map[string]any{"name": "test", "run": "go test ./..."}
		for k, v := range gate {
			g[k] = v
		}
		return map[string]any{
			"agents": map[string]any{"builder": map[string]any{"provider": "claude"}},
			"gates":  []any{g},
			"policy": p,
		}
	}

	t.Run("absent keys keep the old parse and default to one slot, every gate heavy", func(t *testing.T) {
		c := mustParse(t, base(nil, nil))
		if c.Policy.GateSlots != nil || c.Gates[0].Heavy != nil {
			t.Fatalf("absent keys parsed to %v, %v", c.Policy.GateSlots, c.Gates[0].Heavy)
		}
		if c.Policy.Slots() != 1 || !c.Gates[0].IsHeavy() {
			t.Fatalf("slots %d heavy %v", c.Policy.Slots(), c.Gates[0].IsHeavy())
		}
		text := marshal(t, c)
		if strings.Contains(text, "gate_slots") || strings.Contains(text, "heavy") {
			t.Fatalf("the parsed config grew keys it was not given: %s", text)
		}
		// A gate built in code, like the setup commands, is heavy too.
		if !(Gate{}).IsHeavy() || (Policy{}).Slots() != 1 {
			t.Fatal("zero values are not the defaults")
		}
	})

	t.Run("parses both keys", func(t *testing.T) {
		c := mustParse(t, base(map[string]any{"gate_slots": 2}, map[string]any{"heavy": false}))
		if c.Policy.Slots() != 2 || c.Gates[0].IsHeavy() {
			t.Fatalf("slots %d heavy %v", c.Policy.Slots(), c.Gates[0].IsHeavy())
		}
		c = mustParse(t, base(nil, map[string]any{"heavy": true}))
		if !c.Gates[0].IsHeavy() {
			t.Fatal("heavy: true parsed as light")
		}
	})

	t.Run("rejects a gate_slots below 1 or not an integer, and a heavy that is not a boolean", func(t *testing.T) {
		for _, bad := range []any{0, -1, 1.5, "2"} {
			if _, issues := Parse(base(map[string]any{"gate_slots": bad}, nil)); len(issues) == 0 {
				t.Fatalf("gate_slots: %v parsed", bad)
			}
		}
		if _, issues := Parse(base(nil, map[string]any{"heavy": "yes"})); len(issues) == 0 {
			t.Fatal("heavy: \"yes\" parsed")
		}
	})
}

// A gate's outputs, max_output_files and max_output_mb: optional, and a gate
// without them parses to exactly what it did before they existed.
func TestGateOutputsConfig(t *testing.T) {
	base := func(gate map[string]any) map[string]any {
		g := map[string]any{"name": "shots", "run": "npm run shots"}
		for k, v := range gate {
			g[k] = v
		}
		return map[string]any{
			"agents": map[string]any{"builder": map[string]any{"provider": "claude"}},
			"gates":  []any{g},
			"policy": map[string]any{"review": false},
		}
	}
	const plain = `{"name":"shots","run":"npm run shots","required":true,"timeout_ms":600000,"max_output_chars":6000}`

	t.Run("absent keys keep the old JSON and default to 50 files and 20 MB", func(t *testing.T) {
		g := mustParse(t, base(nil)).Gates[0]
		if g.Outputs != nil || g.MaxOutputFiles != nil || g.MaxOutputMB != nil {
			t.Fatalf("absent keys parsed to %+v", g)
		}
		if got := marshal(t, g); got != plain {
			t.Fatalf("got %s", got)
		}
		if g.OutputFileCap() != 50 || g.OutputByteCap() != 20971520 {
			t.Fatalf("caps %d files, %d bytes", g.OutputFileCap(), g.OutputByteCap())
		}
	})

	t.Run("parses all three keys", func(t *testing.T) {
		g := mustParse(t, base(map[string]any{
			"outputs": []any{".kalfa-shots/**/*.png"}, "max_output_files": 3, "max_output_mb": 1,
		})).Gates[0]
		if !reflect.DeepEqual(g.Outputs, []string{".kalfa-shots/**/*.png"}) || g.OutputFileCap() != 3 || g.OutputByteCap() != 1048576 {
			t.Fatalf("outputs %v, caps %d files, %d bytes", g.Outputs, g.OutputFileCap(), g.OutputByteCap())
		}
		want := strings.TrimSuffix(plain, "}") + `,"outputs":[".kalfa-shots/**/*.png"],"max_output_files":3,"max_output_mb":1}`
		if got := marshal(t, g); got != want {
			t.Fatalf("got %s", got)
		}
	})

	t.Run("an empty list means no outputs", func(t *testing.T) {
		g := mustParse(t, base(map[string]any{"outputs": []any{}})).Gates[0]
		if len(g.Outputs) != 0 || marshal(t, g) != plain {
			t.Fatalf("got %s", marshal(t, g))
		}
	})

	t.Run("accepts relative globs with wildcards anywhere", func(t *testing.T) {
		globs := []any{"**/*.png", "*", "a/b.png", "./out/*", "a..b/*.png", ".../x", "shots/c:1.png"}
		if g := mustParse(t, base(map[string]any{"outputs": globs})).Gates[0]; len(g.Outputs) != len(globs) {
			t.Fatalf("outputs = %v", g.Outputs)
		}
	})

	t.Run("rejects a glob that leaves the worktree or is not slash-separated", func(t *testing.T) {
		for _, glob := range []string{"/abs/*.png", "C:/x/*.png", "c:x.png", "a/../b.png", "../b.png", "a/..", "..", `shots\*.png`} {
			expectIssues(t, base(map[string]any{"outputs": []any{"ok/*.png", glob}}),
				issue("gate `shots`: outputs glob `"+glob+"` must be relative to the worktree, with forward slashes and no `..`"))
		}
	})

	t.Run("rejects bad caps, a non-array outputs and an empty glob", func(t *testing.T) {
		for _, key := range []string{"max_output_files", "max_output_mb"} {
			for _, bad := range []any{0, -1, 1.5, "2"} {
				_, issues := Parse(base(map[string]any{key: bad}))
				if len(issues) != 1 || !reflect.DeepEqual(issues[0].Path, []string{"gates", "0", key}) {
					t.Errorf("%s: %v gave %v", key, bad, issues)
				}
			}
		}
		expectIssues(t, base(map[string]any{"outputs": "*.png"}),
			issue("Expected array, received string", "gates", "0", "outputs"))
		expectIssues(t, base(map[string]any{"outputs": []any{""}}),
			issue("String must contain at least 1 character(s)", "gates", "0", "outputs", "0"))
	})
}

// A gate's serve block: optional, and a gate without it parses to exactly
// what it did before it existed.
func TestGateServeConfig(t *testing.T) {
	const run, readyURL = "npm run dev -- --port {port}", "http://127.0.0.1:{port}/"
	base := func(gate map[string]any) map[string]any {
		g := map[string]any{"name": "shots", "run": "npm run shots"}
		for k, v := range gate {
			g[k] = v
		}
		return map[string]any{
			"agents": map[string]any{"builder": map[string]any{"provider": "claude"}},
			"gates":  []any{g},
			"policy": map[string]any{"review": false},
		}
	}
	// serve is a gate with a valid serve block, changed by over; a nil value
	// removes the key.
	serve := func(over map[string]any) map[string]any {
		s := map[string]any{"run": run, "ready_url": readyURL}
		for k, v := range over {
			if v == nil {
				delete(s, k)
			} else {
				s[k] = v
			}
		}
		return base(map[string]any{"serve": s})
	}
	const plain = `{"name":"shots","run":"npm run shots","required":true,"timeout_ms":600000,"max_output_chars":6000}`

	t.Run("an absent serve is nil and keeps the old JSON", func(t *testing.T) {
		g := mustParse(t, base(nil)).Gates[0]
		if g.Serve != nil || marshal(t, g) != plain {
			t.Fatalf("got %s", marshal(t, g))
		}
	})

	t.Run("parses with a default ready_timeout_ms, and is heavy", func(t *testing.T) {
		g := mustParse(t, serve(nil)).Gates[0]
		if g.Serve == nil || *g.Serve != (GateServe{Run: run, ReadyURL: readyURL, ReadyTimeoutMs: 120000}) {
			t.Fatalf("serve = %+v", g.Serve)
		}
		if !g.IsHeavy() {
			t.Fatal("a gate with serve is not heavy")
		}
		want := strings.TrimSuffix(plain, "}") + `,"serve":{"run":"` + run + `","ready_url":"` + readyURL + `","ready_timeout_ms":120000}}`
		if got := marshal(t, g); got != want {
			t.Fatalf("got %s", got)
		}
	})

	t.Run("keeps an explicit ready_timeout_ms, https and values without {port}", func(t *testing.T) {
		g := mustParse(t, serve(map[string]any{"run": "npm start", "ready_url": "https://localhost/", "ready_timeout_ms": 5000})).Gates[0]
		if *g.Serve != (GateServe{Run: "npm start", ReadyURL: "https://localhost/", ReadyTimeoutMs: 5000}) {
			t.Fatalf("serve = %+v", g.Serve)
		}
	})

	t.Run("rejects a ready_timeout_ms that is not a positive integer", func(t *testing.T) {
		for _, bad := range []any{0, -1, 1.5, "2"} {
			_, issues := Parse(serve(map[string]any{"ready_timeout_ms": bad}))
			if len(issues) != 1 || !reflect.DeepEqual(issues[0].Path, []string{"gates", "0", "serve", "ready_timeout_ms"}) {
				t.Errorf("%v gave %v", bad, issues)
			}
		}
	})

	t.Run("rejects a missing or empty key, an unknown key and a non-object", func(t *testing.T) {
		for _, key := range []string{"run", "ready_url"} {
			expectIssues(t, serve(map[string]any{key: nil}), issue("Required", "gates", "0", "serve", key))
			expectIssues(t, serve(map[string]any{key: ""}),
				issue("String must contain at least 1 character(s)", "gates", "0", "serve", key))
		}
		expectIssues(t, serve(map[string]any{"port": 3000}),
			issue("Unrecognized key(s) in object: 'port'", "gates", "0", "serve"))
		expectIssues(t, base(map[string]any{"serve": "npm run dev"}),
			issue("Expected object, received string", "gates", "0", "serve"))
	})

	t.Run("rejects a ready_url that is not http or https", func(t *testing.T) {
		for _, bad := range []string{"127.0.0.1:{port}/", "ftp://127.0.0.1/", "http:/127.0.0.1"} {
			expectIssues(t, serve(map[string]any{"ready_url": bad}),
				issue("gate `shots`: serve.ready_url `"+bad+"` must start with http:// or https://"))
		}
	})
}

// policy.min_free_memory_mb and policy.max_cpu_busy (ADR 0314): optional,
// and a config without them parses to exactly what it did before.
func TestMachineLoadConfig(t *testing.T) {
	base := func(policy map[string]any) map[string]any {
		p := map[string]any{"review": false}
		for k, v := range policy {
			p[k] = v
		}
		return map[string]any{
			"agents": map[string]any{"builder": map[string]any{"provider": "claude"}},
			"gates":  []any{map[string]any{"name": "test", "run": "go test ./..."}},
			"policy": p,
		}
	}

	t.Run("absent keys keep the old parse and default to 0.9", func(t *testing.T) {
		c := mustParse(t, base(nil))
		if c.Policy.MinFreeMemoryMB != nil || c.Policy.MaxCPUBusy != nil {
			t.Fatalf("absent keys parsed to %v, %v", c.Policy.MinFreeMemoryMB, c.Policy.MaxCPUBusy)
		}
		if c.Policy.CPUBusyLimit() != 0.9 {
			t.Fatalf("cpu limit %v", c.Policy.CPUBusyLimit())
		}
		text := marshal(t, c)
		if strings.Contains(text, "min_free_memory_mb") || strings.Contains(text, "max_cpu_busy") {
			t.Fatalf("the parsed config grew keys it was not given: %s", text)
		}
	})

	t.Run("parses both keys", func(t *testing.T) {
		c := mustParse(t, base(map[string]any{"min_free_memory_mb": 2048, "max_cpu_busy": 0.75}))
		if *c.Policy.MinFreeMemoryMB != 2048 || c.Policy.CPUBusyLimit() != 0.75 {
			t.Fatalf("parsed %v, %v", *c.Policy.MinFreeMemoryMB, c.Policy.CPUBusyLimit())
		}
		c = mustParse(t, base(map[string]any{"min_free_memory_mb": 0, "max_cpu_busy": 1}))
		if *c.Policy.MinFreeMemoryMB != 0 || c.Policy.CPUBusyLimit() != 1 {
			t.Fatalf("parsed %v, %v", *c.Policy.MinFreeMemoryMB, c.Policy.CPUBusyLimit())
		}
	})

	t.Run("rejects values out of range", func(t *testing.T) {
		for _, bad := range []any{-1, 1.5, "2048"} {
			if _, issues := Parse(base(map[string]any{"min_free_memory_mb": bad})); len(issues) == 0 {
				t.Fatalf("min_free_memory_mb: %v parsed", bad)
			}
		}
		for _, bad := range []any{0, -0.1, 1.01, "0.9"} {
			if _, issues := Parse(base(map[string]any{"max_cpu_busy": bad})); len(issues) == 0 {
				t.Fatalf("max_cpu_busy: %v parsed", bad)
			}
		}
		_, issues := Parse(base(map[string]any{"max_cpu_busy": 2}))
		if len(issues) != 1 || issues[0].Message != "Number must be less than or equal to 1" {
			t.Fatalf("issues = %+v", issues)
		}
	})
}

// policy.review_budget_share (ADR 0323): optional, 0 to 0.9, and a config
// without it parses to exactly what it did before and reserves 0.2.
func TestReviewBudgetShareConfig(t *testing.T) {
	base := func(policy map[string]any) map[string]any {
		p := map[string]any{"review": true}
		for k, v := range policy {
			p[k] = v
		}
		return map[string]any{
			"agents": map[string]any{"builder": map[string]any{"provider": "claude"}, "reviewer": map[string]any{"provider": "claude"}},
			"policy": p,
		}
	}

	t.Run("an absent key keeps the old parse and defaults to 0.2", func(t *testing.T) {
		c := mustParse(t, base(map[string]any{"max_task_cost_usd": 5}))
		if c.Policy.ReviewBudgetShare != nil {
			t.Fatalf("absent key parsed to %v", *c.Policy.ReviewBudgetShare)
		}
		if c.Policy.ReviewReserveShare() != 0.2 {
			t.Fatalf("share %v", c.Policy.ReviewReserveShare())
		}
		if text := marshal(t, c); strings.Contains(text, "review_budget_share") {
			t.Fatalf("the parsed config grew a key it was not given: %s", text)
		}
	})

	t.Run("an old kalfa.yaml without it loads with the default", func(t *testing.T) {
		dir := t.TempDir()
		yaml := "agents:\n  builder:\n    provider: claude\n  reviewer:\n    provider: claude\npolicy:\n  review: true\n  max_task_cost_usd: 12\n"
		if err := os.WriteFile(filepath.Join(dir, "kalfa.yaml"), []byte(yaml), 0o644); err != nil {
			t.Fatal(err)
		}
		c, _, err := LoadConfig(dir, "")
		if err != nil {
			t.Fatal(err)
		}
		if c.Policy.ReviewBudgetShare != nil || c.Policy.ReviewReserveShare() != 0.2 {
			t.Fatalf("share %v", c.Policy.ReviewReserveShare())
		}
	})

	t.Run("parses the bounds", func(t *testing.T) {
		for _, share := range []float64{0, 0.35, 0.9} {
			c := mustParse(t, base(map[string]any{"review_budget_share": share}))
			if c.Policy.ReviewReserveShare() != share {
				t.Fatalf("parsed %v, want %v", c.Policy.ReviewReserveShare(), share)
			}
		}
	})

	t.Run("rejects values out of range", func(t *testing.T) {
		for _, bad := range []any{-0.1, 0.91, 1, "0.2"} {
			if _, issues := Parse(base(map[string]any{"review_budget_share": bad})); len(issues) == 0 {
				t.Fatalf("review_budget_share: %v parsed", bad)
			}
		}
	})
}

// policy.machine_gate_slots (ADR 0331): optional, default 1, 0 allowed, and
// a config without it parses and serialises as before.
func TestMachineGateSlotsConfig(t *testing.T) {
	base := func(policy map[string]any) map[string]any {
		p := map[string]any{"review": false}
		for k, v := range policy {
			p[k] = v
		}
		return map[string]any{
			"agents": map[string]any{"builder": map[string]any{"provider": "claude"}},
			"gates":  []any{map[string]any{"name": "test", "run": "go test ./..."}},
			"policy": p,
		}
	}
	c := mustParse(t, base(nil))
	if c.Policy.MachineGateSlots != nil || c.Policy.MachineSlots() != 1 {
		t.Fatalf("absent key parsed to %v, slots %d", c.Policy.MachineGateSlots, c.Policy.MachineSlots())
	}
	if text := marshal(t, c); strings.Contains(text, "machine_gate_slots") {
		t.Fatalf("the parsed config grew a key it was not given: %s", text)
	}
	for _, n := range []int{0, 1, 3} {
		if got := mustParse(t, base(map[string]any{"machine_gate_slots": n})).Policy.MachineSlots(); got != n {
			t.Fatalf("machine_gate_slots: %d parsed to %d", n, got)
		}
	}
	for _, bad := range []any{-1, 1.5, "2"} {
		if _, issues := Parse(base(map[string]any{"machine_gate_slots": bad})); len(issues) == 0 {
			t.Fatalf("machine_gate_slots: %v parsed", bad)
		}
	}
}

// policy.gate_load_wait_max_ms (ADR 0333): optional, default 5 minutes, 0
// allowed, and a config without it parses and serialises as before.
func TestGateLoadWaitMaxConfig(t *testing.T) {
	base := func(policy map[string]any) map[string]any {
		p := map[string]any{"review": false}
		for k, v := range policy {
			p[k] = v
		}
		return map[string]any{
			"agents": map[string]any{"builder": map[string]any{"provider": "claude"}},
			"gates":  []any{map[string]any{"name": "test", "run": "go test ./..."}},
			"policy": p,
		}
	}
	c := mustParse(t, base(nil))
	if c.Policy.GateLoadWaitMaxMs != nil || c.Policy.GateLoadWaitMax() != 5*time.Minute {
		t.Fatalf("absent key parsed to %v, wait %v", c.Policy.GateLoadWaitMaxMs, c.Policy.GateLoadWaitMax())
	}
	if text := marshal(t, c); strings.Contains(text, "gate_load_wait_max_ms") {
		t.Fatalf("the parsed config grew a key it was not given: %s", text)
	}
	for _, n := range []int{0, 1, 60_000} {
		if got := mustParse(t, base(map[string]any{"gate_load_wait_max_ms": n})).Policy.GateLoadWaitMax(); got != time.Duration(n)*time.Millisecond {
			t.Fatalf("gate_load_wait_max_ms: %d parsed to %v", n, got)
		}
	}
	for _, bad := range []any{-1, 1.5, "2"} {
		if _, issues := Parse(base(map[string]any{"gate_load_wait_max_ms": bad})); len(issues) == 0 {
			t.Fatalf("gate_load_wait_max_ms: %v parsed", bad)
		}
	}
}

// policy.web, web_allow, web_deny and web_snapshot_max_mb: optional, web off
// by default, and a config without them serialises as before.
func TestWebPolicyConfig(t *testing.T) {
	base := func(policy map[string]any) map[string]any {
		p := map[string]any{"review": false}
		for k, v := range policy {
			p[k] = v
		}
		return map[string]any{
			"agents": map[string]any{"builder": map[string]any{"provider": "claude"}},
			"policy": p,
		}
	}

	c := mustParse(t, base(nil))
	if c.Policy.WebOn() || c.Policy.SnapshotByteCap() != 10485760 || c.Policy.WebAllow != nil || c.Policy.WebDeny != nil {
		t.Fatalf("absent keys parsed to %+v", c.Policy)
	}
	if text := marshal(t, c); strings.Contains(text, `"web`) {
		t.Fatalf("the parsed config grew keys it was not given: %s", text)
	}

	allow := []any{"example.com", "*.example.com", "*", "my_host-1.Example"}
	c = mustParse(t, base(map[string]any{"web": true, "web_allow": allow, "web_deny": []any{"bad.example"}, "web_snapshot_max_mb": 3}))
	if !c.Policy.WebOn() || c.Policy.SnapshotByteCap() != 3*1024*1024 || len(c.Policy.WebAllow) != len(allow) ||
		!reflect.DeepEqual(c.Policy.WebDeny, []string{"bad.example"}) {
		t.Fatalf("policy = %+v", c.Policy)
	}
	if mustParse(t, base(map[string]any{"web": false})).Policy.WebOn() {
		t.Fatal("web: false parsed as on")
	}

	for _, key := range []string{"web_allow", "web_deny"} {
		for _, bad := range []string{"https://a.com", "a.com/x", "a.com:80", "a b", "", "a,b", "a)", "(a", "a.com\n", "é.com"} {
			_, issues := Parse(base(map[string]any{key: []any{"example.com", bad}}))
			if len(issues) != 1 || !strings.Contains(issues[0].Message, "policy."+key) || !strings.Contains(issues[0].Message, strconv.Quote(bad)) {
				t.Errorf("%s: %q: issues = %+v", key, bad, issues)
			}
		}
		for _, bad := range []any{"example.com", []any{5}} {
			if _, issues := Parse(base(map[string]any{key: bad})); len(issues) == 0 {
				t.Errorf("%s: %v parsed", key, bad)
			}
		}
	}
	for _, bad := range []any{0, -1, 1.5, "2"} {
		if _, issues := Parse(base(map[string]any{"web_snapshot_max_mb": bad})); len(issues) == 0 {
			t.Errorf("web_snapshot_max_mb: %v parsed", bad)
		}
	}
	if _, issues := Parse(base(map[string]any{"web": "yes"})); len(issues) == 0 {
		t.Error(`web: "yes" parsed`)
	}
}
