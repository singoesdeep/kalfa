package initfiles

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/config"
)

// withCodex sets PATH to a single fresh directory, holding a fake codex
// (codex.cmd on Windows) when present is true. The developer's real PATH is
// never consulted.
func withCodex(t *testing.T, present bool) {
	t.Helper()
	dir := t.TempDir()
	if present {
		name := "codex"
		if runtime.GOOS == "windows" {
			name = "codex.cmd"
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte("@echo off\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	if runtime.GOOS == "windows" {
		t.Setenv("PATHEXT", ".COM;.EXE;.BAT;.CMD")
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustWrite(t *testing.T, cwd string, force, codexAvailable bool) []StarterFile {
	t.Helper()
	files, err := WriteStarterFiles(cwd, force, codexAvailable)
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func find(files []StarterFile, path string) StarterFile {
	for _, f := range files {
		if f.Path == path {
			return f
		}
	}
	return StarterFile{Path: "<missing " + path + ">"}
}

func loadConfig(t *testing.T, cwd string) config.Config {
	t.Helper()
	cfg, _, err := config.LoadConfig(cwd, "")
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// tests/init.test.ts, describe('writeStarterFiles').
func TestWriteStarterFiles(t *testing.T) {
	t.Run("writes every starter file, creating nested skill directories", func(t *testing.T) {
		cwd := t.TempDir()
		withCodex(t, true)
		result := mustWrite(t, cwd, false, CodexOnPath(cwd))

		if len(result) != 4 {
			t.Fatalf("got %d files", len(result))
		}
		for _, f := range result {
			if !f.Written {
				t.Errorf("%s not written", f.Path)
			}
		}
		for _, tpl := range StarterFiles(true) {
			if read(t, filepath.Join(cwd, filepath.FromSlash(tpl.Path))) == "" {
				t.Errorf("%s is empty", tpl.Path)
			}
		}
	})

	t.Run("installs the same skill for both agent CLIs", func(t *testing.T) {
		cwd := t.TempDir()
		withCodex(t, true)
		mustWrite(t, cwd, false, CodexOnPath(cwd))

		for _, rel := range []string{".claude/skills/kalfa/SKILL.md", ".agents/skills/kalfa/SKILL.md"} {
			if read(t, filepath.Join(cwd, filepath.FromSlash(rel))) != config.AgentSkill {
				t.Errorf("%s is not AGENT_SKILL", rel)
			}
		}
	})

	t.Run("leaves existing files alone without --force", func(t *testing.T) {
		cwd := t.TempDir()
		withCodex(t, true)
		write(t, filepath.Join(cwd, "kalfa.yaml"), "mine\n")

		result := mustWrite(t, cwd, false, CodexOnPath(cwd))

		if find(result, "kalfa.yaml").Written {
			t.Error("kalfa.yaml reported written")
		}
		if got := read(t, filepath.Join(cwd, "kalfa.yaml")); got != "mine\n" {
			t.Errorf("kalfa.yaml = %q", got)
		}
		// the ones that did not exist are still written
		if !find(result, ".agents/skills/kalfa/SKILL.md").Written {
			t.Error(".agents/skills/kalfa/SKILL.md not written")
		}
	})

	t.Run("overwrites with force, including a stale skill", func(t *testing.T) {
		cwd := t.TempDir()
		withCodex(t, true)
		skill := filepath.Join(cwd, ".claude", "skills", "kalfa", "SKILL.md")
		write(t, skill, "old skill\n")

		mustWrite(t, cwd, true, CodexOnPath(cwd))

		if read(t, skill) != config.AgentSkill {
			t.Error("stale skill not overwritten")
		}
	})
}

// tests/init.test.ts, describe('kalfa init fills isolation.setup from the lockfile').
func TestInitFillsSetupFromLockfile(t *testing.T) {
	t.Run("has the placeholder it replaces", func(t *testing.T) {
		if !strings.Contains(config.ExampleConfig, config.SetupPlaceholder) {
			t.Error("EXAMPLE_CONFIG lacks SETUP_PLACEHOLDER")
		}
	})

	for _, tc := range [][2]string{
		{"package-lock.json", "npm ci"},
		{"pnpm-lock.yaml", "pnpm install --frozen-lockfile"},
		{"yarn.lock", "yarn install --frozen-lockfile"},
		{"bun.lockb", "bun install"},
	} {
		lockfile, command := tc[0], tc[1]
		t.Run(lockfile+" -> "+command, func(t *testing.T) {
			cwd := t.TempDir()
			withCodex(t, true)
			write(t, filepath.Join(cwd, lockfile), "")
			mustWrite(t, cwd, false, CodexOnPath(cwd))

			cfg := loadConfig(t, cwd)
			if !reflect.DeepEqual(cfg.Isolation.Setup, []string{command}) {
				t.Errorf("setup = %q, want [%q]", cfg.Isolation.Setup, command)
			}
			if cfg.Isolation.Mode != "worktree" {
				t.Errorf("mode = %q", cfg.Isolation.Mode)
			}
			wantLine := "  setup: [\"" + command + "\"]\n"
			if !strings.Contains(read(t, filepath.Join(cwd, "kalfa.yaml")), wantLine) {
				t.Errorf("kalfa.yaml lacks %q", wantLine)
			}
		})
	}

	t.Run("leaves setup empty without a lockfile", func(t *testing.T) {
		cwd := t.TempDir()
		if got := ConfigFor(cwd, config.ExampleConfig); got != config.ExampleConfig {
			t.Error("ConfigFor changed the config without a lockfile")
		}
		write(t, filepath.Join(cwd, "kalfa.yaml"), config.ExampleConfig)
		cfg := loadConfig(t, cwd)
		if cfg.Isolation.Setup == nil || len(cfg.Isolation.Setup) != 0 {
			t.Errorf("setup = %#v, want []", cfg.Isolation.Setup)
		}
	})
}

// tests/init.test.ts, describe('AGENT_SKILL').
func TestAgentSkill(t *testing.T) {
	t.Run("opens with name and description frontmatter", func(t *testing.T) {
		parts := strings.Split(config.AgentSkill, "---\n")
		if !strings.HasPrefix(config.AgentSkill, "---\n") {
			t.Error("does not open with ---")
		}
		if len(parts) < 2 {
			t.Fatal("no frontmatter")
		}
		frontmatter := parts[1]
		if !regexp.MustCompile(`(?m)^name: kalfa$`).MatchString(frontmatter) {
			t.Error("no name: kalfa")
		}
		if !regexp.MustCompile(`(?m)^description: .+`).MatchString(frontmatter) {
			t.Error("no description")
		}
	})

	t.Run("tells the agent the two things that hang or waste a run", func(t *testing.T) {
		for _, s := range []string{"--no-interview", "detached"} {
			if !strings.Contains(config.AgentSkill, s) {
				t.Errorf("lacks %q", s)
			}
		}
	})
}

// tests/reviewer-setup.test.ts, describe('kalfa init picks the reviewer by
// what is installed').
func TestInitPicksReviewer(t *testing.T) {
	t.Run("writes a codex reviewer when codex is available", func(t *testing.T) {
		cwd := t.TempDir()
		withCodex(t, true)
		if !CodexOnPath(cwd) {
			t.Fatal("fake codex not found on PATH")
		}
		mustWrite(t, cwd, false, true)
		cfg := loadConfig(t, cwd)
		if cfg.Agents.Reviewer == nil || cfg.Agents.Reviewer.Provider != "codex" {
			t.Errorf("reviewer = %+v", cfg.Agents.Reviewer)
		}
		if read(t, filepath.Join(cwd, "kalfa.yaml")) != config.ExampleConfig {
			t.Error("kalfa.yaml is not EXAMPLE_CONFIG")
		}
	})

	t.Run("writes a stronger, read-only claude reviewer when it is not", func(t *testing.T) {
		cwd := t.TempDir()
		withCodex(t, false)
		if CodexOnPath(cwd) {
			t.Fatal("codex found on an empty PATH")
		}
		mustWrite(t, cwd, false, false)
		text := read(t, filepath.Join(cwd, "kalfa.yaml"))
		cfg := loadConfig(t, cwd)
		reviewer := cfg.Agents.Reviewer
		if reviewer == nil {
			t.Fatal("no reviewer")
		}
		if reviewer.Provider != "claude" {
			t.Errorf("provider = %q", reviewer.Provider)
		}
		if cfg.Agents.Builder.Model == nil || *cfg.Agents.Builder.Model != "sonnet" {
			t.Errorf("builder model = %v", cfg.Agents.Builder.Model)
		}
		if reviewer.Model == nil || *reviewer.Model != "opus" {
			t.Errorf("reviewer model = %v", reviewer.Model)
		}
		if reviewer.PermissionMode != "dontAsk" {
			t.Errorf("permission_mode = %q", reviewer.PermissionMode)
		}
		if !reflect.DeepEqual(reviewer.DisallowedTools, []string{"Edit", "Write", "MultiEdit", "NotebookEdit"}) {
			t.Errorf("disallowed_tools = %q", reviewer.DisallowedTools)
		}
		if !slices.Contains(reviewer.AllowedTools, "Bash(git diff:*)") {
			t.Errorf("allowed_tools = %q", reviewer.AllowedTools)
		}
		if !reflect.DeepEqual(reviewer.Tools, []string{"Read", "Grep", "Glob", "Bash"}) {
			t.Errorf("tools = %q", reviewer.Tools)
		}
		if reviewer.StrictMCPConfig == nil || !*reviewer.StrictMCPConfig {
			t.Errorf("strict_mcp_config = %v", reviewer.StrictMCPConfig)
		}
		if !regexp.MustCompile(`DIFFERENT\s+# vendor is better still`).MatchString(text) {
			t.Error("lacks the different-vendor note")
		}
	})

	t.Run("produces templates the loader accepts, with the new policy fields", func(t *testing.T) {
		cwd := t.TempDir()
		for _, codexAvailable := range []bool{true, false} {
			write(t, filepath.Join(cwd, "kalfa.yaml"), config.ExampleConfigFor(codexAvailable))
			cfg := loadConfig(t, cwd)
			if !slices.Contains(cfg.Policy.DenyCommands, "Bash(git push:*)") {
				t.Errorf("codex %v: deny_commands = %q", codexAvailable, cfg.Policy.DenyCommands)
			}
			if cfg.Pricing == nil || len(cfg.Pricing) != 0 {
				t.Errorf("codex %v: pricing = %#v", codexAvailable, cfg.Pricing)
			}
		}
	})
}
