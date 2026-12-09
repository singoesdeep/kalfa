// Package followup ports src/followup: carrying a run's review findings
// forward into the committed findings ledger (SPEC W4, W5).
//
// The ledger's schema, reader and writer live in internal/plan (ADR 0198);
// this package holds the logic that merges into it, which needs internal/adr
// and internal/config and so cannot live in internal/plan (ADR 0222).
package followup

import (
	"regexp"
	"strings"

	"github.com/singoesdeep/kalfa/internal/adr"
	"github.com/singoesdeep/kalfa/internal/plan"
)

// LedgerMerge is what MergeIntoLedger returns: the merged ledger and the
// entries it added, in the order given.
type LedgerMerge struct {
	Ledger plan.Ledger
	Added  []plan.LedgerEntry
}

// MergeIntoLedger appends the entries whose ids the ledger does not have
// yet, in the order given. Existing entries are never touched. Pure: the
// ledger passed in is not modified.
//
// Each added entry is validated as LedgerEntrySchema.parse validates it; an
// entry that does not validate is an error and nothing is merged (ADR 0223).
func MergeIntoLedger(ledger plan.Ledger, incoming []plan.LedgerEntry) (LedgerMerge, error) {
	known := make(map[string]bool, len(ledger.Findings))
	for _, f := range ledger.Findings {
		known[f.ID] = true
	}
	added := []plan.LedgerEntry{}
	for _, entry := range incoming {
		if known[entry.ID] {
			continue
		}
		known[entry.ID] = true
		parsed, err := parseLedgerEntry(entry)
		if err != nil {
			return LedgerMerge{}, err
		}
		added = append(added, parsed)
	}
	findings := make([]plan.LedgerEntry, 0, len(ledger.Findings)+len(added))
	findings = append(findings, ledger.Findings...)
	findings = append(findings, added...)
	merged := ledger
	merged.Findings = findings
	return LedgerMerge{Ledger: merged, Added: added}, nil
}

// parseLedgerEntry is LedgerEntrySchema.parse(entry): the entry written as
// JSON and read back through internal/plan's validator.
func parseLedgerEntry(entry plan.LedgerEntry) (plan.LedgerEntry, error) {
	data, err := entry.MarshalJSON()
	if err != nil {
		return plan.LedgerEntry{}, err
	}
	var parsed plan.LedgerEntry
	if err := parsed.UnmarshalJSON(data); err != nil {
		return plan.LedgerEntry{}, err
	}
	return parsed, nil
}

// RoundFor is which follow-up round a run's findings belong to.
//
//   - A run already in the ledger keeps the round it was given, so a re-run
//     writes the same entries.
//   - Otherwise, a run that follows up a parent in the ledger is one round on.
//   - Otherwise it is round 1.
//
// An empty parentRunID is no parent.
func RoundFor(ledger plan.Ledger, runID, parentRunID string) int {
	for _, f := range ledger.Findings {
		if f.RunID == runID {
			return f.Round
		}
	}
	if parentRunID != "" {
		found := false
		highest := 0
		for _, f := range ledger.Findings {
			if f.RunID != parentRunID {
				continue
			}
			if !found || f.Round > highest {
				highest = f.Round
			}
			found = true
		}
		if found {
			return highest + 1
		}
	}
	return 1
}

// ReopenLineWindow is how close, in lines, a finding must be to a rejected
// one in the same file to reopen it.
const ReopenLineWindow = 15

var firstDigits = regexp.MustCompile(`[0-9]+`)

// ReopenedEntry is the rejected ledger entry a new finding challenges, if
// any (SPEC W5). Only the finding's File, Line, Message and Suggestion are
// read.
//
// Mechanical: the files must be the same, and either both have lines no more
// than 15 apart, or the finding's text cites the rejected entry's ADR. When
// several entries qualify, the first in ledger order wins.
func ReopenedEntry(ledger plan.Ledger, finding plan.LedgerEntry) (plan.LedgerEntry, bool) {
	if finding.File == nil || *finding.File == "" {
		return plan.LedgerEntry{}, false
	}
	suggestion := ""
	if finding.Suggestion != nil {
		suggestion = *finding.Suggestion
	}
	text := finding.Message + "\n" + suggestion
	for _, entry := range ledger.Findings {
		if entry.Status != plan.FindingRejected || entry.File == nil || *entry.File != *finding.File {
			continue
		}
		near := false
		if entry.Line != nil && finding.Line != nil {
			diff := *entry.Line - *finding.Line
			if diff < 0 {
				diff = -diff
			}
			near = diff <= ReopenLineWindow
		}
		// Recorded as `0007`; `7` or `ADR 0007` by hand mean the same record.
		cites := false
		if entry.Adr != nil {
			if digits := firstDigits.FindString(*entry.Adr); digits != "" {
				if len(digits) < 4 {
					digits = strings.Repeat("0", 4-len(digits)) + digits
				}
				cites = adr.CitesAdr(text, digits)
			}
		}
		if near || cites {
			return entry, true
		}
	}
	return plan.LedgerEntry{}, false
}
