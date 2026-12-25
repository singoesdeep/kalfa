package audit

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// fixture writes files, given by their forward-slash paths, to a new
// directory.
func fixture(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			files[p] = "dir"
			return err
		}
		data, err := os.ReadFile(p)
		files[p] = "file " + string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// describe renders a candidate as `kind | command | sources`.
func describe(candidates []Candidate) []string {
	out := []string{}
	for _, c := range candidates {
		var sources []string
		for _, s := range c.Sources {
			sources = append(sources, s.String())
		}
		out = append(out, string(c.Kind)+" | "+c.Command()+" | "+strings.Join(sources, ", "))
	}
	return out
}

func equal(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got %#v\nwant %#v", what, got, want)
	}
}

const pnpmPackage = `{
  "name": "shop",
  "jest": {
    "test": "not a script",
    "scripts": { "lint": "nor this" }
  },
  "scripts": {
    "build": "tsc -b",
    "dev": "vite",
    "test": "vitest run",
    "lint": "eslint .",
    "typecheck": "tsc --noEmit",
    "test:unit": "vitest unit",
    "e2e": "playwright test"
  }
}
`

func TestDetect(t *testing.T) {
	tests := []struct {
		name       string
		files      map[string]string
		languages  []Language
		workspaces []string
		install    []string
		candidates []string
	}{
		{
			name:      "go module",
			files:     map[string]string{"go.mod": "module x\n", "main.go": "package main\n"},
			languages: []Language{{Name: "go", Manifest: "go.mod"}},
			candidates: []string{
				"lint | go vet ./... | language default (go.mod)",
				"build | go build ./... | language default (go.mod)",
				"test | go test ./... | language default (go.mod)",
			},
		},
		{
			name: "go.work without a root go.mod",
			files: map[string]string{
				"go.work": "go 1.25\n\nuse ./single // the tool\nuse (\n\t./b\n\t\"./a dir\" // quoted\n\ta/\n\t../outside\n)\n" +
					"replace (\n\texample.com/x => ./c\n)\n",
				"a/go.mod": "module a\n",
				"b/go.mod": "module b\n",
			},
			languages:  []Language{{Name: "go", Manifest: "a/go.mod"}, {Name: "go", Manifest: "b/go.mod"}},
			workspaces: []string{"go.work"},
			candidates: []string{
				`lint | go vet "./a dir/..." ./a/... ./b/... ./single/... | language default (go.work)`,
				`build | go build "./a dir/..." ./a/... ./b/... ./single/... | language default (go.work)`,
				`test | go test "./a dir/..." ./a/... ./b/... ./single/... | language default (go.work)`,
			},
		},
		{
			name:       "go.work with a root go.mod",
			files:      map[string]string{"go.work": "use (\n\t.\n\t./a\n)\n", "go.mod": "module x\n"},
			languages:  []Language{{Name: "go", Manifest: "go.mod"}},
			workspaces: []string{"go.work"},
			candidates: []string{
				"lint | go vet ./... | language default (go.mod)",
				"build | go build ./... | language default (go.mod)",
				"test | go test ./... | language default (go.mod)",
			},
		},
		{
			name: "pnpm workspace",
			files: map[string]string{
				"package.json":              pnpmPackage,
				"pnpm-lock.yaml":            "lockfileVersion: '9.0'\n",
				"pnpm-workspace.yaml":       "packages: [packages/*]\n",
				"packages/api/package.json": `{"scripts":{"test":"vitest"}}`,
			},
			languages: []Language{
				{Name: "javascript", Manifest: "package.json", PackageManager: "pnpm"},
				{Name: "javascript", Manifest: "packages/api/package.json", PackageManager: "pnpm"},
			},
			workspaces: []string{"pnpm-workspace.yaml"},
			install:    []string{"pnpm install --frozen-lockfile"},
			candidates: []string{
				"lint | pnpm run lint | from package.json line 11",
				"typecheck | pnpm run typecheck | from package.json line 12",
				"build | pnpm run build | from package.json line 8",
				"test | pnpm run test | from package.json line 10",
				"e2e | pnpm run e2e | from package.json line 14",
			},
		},
		{
			name: "npm without a lockfile, with the placeholder test",
			files: map[string]string{
				"package.json": "\ufeff{\"workspaces\":[\"a\"],\r\n\"scripts\":{\r\n" +
					"\"test\":\"echo \\\"Error: no test specified\\\" && exit 1\",\r\n\"lint\":\"eslint .\",\"build\":7}}",
			},
			languages:  []Language{{Name: "javascript", Manifest: "package.json", PackageManager: "npm"}},
			workspaces: []string{"package.json"},
			candidates: []string{"lint | npm run lint | from package.json line 4"},
		},
		{
			name: "python with uv",
			files: map[string]string{
				"pyproject.toml": "[dependency-groups]\ndev = [\"pytest>=8\"]\n",
				"uv.lock":        "version = 1\n",
			},
			languages:  []Language{{Name: "python", Manifest: "pyproject.toml", PackageManager: "uv"}},
			install:    []string{"uv sync --frozen"},
			candidates: []string{"test | uv run --no-sync pytest | language default (pyproject.toml)"},
		},
		{
			name: "python with pip and a conftest.py in tests",
			files: map[string]string{
				"requirements-dev.txt": "requests\n",
				"requirements.txt":     "flask\n",
				"tests/conftest.py":    "",
			},
			languages:  []Language{{Name: "python", Manifest: "requirements.txt", PackageManager: "pip"}},
			candidates: []string{"test | pytest | language default (requirements.txt)"},
		},
		{
			name:      "python without pytest",
			files:     map[string]string{"pyproject.toml": "[project]\nname = \"x\"\n"},
			languages: []Language{{Name: "python", Manifest: "pyproject.toml", PackageManager: "pip"}},
		},
		{
			name: "none of these",
			files: map[string]string{
				"notes.txt": "hello\n", "src/main.c": "int main(){}\n",
				// Skipped, so not a language.
				"node_modules/x/package.json": "{}", "vendor/y/go.mod": "module y\n",
			},
		},
		{
			name: "makefile and justfile",
			files: map[string]string{
				"Makefile": ".PHONY: build test lint\nbuild := out\nlint ::= x\ntest: CFLAGS := -g\n" +
					"tests: build\n\techo\n  e2e:\n\ntest: build\n\tgo test\nbuild :\n\tgo build\ntest:\n",
				"justfile": "build := 'x'\nalias lint := check\n@build target='a: b' *flags: dep\n  x\ntest name:\n  x\n" +
					"lint +files:\n  x\ntypecheck:\n  x\ne2e +$args=(\"a\" + `b`):\n  x\n",
			},
			candidates: []string{
				"typecheck | just typecheck | from justfile line 9",
				"build | just build | from justfile line 3",
				"build | make build | from Makefile line 11",
				"test | make test | from Makefile line 9",
				"e2e | just e2e | from justfile line 11",
			},
		},
		{
			name: "malformed package.json",
			files: map[string]string{
				"package.json": "{\"workspaces\":[],\"scripts\":{\"test\":\"vitest\"},}",
				"yarn.lock":    "",
				"Cargo.toml":   "[workspace]\nmembers = [\"a\"]\n",
			},
			languages: []Language{
				{Name: "javascript", Manifest: "package.json", PackageManager: "yarn"},
				{Name: "rust", Manifest: "Cargo.toml"},
			},
			workspaces: []string{"Cargo.toml"},
			install:    []string{"yarn install --frozen-lockfile"},
			candidates: []string{"test | cargo test | language default (Cargo.toml)"},
		},
		{
			name: "child-directory manifests",
			files: map[string]string{
				"Makefile":         "lint:\n\ttrue\n",
				"api/go.mod":       "module api\n",
				"api/Makefile":     "e2e:\n\ttrue\n",
				"web/package.json": "{\n\"scripts\": {\n\"test\": \"vitest\"\n}\n}",
				"web/bun.lock":     "",
				"web/deep/go.mod":  "module deep\n",
				"tools/Makefile":   "test:\n\ttrue\n",
			},
			languages: []Language{
				{Name: "go", Manifest: "api/go.mod"},
				{Name: "javascript", Manifest: "web/package.json", PackageManager: "bun"},
				{Name: "go", Manifest: "web/deep/go.mod"},
			},
			candidates: []string{
				"lint | make lint | from Makefile line 1",
				`lint | cd "api" && go vet ./... | language default (api/go.mod)`,
				`build | cd "api" && go build ./... | language default (api/go.mod)`,
				`test | cd "api" && go test ./... | language default (api/go.mod)`,
				`test | cd "web" && bun run test | from web/package.json line 3`,
			},
		},
		{
			name: "a root manifest hides child candidates",
			files: map[string]string{
				"composer.json": "{}", "api/go.mod": "module api\n",
			},
			languages: []Language{{Name: "php", Manifest: "composer.json"}, {Name: "go", Manifest: "api/go.mod"}},
		},
		{
			name: "other languages, three directories deep",
			files: map[string]string{
				"Gemfile":             "",
				"a/pom.xml":           "",
				"a/build.gradle":      "",
				"b/build.gradle.kts":  "",
				"c/d/e/App.csproj":    "",
				"c/d/e/f/Deep.csproj": "",
			},
			languages: []Language{
				{Name: "ruby", Manifest: "Gemfile"},
				{Name: "java", Manifest: "a/pom.xml", PackageManager: "maven"},
				{Name: "java", Manifest: "b/build.gradle.kts", PackageManager: "gradle"},
				{Name: "csharp", Manifest: "c/d/e/App.csproj"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := fixture(t, tt.files)
			before := snapshot(t, root)
			project, candidates, err := Detect(root)
			if err != nil {
				t.Fatal(err)
			}
			equal(t, "files after Detect", snapshot(t, root), before)
			equal(t, "languages", project.Languages, append([]Language{}, tt.languages...))
			equal(t, "workspaces", project.Workspaces, append([]string{}, tt.workspaces...))
			equal(t, "install", project.Install, append([]string{}, tt.install...))
			equal(t, "candidates", describe(candidates), append([]string{}, tt.candidates...))
		})
	}
}

func TestDetectExisting(t *testing.T) {
	files := map[string]string{}
	for _, name := range []string{
		".github/workflows/b.yml", ".github/workflows/a.yaml", ".github/workflows/README.md",
		".gitlab-ci.yml", ".circleci/config.yml", "azure-pipelines.yml", "Jenkinsfile", ".travis.yml",
		".prettierrc.json", ".editorconfig", "eslint.config.mjs", ".golangci.yaml", "biome.jsonc",
		".husky/pre-commit", "lefthook.yml", "CLAUDE.md", "README.md", "docs/x.md", "CONTRIBUTING.md",
		"LICENSE", "LICENCE.txt", "COPYING", "sub/README.md",
	} {
		files[name] = ""
	}
	project, _, err := Detect(fixture(t, files))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "has", project.Has, Existing{
		CI: []string{
			".circleci/config.yml", ".github/workflows/a.yaml", ".github/workflows/b.yml",
			".gitlab-ci.yml", ".travis.yml", "Jenkinsfile", "azure-pipelines.yml",
		},
		Formatters: []string{".editorconfig", ".prettierrc.json"},
		Linters:    []string{".golangci.yaml", "biome.jsonc", "eslint.config.mjs"},
		Hooks:      []string{".husky", "lefthook.yml"},
		AgentDocs:  []string{"CLAUDE.md"},
		Docs:       []string{"CONTRIBUTING.md", "README.md", "docs"},
		Licences:   []string{"COPYING", "LICENCE.txt", "LICENSE"},
	})
}

// Empty lists are [], so a reader of the JSON need not handle null.
func TestDetectEmptyListsMarshalAsArrays(t *testing.T) {
	project, candidates, err := Detect(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal([]any{project, candidates})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "null") {
		t.Errorf("got %s", data)
	}
}

func TestDetectUnreadableRoot(t *testing.T) {
	if _, _, err := Detect(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("no error for a missing root")
	}
}

func TestDetectDoesNotFollowSymlinks(t *testing.T) {
	outside := fixture(t, map[string]string{"go.mod": "module x\n"})
	root := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skip("cannot create symlinks here: ", err)
	}
	project, candidates, err := Detect(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(project.Languages) != 0 || len(candidates) != 0 {
		t.Errorf("followed a symlink: %v %v", project.Languages, candidates)
	}
}

func TestMergeCandidates(t *testing.T) {
	script := Source{File: "package.json", Line: 4}
	def := Source{File: "go.mod", Detail: "default"}
	got := mergeCandidates([]Candidate{
		{Kind: KindTest, Run: "go test ./...", Sources: []Source{script}},
		{Kind: KindTest, Dir: "a", Run: "go test ./...", Sources: []Source{def}},
		{Kind: KindTest, Run: "go test ./...", Sources: []Source{def}},
	})
	equal(t, "merged", got, []Candidate{
		{Kind: KindTest, Run: "go test ./...", Sources: []Source{def, script}},
		{Kind: KindTest, Dir: "a", Run: "go test ./...", Sources: []Source{def}},
	})
	if got[0].IsDefault() || !got[1].IsDefault() {
		t.Error("IsDefault is true only when every source is a default")
	}
}

func TestSourceAndCommandStrings(t *testing.T) {
	equal(t, "line", Source{File: "ci.yml", Line: 31}.String(), "from ci.yml line 31")
	equal(t, "no line", Source{File: "ci.yml"}.String(), "from ci.yml")
	equal(t, "default", Source{File: "go.mod", Detail: "default"}.String(), "language default (go.mod)")
	equal(t, "root", Candidate{Run: "make test"}.Command(), "make test")
	equal(t, "dir", Candidate{Dir: "a/b", Run: "make test"}.Command(), `cd "a/b" && make test`)
}
