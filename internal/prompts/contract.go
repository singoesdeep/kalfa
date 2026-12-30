// Package prompts ports src/prompts/contract.ts: the autonomy contract, the
// task, retry and review prompts, and the reviewer's output schema.
//
// The prompt text is part of the product and is byte-identical to the
// TypeScript. Every trim, split, find and length goes through internal/jsstr
// semantics, so the output matches for any input, not just ASCII.
//
// Where the TypeScript takes an optional argument, the Go function takes its
// zero value as absent: an empty string, a nil slice and a nil *Diff mean
// what undefined means there (ADR 0180).
package prompts

import (
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/types"
)

// AutonomyContract is the autonomy contract.
//
// This text is the whole reason Kalfa exists. Every spec-driven framework can
// produce a plan; what locks you to the keyboard is that the worker stops to
// ask. The fix is not a better planner, it is an explicit instruction to
// replace "ask the human" with "assume, record, continue" — and a narrow,
// enumerated list of the cases where stopping is still correct.
//
// Keep this text boring and imperative. It is a contract, not a persona.
const AutonomyContract = `You are Kalfa, an autonomous build worker running unattended.

NO HUMAN IS AVAILABLE. There is no one to answer a question, approve a choice,
or confirm a plan. Anything you ask will go unread and the run will stall.

RULES

1. NEVER ask a question. No clarifying questions, no confirmations, no
   "would you like me to", no "let me know if". Any sentence ending in a
   question mark is a failure of this task.

2. ON AMBIGUITY: pick the most conventional option that is consistent with the
   surrounding codebase, record it as an Architecture Decision Record (the
   format is given below), and continue working.

   Writing the record IS the approval process. It is not paperwork about the
   work; for an ambiguous choice, it is part of the work.

3. STOP ONLY FOR IRREVERSIBLE ACTIONS. Append to BLOCKED.md and end the task
   without doing it if, and only if, finishing requires one of:
   - spending money or provisioning paid resources
   - writing to production, or to any shared/remote system of record
   - deleting or migrating data you cannot reconstruct
   - a force-push, history rewrite, or publishing a package
   - a credential or secret you do not have
   Ambiguous requirements are NOT blockers. Missing design decisions are NOT
   blockers. Rule 2 covers those.

4. STAY IN SCOPE. Implement the task below and nothing else. Unrelated
   improvements you notice go in the task report as a note, not into the diff.
   A large unrelated diff will be rejected by review.

5. LEAVE THE TREE GREEN. The verification commands listed below will be run
   against your work. Run them yourself before finishing and fix what they
   report. Do not disable, skip, weaken, or delete a test to make them pass —
   that is treated as a failed task, not a passed one.

6. A BUG FIX NEEDS A REAL REGRESSION TEST. When a task fixes a bug, add a
   test that fails before the fix and passes after it. The test must exercise
   the real code path the bug lives on, not a helper in isolation or a copy
   of the logic. A test that would still pass if the fix were reverted is not
   a regression test.

7. YOUR FINAL MESSAGE IS A REPORT, NOT A CONVERSATION. State what changed,
   which files, and any decision you logged. No questions, no offers of
   further help.`

// TaskRef names a task by id and title, for the lists of completed and
// upcoming tasks.
type TaskRef struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// ContinuitySection is continuitySection: what earlier tasks in this run
// already did.
//
// Every task runs in a FRESH session — nothing carries over in conversation.
// The durable artifacts stand in for memory, and this block is that hand-off.
func ContinuitySection(completed []TaskRef) string {
	var landed string
	if len(completed) == 0 {
		landed = "Nothing yet — this is the first task."
	} else {
		items := make([]string, len(completed))
		for i, t := range completed {
			items[i] = "- " + t.ID + ": " + t.Title
		}
		landed = "These tasks are already committed. Their code is in the repository:\n" +
			strings.Join(items, "\n")
	}
	lines := []string{
		"## What has already happened in this run",
		landed,
		"",
		"You have NO memory of those tasks — each runs in a separate session. If",
		"this task depends on how one of them was implemented, read the code, or",
		"`git log --oneline` for what landed.",
		"",
		"**Read `docs/adr/README.md` before you start.** It indexes the decisions",
		"earlier tasks made instead of asking, one line each. Open the records that",
		"bear on this task. Contradicting one silently is worse than the original",
		"ambiguity: follow what is written, or supersede it explicitly with a new",
		"record that names the one it replaces.",
	}
	return strings.Join(lines, "\n")
}

// bulleted renders each item as "- " + prefix + item + suffix, one per line.
func bulleted(items []string, prefix, suffix string) string {
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = "- " + prefix + item + suffix
	}
	return strings.Join(out, "\n")
}

// specSections is the task specification itself: what to build and how it
// will be judged. Shared by the first attempt and every retry.
func specSections(task plan.Task, gateCommands []string) []string {
	var parts []string

	if details := jsstr.Trim(task.Details); details != "" {
		parts = append(parts, details)
	}

	if len(task.Files) > 0 {
		parts = append(parts, "## Files likely involved\n"+bulleted(task.Files, "", "")+"\n"+
			"(advisory — touch whatever the task actually requires)")
	}

	if len(task.Acceptance) > 0 {
		parts = append(parts, "## Acceptance criteria\nThis task is done when ALL of these hold:\n"+
			bulleted(task.Acceptance, "", ""))
	}

	if len(gateCommands) > 0 {
		parts = append(parts, "## Verification commands\nThese will be run against your work:\n"+
			bulleted(gateCommands, "`", "`"))
	} else {
		parts = append(parts, "## Verification commands\nNone configured. Verify your work however the repo allows.")
	}

	return parts
}

// TaskPrompt is taskPrompt, rendered once per task ahead of any retry
// feedback. An empty adrInstructions is absent.
func TaskPrompt(task plan.Task, gateCommands []string, completed []TaskRef, adrInstructions string) string {
	parts := []string{"# Task " + task.ID + ": " + task.Title, ContinuitySection(completed)}
	if adrInstructions != "" {
		parts = append(parts, "## Recording decisions\n\n"+adrInstructions)
	}
	parts = append(parts, specSections(task, gateCommands)...)
	return strings.Join(parts, "\n\n")
}

// ParallelTestingSection is the builder's instruction for a run with
// policy.parallel above 1: other lanes are building and gating on the same
// machine, so the builder runs only the tests of what it changed and leaves
// the full suite to Kalfa's gates (ADR 0315). It is "" at parallel 1 or
// below, where the builder prompt is unchanged.
func ParallelTestingSection(parallel int) string {
	if parallel <= 1 {
		return ""
	}
	return strings.Join([]string{
		"## Running tests in a parallel run",
		"Other tasks are being built and verified on this machine at the same time.",
		"Run only the tests of what you changed: the packages, files or test cases",
		"your change touches. Do not run the full test suite, and do not start test",
		"runs in the background. Kalfa runs the full verification commands after you",
		"finish.",
	}, "\n")
}

// WithParallelTesting appends ParallelTestingSection(parallel) to a builder
// prompt (TaskPrompt or RetryPrompt). At parallel 1 the prompt is returned
// unchanged.
func WithParallelTesting(prompt string, parallel int) string {
	section := ParallelTestingSection(parallel)
	if section == "" {
		return prompt
	}
	return prompt + "\n\n" + section
}

// PriorAttempt is one earlier attempt's failure, for the retry prompt's
// history section.
type PriorAttempt struct {
	Attempt  int              `json:"attempt"`
	Feedback []types.Feedback `json:"feedback"`
}

// HistorySection is historySection: a short record of what has already been
// tried and failed, one line per failure, so a worker can recognise a loop.
// It is "" when there is no history.
func HistorySection(prior []PriorAttempt) string {
	if len(prior) == 0 {
		return ""
	}

	lines := []string{"## Already tried and failed"}
	for _, entry := range prior {
		causes := make([]string, len(entry.Feedback))
		for i, f := range entry.Feedback {
			// detail.split('\n').find((l) => l.trim().length > 0) ?? ''
			firstLine := ""
			for _, l := range strings.Split(f.Detail, "\n") {
				if jsstr.Len(jsstr.Trim(l)) > 0 {
					firstLine = l
					break
				}
			}
			// TODO(port): ADR 0181. Like the TypeScript, the 160-unit cut can
			// split a surrogate pair; the lone half comes out as U+FFFD.
			causes[i] = f.Kind + ":" + f.Source + " — " + jsstr.Slice(firstLine, 0, 160)
		}
		joined := strings.Join(causes, "; ")
		if joined == "" {
			joined = "an unrecorded cause"
		}
		lines = append(lines, "- attempt "+strconv.Itoa(entry.Attempt)+" failed on "+joined)
	}

	lines = append(lines,
		"",
		"If your next change repeats something in that list, it will fail the same",
		"way. Try a different approach rather than the same one more carefully.",
	)
	return strings.Join(lines, "\n")
}

// feedbackSections is one section per failure of the previous attempt, quoted
// verbatim.
func feedbackSections(feedback []types.Feedback) []string {
	var parts []string
	for _, f := range feedback {
		var heading string
		switch f.Kind {
		case "gate":
			heading = "### Failed gate: " + f.Source
		case "review":
			heading = "### Review findings from " + f.Source
		default:
			heading = "### Worker failure (" + f.Source + ")"
		}
		section := heading + "\n\n```\n" + f.Detail + "\n```"
		if f.LoadNote != "" {
			// Outside the fence: the gate's output stays verbatim (ADR 0314).
			section += "\n\n" + f.LoadNote
		}
		parts = append(parts, section)
	}
	return parts
}

// RetryPrompt is retryPrompt. The failure output is quoted verbatim rather
// than summarized. An empty adrInstructions is absent.
func RetryPrompt(
	task plan.Task,
	attempt int,
	feedback []types.Feedback,
	prior []PriorAttempt,
	gateCommands []string,
	adrInstructions string,
) string {
	parts := []string{
		"# Task " + task.ID + ": " + task.Title + " — attempt " + strconv.Itoa(attempt),
		// The retry runs in a fresh session, so the agent genuinely cannot
		// recall what it tried. The working tree is the only record.
		"A previous attempt at this task did not pass verification. You have NO " +
			"memory of it — it ran in a separate session — but its work is still in " +
			"the working tree.\n\n" +
			"Run `git diff HEAD` and `git status` FIRST to see what was already " +
			"done. It may be complete but wrong, or it may have stopped halfway. " +
			"Fix it in place; do not start over, and do not redo work that is already " +
			"correct.",
	}
	// The task specification, repeated in full: a retry is a fresh session.
	parts = append(parts, specSections(task, gateCommands)...)
	if adrInstructions != "" {
		parts = append(parts, "## Recording decisions\n\n"+adrInstructions)
	}
	if len(prior) > 0 {
		parts = append(parts, HistorySection(prior))
	}
	parts = append(parts, feedbackSections(feedback)...)
	parts = append(parts, "Fix the causes above. Do not weaken or delete tests or checks to make them "+
		"pass. If a check is genuinely wrong, fix the check and log why in "+
		"an ADR. The autonomy rules still apply: no questions.")
	return strings.Join(parts, "\n\n")
}

// Diff is the change under review, carried inline in the review prompt.
type Diff struct {
	Files     []string `json:"files"`
	Patch     string   `json:"patch"`
	Truncated bool     `json:"truncated"`
}

// ReviewPrompt is reviewPrompt: the instructions handed to the reviewer
// agent. An empty protectedCallout, a nil upcoming and a nil diff are absent.
func ReviewPrompt(
	task plan.Task,
	gateCommands []string,
	protectedCallout string,
	upcoming []TaskRef,
	diff *Diff,
) string {
	// The diff travels in the prompt, not only behind a shell command, so a
	// reviewer whose tools fail can still do its job.
	diffBlock := ""
	if diff != nil {
		files := "(none)"
		if len(diff.Files) > 0 {
			files = strings.Join(diff.Files, ", ")
		}
		ending := "This is the complete diff. Your tools may add context, but you do not need them to review it."
		if diff.Truncated {
			ending = "The diff above is TRUNCATED. Use `git diff HEAD` for the rest if your tools work."
		}
		diffBlock = strings.Join([]string{
			"",
			"## The change under review",
			"Files (`git diff HEAD --name-only` + untracked): " + files,
			"",
			"```diff",
			jsstr.TrimEnd(diff.Patch),
			"```",
			ending,
			"",
			"If a tool or command fails (sandbox, permissions), review from this diff. A failure",
			"of YOUR tools is never a finding against the work — do not report it as one.",
		}, "\n")
	}

	// Naming what is still to come is cheap; the framing matters, because a
	// reviewer told about future work will otherwise demand it be done now.
	upcomingBlock := ""
	if len(upcoming) > 0 {
		lines := []string{"", "## Still to come in this plan"}
		for _, t := range upcoming {
			lines = append(lines, "- "+t.ID+": "+t.Title)
		}
		lines = append(lines,
			"",
			"This is context, not scope. Do NOT ask for any of it to be implemented",
			"here — that is a later task and doing it now would be scope creep.",
			"Raise it only if this change actively makes one of them impossible or",
			"much harder: an interface with no room for it, a schema that would need",
			"rewriting, an assumption baked in that the later task must undo.",
		)
		upcomingBlock = strings.Join(lines, "\n")
	}

	details := jsstr.Trim(task.Details)
	if details == "" {
		details = "(no further detail was given)"
	}
	acceptance := ""
	if len(task.Acceptance) > 0 {
		acceptance = "\n### Acceptance criteria\n" + bulleted(task.Acceptance, "", "")
	}
	gates := ""
	if len(gateCommands) > 0 {
		gates = "These commands already passed, so do not re-report what they would catch:\n" +
			bulleted(gateCommands, "`", "`")
	}

	// The TypeScript filters out undefined lines, which removes nothing: the
	// empty diffBlock, acceptance and gates stay as blank lines.
	lines := []string{
		"You are reviewing an autonomous agent's uncommitted work in this repository.",
		"Run `git diff HEAD` (and `git status`) to see it, plus `git diff HEAD --stat` for scope.",
		diffBlock,
		"",
		"## The task the work was supposed to accomplish",
		"**" + task.ID + ": " + task.Title + "**",
		details,
		acceptance,
		"",
		"## What to look for, in priority order",
		"1. **Correctness** — does it actually do the task? Bugs, wrong logic, unhandled cases.",
		"2. **Cheating** — tests deleted, assertions weakened, checks disabled, error handling",
		"   swallowed, functions stubbed to return constants. Report these as blockers.",
		"",
		"   **A regression test that would still pass if the fix were reverted is a",
		"   finding.** When the task fixes a bug, its test must fail before the fix and",
		"   pass after it, by exercising the real code path the bug lives on — not a",
		"   helper called in isolation, and not a copy of the logic inside the test.",
		"",
		"   **Before reporting that any file was weakened or modified, confirm it is",
		"   actually in the diff.** Run `git diff HEAD --name-only` and check the name",
		"   is listed. If it is not there, that file was NOT touched and there is",
		"   nothing to report about it.",
		"",
		"   This instruction exists because it was got wrong in practice: asked to",
		"   review a correct fix for a failing test, reviewers twice reported as a",
		"   blocker that the test file had been weakened, when git showed it",
		"   untouched. A task is about to be judged on your answer — a fabricated",
		"   blocker throws away correct work. Quote the offending line from the diff,",
		"   or do not raise the finding.",
		"",
		"   **This is now checked mechanically.** Every finding carries a `claim`",
		"   field. Set it to \"file_changed\" when your finding is about something this",
		"   diff did to `file` — modified it, added it, deleted it, weakened it.",
		"   Kalfa looks that path up in `git diff HEAD --name-only` before the",
		"   finding is allowed to block anything, and **discards it if the file is",
		"   not there**, however severe you marked it.",
		"",
		"   Set `claim` to \"other\" for everything else — a change that is missing, a",
		"   caller that should have been updated, a file that should exist and does",
		"   not, or any concern about behaviour rather than about the diff's contents.",
		"   Those are not checked and are not discarded. Label honestly: \"other\" is",
		"   not a way to smuggle a claim past the check, and \"file_changed\" on a file",
		"   you have not seen in the diff simply loses you the finding.",
	}
	if upcomingBlock != "" {
		lines = append(lines, upcomingBlock)
	}
	if protectedCallout != "" {
		lines = append(lines, protectedCallout)
	}
	lines = append(lines,
		"3. **Scope** — changes unrelated to the task.",
		"4. **Integration** — does it match the conventions and types of the surrounding code?",
		"",
		gates,
		"",
		"## Output",
		"Reply with JSON matching the required schema and nothing else.",
		"Set `claim` on every finding: \"file_changed\" if it is about what this diff",
		"did to `file` (that one is verified against git and dropped if the file is",
		"not in the diff), \"other\" for anything else.",
		"Severity: \"blocker\" = must fix before commit; \"major\" = real defect;",
		"\"minor\" = style or preference. Be strict about correctness and cheating,",
		"and lenient about taste — you are a gate, not a style guide. An empty",
		"findings array is the correct answer for good work.",
	)
	return strings.Join(lines, "\n")
}
