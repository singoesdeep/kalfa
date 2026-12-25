// Package audit inspects an existing project so that `kalfa audit` can
// propose a config for it (docs/AUDIT.md).
package audit

import "strconv"

// Kind is what a check checks.
type Kind string

// The kinds of check. `go vet` is a lint.
const (
	KindFormat    Kind = "format"
	KindLint      Kind = "lint"
	KindTypecheck Kind = "typecheck"
	KindBuild     Kind = "build"
	KindTest      Kind = "test"
	KindE2E       Kind = "e2e"
)

// KindOrder is the order checks are listed and run in.
var KindOrder = []Kind{KindFormat, KindLint, KindTypecheck, KindBuild, KindTest, KindE2E}

// detailDefault is the Detail of a Source that is a language default rather
// than something the project wrote down.
const detailDefault = "default"

// Source is where a command came from.
type Source struct {
	// Repo-relative, with forward slashes.
	File string `json:"file"`
	// 1-based; 0 when unknown.
	Line   int    `json:"line,omitempty"`
	Detail string `json:"detail,omitempty"`
}

func (s Source) String() string {
	if s.Detail == detailDefault {
		return "language default (" + s.File + ")"
	}
	if s.Line == 0 {
		return "from " + s.File
	}
	return "from " + s.File + " line " + strconv.Itoa(s.Line)
}

// Candidate is a command that may be one of the project's checks.
type Candidate struct {
	Kind Kind `json:"kind"`
	// The repo-relative directory the command runs in, with forward
	// slashes. Empty for the root.
	Dir     string   `json:"dir,omitempty"`
	Run     string   `json:"run"`
	Sources []Source `json:"sources"`
}

// Command is the command line to run from the repository root. The form it
// takes for a directory works in cmd.exe and in sh.
func (c Candidate) Command() string {
	if c.Dir == "" {
		return c.Run
	}
	return `cd "` + c.Dir + `" && ` + c.Run
}

// IsDefault reports whether nothing but language defaults suggests the
// command.
func (c Candidate) IsDefault() bool {
	for _, s := range c.Sources {
		if s.Detail != detailDefault {
			return false
		}
	}
	return len(c.Sources) > 0
}

// Skipped is a command that was seen but is not run.
type Skipped struct {
	Command string `json:"command"`
	Reason  string `json:"reason"`
	Source  Source `json:"source"`
}

// Language is a language used in one directory of the project.
type Language struct {
	Name string `json:"name"`
	// The repo-relative file that shows it.
	Manifest string `json:"manifest"`
	// Set for the languages with more than one manager in use: javascript,
	// python and java. Empty for the others.
	PackageManager string `json:"packageManager,omitempty"`
}

// Existing is what the project already has. Each field is a sorted list of
// repo-relative paths.
type Existing struct {
	CI         []string `json:"ci"`
	Formatters []string `json:"formatters"`
	Linters    []string `json:"linters"`
	Hooks      []string `json:"hooks"`
	AgentDocs  []string `json:"agentDocs"`
	Docs       []string `json:"docs"`
	Licences   []string `json:"licences"`
}

// Project is what the files of a repository say about it.
type Project struct {
	Languages []Language `json:"languages"`
	// The files that declare a monorepo.
	Workspaces []string `json:"workspaces"`
	// The commands that install its dependencies.
	Install []string `json:"install"`
	Has     Existing `json:"has"`
}
