package audit

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/singoesdeep/kalfa/internal/followup"
	"github.com/singoesdeep/kalfa/internal/plan"
)

// auditRun is the run id and the task of the audit's findings.
const auditRun = "audit"

// Limits of a finding's message, in characters.
const (
	maxMessageChars     = 600
	maxMessageCommand   = 200
	maxMessageTests     = 150
	maxMessageTailLines = 5
)

// Findings is one ledger entry for each check that failed, timed out or is
// flaky (ADR 0358). An entry whose id the ledger already has is returned as
// well: followup.MergeIntoLedger skips it.
func Findings(results []CheckResult, ledger plan.Ledger) []plan.LedgerEntry {
	entries := []plan.LedgerEntry{}
	round := followup.RoundFor(ledger, auditRun, "")
	for _, r := range results {
		base, ok := findingBase(r)
		if !ok {
			continue
		}
		suggestion := findingSuggestion(r)
		entry := plan.LedgerEntry{
			ID:         currentID(base, ledger),
			Round:      round,
			RunID:      auditRun,
			Task:       auditRun,
			Severity:   findingSeverity(r),
			Message:    findingMessage(r),
			Suggestion: &suggestion,
			Status:     plan.FindingOpen,
		}
		if len(r.Candidate.Sources) > 0 {
			source := r.Candidate.Sources[0]
			if source.File != "" {
				entry.File = &source.File
			}
			if source.Line != 0 {
				entry.Line = &source.Line
			}
		}
		entries = append(entries, entry)
	}
	return entries
}

// FindingIDs maps the Command() of each check with a finding to its id.
// entries are those Findings returned, or a whole ledger they were merged
// into: a fixed entry is not the finding of a check that fails today.
func FindingIDs(entries []plan.LedgerEntry, results []CheckResult) map[string]string {
	ids := map[string]string{}
	for _, r := range results {
		base, ok := findingBase(r)
		if !ok {
			continue
		}
		for _, e := range entries {
			if e.Status != plan.FindingFixed && (e.ID == base || strings.HasPrefix(e.ID, base+":")) {
				ids[r.Candidate.Command()] = e.ID
				break
			}
		}
	}
	return ids
}

// findingBase is the id of a check's first finding. It is the same in every
// audit. ok is false for a check that gives no finding.
func findingBase(r CheckResult) (id string, ok bool) {
	problem := ""
	switch r.Outcome {
	case OutcomeFailed, OutcomeTimedOut:
		problem = "failing-check"
	case OutcomeFlaky:
		problem = "flaky-check"
	default:
		return "", false
	}
	sum := sha256.Sum256([]byte(r.Candidate.Command()))
	return auditRun + ":" + problem + ":" + hex.EncodeToString(sum[:])[:8], true
}

// currentID is the first of base, base:2, base:3, ... that the ledger does
// not have as fixed. A fixed one means the problem has come back.
func currentID(base string, ledger plan.Ledger) string {
	fixed := map[string]bool{}
	for _, e := range ledger.Findings {
		if e.Status == plan.FindingFixed {
			fixed[e.ID] = true
		}
	}
	id := base
	for n := 2; fixed[id]; n++ {
		id = base + ":" + strconv.Itoa(n)
	}
	return id
}

func findingSeverity(r CheckResult) string {
	if r.Outcome != OutcomeFlaky && (r.Candidate.Kind == KindFormat || r.Candidate.Kind == KindLint) {
		return "minor"
	}
	return "major"
}

func findingSuggestion(r CheckResult) string {
	command := codeSpan(r.Candidate.Command())
	if r.Outcome == OutcomeFlaky {
		return "Fixed when " + command + " passes repeatedly, for example ten times in a row."
	}
	return "Fixed when " + command + " passes."
}

// findingMessage is what happened and the last lines of the output.
func findingMessage(r CheckResult) string {
	message := codeSpan(cutEnd(oneLine(r.Candidate.Command()), maxMessageCommand)) + " " + whatHappened(r) + "."
	if r.Outcome == OutcomeFlaky && len(r.FlakyTests) > 0 {
		message += " Changed tests: " + cutEnd(oneLine(strings.Join(r.FlakyTests, ", ")), maxMessageTests) + "."
	}
	const intro = "\n\nThe end of its output:\n"
	if tail := lastLines(cleanOutput(r.Tail), maxMessageChars-utf8.RuneCountInString(message+intro)); tail != "" {
		message += intro + tail
	}
	return message
}

// whatHappened says how a check with a finding went, after its command.
func whatHappened(r CheckResult) string {
	failed := "failed without an exit code"
	if r.ExitCode != -1 {
		failed = fmt.Sprintf("failed with exit code %d", r.ExitCode)
	}
	switch r.Outcome {
	case OutcomeTimedOut:
		return "timed out after " + formatDuration(r.DurationMs)
	case OutcomeFlaky:
		return "is flaky: it passed, and run again without a change it " + failed
	default:
		return failed
	}
}

// lastLines is the last few lines of text that fit in limit characters. Of a
// last line that is too long by itself it is the end.
func lastLines(text string, limit int) string {
	if limit < 1 {
		return ""
	}
	lines := strings.Split(text, "\n")
	lines = lines[max(0, len(lines)-maxMessageTailLines):]
	for len(lines) > 1 && utf8.RuneCountInString(strings.Join(lines, "\n")) > limit {
		lines = lines[1:]
	}
	kept := []rune(strings.Trim(strings.Join(lines, "\n"), "\n"))
	if len(kept) > limit {
		kept = append([]rune("…"), kept[len(kept)-limit+1:]...)
	}
	return string(kept)
}

// cutEnd shortens text to limit characters.
func cutEnd(text string, limit int) string {
	if runes := []rune(text); len(runes) > limit {
		return string(runes[:limit-1]) + "…"
	}
	return text
}
