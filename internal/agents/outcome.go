package agents

import (
	"strconv"

	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// BudgetKill says Kalfa killed the process because its estimated cost passed
// the budget it was given.
type BudgetKill struct {
	EstimateUsd float64
	BudgetUsd   float64
}

// CodexOutcomeInput is the settled codex process codexOutcome judges.
type CodexOutcomeInput struct {
	// Contents of --output-last-message, or nil if it was never written.
	AnswerFile *string
	Stdout     string
	// Exit code; nil when the process was killed by a signal.
	Code      *int
	TimedOut  bool
	TimeoutMs int
	Stderr    string
	// Set when Kalfa killed the process for cost. Distinct from a timeout:
	// the process was not stuck, it was expensive.
	BudgetKill *BudgetKill
}

// CodexOutcomeResult is codexOutcome's verdict. Note and Error are "" when
// absent.
type CodexOutcomeResult struct {
	Text           string
	OK             bool
	Lingered       bool
	BudgetExceeded bool
	Note           string
	Error          string
}

// CodexOutcome is codexOutcome: whether a codex run produced its answer.
//
// A timeout holding a non-empty written answer is a process that would not
// leave, not a review that did not happen: the answer is used, with a note.
// A non-zero exit is never forgiven, and stdout is only a fallback text.
func CodexOutcome(in CodexOutcomeInput) CodexOutcomeResult {
	answer := ""
	if in.AnswerFile != nil {
		answer = jsstr.Trim(*in.AnswerFile)
	}
	text := answer
	if answer == "" {
		text = jsstr.Trim(in.Stdout)
	}

	if in.BudgetKill != nil {
		// Usage arrives when a turn completes, so by the time the estimate can
		// pass the budget the answer is often already on disk and paid for.
		what := "estimated cost ~$" + jsstr.ToFixed(in.BudgetKill.EstimateUsd, 4) + " passed the " +
			"remaining budget $" + jsstr.ToFixed(in.BudgetKill.BudgetUsd, 4)
		if answer != "" {
			return CodexOutcomeResult{Text: text, OK: true, BudgetExceeded: true, Note: "codex killed: " + what + "; its written answer used"}
		}
		return CodexOutcomeResult{Text: text, OK: false, BudgetExceeded: true, Error: "codex killed: " + what}
	}

	lingered := in.TimedOut && answer != ""
	ok := lingered || (in.Code != nil && *in.Code == 0 && !in.TimedOut)
	out := CodexOutcomeResult{Text: text, OK: ok, Lingered: lingered}
	timeout := strconv.Itoa(in.TimeoutMs) + "ms"
	if lingered {
		// Salvaged, never silently: a CLI that has to be killed every time
		// costs the whole timeout on every task.
		out.Note = "codex produced its answer but did not exit; killed after " + timeout + " and its written answer used"
	}
	if !ok {
		if in.TimedOut {
			out.Error = "timed out after " + timeout
		} else {
			code := "null"
			if in.Code != nil {
				code = strconv.Itoa(*in.Code)
			}
			out.Error = "codex exited " + code + ": " + jsstr.SliceFrom(jsstr.Trim(in.Stderr), -2000)
		}
	}
	return out
}
