package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/validation"
)

// agentsConfig is a config whose agents block is a claude builder and rest.
func agentsConfig(rest string) string {
	return "agents:\n  builder: { provider: claude, model: opus }\n" + rest + "\npolicy: { review: false }\n"
}

const goodCommand = `sd --prompt {prompt_file} --out {output_dir} -W {width} -H {height}`

func TestArtistCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kalfa.yaml")
	text := agentsConfig("  artist:\n    provider: command\n    command: " + goodCommand + "\n    capabilities: [image_gen]\n    timeout_ms: 5000")
	if err := os.WriteFile(path, []byte(text), 0o666); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := LoadConfig(filepath.Dir(path), path)
	if err != nil {
		t.Fatal(err)
	}
	a := cfg.Agents.Artist
	if a == nil || a.Provider != "command" || a.Command == nil || *a.Command != goodCommand ||
		!reflect.DeepEqual(a.Capabilities, []string{"image_gen"}) || a.TimeoutMs != 5000 {
		t.Fatalf("artist = %+v", a)
	}
	if a.StrictMCPConfig != nil {
		t.Error("a command artist got a claude default")
	}
}

func TestArtistTakesTheBuildersDefaults(t *testing.T) {
	for _, provider := range []string{"claude", "codex"} {
		cfg := mustParse(t, decodeYAML(t, "agents:\n  builder: { provider: "+provider+" }\n  artist: { provider: "+provider+" }\npolicy: { review: false }"))
		if !reflect.DeepEqual(*cfg.Agents.Artist, cfg.Agents.Builder) {
			t.Errorf("%s: artist = %+v, builder = %+v", provider, *cfg.Agents.Artist, cfg.Agents.Builder)
		}
	}
}

func TestAgentRejections(t *testing.T) {
	artist := func(command string) string {
		return agentsConfig("  artist: { provider: command, capabilities: [image_gen], command: " + command + " }")
	}
	const oneOf = "Expected 'claude' | 'codex', received 'command'"
	cases := []struct{ name, text, path, want string }{
		{"missing command", agentsConfig("  artist: { provider: command, capabilities: [image_gen] }"), "agents.artist.command", "Required"},
		{"missing capabilities", agentsConfig(`  artist: { provider: command, command: "x {prompt_file} {output_dir}" }`), "agents.artist.capabilities", "Required"},
		{"blank command", artist(`"  "`), "agents.artist.command", "must not be empty"},
		{"two lines", artist(`"x {prompt_file}\ny {output_dir}"`), "agents.artist.command", "single line"},
		{"unknown placeholder", artist(`"x {prompt_file} {output_dir} {seed}"`), "agents.artist.command", "unknown placeholder {seed}"},
		{"no prompt_file", artist(`"x {output_dir}"`), "agents.artist.command", "must use {prompt_file}"},
		{"no output_dir", artist(`"x {prompt_file}"`), "agents.artist.command", "must use {output_dir}"},
		{"a shell variable is no placeholder", artist(`"x {prompt_file} ${output_dir}"`), "agents.artist.command", "must use {output_dir}"},
		{"command on a claude artist", agentsConfig(`  artist: { provider: claude, command: "x {prompt_file} {output_dir}" }`), "agents.artist.command", "only provider `command`"},
		{"command on a codex planner", agentsConfig(`  planner: { provider: codex, command: "x {prompt_file} {output_dir}" }`), "agents.planner.command", "only provider `command`"},
		{"unknown capability", agentsConfig("  planner: { provider: claude, capabilities: [hear] }"), "agents.planner.capabilities.0", "received 'hear'"},
		{"command builder", "agents: { builder: { provider: command } }\npolicy: { review: false }", "agents.builder.provider", oneOf},
		{"command reviewer", agentsConfig("  reviewer: { provider: command }"), "agents.reviewer.provider", oneOf},
		{"command planner", agentsConfig("  planner: { provider: command }"), "agents.planner.provider", oneOf},
		{"command researcher", agentsConfig("  researcher: { provider: command }"), "agents.researcher.provider", oneOf},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, issues := Parse(decodeYAML(t, c.text))
			if len(issues) != 1 {
				t.Fatalf("issues:\n%s", validation.FormatValidationErrors(issues))
			}
			if got := strings.Join(issues[0].Path, "."); got != c.path || !strings.Contains(issues[0].Message, c.want) {
				t.Errorf("issue = %s: %s", got, issues[0].Message)
			}
		})
	}
}

func TestCapabilitiesAbsentAndEmptyStayDifferent(t *testing.T) {
	for _, c := range []struct {
		text string
		want []string
	}{
		{`{"provider":"claude"}`, nil},
		{`{"provider":"claude","capabilities":[]}`, []string{}},
		{`{"provider":"claude","capabilities":["see","web","image_gen"]}`, []string{"see", "web", "image_gen"}},
	} {
		agent, issues := ParseAgent(decodeJSON(t, c.text))
		if len(issues) > 0 {
			t.Fatalf("%s: %v", c.text, issues)
		}
		text := marshal(t, agent)
		if strings.Contains(text, `"capabilities"`) != (c.want != nil) || strings.Contains(text, `"command"`) {
			t.Errorf("%s marshals as %s", c.text, text)
		}
		var back Agent
		if err := json.Unmarshal([]byte(text), &back); err != nil {
			t.Fatal(err)
		}
		// DeepEqual tells a nil slice from an empty one.
		if !reflect.DeepEqual(agent.Capabilities, c.want) || !reflect.DeepEqual(back, agent) {
			t.Errorf("%s: parsed %#v, after a round trip %#v", c.text, agent.Capabilities, back.Capabilities)
		}
	}
}

func TestResearcherDefaults(t *testing.T) {
	t.Run("none is filled in", func(t *testing.T) {
		cfg := mustParse(t, decodeYAML(t, agentsConfig("")))
		if cfg.Agents.Researcher != nil || cfg.Agents.Artist != nil {
			t.Errorf("agents = %+v", cfg.Agents)
		}
		if text := marshal(t, cfg.Agents); strings.Contains(text, "researcher") || strings.Contains(text, "artist") {
			t.Errorf("agents marshal as %s", text)
		}
	})
	t.Run("claude", func(t *testing.T) {
		r := mustParse(t, decodeYAML(t, agentsConfig("  researcher: { provider: claude }"))).Agents.Researcher
		if r.Model == nil || *r.Model != "opus" || r.PermissionMode != "dontAsk" || r.StrictMCPConfig == nil || !*r.StrictMCPConfig {
			t.Errorf("researcher = %+v", r)
		}
		if want := []string{"WebSearch", "WebFetch", "Read", "Grep", "Glob", "Write", "Edit"}; !reflect.DeepEqual(r.Tools, want) {
			t.Errorf("tools = %q", r.Tools)
		}
		if want := []string{"WebSearch", "WebFetch", "Read", "Grep", "Glob", "Write(docs/research/**)", "Edit(docs/research/**)"}; !reflect.DeepEqual(r.AllowedTools, want) {
			t.Errorf("allowed_tools = %q", r.AllowedTools)
		}
		if want := []string{"Bash", "PowerShell", "MultiEdit", "NotebookEdit"}; !reflect.DeepEqual(r.DisallowedTools, want) {
			t.Errorf("disallowed_tools = %q", r.DisallowedTools)
		}
	})
	t.Run("given keys are kept, and one tool list does not drop the others", func(t *testing.T) {
		r := mustParse(t, decodeYAML(t, agentsConfig("  researcher: { provider: claude, model: haiku, tools: [Read, WebFetch] }"))).Agents.Researcher
		if *r.Model != "haiku" || !reflect.DeepEqual(r.Tools, []string{"Read", "WebFetch"}) || !reflect.DeepEqual(r.DisallowedTools, ClaudeResearcherDisallowedTools) {
			t.Errorf("researcher = %+v", r)
		}
	})
	t.Run("a codex builder's model is not a claude model", func(t *testing.T) {
		r := mustParse(t, decodeYAML(t, "agents:\n  builder: { provider: codex, model: gpt-5 }\n  researcher: { provider: claude }\npolicy: { review: false }")).Agents.Researcher
		if r.Model != nil {
			t.Errorf("model = %q", *r.Model)
		}
	})
	t.Run("codex is read-only", func(t *testing.T) {
		r := mustParse(t, decodeYAML(t, agentsConfig("  researcher: { provider: codex }"))).Agents.Researcher
		if r.Sandbox != "read-only" || r.Model != nil || r.Tools != nil {
			t.Errorf("researcher = %+v", r)
		}
	})
}

func TestExpandCommand(t *testing.T) {
	// One pass: a value that looks like a placeholder is not expanded again.
	got := ExpandCommand(`a {output_dir} ${width} {"k":1} {} {width}`, func(name string) string {
		return map[string]string{"output_dir": "<{width}>", "width": "7"}[name]
	})
	if want := `a <{width}> ${width} {"k":1} {} 7`; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
