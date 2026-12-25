package audit

import (
	"bytes"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/singoesdeep/kalfa/internal/runner"
)

// maxDepth is how many directories below the root the walk goes: a/b/c is
// read, a/b/c/d is not.
const maxDepth = 3

var skipDirs = []string{
	".git", ".kalfa", "node_modules", "vendor", "testdata",
	"dist", "build", "target", ".venv", "venv",
}

// Detect reads the project files under root and says what the project is and
// which commands look like its checks. It runs nothing and writes nothing.
//
// A file that is malformed or cannot be read yields no candidates and is not
// an error: the only error is a root that cannot be read.
func Detect(root string) (Project, []Candidate, error) {
	t, err := walk(root)
	if err != nil {
		return Project{}, nil, err
	}
	project := Project{
		Languages:  []Language{},
		Workspaces: []string{},
		Install:    runner.DetectSetup(root),
		Has:        t.existing(),
	}
	if len(project.Install) == 0 && t.has("", "uv.lock") {
		project.Install = []string{"uv sync --frozen"}
	}
	for _, dir := range t.dirs {
		project.Languages = append(project.Languages, t.languages(dir)...)
		project.Workspaces = append(project.Workspaces, t.workspaces(dir)...)
	}
	slices.Sort(project.Workspaces)

	candidates := append(t.manifestCandidates(""), t.taskCandidates()...)
	if len(t.languages("")) == 0 && !t.has("", "go.work") {
		for _, dir := range t.dirs {
			if dir != "" && !strings.Contains(dir, "/") {
				candidates = append(candidates, t.manifestCandidates(dir)...)
			}
		}
	}
	return project, mergeCandidates(candidates), nil
}

// tree is the listing of the directories detection looks at. Names are
// matched against the listing, never probed with stat: on a case-insensitive
// file system a probe for "makefile" finds "Makefile".
type tree struct {
	root string
	// Repo-relative directories with forward slashes, sorted; the root is "".
	dirs    []string
	entries map[string][]fs.DirEntry
}

// walk lists root and the directories below it. A directory entry's own type
// decides, so symlinks and junctions are not followed.
func walk(root string) (*tree, error) {
	t := &tree{root: root, entries: map[string][]fs.DirEntry{}}
	var visit func(dir string, depth int) error
	visit = func(dir string, depth int) error {
		entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(dir)))
		if err != nil {
			return err
		}
		t.dirs = append(t.dirs, dir)
		t.entries[dir] = entries
		if depth == maxDepth {
			return nil
		}
		for _, e := range entries {
			if e.IsDir() && !slices.Contains(skipDirs, e.Name()) {
				// A directory below the root that cannot be read is left out.
				_ = visit(path.Join(dir, e.Name()), depth+1)
			}
		}
		return nil
	}
	if err := visit("", 0); err != nil {
		return nil, err
	}
	slices.Sort(t.dirs)
	return t, nil
}

// files are the names of the regular files in dir that match one of the
// patterns: in the order of the patterns, then by name.
func (t *tree) files(dir string, patterns ...string) []string {
	var names []string
	for _, pattern := range patterns {
		for _, e := range t.entries[dir] {
			if ok, _ := path.Match(pattern, e.Name()); ok && e.Type().IsRegular() {
				names = append(names, e.Name())
			}
		}
	}
	return names
}

// first is the first of files, or empty.
func (t *tree) first(dir string, patterns ...string) string {
	if names := t.files(dir, patterns...); len(names) > 0 {
		return names[0]
	}
	return ""
}

func (t *tree) has(dir, name string) bool {
	return t.first(dir, name) != ""
}

// read is the content of a file without its byte order mark, and nothing
// when it cannot be read.
func (t *tree) read(dir, name string) []byte {
	data, err := os.ReadFile(filepath.Join(t.root, filepath.FromSlash(dir), name))
	if err != nil {
		return nil
	}
	return bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
}

// languages are the languages with a manifest in dir, sorted by name.
func (t *tree) languages(dir string) []Language {
	var found []Language
	add := func(name, manager string, manifests ...string) {
		if m := t.first(dir, manifests...); m != "" {
			found = append(found, Language{Name: name, Manifest: path.Join(dir, m), PackageManager: manager})
		}
	}
	add("csharp", "", "*.csproj")
	add("go", "", "go.mod")
	java := "gradle"
	if t.has(dir, "pom.xml") {
		java = "maven"
	}
	add("java", java, "pom.xml", "build.gradle", "build.gradle.kts")
	add("javascript", t.nodeManager(dir), "package.json")
	add("php", "", "composer.json")
	python := "pip"
	if t.above(dir, "uv.lock") != "" {
		python = "uv"
	}
	add("python", python, pythonManifests...)
	add("ruby", "", "Gemfile")
	add("rust", "", "Cargo.toml")
	return found
}

var pythonManifests = []string{"pyproject.toml", "requirements.txt", "requirements*.txt", "uv.lock"}

// above is the first of names in dir or in the nearest directory above it
// that has one. A workspace member's lockfile is the workspace's.
func (t *tree) above(dir string, names ...string) string {
	for {
		if name := t.first(dir, names...); name != "" {
			return name
		}
		if dir == "" {
			return ""
		}
		if dir = path.Dir(dir); dir == "." {
			dir = ""
		}
	}
}

// nodeManager is the package manager of the package.json in dir. Among
// several lockfiles the order is runner.LockfileSetup's, so the manager
// agrees with the install command.
func (t *tree) nodeManager(dir string) string {
	switch t.above(dir, "package-lock.json", "pnpm-lock.yaml", "yarn.lock", "bun.lockb", "bun.lock") {
	case "pnpm-lock.yaml":
		return "pnpm"
	case "yarn.lock":
		return "yarn"
	case "bun.lockb", "bun.lock":
		return "bun"
	}
	return "npm"
}

var cargoWorkspace = regexp.MustCompile(`(?m)^[ \t]*\[[ \t]*workspace[ \t]*\]`)

// workspaces are the files in dir that declare a monorepo.
func (t *tree) workspaces(dir string) []string {
	var found []string
	for _, name := range t.files(dir, "pnpm-workspace.yaml", "go.work") {
		found = append(found, path.Join(dir, name))
	}
	if t.has(dir, "package.json") && parsePackageJSON(t.read(dir, "package.json")).workspaces {
		found = append(found, path.Join(dir, "package.json"))
	}
	if t.has(dir, "Cargo.toml") && cargoWorkspace.Match(t.read(dir, "Cargo.toml")) {
		found = append(found, path.Join(dir, "Cargo.toml"))
	}
	return found
}

// existing is what the root already has.
func (t *tree) existing() Existing {
	list := func(dir string, patterns ...string) []string {
		found := []string{}
		for _, e := range t.entries[dir] {
			// A symlink counts: CLAUDE.md is often a link to AGENTS.md.
			if e.IsDir() {
				continue
			}
			for _, pattern := range patterns {
				if ok, _ := path.Match(pattern, e.Name()); ok {
					found = append(found, path.Join(dir, e.Name()))
					break
				}
			}
		}
		return found
	}
	withDir := func(found []string, name string) []string {
		for _, e := range t.entries[""] {
			if e.IsDir() && e.Name() == name {
				found = append(found, name)
			}
		}
		slices.Sort(found)
		return found
	}
	ci := slices.Concat(
		list("", ".gitlab-ci.yml", "azure-pipelines.yml", "Jenkinsfile", ".travis.yml"),
		list(".circleci", "config.yml"),
		list(".github/workflows", "*.yml", "*.yaml"),
	)
	slices.Sort(ci)
	if ci == nil {
		ci = []string{}
	}
	return Existing{
		CI: ci,
		Formatters: list("", ".prettierrc*", "prettier.config.*", "rustfmt.toml", ".rustfmt.toml",
			".editorconfig", ".clang-format"),
		Linters: list("", ".eslintrc*", "eslint.config.*", ".golangci.y*ml", ".golangci.toml",
			"ruff.toml", ".ruff.toml", ".flake8", "biome.json", "biome.jsonc", ".rubocop.yml",
			"clippy.toml", ".pylintrc"),
		Hooks:     withDir(list("", ".pre-commit-config.yaml", "lefthook.yml"), ".husky"),
		AgentDocs: list("", "CLAUDE.md", "AGENTS.md"),
		Docs:      withDir(list("", "README*", "CONTRIBUTING*"), "docs"),
		Licences:  list("", "LICENSE*", "LICENCE*", "COPYING*"),
	}
}

// manifestCandidates are the commands the language manifests in dir suggest:
// package.json scripts and the language defaults.
func (t *tree) manifestCandidates(dir string) []Candidate {
	var found []Candidate
	add := func(kind Kind, run string, source Source) {
		source.File = path.Join(dir, source.File)
		found = append(found, Candidate{Kind: kind, Dir: dir, Run: run, Sources: []Source{source}})
	}

	if t.has(dir, "package.json") {
		manager := t.nodeManager(dir)
		for _, s := range parsePackageJSON(t.read(dir, "package.json")).scripts {
			kind, ok := taskKinds[s.name]
			if ok && !strings.Contains(s.command, "no test specified") {
				add(kind, manager+" run "+s.name, Source{File: "package.json", Line: s.line})
			}
		}
	}

	goFile, packages := "", ""
	if t.has(dir, "go.mod") {
		goFile, packages = "go.mod", "./..."
	} else if t.has(dir, "go.work") {
		goFile, packages = "go.work", strings.Join(goWorkPackages(t.read(dir, "go.work")), " ")
	}
	if packages != "" {
		source := Source{File: goFile, Detail: detailDefault}
		add(KindBuild, "go build "+packages, source)
		add(KindLint, "go vet "+packages, source)
		add(KindTest, "go test "+packages, source)
	}

	if t.has(dir, "Cargo.toml") {
		add(KindTest, "cargo test", Source{File: "Cargo.toml", Detail: detailDefault})
	}

	if manifest := t.first(dir, pythonManifests...); manifest != "" && t.usesPytest(dir) {
		run := "pytest"
		if t.has(dir, "uv.lock") {
			run = "uv run --no-sync pytest"
		}
		add(KindTest, run, Source{File: manifest, Detail: detailDefault})
	}
	return found
}

// usesPytest reports whether anything in dir shows that its tests are
// pytest's.
func (t *tree) usesPytest(dir string) bool {
	if t.has(dir, "pytest.ini") || t.has(dir, "conftest.py") || t.has(path.Join(dir, "tests"), "conftest.py") {
		return true
	}
	for _, name := range t.files(dir, "pyproject.toml", "requirements*.txt") {
		if bytes.Contains(t.read(dir, name), []byte("pytest")) {
			return true
		}
	}
	return false
}

// taskCandidates are the targets of the root's Makefile and justfile. When
// there are several spellings, the file is the one make itself would read.
func (t *tree) taskCandidates() []Candidate {
	var found []Candidate
	add := func(tool, file string, tasks []task) {
		for _, task := range tasks {
			found = append(found, Candidate{
				Kind:    taskKinds[task.name],
				Run:     tool + " " + task.name,
				Sources: []Source{{File: file, Line: task.line}},
			})
		}
	}
	if file := t.first("", "GNUmakefile", "makefile", "Makefile"); file != "" {
		add("make", file, makeTargets(t.read("", file)))
	}
	if file := t.first("", "justfile", "Justfile", ".justfile"); file != "" {
		add("just", file, justRecipes(t.read("", file)))
	}
	return found
}

// mergeCandidates makes one candidate of those with the same Dir and Run,
// keeping every source, and sorts by Dir, then KindOrder, then Run.
func mergeCandidates(candidates []Candidate) []Candidate {
	merged := []Candidate{}
	for _, c := range candidates {
		i := slices.IndexFunc(merged, func(m Candidate) bool { return m.Dir == c.Dir && m.Run == c.Run })
		if i < 0 {
			c.Sources = slices.Clone(c.Sources)
			merged = append(merged, c)
			continue
		}
		for _, s := range c.Sources {
			if !slices.Contains(merged[i].Sources, s) {
				merged[i].Sources = append(merged[i].Sources, s)
			}
		}
	}
	for _, c := range merged {
		slices.SortFunc(c.Sources, func(a, b Source) int {
			if d := strings.Compare(a.File, b.File); d != 0 {
				return d
			}
			if d := a.Line - b.Line; d != 0 {
				return d
			}
			return strings.Compare(a.Detail, b.Detail)
		})
	}
	slices.SortFunc(merged, func(a, b Candidate) int {
		if d := strings.Compare(a.Dir, b.Dir); d != 0 {
			return d
		}
		if d := slices.Index(KindOrder, a.Kind) - slices.Index(KindOrder, b.Kind); d != 0 {
			return d
		}
		return strings.Compare(a.Run, b.Run)
	})
	return merged
}
