package agents

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// reviewOutputSchema is JSON.stringify(REVIEW_OUTPUT_SCHEMA) from
// src/prompts/contract.ts, pinned with `npx tsx -e`. The prompts port owns
// the schema itself; this fixture only stands in for it here.
const reviewOutputSchema = `{"type":"object","additionalProperties":false,"required":["findings"],"properties":{"findings":{"type":"array","items":{"type":"object","additionalProperties":false,"required":["severity","summary","file","line","suggestion","claim"],"properties":{"severity":{"type":"string","enum":["blocker","major","minor"]},"summary":{"type":"string"},"file":{"type":["string","null"]},"line":{"type":["integer","null"]},"suggestion":{"type":["string","null"]},"claim":{"type":["string","null"]}}}}}}`

func mustAgent(t *testing.T, raw map[string]any) config.Agent {
	t.Helper()
	agent, issues := config.ParseAgent(raw)
	if len(issues) > 0 {
		t.Fatalf("agent %v: %v", raw, issues)
	}
	return agent
}

func mustConfig(t *testing.T, raw map[string]any) config.Config {
	t.Helper()
	c, issues := config.Parse(raw)
	if len(issues) > 0 {
		t.Fatalf("config %v: %v", raw, issues)
	}
	return c
}

// indexOf is Array.prototype.indexOf.
func indexOf(args []string, s string) int { return slices.Index(args, s) }

// after is args[args.indexOf(flag) + 1], where an absent flag reads args[0].
func after(args []string, flag string) string {
	return args[indexOf(args, flag)+1]
}

// sliceFrom is args.slice(args.indexOf(flag)): -1 keeps the last element.
func sliceFrom(args []string, flag string) []string {
	i := indexOf(args, flag)
	if i < 0 {
		i = len(args) - 1
	}
	return args[i:]
}

func hasJSSpace(s string) bool { return strings.IndexFunc(s, jsstr.IsSpace) >= 0 }

func ptrTo[T any](v T) *T { return &v }

// tests/claude-args.test.ts, describe('claudeArgs').
func TestClaudeArgs(t *testing.T) {
	agent := mustAgent(t, map[string]any{"provider": "claude", "model": "sonnet"})

	t.Run("passes the schema inline, minified, and never a path", func(t *testing.T) {
		args := ClaudeArgs(agent, ClaudeArgExtras{JSONSchema: json.RawMessage(reviewOutputSchema)})
		value := after(args, "--json-schema")
		var got, want any
		if err := json.Unmarshal([]byte(value), &got); err != nil {
			t.Fatalf("not JSON: %v", err)
		}
		_ = json.Unmarshal([]byte(reviewOutputSchema), &want)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("schema = %s", value)
		}
		if hasJSSpace(value) {
			t.Errorf("whitespace in %q", value)
		}
		if value != reviewOutputSchema {
			t.Errorf("not byte for byte:\n got %s\nwant %s", value, reviewOutputSchema)
		}
	})

	t.Run("passes the budget, the settings file and the system prompt file", func(t *testing.T) {
		args := ClaudeArgs(agent, ClaudeArgExtras{
			MaxBudgetUsd:     ptrTo(1.23456),
			SettingsFile:     "/tmp/s.json",
			SystemPromptFile: "/tmp/p.md",
		})
		if got := after(args, "--max-budget-usd"); got != "1.2345" {
			t.Errorf("--max-budget-usd %q", got)
		}
		if got := after(args, "--settings"); got != "/tmp/s.json" {
			t.Errorf("--settings %q", got)
		}
		if got := after(args, "--append-system-prompt-file"); got != "/tmp/p.md" {
			t.Errorf("--append-system-prompt-file %q", got)
		}
		if slices.Contains(args, "--append-system-prompt") {
			t.Errorf("args %q", args)
		}
	})

	// On Windows cmd.exe ends the command at a line break, dropping every
	// flag behind it. Nothing claude is given on argv may contain one.
	t.Run("puts no line break on the command line", func(t *testing.T) {
		args := ClaudeArgs(agent, ClaudeArgExtras{
			JSONSchema:       json.RawMessage(reviewOutputSchema),
			MaxBudgetUsd:     ptrTo(2.0),
			SettingsFile:     "x",
			SystemPromptFile: "y",
		})
		for _, a := range args {
			if strings.ContainsAny(a, "\r\n") {
				t.Errorf("line break in %q", a)
			}
		}
	})

	t.Run("omits what it was not given", func(t *testing.T) {
		args := ClaudeArgs(agent, ClaudeArgExtras{})
		for _, flag := range []string{"--json-schema", "--max-budget-usd", "--settings", "--append-system-prompt-file"} {
			if slices.Contains(args, flag) {
				t.Errorf("%s in %q", flag, args)
			}
		}
	})

	t.Run("formats a budget down, never up", func(t *testing.T) {
		if got := FormatBudget(0.99999); got != "0.9999" {
			t.Errorf("FormatBudget(0.99999) = %q", got)
		}
		if got := FormatBudget(0); got != "0.0001" {
			t.Errorf("FormatBudget(0) = %q", got)
		}
	})
}

// Values pinned from the TypeScript with `npx tsx`.
func TestClaudeArgsPinned(t *testing.T) {
	t.Run("emits every flag in the TypeScript order", func(t *testing.T) {
		agent := mustAgent(t, map[string]any{
			"provider": "claude", "model": "sonnet", "permission_mode": "bypassPermissions", "max_turns": 7,
			"tools": []any{"Read", "Bash"}, "strict_mcp_config": true, "allowed_tools": []any{"Read", "Grep"},
			"disallowed_tools": []any{"Edit"}, "add_dirs": []any{"/a", "/b"},
		})
		got := ClaudeArgs(agent, ClaudeArgExtras{
			SystemPromptFile: "/p.md",
			JSONSchema:       json.RawMessage("{\n  \"b\": 1,\n  \"a\": \"<&>\"\n}"),
			SettingsFile:     "/s.json",
			MaxBudgetUsd:     ptrTo(0.123456),
		})
		want := []string{"-p", "--output-format", "stream-json", "--verbose", "--permission-mode", "bypassPermissions",
			"--model", "sonnet", "--max-turns", "7", "--append-system-prompt-file", "/p.md",
			"--json-schema", `{"b":1,"a":"<&>"}`, "--settings", "/s.json", "--max-budget-usd", "0.1234",
			"--tools", "Read,Bash", "--strict-mcp-config", "--allowed-tools", "Read", "Grep",
			"--disallowed-tools", "Edit", "--add-dir", "/a", "--add-dir", "/b", "--dangerously-skip-permissions"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got  %q\nwant %q", got, want)
		}
		if got[len(got)-1] != "--dangerously-skip-permissions" {
			t.Errorf("last %q", got[len(got)-1])
		}
		if s := indexOf(got, "--settings"); indexOf(got, "--max-budget-usd") != s+2 || got[s+3] != FormatBudget(0.123456) {
			t.Errorf("budget does not follow --settings: %q", got)
		}
	})

	t.Run("marshals a non-raw schema without HTML escaping", func(t *testing.T) {
		agent := mustAgent(t, map[string]any{"provider": "claude"})
		args := ClaudeArgs(agent, ClaudeArgExtras{JSONSchema: map[string]any{"pattern": "<a&b>"}})
		if got := after(args, "--json-schema"); got != `{"pattern":"<a&b>"}` {
			t.Errorf("--json-schema %q", got)
		}
	})

	t.Run("writes U+2028 and U+2029 raw, as JSON.stringify does", func(t *testing.T) {
		agent := mustAgent(t, map[string]any{"provider": "claude"})
		want := "{\"pattern\":\"a\u2028b\u2029c<\"}"
		args := ClaudeArgs(agent, ClaudeArgExtras{JSONSchema: map[string]any{"pattern": "a\u2028b\u2029c<"}})
		if got := after(args, "--json-schema"); got != want {
			t.Errorf("map: --json-schema %q, want %q", got, want)
		}
		args = ClaudeArgs(agent, ClaudeArgExtras{JSONSchema: json.RawMessage(`{"pattern":"a\u2028b\u2029c\u003c"}`)})
		if got := after(args, "--json-schema"); got != want {
			t.Errorf("raw: --json-schema %q, want %q", got, want)
		}
	})

	t.Run("omits an empty model, like a falsy one", func(t *testing.T) {
		agent := mustAgent(t, map[string]any{"provider": "claude", "model": ""})
		if args := ClaudeArgs(agent, ClaudeArgExtras{}); slices.Contains(args, "--model") {
			t.Errorf("args %q", args)
		}
		if args := CodexArgs(agent, ""); slices.Contains(args, "--model") {
			t.Errorf("args %q", args)
		}
	})

	t.Run("builds the codex command", func(t *testing.T) {
		agent := mustAgent(t, map[string]any{"provider": "codex", "model": "gpt-5", "add_dirs": []any{"/x"}})
		want := []string{"exec", "-", "--json", "--sandbox", "workspace-write", "--skip-git-repo-check",
			"--model", "gpt-5", "--output-schema", "/sch.json", "--add-dir", "/x"}
		if got := CodexArgs(agent, "/sch.json"); !reflect.DeepEqual(got, want) {
			t.Errorf("got %q", got)
		}
	})

	t.Run("formats budgets as JavaScript prints them", func(t *testing.T) {
		for in, want := range map[float64]string{0.123456: "0.1234", 1e-9: "0.0001", 12345.67891: "12345.6789", 0.1 + 0.2: "0.3"} {
			if got := FormatBudget(in); got != want {
				t.Errorf("FormatBudget(%v) = %q, want %q", in, got, want)
			}
		}
	})
}

// tests/claude-args.test.ts, describe('a claude reviewer is read-only by
// default'). ConfigSchema.parse is config.Parse.
func TestClaudeReviewerReadOnly(t *testing.T) {
	reviewerOf := func(raw map[string]any) config.Agent {
		c := mustConfig(t, map[string]any{"agents": map[string]any{"builder": map[string]any{"provider": "claude"}, "reviewer": raw}})
		return *c.Agents.Reviewer
	}

	t.Run("gets the read-only tools and dontAsk when it names none", func(t *testing.T) {
		reviewer := reviewerOf(map[string]any{"provider": "claude", "model": "opus"})
		if reviewer.PermissionMode != "dontAsk" {
			t.Errorf("permission_mode %q", reviewer.PermissionMode)
		}
		if want := []string{"Edit", "Write", "MultiEdit", "NotebookEdit"}; !reflect.DeepEqual(reviewer.DisallowedTools, want) {
			t.Errorf("disallowed_tools %q", reviewer.DisallowedTools)
		}
		if !slices.Contains(reviewer.AllowedTools, "Bash(git diff:*)") || slices.Contains(reviewer.AllowedTools, "Bash") {
			t.Errorf("allowed_tools %q", reviewer.AllowedTools)
		}
		// and they reach the command line
		args := ClaudeArgs(reviewer, ClaudeArgExtras{})
		if slices.Contains(args, "--dangerously-skip-permissions") {
			t.Errorf("args %q", args)
		}
		if !slices.Contains(sliceFrom(args, "--disallowed-tools"), "Write") {
			t.Errorf("args %q", args)
		}
	})

	t.Run("is offered only the read-only built-ins, and no MCP servers", func(t *testing.T) {
		reviewer := reviewerOf(map[string]any{"provider": "claude"})
		if want := []string{"Read", "Grep", "Glob", "Bash"}; !reflect.DeepEqual(reviewer.Tools, want) {
			t.Errorf("tools %q", reviewer.Tools)
		}
		if reviewer.StrictMCPConfig == nil || !*reviewer.StrictMCPConfig {
			t.Errorf("strict_mcp_config %v", reviewer.StrictMCPConfig)
		}
		args := ClaudeArgs(reviewer, ClaudeArgExtras{})
		if got := after(args, "--tools"); got != "Read,Grep,Glob,Bash" {
			t.Errorf("--tools %q", got)
		}
		if !slices.Contains(args, "--strict-mcp-config") {
			t.Errorf("args %q", args)
		}
	})

	t.Run("never narrows the builder's tools, but loads none of its MCP servers", func(t *testing.T) {
		builder := mustConfig(t, map[string]any{
			"agents": map[string]any{"builder": map[string]any{"provider": "claude"}},
			"policy": map[string]any{"review": false},
		}).Agents.Builder
		args := ClaudeArgs(builder, ClaudeArgExtras{})
		if slices.Contains(args, "--tools") || !slices.Contains(args, "--strict-mcp-config") {
			t.Errorf("args %q", args)
		}
	})

	t.Run("lets a builder with strict_mcp_config: false keep its MCP servers", func(t *testing.T) {
		builder := mustConfig(t, map[string]any{
			"agents": map[string]any{"builder": map[string]any{"provider": "claude", "strict_mcp_config": false}},
			"policy": map[string]any{"review": false},
		}).Agents.Builder
		if args := ClaudeArgs(builder, ClaudeArgExtras{}); slices.Contains(args, "--strict-mcp-config") {
			t.Errorf("args %q", args)
		}
	})

	t.Run("never overrides a choice the config made", func(t *testing.T) {
		reviewer := reviewerOf(map[string]any{
			"provider":         "claude",
			"permission_mode":  "acceptEdits",
			"disallowed_tools": []any{"Edit"},
		})
		if reviewer.PermissionMode != "acceptEdits" {
			t.Errorf("permission_mode %q", reviewer.PermissionMode)
		}
		if !reflect.DeepEqual(reviewer.DisallowedTools, []string{"Edit"}) {
			t.Errorf("disallowed_tools %q", reviewer.DisallowedTools)
		}
		if reviewer.AllowedTools != nil {
			t.Errorf("allowed_tools %q", reviewer.AllowedTools)
		}
	})

	t.Run("leaves a codex reviewer and the builder alone", func(t *testing.T) {
		c := mustConfig(t, map[string]any{
			"agents": map[string]any{"builder": map[string]any{"provider": "claude"}, "reviewer": map[string]any{"provider": "codex"}},
		})
		if c.Agents.Reviewer == nil || c.Agents.Reviewer.AllowedTools != nil {
			t.Errorf("reviewer %+v", c.Agents.Reviewer)
		}
		if c.Agents.Builder.PermissionMode != "bypassPermissions" {
			t.Errorf("builder permission_mode %q", c.Agents.Builder.PermissionMode)
		}
		if c.Agents.Builder.DisallowedTools != nil {
			t.Errorf("builder disallowed_tools %q", c.Agents.Builder.DisallowedTools)
		}
	})
}

// tests/claude-args.test.ts, describe('deny settings').
func TestDenySettings(t *testing.T) {
	builderOnly := func(policy map[string]any) map[string]any {
		return map[string]any{"agents": map[string]any{"builder": map[string]any{"provider": "claude"}}, "policy": policy}
	}

	t.Run("defaults to the irreversible commands and can be switched off", func(t *testing.T) {
		on := mustConfig(t, builderOnly(map[string]any{"review": false}))
		if !reflect.DeepEqual(on.Policy.DenyCommands, config.DefaultDenyCommands) {
			t.Fatalf("deny_commands %q", on.Policy.DenyCommands)
		}
		for _, rule := range []string{"Bash(git push:*)", "Bash(git push)", "Bash(git reset --hard:*)", "Bash(rm -rf:*)", "Bash(npm publish:*)"} {
			if !slices.Contains(on.Policy.DenyCommands, rule) {
				t.Errorf("missing %s", rule)
			}
		}
		off := mustConfig(t, builderOnly(map[string]any{"review": false, "deny_commands": []any{}}))
		if off.Policy.DenyCommands == nil || len(off.Policy.DenyCommands) != 0 {
			t.Fatalf("deny_commands %q", off.Policy.DenyCommands)
		}
	})

	// On Windows claude offers PowerShell beside Bash; a Bash-only list
	// would leave `git push` one tool away.
	t.Run("denies every git and publish command through PowerShell too", func(t *testing.T) {
		for _, rule := range config.DefaultDenyCommands {
			if !strings.HasPrefix(rule, "Bash(") || rule == "Bash(rm -rf:*)" {
				continue
			}
			if ps := "PowerShell(" + strings.TrimPrefix(rule, "Bash("); !slices.Contains(config.DefaultDenyCommands, ps) {
				t.Errorf("missing %s", ps)
			}
		}
	})

	t.Run("is a Claude Code settings document with permissions.deny", func(t *testing.T) {
		got := DenySettings([]string{"Bash(git push:*)"})
		want := DenySettingsDocument{Permissions: DenyPermissions{Deny: []string{"Bash(git push:*)"}}}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %+v", got)
		}
		text, _ := json.Marshal(got)
		if string(text) != `{"permissions":{"deny":["Bash(git push:*)"]}}` {
			t.Errorf("json %s", text)
		}
		if text, _ := json.Marshal(DenySettings(nil)); string(text) != `{"permissions":{"deny":[]}}` {
			t.Errorf("json of nil %s", text)
		}
	})
}

// tests/claude-args.test.ts, describe('quoteForCmd: arguments that contain
// quotes'). The describe('quoteForCmd: round trip through cmd.exe') its
// ('arrives intact at a native program', 'arrives intact through a .cmd
// shim', 'refuses a multi-line argument instead of silently truncating the
// line') spawn processes through runProcess and belong to the invoker task.
func TestQuoteForCmdWithQuotes(t *testing.T) {
	t.Run("is unchanged for every argument without a quote", func(t *testing.T) {
		if got := QuoteForCmd("a b"); got != `"a b"` {
			t.Errorf("got %s", got)
		}
		if got := QuoteForCmd("Bash(git diff:*)"); got != `"Bash(git diff:*)"` {
			t.Errorf("got %s", got)
		}
	})

	t.Run("escapes embedded quotes the way an argv parser reads them", func(t *testing.T) {
		if got := QuoteForCmd(`{"a":1}`); got != `"{\"a\":1}"` {
			t.Errorf("got %s", got)
		}
	})

	t.Run("caret-escapes a metacharacter cmd.exe would see outside its quote state", func(t *testing.T) {
		// After `\"` cmd believes it is outside quotes, so the `&` there is live.
		if got := QuoteForCmd(`x"&"y`); got != `"x\"^&\"y"` {
			t.Errorf("got %s", got)
		}
	})
}

// tests/provider.test.ts, describe('quoteForCmd').
func TestQuoteForCmd(t *testing.T) {
	t.Run("leaves ordinary arguments alone", func(t *testing.T) {
		for _, arg := range []string{"--sandbox", "read-only", `C:\Users\singo\tmp\schema.json`} {
			if got := QuoteForCmd(arg); got != arg {
				t.Errorf("%s became %s", arg, got)
			}
		}
	})

	t.Run("quotes a path containing a space, which is the case that broke", func(t *testing.T) {
		spaced := `C:\Users\John Smith\tmp\schema.json`
		if got := QuoteForCmd(spaced); got != `"`+spaced+`"` {
			t.Errorf("got %s", got)
		}
	})

	t.Run("quotes cmd.exe metacharacters", func(t *testing.T) {
		for _, arg := range []string{"a&b", "a|b", "a>b", "a(b)", "a%b%", "a^b", "a!b"} {
			if got := QuoteForCmd(arg); got != `"`+arg+`"` {
				t.Errorf("%s: got %s", arg, got)
			}
		}
	})
}

// Values pinned from the TypeScript with `npx tsx`: JavaScript's \s, the
// backslash runs before a quote and at the end, and quotes that leave every
// metacharacter inside cmd's quote state.
func TestQuoteForCmdPinned(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"a\u000bb", "\"a\u000bb\""},
		{"a\u00a0b", "\"a\u00a0b\""},
		{"a\u0085b", "a\u0085b"},
		{"\ufeff", "\"\ufeff\""},
		{`x\\"y\`, `"x\\\\\"y\\"`},
		{`a\`, `a\`},
		{`p"q\`, `"p\"q\\"`},
		{`say "hi" & (bye) %X% !`, `"say \"hi\" & (bye) %X% !"`},
	} {
		if got := QuoteForCmd(c.in); got != c.want {
			t.Errorf("QuoteForCmd(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestCodexImageArgs(t *testing.T) {
	agent := mustAgent(t, map[string]any{"provider": "codex", "add_dirs": []any{"/x"}})
	args := append(CodexArgs(agent, "/sch.json"), codexImageArgs([]string{"/p/a.png", "/p/b c.jpg"})...)
	want := []string{"exec", "-", "--json", "--sandbox", "workspace-write", "--skip-git-repo-check",
		"--output-schema", "/sch.json", "--add-dir", "/x", "--image", "/p/a.png", "--image", "/p/b c.jpg"}
	if !reflect.DeepEqual(args, want) {
		t.Errorf("got %q", args)
	}
	if got := codexImageArgs(nil); len(got) != 0 {
		t.Errorf("no images: %q", got)
	}

	var images, flags, dirs []string
	for i := range 11 {
		dir := filepath.Join(t.TempDir(), strconv.Itoa(i))
		images = append(images, filepath.Join(dir, "a.png"))
		flags = append(flags, "--image", images[i])
		dirs = append(dirs, dir)
	}
	for _, n := range []int{10, 11} {
		if got := codexImageArgs(images[:n]); !reflect.DeepEqual(got, flags[:20]) {
			t.Errorf("%d images: %q", n, got)
		}
	}
	// claude opens images by path, so none is left out.
	if got := claudeReadDirs(t.TempDir(), images, nil); !reflect.DeepEqual(got, dirs) {
		t.Errorf("claude gets %q", got)
	}
}

func TestClaudeReadDirs(t *testing.T) {
	root := t.TempDir()
	at := func(parts ...string) string { return filepath.Join(append([]string{root}, parts...)...) }
	cwd := at("work")
	for _, c := range []struct {
		name             string
		images, readDirs []string
		want             []string
	}{
		{"nothing", nil, nil, nil},
		{"images inside the working directory", []string{at("work", "a.png"), at("work", "deep", "b.png")}, nil, nil},
		{"a sibling with the same prefix is outside", []string{at("work2", "a.png")}, nil, []string{at("work2")}},
		{"each directory once, images first", []string{at("shots", "a.png"), at("shots", "b.png"), at("c.png")},
			[]string{at("read"), at("shots") + string(filepath.Separator)}, []string{at("shots"), root, at("read")}},
		{"a read dir is passed wherever it is", nil, []string{at("work", "docs")}, []string{at("work", "docs")}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := claudeReadDirs(cwd, c.images, c.readDirs); !reflect.DeepEqual(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}
