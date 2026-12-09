package followup

import (
	"reflect"
	"slices"
	"testing"

	"github.com/singoesdeep/kalfa/internal/plan"
)

func ptr[T any](v T) *T { return &v }

// From tests/followup.test.ts, describe('rounds'). Its first case, 'is one
// past the parent named by the run plan', calls followup() and is ported
// with it.
func TestRounds(t *testing.T) {
	t.Run("keeps a run in the round it was given, and defaults to 1", func(t *testing.T) {
		ledger := plan.Ledger{
			Version: 1,
			Findings: []plan.LedgerEntry{
				{ID: "r:T:1", Round: 4, RunID: "r", Task: "T", Severity: "minor", Message: "m", Status: plan.FindingOpen},
			},
		}
		if got := RoundFor(ledger, "r", "whatever"); got != 4 {
			t.Errorf("RoundFor(r, whatever) = %d, want 4", got)
		}
		if got := RoundFor(ledger, "new", "r"); got != 5 {
			t.Errorf("RoundFor(new, r) = %d, want 5", got)
		}
		if got := RoundFor(ledger, "new", "unknown"); got != 1 {
			t.Errorf("RoundFor(new, unknown) = %d, want 1", got)
		}
		if got := RoundFor(ledger, "new", ""); got != 1 {
			t.Errorf("RoundFor(new) = %d, want 1", got)
		}
	})

	t.Run("merging never replaces an entry it already has", func(t *testing.T) {
		existing := plan.Ledger{
			Version: 1,
			Findings: []plan.LedgerEntry{
				{ID: "r:T:1", Round: 1, RunID: "r", Task: "T", Severity: "minor", Message: "m", Status: plan.FindingRejected, Adr: ptr("0003")},
			},
		}
		replacement := existing.Findings[0]
		replacement.Status = plan.FindingOpen
		replacement.Adr = nil
		merged, err := MergeIntoLedger(existing, []plan.LedgerEntry{
			replacement,
			{ID: "r:T:2", Round: 1, RunID: "r", Task: "T", Severity: "major", Message: "n", Status: plan.FindingOpen},
		})
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, f := range merged.Added {
			ids = append(ids, f.ID)
		}
		if !slices.Equal(ids, []string{"r:T:2"}) {
			t.Errorf("added ids = %v, want [r:T:2]", ids)
		}
		if !reflect.DeepEqual(merged.Ledger.Findings[0], existing.Findings[0]) {
			t.Errorf("first entry = %+v, want %+v", merged.Ledger.Findings[0], existing.Findings[0])
		}
	})
}

// rejected is the TypeScript rejected(extra) of describe('W5: reopened
// findings'): a rejected finding from an earlier round, in the file the
// fixture's T1:1 names.
func rejected(edit func(e *plan.LedgerEntry)) plan.LedgerEntry {
	e := plan.LedgerEntry{
		ID:       "old:T1:1",
		Round:    1,
		RunID:    "old",
		Task:     "T1",
		Severity: "major",
		File:     ptr("src/runner/lanes.ts"),
		Line:     ptr(400),
		Message:  "lanes land out of order",
		Status:   plan.FindingRejected,
		Adr:      ptr("0004"),
	}
	if edit != nil {
		edit(&e)
	}
	return e
}

func reopenedID(ledger plan.Ledger, finding plan.LedgerEntry) string {
	entry, ok := ReopenedEntry(ledger, finding)
	if !ok {
		return ""
	}
	return entry.ID
}

// From tests/followup.test.ts, describe('W5: reopened findings'). Its other
// cases call followup() or buildFollowupPlan and are ported with them.
func TestW5ReopenedFindings(t *testing.T) {
	t.Run("matches ADR citations as references only, and takes the first qualifying entry", func(t *testing.T) {
		ledger := plan.Ledger{
			Version: 1,
			Findings: []plan.LedgerEntry{
				rejected(func(e *plan.LedgerEntry) { e.ID = "a"; e.Adr = ptr("0012") }),
				rejected(func(e *plan.LedgerEntry) { e.ID = "b"; e.Adr = ptr("12") }),
				rejected(func(e *plan.LedgerEntry) { e.ID = "c"; e.Line = ptr(10) }),
			},
		}
		finding := plan.LedgerEntry{File: ptr("src/runner/lanes.ts"), Message: "see line 0012 of the table"}
		if _, ok := ReopenedEntry(ledger, finding); ok {
			t.Error("a bare 0012 reopened an entry")
		}
		cites := finding
		cites.Message = "contradicts ADR-0012"
		if got := reopenedID(ledger, cites); got != "a" {
			t.Errorf("ADR-0012 reopened %q, want a", got)
		}
		inSuggestion := finding
		inSuggestion.Message = "x"
		inSuggestion.Suggestion = ptr("per docs/adr/0012-lanes.md")
		if got := reopenedID(ledger, inSuggestion); got != "a" {
			t.Errorf("a suggestion citing docs/adr/0012-lanes.md reopened %q, want a", got)
		}
		near := finding
		near.Line = ptr(1)
		if got := reopenedID(ledger, near); got != "c" {
			t.Errorf("line 1 reopened %q, want c", got)
		}
		if _, ok := ReopenedEntry(ledger, plan.LedgerEntry{Message: "ADR 0012", Line: ptr(400)}); ok {
			t.Error("a finding without a file reopened an entry")
		}
	})
}

// Direct unit tests of ReopenedEntry (not ported cases).

func TestReopenedEntryLineWindow(t *testing.T) {
	ledger := plan.Ledger{Version: 1, Findings: []plan.LedgerEntry{rejected(func(e *plan.LedgerEntry) { e.Line = ptr(57) })}}
	finding := plan.LedgerEntry{File: ptr("src/runner/lanes.ts"), Line: ptr(42), Message: "m"}
	if got := reopenedID(ledger, finding); got != "old:T1:1" {
		t.Errorf("15 lines away reopened %q, want old:T1:1", got)
	}
	below := finding
	below.Line = ptr(72)
	if got := reopenedID(ledger, below); got != "old:T1:1" {
		t.Errorf("15 lines below reopened %q, want old:T1:1", got)
	}
	ledger.Findings[0].Line = ptr(58)
	if _, ok := ReopenedEntry(ledger, finding); ok {
		t.Error("16 lines away reopened an entry")
	}
	noLine := finding
	noLine.Line = nil
	ledger.Findings[0].Line = ptr(42)
	if _, ok := ReopenedEntry(ledger, noLine); ok {
		t.Error("a finding without a line reopened an entry by distance")
	}
}

func TestReopenedEntryAdrCitation(t *testing.T) {
	ledger := plan.Ledger{Version: 1, Findings: []plan.LedgerEntry{rejected(func(e *plan.LedgerEntry) { e.Adr = ptr("0009") })}}
	sameFile := plan.LedgerEntry{File: ptr("src/runner/lanes.ts"), Line: ptr(42), Message: "contradicts ADR 0009"}
	if got := reopenedID(ledger, sameFile); got != "old:T1:1" {
		t.Errorf("an ADR cited in the same file reopened %q, want old:T1:1", got)
	}
	otherFile := sameFile
	otherFile.File = ptr("src/runner/other.ts")
	if _, ok := ReopenedEntry(ledger, otherFile); ok {
		t.Error("an ADR cited from another file reopened an entry")
	}
	// `9` recorded by hand means the same record as `0009`.
	ledger.Findings[0].Adr = ptr("ADR 9")
	if got := reopenedID(ledger, sameFile); got != "old:T1:1" {
		t.Errorf("an ADR recorded as `ADR 9` reopened %q, want old:T1:1", got)
	}
}

func TestReopenedEntryNotRejected(t *testing.T) {
	finding := plan.LedgerEntry{File: ptr("src/runner/lanes.ts"), Line: ptr(42), Message: "contradicts ADR 0004"}
	for _, status := range []plan.FindingStatus{plan.FindingOpen, plan.FindingFixed} {
		ledger := plan.Ledger{Version: 1, Findings: []plan.LedgerEntry{
			rejected(func(e *plan.LedgerEntry) { e.Status = status; e.Line = ptr(42) }),
		}}
		if _, ok := ReopenedEntry(ledger, finding); ok {
			t.Errorf("a %s entry was reopened", status)
		}
	}
}

func TestMergeIntoLedgerRefusesAnInvalidEntry(t *testing.T) {
	ledger := plan.Ledger{Version: 1, Findings: []plan.LedgerEntry{}}
	_, err := MergeIntoLedger(ledger, []plan.LedgerEntry{
		{ID: "r:T:1", Round: 0, RunID: "r", Task: "T", Severity: "major", Message: "m", Status: plan.FindingOpen},
	})
	if err == nil {
		t.Fatal("an entry with round 0 was merged")
	}
}

func TestMergeIntoLedgerDoesNotModifyItsInput(t *testing.T) {
	findings := make([]plan.LedgerEntry, 1, 4)
	findings[0] = plan.LedgerEntry{ID: "r:T:1", Round: 1, RunID: "r", Task: "T", Severity: "minor", Message: "m", Status: plan.FindingOpen}
	ledger := plan.Ledger{Version: 1, Findings: findings}
	merged, err := MergeIntoLedger(ledger, []plan.LedgerEntry{
		{ID: "r:T:2", Round: 1, RunID: "r", Task: "T", Severity: "major", Message: "n", Status: plan.FindingOpen},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(ledger.Findings) != 1 || len(merged.Ledger.Findings) != 2 {
		t.Fatalf("input has %d findings, merged %d; want 1 and 2", len(ledger.Findings), len(merged.Ledger.Findings))
	}
	merged.Ledger.Findings[0].Message = "changed"
	if ledger.Findings[0].Message != "m" {
		t.Error("the merged ledger shares the input's backing array")
	}
}
