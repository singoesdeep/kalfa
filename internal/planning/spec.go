package planning

// The generating half of src/spec/spec.ts: specPrompt, validateSpec,
// generateSpec and writeSpec. The reading half (DOCS_DIR, PRD_PATH,
// SPEC_PATH, readSpec) is internal/spec. Generation lives here because it
// needs the planner helpers, and internal/planning already imports
// internal/spec (ADR 0233).
//
// Non-goals earn their place on their own. The characteristic failure of an
// unattended agent is not doing too little, it is doing too much — adding
// caching nobody asked for, generalising a function used once. A written list
// of what is out of scope is the only thing the reviewer can hold a diff
// against when it looks for scope creep.

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/spec"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// SpecDocuments is SpecDocuments: the PRD and the SPEC, as markdown.
type SpecDocuments struct {
	PRD  string
	Spec string
}

// SpecPrompt is specPrompt. An empty repair is the TypeScript's undefined
// (it is only tested for truthiness there).
func SpecPrompt(goal string, answers []Answer, repair string) string {
	answersBlock := ""
	if len(answers) > 0 {
		lines := make([]string, len(answers))
		for i, a := range answers {
			accepted := ""
			if a.Defaulted {
				accepted = " (accepted your suggestion)"
			}
			lines[i] = "- Q: " + a.Question + "\n  A: " + a.Answer + accepted
		}
		answersBlock = "\n## Answers you were given\n" + strings.Join(lines, "\n") + "\n"
	}

	repairBlock := ""
	if repair != "" {
		repairBlock = "\n## Your previous attempt was rejected\n```\n" + repair + "\n```\nFix exactly these problems.\n"
	}

	return `You are writing the product and technical specification for work that will
be executed by autonomous agents with no human present.

## The goal
` + goal + `
` + answersBlock + repairBlock + `
## Your job
Inspect this repository first — its purpose, stack, conventions, existing
features. Then write two documents.

### PRD.md — why
- **Problem**: what is broken or missing today, concretely
- **Users**: who is affected and what they are trying to do
- **Success criteria**: how anyone would know this worked. Observable, not
  aspirational. "p95 webhook latency under 200ms", not "better performance"
- **Out of scope**: what this explicitly does not address
Keep it short. A PRD nobody reads is worse than no PRD.

### SPEC.md — what
- **Overview**: one paragraph
- **Behaviour**: what the system does, case by case, including error cases and
  edge cases. This is the bulk of the document
- **Interfaces and contracts**: function signatures, endpoints, schemas, config
  keys, or file formats that this work introduces or changes. Name them exactly
- **Data and state**: what is stored, where, and what happens on migration
- **Non-goals**: what an implementer might reasonably assume is included and is
  NOT. Be specific and slightly paranoid here
- **Open questions**: anything genuinely undecided, each with the default that
  will be taken if nobody decides

### The audience is not human
Every task built from this will be handed to an agent that cannot ask you
anything. Ambiguity you leave here becomes an assumption it makes alone. State
things that feel obvious — obvious to you is not present in its context.

Do not write implementation steps, task lists, or sequencing. That is the
plan's job, and it is generated separately from this.

Reply with ONLY this JSON, no prose, no code fence. Both values are markdown
documents as strings:
{"prd":"# Product Requirements\n\n...","spec":"# Specification\n\n..."}`
}

var (
	nonGoals  = regexp.MustCompile(`non-?goals?`)
	structure = regexp.MustCompile(`behaviou?r|## `)
)

// jsToLowerCase is String.prototype.toLowerCase for what validateSpec
// matches. Go's ToLower agrees with it except that JavaScript lowers U+0130
// (İ) to "i̇" (i and a combining dot above), where Go gives a bare "i".
func jsToLowerCase(s string) string {
	return strings.ToLower(strings.ReplaceAll(s, "İ", "i̇"))
}

// ValidateSpec is validateSpec. Structural checks only. Nothing here judges
// whether the content is right.
func ValidateSpec(docs SpecDocuments) []string {
	problems := []string{}
	lower := jsToLowerCase(docs.Spec)

	if !nonGoals.MatchString(lower) {
		problems = append(problems,
			"SPEC.md has no \"Non-goals\" section. It is required: it is the only thing "+
				"the reviewer can hold a diff against when checking for scope creep.")
	}
	if !structure.MatchString(lower) {
		problems = append(problems, "SPEC.md has no section headings — it must be a structured document.")
	}
	// /success criteria/i without the u flag matches no non-ASCII character
	// to an ASCII one, unlike Go's (?i), which folds ſ to s: so lower ASCII
	// letters only (asciiLower, replan.go).
	if !strings.Contains(asciiLower(docs.PRD), "success criteria") {
		problems = append(problems, "PRD.md has no \"Success criteria\" section.")
	}
	return problems
}

// parseSpecPayload is SpecPayload.safeParse over what ExtractJSON returned
// (present is false for the TypeScript's undefined): an object whose `prd`
// and `spec` are strings of at least 50 UTF-16 units. Unknown keys are
// stripped. It returns zod's issues in schema order.
func parseSpecPayload(raw any, present bool) (SpecDocuments, []validation.Issue) {
	if !present {
		return SpecDocuments{}, []validation.Issue{validation.Required(nil)}
	}
	root, isObj := raw.(map[string]any)
	if !isObj {
		return SpecDocuments{}, []validation.Issue{validation.InvalidType(nil, "object", validation.Kind(raw))}
	}
	var issues []validation.Issue
	field := func(key, tooShort string) string {
		path := []string{key}
		v, ok := root[key]
		if !ok {
			issues = append(issues, validation.Required(path))
			return ""
		}
		s, isStr := v.(string)
		if !isStr {
			issues = append(issues, validation.InvalidType(path, "string", validation.Kind(v)))
			return ""
		}
		if validation.StringLength(s) < 50 {
			issues = append(issues, validation.Custom(path, tooShort))
		}
		return s
	}
	docs := SpecDocuments{
		PRD:  field("prd", "PRD is too short to be useful"),
		Spec: field("spec", "SPEC is too short to be useful"),
	}
	return docs, issues
}

// GenerateSpecOptions is GenerateSpecOptions. The TypeScript signal is the
// ctx argument of GenerateSpec.
type GenerateSpecOptions struct {
	Goal    string
	Cwd     string
	Answers []Answer
	// Attempts before giving up. 0 means the default, 3.
	MaxAttempts int
	// Called before each attempt with the problems the previous one left;
	// problems is empty on the first attempt.
	OnAttempt func(attempt int, problems string)
}

// GenerateSpecResult is what generateSpec resolves to.
type GenerateSpecResult struct {
	Docs     SpecDocuments
	CostUsd  float64
	Attempts int
}

// GenerateSpec is generateSpec: ask for the PRD and SPEC, and hand each
// rejected pair back with its problems until one passes or the attempts run
// out. A provider failure returns *PlannerUnavailableError at once; an error
// that Invoke returns is returned unchanged (ADR 0227, ADR 0234).
func GenerateSpec(ctx context.Context, planner agents.Invoker, opts GenerateSpecOptions) (GenerateSpecResult, error) {
	maxAttempts := opts.MaxAttempts
	if maxAttempts == 0 {
		maxAttempts = 3
	}
	var repair *string
	costUsd := 0.0
	lastOutput := ""

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		repairText := ""
		if repair != nil {
			repairText = *repair
		}
		if opts.OnAttempt != nil {
			opts.OnAttempt(attempt, repairText)
		}

		run, err := planner.Invoke(ctx, SpecPrompt(opts.Goal, opts.Answers, repairText), agents.InvokeOptions{Cwd: opts.Cwd})
		if err != nil {
			return GenerateSpecResult{}, err
		}
		costUsd += run.CostUsd
		lastOutput = run.Text

		if run.ProviderFailure != nil {
			return GenerateSpecResult{}, &PlannerUnavailableError{Provider: planner.Provider(), Failure: *run.ProviderFailure, LastOutput: run.Text}
		}
		if !run.Ok {
			msg := "the planner process failed"
			if run.Error != nil {
				msg = *run.Error
			}
			repair = &msg
			continue
		}

		value, present := ExtractJSON(run.Text)
		docs, issues := parseSpecPayload(value, present)
		if len(issues) > 0 {
			// `${i.path.join('.')}: ${i.message}`: a root issue has an empty
			// path, so its line starts with ": ".
			lines := make([]string, len(issues))
			for i, issue := range issues {
				lines[i] = strings.Join(issue.Path, ".") + ": " + issue.Message
			}
			msg := strings.Join(lines, "\n")
			repair = &msg
			continue
		}

		problems := ValidateSpec(docs)
		if len(problems) == 0 {
			return GenerateSpecResult{Docs: docs, CostUsd: costUsd, Attempts: attempt}, nil
		}
		msg := strings.Join(problems, "\n")
		repair = &msg
	}

	problems := "unknown"
	if repair != nil {
		problems = *repair
	}
	return GenerateSpecResult{}, &PlanGenerationError{
		Message:    "the spec did not pass validation in " + strconv.Itoa(maxAttempts) + " attempts:\n" + problems,
		LastOutput: lastOutput,
	}
}

// WriteSpec is writeSpec: it creates docs/ under cwd and writes the PRD and
// SPEC there, each ending in a newline. It returns their paths relative to
// cwd, spec.PRDPath and spec.SPECPath.
func WriteSpec(cwd string, docs SpecDocuments) (prd, specPath string, err error) {
	if err := os.MkdirAll(filepath.Join(cwd, spec.DocsDir), 0o777); err != nil {
		return "", "", err
	}
	if err := os.WriteFile(filepath.Join(cwd, spec.PRDPath), []byte(withNewline(docs.PRD)), 0o666); err != nil {
		return "", "", err
	}
	if err := os.WriteFile(filepath.Join(cwd, spec.SPECPath), []byte(withNewline(docs.Spec)), 0o666); err != nil {
		return "", "", err
	}
	return spec.PRDPath, spec.SPECPath, nil
}

func withNewline(s string) string {
	if strings.HasSuffix(s, "\n") {
		return s
	}
	return s + "\n"
}
