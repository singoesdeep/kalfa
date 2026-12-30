// Package planning ports src/plan/replan.ts and the planner helpers of
// src/plan/generate.ts: the read-only planner agent, recovering JSON from a
// model's reply, and replanning a run after a task blocks.
//
// It is not internal/plan because internal/config and internal/state import
// internal/plan, and planning needs both (ADR 0204). It also holds G4's plan
// generation: the interview and the plan prompt with its repair loop, and
// the generating half of src/spec/spec.ts (spec.go, ADR 0233).
package planning

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/types"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// plannerDeniedTools is PLANNER_DENIED_TOOLS: the tools a claude planner is
// never given, because they would let it change the tree.
var plannerDeniedTools = []string{"Edit", "Write", "NotebookEdit", "MultiEdit"}

// PlannerAgent is plannerAgent: a read-only agent that inspects the
// repository and must not modify it. An empty model is the TypeScript's
// absent (or empty) one: no model is set.
func PlannerAgent(model string) config.Agent {
	raw := map[string]any{"provider": "claude"}
	if model != "" {
		raw["model"] = model
	}
	raw["permission_mode"] = "acceptEdits"
	// Enforced by the CLI, not by asking nicely. A planner that edits code has
	// started the work before you have agreed to it.
	raw["disallowed_tools"] = []any{"Edit", "Write", "NotebookEdit", "MultiEdit"}
	raw["max_turns"] = 40
	raw["timeout_ms"] = 15 * 60 * 1000
	return mustAgent(raw)
}

func mustAgent(raw map[string]any) config.Agent {
	agent, issues := config.ParseAgent(raw)
	if len(issues) > 0 {
		// AgentSchema.parse throws; every input here is built to be valid.
		panic("planning: invalid planner agent: " + issues[0].Message)
	}
	return agent
}

// ConfiguredPlannerAgent is configuredPlannerAgent: the planner kalfa.yaml
// asks for, held read-only whatever it says. cfg nil is the TypeScript's
// undefined config; model nil is an omitted --model flag, and a non-nil
// empty model is an explicit empty --model flag.
//
// Without `agents.planner` this is exactly PlannerAgent(model). With it, the
// configured agent is used, model (even an empty one) replaces its model,
// and the write tools are denied: a claude planner gets `acceptEdits` and the
// four edit tools in `disallowed_tools`, a codex planner the `read-only`
// sandbox. bypassPermissions, or a writable sandbox, would let it start the
// work before anyone agreed to it.
func ConfiguredPlannerAgent(cfg *config.Config, model *string) config.Agent {
	if cfg == nil || cfg.Agents.Planner == nil {
		m := ""
		if model != nil {
			m = *model
		}
		return PlannerAgent(m)
	}
	override := *cfg.Agents.Planner
	agent := override
	agent.AllowedTools = cloneStrings(override.AllowedTools)
	agent.Tools = cloneStrings(override.Tools)
	agent.AddDirs = cloneStrings(override.AddDirs)
	// An explicit empty `--model ''` still replaces the configured model: the
	// provider adapters then omit their own --model flag, so the provider's
	// default model is used. Only an omitted flag keeps the configured one.
	if model != nil {
		m := *model
		agent.Model = &m
	} else if override.Model != nil {
		m := *override.Model
		agent.Model = &m
	}
	agent.DisallowedTools = uniqueStrings(append(cloneStrings(override.DisallowedTools), plannerDeniedTools...))
	if override.Provider == "claude" {
		agent.PermissionMode = "acceptEdits"
	} else {
		agent.Sandbox = "read-only"
	}
	return agent
}

func cloneStrings(s []string) []string {
	if s == nil {
		return nil
	}
	return append([]string{}, s...)
}

// uniqueStrings is [...new Set(s)]: first occurrences, in order.
func uniqueStrings(s []string) []string {
	out := make([]string, 0, len(s))
	seen := map[string]bool{}
	for _, v := range s {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// fencedJSON is /```(?:json)?\s*([\s\S]*?)```/. RE2's \s is narrower than
// JavaScript's, which only changes what leading white space the group
// starts with; the candidate is trimmed with JavaScript's trim either way.
var fencedJSON = regexp.MustCompile("```" + `(?:json)?\s*([\s\S]*?)` + "```")

// ExtractJSON is extractJson. Models wrap JSON in prose or fences even when
// told not to. Same recovery ladder as the review parser: strict, then
// fenced, then outermost braces. ok is false where the TypeScript returns
// undefined; a reply that is JSON null is (nil, true).
//
// The value is decoded by encoding/json (objects as map[string]any, numbers
// as float64), the form plan.ParsePlan and ParseRevisionPayload take.
func ExtractJSON(text string) (value any, ok bool) {
	candidates := []string{jsstr.Trim(text)}

	if m := fencedJSON.FindStringSubmatch(text); m != nil && m[1] != "" {
		candidates = append(candidates, jsstr.Trim(m[1]))
	}

	first := strings.Index(text, "{")
	last := strings.LastIndex(text, "}")
	if first != -1 && last > first {
		candidates = append(candidates, text[first:last+1])
	}

	for _, candidate := range candidates {
		var v any
		if err := json.Unmarshal([]byte(candidate), &v); err == nil {
			return v, true
		}
		// Try the next shape.
	}
	return nil, false
}

// PlannerUnavailableMessage is plannerUnavailableMessage: the one line that
// says the planner's provider, not the plan, is the problem.
func PlannerUnavailableMessage(provider string, failure types.ProviderFailure) string {
	return "planner unavailable: " + provider + ": " + failure.Message
}

// Question is one entry of QuestionSchema: a question the interview asks.
type Question struct {
	ID       string `json:"id"`
	Question string `json:"question"`
	// Why the answer changes the plan. Shown so you can judge if it matters.
	Why string `json:"why"`
	// The planner's own answer if you press Enter. Never empty.
	Suggested string `json:"suggested"`
}

// Answer is one answer the user gave to the interview.
type Answer struct {
	Question string
	Answer   string
	// True when the user pressed Enter and took the planner's suggestion.
	Defaulted bool
}

// parseQuestionsPayload is QuestionsPayload.safeParse: an object whose
// `questions` is an array of questions, each with string `id` and
// `question`, and `why` and `suggested` that are strings or absent (then
// empty). Unknown keys are stripped. ok is false where the parse fails.
func parseQuestionsPayload(raw any) ([]Question, bool) {
	root, isObj := raw.(map[string]any)
	if !isObj {
		return nil, false
	}
	list, isArr := root["questions"].([]any)
	if !isArr {
		return nil, false
	}
	out := make([]Question, 0, len(list))
	for _, item := range list {
		entry, isObj := item.(map[string]any)
		if !isObj {
			return nil, false
		}
		id, okID := entry["id"].(string)
		question, okQuestion := entry["question"].(string)
		if !okID || !okQuestion {
			return nil, false
		}
		why, okWhy := optionalString(entry, "why")
		suggested, okSuggested := optionalString(entry, "suggested")
		if !okWhy || !okSuggested {
			return nil, false
		}
		out = append(out, Question{ID: id, Question: question, Why: why, Suggested: suggested})
	}
	return out, true
}

// optionalString is z.string().default(""): an absent key is empty, and
// a present one must be a string (null is not).
func optionalString(entry map[string]any, key string) (string, bool) {
	v, present := entry[key]
	if !present {
		return "", true
	}
	s, isStr := v.(string)
	return s, isStr
}

// plannerRole is PLANNER_ROLE, the shared preamble. The planner is writing
// FOR an agent that cannot ask.
const plannerRole = `You are planning work for Kalfa, an unattended build runner.

Kalfa will execute your plan with no human present. Each task is handed to a
coding agent that CANNOT ask questions: anything you leave vague becomes an
assumption that agent makes alone, at 3am, and files as an ADR. Your job
is to leave as little to assumption as possible.

Tasks run ONE AT A TIME, in dependency order, each starting from the commit the
previous task produced. After each task, configured gates (typecheck, tests)
run, and a second model (ideally another vendor's) reviews the diff. A task that fails
its gates three times is abandoned and stashed.`

// InterviewPrompt is interviewPrompt: the single batch of questions, asked
// once.
func InterviewPrompt(goal string, maxQuestions int) string {
	return plannerRole + `

## The goal
` + goal + `

## Your job right now
Inspect this repository — its structure, conventions, test setup, existing
patterns — and work out what you would need to know to write a plan you would
not have to guess at.

Then ask AT MOST ` + strconv.Itoa(maxQuestions) + ` questions. This is the ONLY time you may ask.
There is no follow-up round.

Ask only about things that:
- change what gets built or how it is structured, AND
- you genuinely cannot determine by reading the repository

Do NOT ask about: code style, naming, formatting, library choice where the repo
already shows a preference, or anything a conventional default settles. Those
are your call — make them.

For every question, provide a "suggested" answer: the choice you would make if
nobody replied. It must be a real, specific answer, not "it depends". Most
users will press Enter, so treat the suggestion as your actual recommendation.

Reply with ONLY this JSON, no prose:
{"questions":[{"id":"q1","question":"...","why":"what this changes about the plan","suggested":"..."}]}

If the repository and goal are clear enough that you would not benefit from
asking anything, reply {"questions":[]}. That is a good outcome, not a failure.`
}

// PlanPrompt is planPrompt. An empty repair or spec is the TypeScript's
// undefined (both are only tested for truthiness there).
func PlanPrompt(goal string, answers []Answer, repair, spec string) string {
	return PlanPromptWithScreens(goal, answers, repair, spec, Screens{})
}

// PlanPromptWithScreens is PlanPrompt with, when screens has gates, a section
// about work that is judged on screen before the reply format.
func PlanPromptWithScreens(goal string, answers []Answer, repair, spec string, screens Screens) string {
	// A spec, when one exists, is the source of truth — the goal line is only a
	// pointer into it. Non-goals in particular have to reach the planner: they
	// are what stop it inventing tasks nobody asked for.
	specBlock := ""
	if spec != "" {
		specBlock = "\n## The specification\nThis is authoritative. Plan to it, and to nothing beyond it —\nespecially respect its non-goals.\n\n" + spec + "\n"
	}
	answersBlock := ""
	if len(answers) > 0 {
		lines := make([]string, len(answers))
		for i, a := range answers {
			accepted := ""
			if a.Defaulted {
				accepted = " (user accepted your suggestion)"
			}
			lines[i] = "- Q: " + a.Question + "\n  A: " + a.Answer + accepted
		}
		answersBlock = "\n## Answers you were given\n" + strings.Join(lines, "\n") + "\n"
	}

	repairBlock := ""
	if repair != "" {
		repairBlock = "\n## Your previous attempt was rejected\nThe plan you produced failed validation:\n```\n" + repair + "\n```\nFix exactly these problems. Do not restructure the rest.\n"
	}

	return plannerRole + `

## The goal
` + goal + `
` + specBlock + answersBlock + repairBlock + `
## Your job right now
Write the plan. Inspect the repository first if you have not already.

### What makes a good task
- **Small enough to verify.** One coherent change a reviewer can check in one
  sitting. If a task needs three unrelated things, it is three tasks.
- **Ordered by real dependency.** ` + bt + `deps` + bt + ` means "cannot start until that
  commit exists". Do not invent dependencies for tidiness — independent tasks
  should stay independent.
- **Self-contained ` + bt + `details` + bt + `.** Written for an agent that has never seen this
  plan, cannot see other tasks, and cannot ask you anything. Name the files,
  the existing patterns to follow, the edge cases that matter. This is the
  single highest-leverage field in the plan.
- **Machine-checkable ` + bt + `acceptance` + bt + `.** Prefer "returns 429 when over the
  limit" over "handles rate limiting well". Each criterion should be something
  a test could assert or a reviewer could confirm from the diff.
- **Tests belong inside the task that needs them**, not batched into a final
  "write tests" task. A task whose tests come later is a task that ships
  unverified.

### Hard rules
- The first task must be runnable against the repository as it exists today.
- Every ` + bt + `deps` + bt + ` entry must be an id defined in this same plan.
- No cycles.
- Prefer 3-12 tasks. If the goal genuinely needs more, split the goal instead
  and say so in the goal field.

` + screens.section() + `Reply with ONLY the JSON plan, no prose, no code fence:
{"version":1,"goal":"one sentence","tasks":[{"id":"T1","title":"...","details":"...","deps":[],"files":["..."],"acceptance":["..."]}]}`
}

// PlanGenerationError is PlanGenerationError: the planner did not produce
// what was asked for. LastOutput keeps its last raw reply, so the work is
// not lost.
type PlanGenerationError struct {
	Message    string
	LastOutput string
}

func (e *PlanGenerationError) Error() string { return e.Message }

// PlannerUnavailableError is PlannerUnavailableError: the planner's provider
// failed (docs/AUTOPILOT.md A0): logged out, out of quota, unreachable.
// Repairing the prompt cannot fix that, so no retry.
//
// It is also a PlanGenerationError, as the TypeScript subclass is: errors.As
// with a **PlanGenerationError target matches it through As (ADR 0226).
type PlannerUnavailableError struct {
	Provider   string
	Failure    types.ProviderFailure
	LastOutput string
}

func (e *PlannerUnavailableError) Error() string {
	return PlannerUnavailableMessage(e.Provider, e.Failure)
}

// As lets errors.As match a *PlannerUnavailableError as a
// *PlanGenerationError: the target receives a new PlanGenerationError with
// this error's message and last output.
func (e *PlannerUnavailableError) As(target any) bool {
	if t, ok := target.(**PlanGenerationError); ok {
		*t = &PlanGenerationError{Message: e.Error(), LastOutput: e.LastOutput}
		return true
	}
	return false
}

// jsSliceEnd is the end index Array.prototype.slice(0, end) uses on a list
// of length n.
func jsSliceEnd(end, n int) int {
	if end < 0 {
		end += n
		if end < 0 {
			end = 0
		}
	}
	if end > n {
		end = n
	}
	return end
}

// AskQuestions is askQuestions: the interview, in one batch. An error that
// Invoke returns is returned unchanged (ADR 0227).
func AskQuestions(ctx context.Context, planner agents.Invoker, goal, cwd string, maxQuestions int) ([]Question, float64, error) {
	run, err := planner.Invoke(ctx, InterviewPrompt(goal, maxQuestions), agents.InvokeOptions{Cwd: cwd})
	if err != nil {
		return nil, 0, err
	}

	if run.ProviderFailure != nil {
		return nil, 0, &PlannerUnavailableError{Provider: planner.Provider(), Failure: *run.ProviderFailure, LastOutput: run.Text}
	}
	if !run.Ok {
		msg := "planner failed"
		if run.Error != nil {
			msg = *run.Error
		}
		return nil, 0, &PlanGenerationError{Message: msg, LastOutput: run.Text}
	}

	value, ok := ExtractJSON(run.Text)
	var questions []Question
	if ok {
		questions, ok = parseQuestionsPayload(value)
	}
	if !ok {
		// An unreadable question list is not worth a retry round-trip; falling
		// through to generation without answers is a valid, cheaper outcome.
		return []Question{}, run.CostUsd, nil
	}
	return questions[:jsSliceEnd(maxQuestions, len(questions))], run.CostUsd, nil
}

// GenerateOptions is GenerateOptions. The TypeScript signal is the ctx
// argument of GeneratePlan.
type GenerateOptions struct {
	Goal    string
	Cwd     string
	Answers []Answer
	// The SPEC.md contents, when the project has one. Authoritative if
	// present. Empty means absent.
	Spec string
	// What the config says about screenshots. The zero value adds nothing to
	// the prompt.
	Screens Screens
	// Validation-repair attempts. A plan that never validates is not
	// written. 0 means the default, 3.
	MaxAttempts int
	// Called before each attempt with the problems the previous one left;
	// errors is empty on the first attempt.
	OnAttempt func(attempt int, errors string)
}

// GenerateResult is GenerateResult.
type GenerateResult struct {
	Plan     plan.Plan
	CostUsd  float64
	Attempts int
}

// GeneratePlan is generatePlan: ask for a plan, and hand each invalid one
// back with its problems until one validates or the attempts run out. An
// error that Invoke returns is returned unchanged (ADR 0227).
func GeneratePlan(ctx context.Context, planner agents.Invoker, opts GenerateOptions) (GenerateResult, error) {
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

		run, err := planner.Invoke(ctx, PlanPromptWithScreens(opts.Goal, opts.Answers, repairText, opts.Spec, opts.Screens), agents.InvokeOptions{Cwd: opts.Cwd})
		if err != nil {
			return GenerateResult{}, err
		}
		costUsd += run.CostUsd
		lastOutput = run.Text

		if run.ProviderFailure != nil {
			return GenerateResult{}, &PlannerUnavailableError{Provider: planner.Provider(), Failure: *run.ProviderFailure, LastOutput: run.Text}
		}
		if !run.Ok {
			msg := "the planner process failed"
			if run.Error != nil {
				msg = *run.Error
			}
			repair = &msg
			continue
		}

		value, ok := ExtractJSON(run.Text)
		if !ok {
			msg := "Your reply contained no parseable JSON object. Reply with JSON only."
			repair = &msg
			continue
		}

		parsed, issues := plan.ParsePlan(value)
		if len(issues) == 0 {
			return GenerateResult{Plan: parsed, CostUsd: costUsd, Attempts: attempt}, nil
		}

		msg := validation.FormatValidationErrors(issues)
		repair = &msg
	}

	// Refusing to write an invalid plan is the point: an unattended run against
	// a broken plan fails slowly and expensively, hours from now.
	problems := "unknown"
	if repair != nil {
		problems = *repair
	}
	return GenerateResult{}, &PlanGenerationError{
		Message:    "planner did not produce a valid plan in " + strconv.Itoa(maxAttempts) + " attempts. Last problems:\n" + problems,
		LastOutput: lastOutput,
	}
}
