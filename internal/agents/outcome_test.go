package agents

import (
	"regexp"
	"strings"
	"testing"
)

func strPtr(s string) *string { return &s }
func intPtr(n int) *int       { return &n }

// tests/provider.test.ts: describe('codexOutcome').
func TestCodexOutcome(t *testing.T) {
	base := func() CodexOutcomeInput {
		return CodexOutcomeInput{Stdout: "", Code: intPtr(0), TimedOut: false, TimeoutMs: 1000, Stderr: ""}
	}

	t.Run("prefers the written answer over stdout", func(t *testing.T) {
		in := base()
		in.AnswerFile = strPtr("{\"findings\":[]}\n")
		in.Stdout = "noise"
		out := CodexOutcome(in)
		if out.Text != `{"findings":[]}` || !out.OK {
			t.Fatalf("got %+v", out)
		}
	})

	t.Run("falls back to stdout when no answer file was written", func(t *testing.T) {
		in := base()
		in.Stdout = "  hello  "
		if got := CodexOutcome(in).Text; got != "hello" {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("accepts a timeout whose answer was already written, and says so", func(t *testing.T) {
		in := base()
		in.AnswerFile = strPtr(`{"findings":[]}`)
		in.Code = nil
		in.TimedOut = true
		out := CodexOutcome(in)
		if !out.OK || !out.Lingered || out.Error != "" || !strings.Contains(out.Note, "did not exit") {
			t.Fatalf("got %+v", out)
		}
		if want := "codex produced its answer but did not exit; killed after 1000ms and its written answer used"; out.Note != want {
			t.Fatalf("note %q, want %q", out.Note, want)
		}
	})

	// Without a file there is no evidence the agent finished anything, so a
	// timeout is what it has always been: the review did not happen.
	t.Run("still fails a timeout that produced no answer", func(t *testing.T) {
		in := base()
		in.Code = nil
		in.TimedOut = true
		in.Stdout = "partial chatter"
		out := CodexOutcome(in)
		if out.OK || !strings.Contains(out.Error, "timed out") || out.Note != "" {
			t.Fatalf("got %+v", out)
		}
		if out.Error != "timed out after 1000ms" {
			t.Fatalf("error %q", out.Error)
		}
	})

	t.Run("treats an empty answer file as no answer", func(t *testing.T) {
		in := base()
		in.AnswerFile = strPtr("   \n")
		in.Code = nil
		in.TimedOut = true
		if out := CodexOutcome(in); out.OK {
			t.Fatalf("got %+v", out)
		}
	})

	// Narrow on purpose: only a lingering process is forgiven.
	t.Run("does not forgive a non-zero exit just because a file exists", func(t *testing.T) {
		in := base()
		in.AnswerFile = strPtr(`{"findings":[]}`)
		in.Code = intPtr(1)
		in.Stderr = "boom"
		out := CodexOutcome(in)
		if out.OK || !strings.Contains(out.Error, "codex exited 1") {
			t.Fatalf("got %+v", out)
		}
		if out.Error != "codex exited 1: boom" {
			t.Fatalf("error %q", out.Error)
		}
	})
}

// tests/codex-cost.test.ts: describe('codexOutcome: killed for cost').
func TestCodexOutcomeKilledForCost(t *testing.T) {
	base := func() CodexOutcomeInput {
		return CodexOutcomeInput{Stdout: "", Code: nil, TimedOut: false, TimeoutMs: 1000, Stderr: "",
			BudgetKill: &BudgetKill{EstimateUsd: 2.5, BudgetUsd: 1}}
	}

	t.Run("is its own outcome, not a timeout", func(t *testing.T) {
		out := CodexOutcome(base())
		if out.OK || !out.BudgetExceeded || !regexp.MustCompile(`estimated cost`).MatchString(out.Error) ||
			regexp.MustCompile(`timed out`).MatchString(out.Error) {
			t.Fatalf("got %+v", out)
		}
		if want := "codex killed: estimated cost ~$2.5000 passed the remaining budget $1.0000"; out.Error != want {
			t.Fatalf("error %q, want %q", out.Error, want)
		}
	})

	// Usage arrives with the completed turn, so the answer is often already on
	// disk and already paid for. Discarding it would save nothing.
	t.Run("keeps an answer that was already written, and says so", func(t *testing.T) {
		in := base()
		in.AnswerFile = strPtr(`{"findings":[]}`)
		out := CodexOutcome(in)
		if !out.OK || !out.BudgetExceeded || !regexp.MustCompile(`answer used`).MatchString(out.Note) {
			t.Fatalf("got %+v", out)
		}
		if want := "codex killed: estimated cost ~$2.5000 passed the remaining budget $1.0000; its written answer used"; out.Note != want || out.Error != "" || out.Lingered {
			t.Fatalf("got %+v", out)
		}
	})
}

func TestCodexOutcomeExitText(t *testing.T) {
	t.Run("a nil exit code prints as null", func(t *testing.T) {
		out := CodexOutcome(CodexOutcomeInput{Code: nil, TimeoutMs: 1000, Stderr: "  killed\n"})
		if out.OK || out.Error != "codex exited null: killed" {
			t.Fatalf("got %+v", out)
		}
	})
	t.Run("keeps the last 2000 UTF-16 units of the trimmed stderr", func(t *testing.T) {
		stderr := "\n" + strings.Repeat("a", 10) + strings.Repeat("b", 2000) + " \n"
		out := CodexOutcome(CodexOutcomeInput{Code: intPtr(2), Stderr: stderr})
		if out.Error != "codex exited 2: "+strings.Repeat("b", 2000) {
			t.Fatalf("got %q", out.Error)
		}
	})
	t.Run("a timeout without an answer is an error even with exit code 0", func(t *testing.T) {
		out := CodexOutcome(CodexOutcomeInput{Code: intPtr(0), TimedOut: true, TimeoutMs: 5})
		if out.OK || out.Error != "timed out after 5ms" || out.Lingered {
			t.Fatalf("got %+v", out)
		}
	})
}
