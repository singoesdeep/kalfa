// Package spec ports the reading half of src/spec/spec.ts: where the PRD and
// SPEC live, and ReadSpec. Generating and writing them (specPrompt,
// validateSpec, generateSpec, writeSpec) is in internal/planning (ADR 0233).
//
// A one-line goal string is a thin contract to hand an agent that will work
// unsupervised for hours. Two documents carry what it cannot infer:
//
//	PRD  — why this is being built, for whom, and what "working" means.
//	       Read by the planner. Rarely read by individual tasks.
//	SPEC — what exactly gets built: behaviour, contracts, and NON-GOALS.
//	       Read by the planner and available to every task.
package spec

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// DocsDir is DOCS_DIR.
const DocsDir = "docs"

// PRDPath is PRD_PATH, relative to the repository root.
var PRDPath = filepath.Join(DocsDir, "PRD.md")

// SPECPath is SPEC_PATH, relative to the repository root.
var SPECPath = filepath.Join(DocsDir, "SPEC.md")

// ReadSpec is readSpec: the spec as the planner's source of truth, trimmed.
// ok is false when there is no spec: no file, a file that cannot be read,
// or one that is empty after trimming.
//
// When it exists it replaces the one-line goal, which is why `kalfa plan` can
// be called with no argument once a spec is written.
func ReadSpec(cwd string) (text string, ok bool) {
	b, err := os.ReadFile(filepath.Join(cwd, SPECPath))
	if err != nil {
		return "", false
	}
	// readFileSync(path, 'utf8') decodes invalid bytes as U+FFFD.
	text = jsstr.Trim(strings.ToValidUTF8(string(b), "\uFFFD"))
	if text == "" {
		return "", false
	}
	return text, true
}
