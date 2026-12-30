package capability

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/types"
)

// The stub CLI is a script that logs its arguments and prints the file named
// after them, or fails when there is none. A file called hang makes it hang.
const (
	stubCmd = "@echo off\r\n" +
		">>\"%~dp0calls.log\" echo %*\r\n" +
		"if exist \"%~dp0hang\" for /l %%i in (0,0,1) do rem\r\n" +
		"if not exist \"%~dp0%~1%~2%~3.txt\" (\r\n" +
		"  echo stub: no answer 1>&2\r\n" +
		"  exit /b 2\r\n" +
		")\r\n" +
		"type \"%~dp0%~1%~2%~3.txt\"\r\n"
	stubSh = `#!/bin/sh
dir=$(dirname "$0")
echo "$*" >>"$dir/calls.log"
if [ -e "$dir/hang" ]; then sleep 60; fi
if [ ! -e "$dir/$1$2$3.txt" ]; then
  echo "stub: no answer" >&2
  exit 2
fi
cat "$dir/$1$2$3.txt"
`
)

// stubCLI puts a stub called name first on PATH and returns its directory.
// answers is what it prints, by its arguments.
func stubCLI(t *testing.T, name string, answers map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	file, script := name, stubSh
	if runtime.GOOS == "windows" {
		file, script = name+".cmd", stubCmd
	}
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(file, script)
	for args, output := range answers {
		write(strings.ReplaceAll(args, " ", "")+".txt", output)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

// calls is every command line the stub in dir was run with.
func calls(t *testing.T, dir string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "calls.log"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func claudeAgent() config.Agent { return config.Agent{Provider: "claude"} }

func codexAgent(sandbox string) config.Agent {
	return config.Agent{Provider: "codex", Sandbox: sandbox}
}

func builderOnly(agent config.Agent) config.Config {
	return config.Config{Agents: config.Agents{Builder: agent}}
}

// healthy answers like an installed claude and codex with everything on.
func healthy(_ context.Context, binary string, args ...string) (string, error) {
	switch binary + " " + strings.Join(args, " ") {
	case "claude --version":
		return "2.1.354 (Claude Code)\n", nil
	case "codex --version":
		return "codex-cli 0.172.0\n", nil
	case "codex exec --help":
		return helpWithImage, nil
	case "codex features list":
		return "image_generation  stable  true\nview_image  stable  true\n", nil
	}
	return "", errors.New("unexpected command")
}

const (
	helpWithImage = "Options:\n  -i, --image <FILE>...\n          Optional image(s)\n"
	// Neither the prose nor the longer flag is --image.
	helpWithoutImage = "Options:\n      --image-detail <LEVEL>\n          Unlike --image, this takes a level\n"
)

func result(t *testing.T, caps AgentCaps, capability string) Result {
	t.Helper()
	for _, r := range caps.Results {
		if r.Capability == capability {
			return r
		}
	}
	t.Fatalf("no result for %s in %+v", capability, caps)
	return Result{}
}

// wantCaps checks which capabilities the agent has, that How agrees, and
// that every result says why.
func wantCaps(t *testing.T, caps AgentCaps, how How, want ...string) {
	t.Helper()
	got := []string{}
	names := []string{}
	for _, r := range caps.Results {
		names = append(names, r.Capability)
		wantHow := NotAvailable
		if r.Available {
			got = append(got, r.Capability)
			wantHow = how
		}
		if r.How != wantHow || caps.Has(r.Capability) != r.Available || r.Detail == "" {
			t.Errorf("result = %+v, want How %q and a detail", r, wantHow)
		}
	}
	if !reflect.DeepEqual(names, []string{See, Web, ImageGen}) {
		t.Errorf("results cover %q", names)
	}
	if !reflect.DeepEqual(got, append([]string{}, want...)) {
		t.Errorf("available = %q, want %q (%+v)", got, want, caps.Results)
	}
}

func TestCodexThroughStubScripts(t *testing.T) {
	const version = "codex-cli 0.172.0\n"
	for _, tc := range []struct {
		name        string
		answers     map[string]string
		sandbox     string
		want        []string
		imageFlag   bool
		cliImageGen bool
		detail      map[string]string
	}{
		{
			name: "the output of codex-cli 0.172.0",
			answers: map[string]string{
				"--version":     fixture(t, "codex-version.txt"),
				"exec --help":   fixture(t, "codex-exec-help.txt"),
				"--help":        fixture(t, "codex-help.txt"),
				"features list": fixture(t, "codex-features-list.txt"),
			},
			want: []string{See, Web, ImageGen}, imageFlag: true, cliImageGen: true,
			detail: map[string]string{Web: "codex takes --search before exec"},
		},
		{
			name: "--image present, image_generation false",
			answers: map[string]string{
				"--version": version, "exec --help": helpWithImage,
				"features list": "image_generation  stable  false\nimage_generation_animation  under development  true\n",
			},
			want: []string{See}, imageFlag: true,
		},
		{
			name: "--image absent, view_image enabled",
			answers: map[string]string{
				"--version": version, "exec --help": helpWithoutImage,
				"features list": "view_image  stable  true\n",
			},
			want: []string{See},
		},
		{
			name: "neither --image nor view_image, image_generation true",
			answers: map[string]string{
				"--version": version, "exec --help": helpWithoutImage,
				"features list": "image_generation  under development  true\nview_image  stable  false\n",
			},
			want: []string{ImageGen}, cliImageGen: true,
		},
		{
			name: "a read-only sandbox",
			answers: map[string]string{
				"--version": version, "exec --help": helpWithImage,
				"features list": "image_generation  stable  true\n",
			},
			sandbox: "read-only",
			want:    []string{See}, imageFlag: true, cliImageGen: true,
			detail: map[string]string{ImageGen: "codex has image_generation enabled, but"},
		},
		{
			name:    "the features list fails",
			answers: map[string]string{"--version": version, "exec --help": helpWithImage},
			want:    []string{See}, imageFlag: true,
			detail: map[string]string{ImageGen: "stub: no answer"},
		},
		{
			name:    "the features list fails and there is no --image",
			answers: map[string]string{"--version": version, "exec --help": helpWithoutImage},
			detail:  map[string]string{See: "stub: no answer"},
		},
		{
			name: "the features list is unreadable",
			answers: map[string]string{
				"--version": version, "exec --help": helpWithoutImage,
				"features list": "image_generation true (default)\nview_image: yes\n",
			},
			detail: map[string]string{ImageGen: "printed no feature"},
		},
		{
			name:    "only the help fails",
			answers: map[string]string{"--version": version, "features list": "view_image stable true\n"},
			want:    []string{See},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubCLI(t, "codex", tc.answers)
			sandbox := tc.sandbox
			if sandbox == "" {
				sandbox = "workspace-write"
			}
			caps := Detect(context.Background(), builderOnly(codexAgent(sandbox)), ProbeCLI)[0]
			wantCaps(t, caps, Probed, tc.want...)
			if caps.ImageFlag != tc.imageFlag || caps.CLIImageGen != tc.cliImageGen {
				t.Errorf("ImageFlag, CLIImageGen = %v, %v; want %v, %v",
					caps.ImageFlag, caps.CLIImageGen, tc.imageFlag, tc.cliImageGen)
			}
			for capability, want := range tc.detail {
				if got := result(t, caps, capability).Detail; !strings.Contains(got, want) {
					t.Errorf("%s detail = %q, want %q in it", capability, got, want)
				}
			}
		})
	}
}

// helpWithSearch is made up: codex-cli 0.172.0 lists the flag in its top-level
// help only, not in that of exec.
const helpWithSearch = "Options:\n      --search\n          Enable live web search\n"

func TestCodexWebSearch(t *testing.T) {
	// Prose about the flag, and a longer one, are not the flag.
	const without = "Options:\n      --search-context <N>\n          Unlike --search, this takes a size\n"
	for _, tc := range []struct {
		name    string
		answers map[string]string
		place   types.CodexSearch
		detail  string
		// asked is whether the top-level help was asked for.
		asked bool
	}{
		{"in the help of exec", map[string]string{"exec --help": helpWithSearch}, types.CodexSearchExec, "codex exec takes --search", false},
		{"only in the top-level help", map[string]string{"exec --help": without, "--help": helpWithSearch},
			types.CodexSearchTopLevel, "codex takes --search before exec", true},
		{"in neither", map[string]string{"exec --help": without, "--help": without}, types.CodexSearchNone, "codex has no --search flag", true},
		{"the top-level help fails", map[string]string{"exec --help": without}, types.CodexSearchNone, "codex exec has no --search, and `codex --help` failed", true},
		{"the help of exec fails", map[string]string{"--help": without}, types.CodexSearchNone, "`codex exec --help` failed", true},
		{"only the help of exec fails", map[string]string{"--help": helpWithSearch}, types.CodexSearchTopLevel, "codex takes --search before exec", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.answers["--version"] = "codex-cli 0.172.0\n"
			dir := stubCLI(t, "codex", tc.answers)
			cfg := parsed(t, m{"builder": m{"provider": "codex"}, "reviewer": m{"provider": "codex"}, "researcher": m{"provider": "codex"}})
			caps := Detect(context.Background(), cfg, ProbeCLI)
			researcher := of(caps, RoleResearcher)
			web := result(t, researcher, Web)
			if researcher.SearchFlag != tc.place || web.Available != (tc.place != types.CodexSearchNone) || !strings.Contains(web.Detail, tc.detail) {
				t.Errorf("place %q, web %+v; want place %q and %q", researcher.SearchFlag, web, tc.place, tc.detail)
			}
			if got := slices.Contains(calls(t, dir), "--help"); got != tc.asked {
				t.Errorf("codex --help was run: %v, want %v", got, tc.asked)
			}

			choice, err := Pick(cfg, caps, task("T1", plan.KindResearch))
			if tc.place == types.CodexSearchNone {
				if err == nil || !strings.Contains(err.Error(), tc.detail) {
					t.Errorf("Pick: %v, want the reason %q", err, tc.detail)
				}
			} else if err != nil || choice.ProducerSearch != tc.place {
				t.Errorf("Pick: %q, %v; want place %q", choice.ProducerSearch, err, tc.place)
			}
		})
	}

	t.Run("only a research task's producer searches", func(t *testing.T) {
		cfg := parsed(t, m{"builder": m{"provider": "codex"}, "reviewer": m{"provider": "codex"}, "researcher": m{"provider": "codex"}})
		caps := Detect(context.Background(), cfg, func(ctx context.Context, binary string, args ...string) (string, error) {
			if strings.Join(args, " ") == "exec --help" {
				return helpWithImage + helpWithSearch, nil
			}
			return healthy(ctx, binary, args...)
		})
		for _, kind := range []string{plan.KindDocument, plan.KindDesign, plan.KindAsset} {
			choice, err := Pick(cfg, caps, task("T1", kind))
			if err != nil || choice.Producer.Provider != "codex" || choice.ProducerSearch != types.CodexSearchNone {
				t.Errorf("%s: %+v, %v", kind, choice, err)
			}
		}
	})

	t.Run("the config narrows web but not what the CLI takes", func(t *testing.T) {
		stubCLI(t, "codex", map[string]string{"--version": "1.0", "exec --help": helpWithSearch})
		agent := codexAgent("read-only")
		agent.Capabilities = []string{See}
		caps := Detect(context.Background(), builderOnly(agent), ProbeCLI)[0]
		if caps.Has(Web) || caps.SearchFlag != types.CodexSearchExec {
			t.Errorf("web %v, place %q", caps.Has(Web), caps.SearchFlag)
		}
	})
}

func TestAFailedVersionMeansNothingIsAvailable(t *testing.T) {
	for _, tc := range []struct {
		provider string
		answers  map[string]string
	}{
		{"claude", nil},
		{"claude", map[string]string{"--version": "hello\n"}},
		{"codex", map[string]string{"exec --help": helpWithImage, "features list": "image_generation stable true\n"}},
	} {
		dir := stubCLI(t, tc.provider, tc.answers)
		agent := config.Agent{Provider: tc.provider, Sandbox: "workspace-write"}
		caps := Detect(context.Background(), builderOnly(agent), ProbeCLI)[0]
		wantCaps(t, caps, Probed)
		if got := calls(t, dir); !reflect.DeepEqual(got, []string{"--version"}) {
			t.Errorf("%s was run with %q, want only --version", tc.provider, got)
		}
	}
}

func TestProbeCLI(t *testing.T) {
	t.Run("a CLI that hangs is stopped at the limit", func(t *testing.T) {
		dir := stubCLI(t, "codex", map[string]string{"--version": "codex-cli 1.0.0\n"})
		if err := os.WriteFile(filepath.Join(dir, "hang"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		old := probeTimeout
		probeTimeout = 500 * time.Millisecond
		t.Cleanup(func() { probeTimeout = old })
		out, err := ProbeCLI(context.Background(), "codex", "--version")
		if out != "" || err == nil || !strings.Contains(err.Error(), "timed out after 500ms") {
			t.Errorf("got %q, %v; want a timeout", out, err)
		}
	})
	t.Run("a cancelled context starts nothing", func(t *testing.T) {
		dir := stubCLI(t, "codex", nil)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := ProbeCLI(ctx, "codex", "--version"); !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", err)
		}
		if got := calls(t, dir); len(got) != 0 {
			t.Errorf("codex was run with %q", got)
		}
	})
	t.Run("a missing CLI is an error", func(t *testing.T) {
		if _, err := ProbeCLI(context.Background(), "kalfa-no-such-cli", "--version"); err == nil {
			t.Error("no error")
		}
	})
}

func TestClaudeTools(t *testing.T) {
	for _, tc := range []struct {
		name              string
		tools, disallowed []string
		want              []string
	}{
		{"by default", nil, nil, []string{See, Web}},
		{"an empty tools list means all", []string{}, nil, []string{See, Web}},
		{"the default tool set", []string{"default"}, nil, []string{See, Web}},
		{"without Read among its tools", []string{"WebSearch", "WebFetch"}, nil, []string{Web}},
		{"one entry with several tools", []string{"Read,WebSearch WebFetch"}, nil, []string{See, Web}},
		{"with WebSearch only", []string{"Read", "WebSearch"}, nil, []string{See}},
		{"with WebFetch disallowed", nil, []string{"Bash", "WebFetch"}, []string{See}},
		{"with every WebFetch disallowed", nil, []string{"WebFetch(*)"}, []string{See}},
		{"with one entry disallowing two", nil, []string{"Bash(git push:*), Read"}, []string{Web}},
		{"with every tool disallowed", nil, []string{"*"}, nil},
		{"with some uses disallowed", nil, []string{"Read(.env)", "WebFetch(domain:example.com)"}, []string{See, Web}},
		{"with a tool of a longer name disallowed", nil, []string{"ReadMcpResource"}, []string{See, Web}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agent := claudeAgent()
			agent.Tools, agent.DisallowedTools = tc.tools, tc.disallowed
			caps := Detect(context.Background(), builderOnly(agent), healthy)[0]
			wantCaps(t, caps, Probed, tc.want...)
		})
	}
}

func TestCapabilitiesNarrows(t *testing.T) {
	t.Run("never widens a claude agent to image_gen", func(t *testing.T) {
		agent := claudeAgent()
		agent.Capabilities = []string{See, ImageGen}
		caps := Detect(context.Background(), builderOnly(agent), healthy)[0]
		wantCaps(t, caps, Probed, See)
		if got := result(t, caps, ImageGen).Detail; !strings.Contains(got, "asks for it") {
			t.Errorf("image_gen detail = %q, want it to say it was asked for", got)
		}
		if got := result(t, caps, Web).Detail; !strings.Contains(got, "narrows") {
			t.Errorf("web detail = %q, want it to say the config narrows it", got)
		}
	})
	t.Run("an empty list removes everything from a claude agent", func(t *testing.T) {
		agent := claudeAgent()
		agent.Capabilities = []string{}
		wantCaps(t, Detect(context.Background(), builderOnly(agent), healthy)[0], Probed)
	})
	t.Run("an empty list removes everything, but not what the CLI can do", func(t *testing.T) {
		agent := codexAgent("workspace-write")
		agent.Capabilities = []string{}
		caps := Detect(context.Background(), builderOnly(agent), healthy)[0]
		wantCaps(t, caps, Probed)
		if !caps.ImageFlag || !caps.CLIImageGen {
			t.Errorf("ImageFlag, CLIImageGen = %v, %v; want both", caps.ImageFlag, caps.CLIImageGen)
		}
	})
	t.Run("a failed probe stays failed when it is asked for", func(t *testing.T) {
		agent := claudeAgent()
		agent.Capabilities = []string{See}
		caps := Detect(context.Background(), builderOnly(agent), func(context.Context, string, ...string) (string, error) {
			return "2.1.354", errors.New("boom")
		})[0]
		wantCaps(t, caps, Probed)
		if got := result(t, caps, See).Detail; !strings.Contains(got, "boom") || !strings.Contains(got, "asks for it") {
			t.Errorf("see detail = %q", got)
		}
	})
}

func TestACommandAgentIsTakenAtItsWordAndNotRun(t *testing.T) {
	// The builder is claude, so the only process may be claude's version.
	command := "codex {prompt_file} {output_dir}"
	cfg := builderOnly(claudeAgent())
	cfg.Agents.Artist = &config.Agent{
		Provider: config.ProviderCommand, Command: &command, Capabilities: []string{ImageGen},
	}
	claudeDir := stubCLI(t, "claude", map[string]string{"--version": "2.1.354 (Claude Code)\n"})
	codexDir := stubCLI(t, "codex", nil)

	all := Detect(context.Background(), cfg, ProbeCLI)
	if len(all) != 2 || all[1].Role != "artist" {
		t.Fatalf("got %+v, want the builder and the artist", all)
	}
	wantCaps(t, all[1], Declared, ImageGen)
	if got := calls(t, codexDir); len(got) != 0 {
		t.Errorf("the artist's command was run with %q", got)
	}
	if got := calls(t, claudeDir); !reflect.DeepEqual(got, []string{"--version"}) {
		t.Errorf("claude was run with %q, want --version once", got)
	}
}

func TestDetectRunsEachCommandOnce(t *testing.T) {
	dir := stubCLI(t, "codex", map[string]string{
		"--version": "codex-cli 0.172.0\n", "exec --help": helpWithImage,
		"features list": "image_generation stable true\n",
	})
	cfg := builderOnly(codexAgent("workspace-write"))
	reviewer, researcher, artist := codexAgent("read-only"), codexAgent("read-only"), codexAgent("workspace-write")
	cfg.Agents.Reviewer, cfg.Agents.Researcher, cfg.Agents.Artist = &reviewer, &researcher, &artist

	all := Detect(context.Background(), cfg, ProbeCLI)

	roles := []string{}
	for _, caps := range all {
		roles = append(roles, caps.Role)
	}
	if want := []string{"builder", "reviewer", "researcher", "artist"}; !reflect.DeepEqual(roles, want) {
		t.Errorf("roles = %q, want %q", roles, want)
	}
	if !all[0].Has(ImageGen) || all[1].Has(ImageGen) || !all[3].Has(ImageGen) {
		t.Errorf("image_gen does not follow each agent's sandbox: %+v", all)
	}
	if got, want := calls(t, dir), []string{"--version", "exec --help", "features list", "--help"}; !reflect.DeepEqual(got, want) {
		t.Errorf("codex was run with %q, want %q", got, want)
	}
}
