package planning

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/spec"
	"github.com/singoesdeep/kalfa/internal/types"
)

// Ported from the 'spec validation' and 'specPrompt' describes of
// tests/board.test.ts, and the generateSpec cases of the 'a planner
// provider failure' describe of tests/generate.test.ts.

// specMatch is toMatch: text matches the RE2 form of the pattern.
func specMatch(t *testing.T, text, pattern string) {
	t.Helper()
	if !regexp.MustCompile(pattern).MatchString(text) {
		t.Fatalf("text does not match /%s/:\n%s", pattern, text)
	}
}

// padEnd is String.prototype.padEnd(n, ' ') for ASCII text.
func padEnd(s string, n int) string {
	if len(s) >= n {
		return s
	}
	return s + strings.Repeat(" ", n-len(s))
}

func TestSpecValidation(t *testing.T) {
	good := SpecDocuments{
		PRD:  padEnd("# PRD\n\n## Success criteria\n- p95 under 200ms\n", 60),
		Spec: padEnd("# Spec\n\n## Behaviour\nthings\n\n## Non-goals\n- not caching\n", 60),
	}

	t.Run("accepts a document with behaviour, non-goals and success criteria", func(t *testing.T) {
		if problems := ValidateSpec(good); problems == nil || len(problems) != 0 {
			t.Fatalf("problems = %q, want []", problems)
		}
	})

	t.Run("rejects a spec with no non-goals — the reviewer needs them for scope creep", func(t *testing.T) {
		docs := good
		docs.Spec = "# Spec\n\n## Behaviour\nthings\n"
		joined := strings.Join(ValidateSpec(docs), " ")
		specMatch(t, joined, `Non-goals`)
		specMatch(t, joined, `scope creep`)
	})

	t.Run("rejects a PRD with no success criteria", func(t *testing.T) {
		docs := good
		docs.PRD = "# PRD\n\n## Problem\nit is slow\n"
		specMatch(t, strings.Join(ValidateSpec(docs), " "), `Success criteria`)
	})
}

func TestSpecPrompt(t *testing.T) {
	t.Run("states that the audience cannot ask questions", func(t *testing.T) {
		specMatch(t, SpecPrompt("g", []Answer{}, ""), `(?i)audience is not human`)
		specMatch(t, SpecPrompt("g", []Answer{}, ""), `cannot ask you\s+anything`)
	})

	t.Run("demands observable success criteria rather than aspirations", func(t *testing.T) {
		specMatch(t, SpecPrompt("g", []Answer{}, ""), `Observable, not`)
	})

	t.Run("keeps sequencing out of the spec — that is the plan's job", func(t *testing.T) {
		specMatch(t, SpecPrompt("g", []Answer{}, ""), `Do not write implementation steps`)
	})
}

func TestGenerateSpecProviderFailure(t *testing.T) {
	cwd := t.TempDir()
	ctx := context.Background()
	fatal := types.ProviderFailure{Kind: types.ProviderFatal, Message: "Not logged in"}

	t.Run("makes generateSpec throw PlannerUnavailableError after one invoke", func(t *testing.T) {
		planner := failingProvider(fatal)
		_, err := GenerateSpec(ctx, planner, GenerateSpecOptions{Goal: "g", Cwd: cwd, Answers: []Answer{}, MaxAttempts: 3})

		asUnavailable(t, err)
		if err.Error() != "planner unavailable: claude: Not logged in" {
			t.Fatalf("message = %q", err.Error())
		}
		if len(planner.prompts) != 1 {
			t.Fatalf("calls = %d", len(planner.prompts))
		}
	})

	t.Run("leaves a generateSpec failure without providerFailure on the repair path", func(t *testing.T) {
		planner := &scriptedPlanner{script: []func() types.AgentRun{func() types.AgentRun {
			return types.AgentRun{Text: "", Ok: false, Error: strRef("exit 1"), CostUsd: 0, CostKnown: boolRef(true), DurationMs: 1}
		}}}

		_, err := GenerateSpec(ctx, planner, GenerateSpecOptions{Goal: "g", Cwd: cwd, Answers: []Answer{}, MaxAttempts: 2})
		asGenerationError(t, err)
		var unavailable *PlannerUnavailableError
		if errors.As(err, &unavailable) {
			t.Fatalf("error = %v, want no PlannerUnavailableError", err)
		}
		if len(planner.prompts) != 2 {
			t.Fatalf("calls = %d", len(planner.prompts))
		}
	})
}

// Not in the TypeScript: the repair loop's text and the accepted result.
func TestGenerateSpecRepair(t *testing.T) {
	ctx := context.Background()
	goodDocs := mustJSON(obj{
		"prd":  padEnd("# PRD\n\n## Success criteria\n- p95 under 200ms\n", 60),
		"spec": padEnd("# Spec\n\n## Behaviour\nthings\n\n## Non-goals\n- not caching\n", 60),
	})
	noNonGoals := mustJSON(obj{
		"prd":  padEnd("# PRD\n\n## Success criteria\n- p95 under 200ms\n", 60),
		"spec": padEnd("# Spec\n\n## Behaviour\nthings\n", 60),
	})

	t.Run("hands schema issues and validation problems back, then accepts", func(t *testing.T) {
		planner := stubPlanner([]string{"no json here", `{"prd":"short","spec":7}`, noNonGoals, goodDocs}, true)
		var repairs []string
		result, err := GenerateSpec(ctx, planner, GenerateSpecOptions{
			Goal: "g", Cwd: t.TempDir(), MaxAttempts: 4,
			OnAttempt: func(_ int, problems string) { repairs = append(repairs, problems) },
		})
		if err != nil {
			t.Fatal(err)
		}
		if result.Attempts != 4 {
			t.Fatalf("attempts = %d", result.Attempts)
		}
		closeTo(t, result.CostUsd, 0.2)
		if !strings.HasPrefix(result.Docs.Spec, "# Spec") || !strings.HasPrefix(result.Docs.PRD, "# PRD") {
			t.Fatalf("docs = %+v", result.Docs)
		}
		want := []string{
			"",
			": Required",
			"prd: PRD is too short to be useful\nspec: Expected string, received number",
			ValidateSpec(SpecDocuments{PRD: "success criteria", Spec: "## "})[0],
		}
		if strings.Join(repairs, "|") != strings.Join(want, "|") {
			t.Fatalf("repairs = %q, want %q", repairs, want)
		}
		if !strings.Contains(planner.prompts[1], "## Your previous attempt was rejected\n```\n: Required\n```") {
			t.Fatalf("second prompt has no repair block:\n%s", planner.prompts[1])
		}
	})

	t.Run("gives up with the last problems after maxAttempts", func(t *testing.T) {
		planner := stubPlanner([]string{"null"}, true)
		_, err := GenerateSpec(ctx, planner, GenerateSpecOptions{Goal: "g", Cwd: t.TempDir(), MaxAttempts: 2})
		gen := asGenerationError(t, err)
		if gen.Message != "the spec did not pass validation in 2 attempts:\n: Expected object, received null" {
			t.Fatalf("message = %q", gen.Message)
		}
		if gen.LastOutput != "null" {
			t.Fatalf("lastOutput = %q", gen.LastOutput)
		}
	})
}

func TestWriteSpec(t *testing.T) {
	t.Run("writes both files under a new docs directory and returns their relative paths", func(t *testing.T) {
		cwd := t.TempDir()
		prd, specPath, err := WriteSpec(cwd, SpecDocuments{PRD: "# PRD", Spec: "# Spec\n"})
		if err != nil {
			t.Fatal(err)
		}
		if prd != spec.PRDPath || specPath != spec.SPECPath {
			t.Fatalf("paths = %q, %q", prd, specPath)
		}
		if prd != filepath.Join("docs", "PRD.md") || specPath != filepath.Join("docs", "SPEC.md") {
			t.Fatalf("paths = %q, %q", prd, specPath)
		}
		if info, err := os.Stat(filepath.Join(cwd, "docs")); err != nil || !info.IsDir() {
			t.Fatalf("docs/ not created: %v", err)
		}
		for path, want := range map[string]string{prd: "# PRD\n", specPath: "# Spec\n"} {
			got, err := os.ReadFile(filepath.Join(cwd, path))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != want {
				t.Fatalf("%s = %q, want %q", path, got, want)
			}
		}
		if text, ok := spec.ReadSpec(cwd); !ok || text != "# Spec" {
			t.Fatalf("ReadSpec = %q, %v", text, ok)
		}
	})
}

// Not in the TypeScript: where JavaScript's toLowerCase and non-unicode /i
// differ from Go's ToLower and (?i).
func TestValidateSpecCaseFolding(t *testing.T) {
	prd := "## Success criteria"
	if p := ValidateSpec(SpecDocuments{PRD: "## ſuccess criteria", Spec: "## non-goals"}); len(p) != 1 {
		t.Fatalf("long s matched success criteria: %q", p)
	}
	if p := ValidateSpec(SpecDocuments{PRD: prd, Spec: "non-goals behavİour"}); len(p) != 1 {
		t.Fatalf("dotted capital I lowered to a bare i: %q", p)
	}
	if !regexp.MustCompile(`non-?goals?`).MatchString(jsToLowerCase("NON-GOALS")) {
		t.Fatal("NON-GOALS did not lower")
	}
}
