package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/config"
)

// initPath sets PATH to a single fresh directory, holding a fake codex
// (codex.cmd on Windows) when codex is true. The developer's real PATH is
// never consulted.
func initPath(t *testing.T, codex bool) {
	t.Helper()
	dir := t.TempDir()
	if codex {
		name := "codex"
		if runtime.GOOS == "windows" {
			name = "codex.cmd"
		}
		writeFile(t, filepath.Join(dir, name), "@echo off\n")
	}
	t.Setenv("PATH", dir)
	if runtime.GOOS == "windows" {
		t.Setenv("PATHEXT", ".COM;.EXE;.BAT;.CMD")
	}
}

const (
	initWrote = "wrote kalfa.yaml\n" +
		"wrote kalfa.plan.json\n" +
		"wrote .claude/skills/kalfa/SKILL.md\n" +
		"wrote .agents/skills/kalfa/SKILL.md\n"
	initSkipped = "skipped kalfa.yaml (exists — pass --force to overwrite)\n" +
		"skipped kalfa.plan.json (exists — pass --force to overwrite)\n" +
		"skipped .claude/skills/kalfa/SKILL.md (exists — pass --force to overwrite)\n" +
		"skipped .agents/skills/kalfa/SKILL.md (exists — pass --force to overwrite)\n"
	initNoCodex = "\ncodex is not on PATH, so the reviewer in kalfa.yaml is claude (opus, read-only)\n" +
		"reviewing a claude builder (sonnet). That works, but a reviewer from a different\n" +
		"vendor catches more — install codex and switch the reviewer if you can.\n"
	initClosing = "\nThe SKILL.md files let Claude Code and Codex drive kalfa for you: ask either\n" +
		"one to build something with kalfa and it will spec, plan and run it. Commit\n" +
		"them, so a teammate’s agent finds them too.\n\n" +
		"Next: edit kalfa.plan.json into real tasks, then `kalfa validate` and `kalfa run`.\n" +
		"Or skip the hand-editing: `kalfa spec \"<what you want built>\"`.\n"
)

func readText(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestInitCommand(t *testing.T) {
	starter := map[string]string{
		"kalfa.yaml":                    config.ExampleConfig,
		"kalfa.plan.json":               config.ExamplePlan,
		".claude/skills/kalfa/SKILL.md": config.AgentSkill,
		".agents/skills/kalfa/SKILL.md": config.AgentSkill,
	}

	t.Run("writes the starter files in an empty repo, with codex on PATH", func(t *testing.T) {
		repo := gitRepo(t)
		initPath(t, true)
		stdout, stderr, code := runIn(t, repo, "init")
		if stdout != initWrote+initClosing || stderr != "" || code != 0 {
			t.Fatalf("got %q %q %d", stdout, stderr, code)
		}
		for rel, want := range starter {
			if readText(t, filepath.Join(repo, filepath.FromSlash(rel))) != want {
				t.Errorf("%s differs from its template", rel)
			}
		}
	})

	t.Run("says why the reviewer is claude without codex on PATH", func(t *testing.T) {
		repo := gitRepo(t)
		initPath(t, false)
		stdout, stderr, code := runIn(t, repo, "init")
		if stdout != initWrote+initNoCodex+initClosing || stderr != "" || code != 0 {
			t.Fatalf("got %q %q %d", stdout, stderr, code)
		}
		if readText(t, filepath.Join(repo, "kalfa.yaml")) != config.ExampleConfigFor(false) {
			t.Error("kalfa.yaml is not the claude-reviewer template")
		}
	})

	t.Run("skips existing files without --force and overwrites with it", func(t *testing.T) {
		repo := gitRepo(t)
		initPath(t, true)
		if _, _, code := runIn(t, repo, "init"); code != 0 {
			t.Fatal("first init failed")
		}
		for rel := range starter {
			writeFile(t, filepath.Join(repo, filepath.FromSlash(rel)), "mine\n")
		}

		stdout, stderr, code := runIn(t, repo, "init")
		if stdout != initSkipped+initClosing || stderr != "" || code != 0 {
			t.Fatalf("second init: got %q %q %d", stdout, stderr, code)
		}
		for rel := range starter {
			if got := readText(t, filepath.Join(repo, filepath.FromSlash(rel))); got != "mine\n" {
				t.Errorf("%s overwritten without --force: %q", rel, got)
			}
		}

		for _, flag := range []string{"--force", "-f"} {
			for rel := range starter {
				writeFile(t, filepath.Join(repo, filepath.FromSlash(rel)), "mine\n")
			}
			stdout, stderr, code = runIn(t, repo, "init", flag)
			if stdout != initWrote+initClosing || stderr != "" || code != 0 {
				t.Fatalf("%s: got %q %q %d", flag, stdout, stderr, code)
			}
			for rel, want := range starter {
				if readText(t, filepath.Join(repo, filepath.FromSlash(rel))) != want {
					t.Errorf("%s: %s not overwritten", flag, rel)
				}
			}
		}
	})

	t.Run("puts the detected setup in kalfa.yaml when a lockfile is present", func(t *testing.T) {
		repo := gitRepo(t)
		initPath(t, true)
		writeFile(t, filepath.Join(repo, "pnpm-lock.yaml"), "")
		stdout, _, code := runIn(t, repo, "init")
		if stdout != initWrote+initClosing || code != 0 {
			t.Fatalf("got %q %d", stdout, code)
		}
		want := strings.Replace(config.ExampleConfig, config.SetupPlaceholder, "  setup: [\"pnpm install --frozen-lockfile\"]\n", 1)
		if want == config.ExampleConfig {
			t.Fatal("template lost its placeholder")
		}
		if readText(t, filepath.Join(repo, "kalfa.yaml")) != want {
			t.Error("kalfa.yaml does not carry the detected setup line")
		}
	})
}
