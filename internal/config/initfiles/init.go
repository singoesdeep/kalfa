// Package initfiles is src/config/init.ts: the starter files `kalfa init`
// writes. It lives below internal/config rather than in it because it needs
// internal/doctor and internal/runner, which both import internal/config
// (ADR 0250).
package initfiles

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/doctor"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/runner"
)

// Template is one starter file: its repo-relative, forward-slashed path and
// its content.
type Template struct {
	Path    string
	Content string
}

// configPath is the starter config's path, the one file whose content
// depends on the machine and the repository.
const configPath = "kalfa.yaml"

// StarterFiles is starterFiles: what `kalfa init` puts in a repository, in
// the order it reports them. Without codex on PATH the config's reviewer is
// claude, a different and stronger model than the builder, read-only.
//
// The agent skill is written once per agent CLI rather than symlinked from
// one copy: a symlink checked into a repository does not survive Windows or
// a tarball, and these files are meant to be committed.
func StarterFiles(codexAvailable bool) []Template {
	return []Template{
		{configPath, config.ExampleConfigFor(codexAvailable)},
		{"kalfa.plan.json", config.ExamplePlan},
		{".claude/skills/kalfa/SKILL.md", config.AgentSkill},
		{".agents/skills/kalfa/SKILL.md", config.AgentSkill},
	}
}

// CodexOnPath is codexOnPath: whether the codex CLI resolves on PATH, by the
// same rules doctor uses.
func CodexOnPath(cwd string) bool {
	_, ok := doctor.ResolveExecutable("codex", cwd)
	return ok
}

// StarterFile is one file WriteStarterFiles considered.
type StarterFile struct {
	// Path is repo-relative and forward-slashed: what gets printed.
	Path    string
	Written bool
}

// WriteStarterFiles is writeStarterFiles. It never overwrites without
// force: `init` is the command people re-run to get the skill after
// upgrading kalfa, and an edited kalfa.yaml is the last thing that should be
// silently reset when they do.
//
// Where the TypeScript throws, it returns the error and no files list; the
// files before the failing one may already be written (ADR 0251).
func WriteStarterFiles(cwd string, force, codexAvailable bool) ([]StarterFile, error) {
	templates := StarterFiles(codexAvailable)
	result := make([]StarterFile, 0, len(templates))
	for _, tpl := range templates {
		path := filepath.Join(cwd, filepath.FromSlash(tpl.Path))
		if !force && exists(path) {
			result = append(result, StarterFile{Path: tpl.Path, Written: false})
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
			return nil, err
		}
		content := tpl.Content
		if tpl.Path == configPath {
			content = ConfigFor(cwd, content)
		}
		if err := os.WriteFile(path, []byte(content), 0o666); err != nil {
			return nil, err
		}
		result = append(result, StarterFile{Path: tpl.Path, Written: true})
	}
	return result, nil
}

// exists is existsSync: true when the path resolves, following links, to
// anything at all; any error reads as absent.
func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// ConfigFor is configFor: the starter config base, with isolation.setup
// filled in from the lockfile in cwd. A worktree run starts in a bare
// checkout, so leaving setup empty in a project with a lockfile means every
// gate fails on missing dependencies; init writes the install command it can
// see instead. Like String.prototype.replace with a string pattern, only the
// first occurrence of the placeholder is replaced.
//
// In a project with a frontend it also adds a commented screenshot gate to
// the end of the gate list.
func ConfigFor(cwd, base string) string {
	if setup := runner.DetectSetup(cwd); len(setup) > 0 {
		quoted := make([]string, len(setup))
		for i, c := range setup {
			quoted[i] = jsstr.Encode(c)
		}
		base = strings.Replace(base, config.SetupPlaceholder, "  setup: ["+strings.Join(quoted, ", ")+"]\n", 1)
	}
	if f, ok := detectFrontend(cwd); ok {
		base = strings.Replace(base, screensMarker, screensMarker+f.screensGate(), 1)
	}
	return base
}
