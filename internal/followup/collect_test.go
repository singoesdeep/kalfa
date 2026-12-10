package followup

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/adr"
	"github.com/singoesdeep/kalfa/internal/plan"
)

func renumberMap(t *testing.T, f *fixture, task string, fromAttempt int) []adr.AdrRenumbering {
	t.Helper()
	got, err := RenumberMapFor(f.dir, RUN, task, fromAttempt, "")
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func readRun(t *testing.T, f *fixture) RunFindings {
	t.Helper()
	got, err := ReadRunFindings(f.dir, RUN, "")
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// From tests/followup.test.ts, describe('kalfa followup: an unreadable
// latest review'). Its other cases call followup() and are ported with it.
func TestKalfaFollowupAnUnreadableLatestReview(t *testing.T) {
	t1 := ".kalfa/runs/" + RUN + "/artifacts/T1/2/review.findings.json"

	t.Run("does not fall back to an earlier attempt when the latest review is unreadable", func(t *testing.T) {
		f := newFixture(t)
		f.write(attempt("T1", 2)+"/review.findings.json", "")
		_, err := ReadRunFindings(f.dir, RUN, "")
		if err == nil || !strings.Contains(err.Error(), t1) {
			t.Fatalf("ReadRunFindings error = %v, want one naming %s", err, t1)
		}
	})

	t.Run("still reads an empty findings list as no findings", func(t *testing.T) {
		f := newFixture(t)
		f.write(attempt("T1", 2)+"/review.findings.json", obj{{"findings", []any{}}})
		for _, finding := range readRun(t, f).Findings {
			if finding.Task == "T1" {
				t.Errorf("T1 finding %+v, want none", finding)
			}
		}
	})
}

// From tests/followup.test.ts, describe('the renumber map').
func TestTheRenumberMap(t *testing.T) {
	t.Run("is read from decision.json when the journal has none", func(t *testing.T) {
		f := newFixture(t)
		if err := os.Remove(filepath.Join(f.dir, ".kalfa", "journal.jsonl")); err != nil {
			t.Fatal(err)
		}
		f.write(attempt("T1", 2)+"/decision.json", obj{
			{"adrsRenumbered", []any{obj{{"from", "0007-cache.md"}, {"to", "0011-cache.md"}}}},
		})
		want := []adr.AdrRenumbering{{From: "0007-cache.md", To: "0011-cache.md"}}
		if got := renumberMap(t, f, "T1", 2); !reflect.DeepEqual(got, want) {
			t.Errorf("RenumberMapFor = %v, want %v", got, want)
		}
		findings := readRun(t, f).Findings
		if got := findings[0].Message; got != "Lane landing contradicts ADR 0011 (see docs/adr/0011-cache.md)" {
			t.Errorf("first message = %q", got)
		}
	})

	t.Run("ignores renumberings recorded for earlier attempts than the reviewed one", func(t *testing.T) {
		f := newFixture(t)
		event := obj{
			{"runId", RUN}, {"type", "adrs_renumbered"}, {"taskId", "T1"}, {"attempt", 1},
			{"renumbered", []any{obj{{"from", "0007-cache.md"}, {"to", "0008-cache.md"}}}},
		}
		raw, err := marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		f.write(".kalfa/journal.jsonl", string(raw)+"\n")
		if got := renumberMap(t, f, "T1", 2); len(got) != 0 {
			t.Errorf("RenumberMapFor = %v, want []", got)
		}
		if got := readRun(t, f).Findings[0].Message; !strings.Contains(got, "ADR 0007") {
			t.Errorf("first message = %q, want it to contain ADR 0007", got)
		}
	})

	t.Run("dedupes a map recorded in both the journal and decision.json", func(t *testing.T) {
		f := newFixture(t)
		f.write(attempt("T1", 2)+"/decision.json", obj{
			{"adrsRenumbered", []any{obj{{"from", "0007-cache.md"}, {"to", "0009-cache.md"}}}},
		})
		want := []adr.AdrRenumbering{{From: "0007-cache.md", To: "0009-cache.md"}}
		if got := renumberMap(t, f, "T1", 2); !reflect.DeepEqual(got, want) {
			t.Errorf("RenumberMapFor = %v, want %v", got, want)
		}
	})
}

// From tests/followup.test.ts, describe('W5: the cap from kalfa.yaml'). Its
// last case calls followup() and is ported with it.
func TestW5TheCapFromKalfaYaml(t *testing.T) {
	config := func(f *fixture, policy string) {
		f.write("kalfa.yaml", "agents:\n  builder:\n    provider: claude\npolicy:\n  review: false\n"+policy)
	}
	rounds := func(t *testing.T, f *fixture) int {
		t.Helper()
		n, err := MaxFollowupRoundsFor(f.dir, "")
		if err != nil {
			t.Fatal(err)
		}
		return n
	}

	t.Run("is the default without a config file, or without the field", func(t *testing.T) {
		f := newFixture(t)
		if got := rounds(t, f); got != 3 {
			t.Errorf("without a config: %d, want 3", got)
		}
		config(f, "")
		if got := rounds(t, f); got != 3 {
			t.Errorf("without the field: %d, want 3", got)
		}
	})

	t.Run("reads policy.max_followup_rounds, and fails on an invalid config", func(t *testing.T) {
		f := newFixture(t)
		config(f, "  max_followup_rounds: 1\n")
		if got := rounds(t, f); got != 1 {
			t.Errorf("max_followup_rounds: 1 read as %d", got)
		}
		config(f, "  max_followup_rounds: 0\n")
		_, err := MaxFollowupRoundsFor(f.dir, "")
		if err == nil || !regexp.MustCompile(`max_followup_rounds`).MatchString(err.Error()) {
			t.Errorf("max_followup_rounds: 0 error = %v, want one naming max_followup_rounds", err)
		}
	})
}

// Direct tests (not ported cases).

func TestReadRunFindingsNamesATruncatedArtifact(t *testing.T) {
	f := newFixture(t)
	f.write(attempt("T1", 2)+"/review.findings.json", `{ "findings": [ { "severity": "major", "summ`)
	_, err := ReadRunFindings(f.dir, RUN, "")
	want := ".kalfa/runs/" + RUN + "/artifacts/T1/2/review.findings.json is not valid JSON"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("ReadRunFindings error = %v, want one containing %q", err, want)
	}
}

func TestReadRunFindingsReadsTheFixture(t *testing.T) {
	f := newFixture(t)
	got := readRun(t, f)
	if !reflect.DeepEqual(got.Tasks, []string{"T1", "T2", "T3"}) {
		t.Errorf("tasks = %v", got.Tasks)
	}
	var ids []string
	for _, finding := range got.Findings {
		ids = append(ids, finding.ID)
	}
	want := []string{RUN + ":T1:1", RUN + ":T1:3", RUN + ":T2:1", RUN + ":T3:1"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
	first := got.Findings[0]
	if first.Message != "Lane landing contradicts ADR 0009 (see docs/adr/0009-cache.md)" ||
		first.Suggestion == nil || *first.Suggestion != "Follow ADR-0009" || first.Attempt != 2 {
		t.Errorf("first finding = %+v", first)
	}
	if f3 := got.Findings[1]; f3.File == nil || *f3.File != "src/runner/runner.ts" || f3.Line == nil || *f3.Line != 7 {
		t.Errorf("third T1 finding = %+v", f3)
	}
	if t3 := got.Findings[3]; t3.File != nil || t3.Line != nil {
		t.Errorf("T3 finding = %+v, want no file or line", t3)
	}
	wantMap := map[string]map[int][]adr.AdrRenumbering{
		"T1": {2: {{From: "0007-cache.md", To: "0009-cache.md"}}},
		"T2": {10: {{From: "0003-x.md", To: "0005-x.md"}}},
	}
	if !reflect.DeepEqual(got.Renumbered, wantMap) {
		t.Errorf("renumbered = %v, want %v", got.Renumbered, wantMap)
	}
}

// A journal line that is JSON null makes the TypeScript throw (ADR 0224).
func TestRenumberMapForFailsOnANullJournalLine(t *testing.T) {
	f := newFixture(t)
	f.write(".kalfa/journal.jsonl", "null\n")
	_, err := RenumberMapFor(f.dir, RUN, "T1", 2, "")
	if err == nil || err.Error() != "Cannot read properties of null (reading 'type')" {
		t.Fatalf("RenumberMapFor error = %v", err)
	}
}

func TestDefaultRunID(t *testing.T) {
	f := newFixture(t)
	if id, ok, err := DefaultRunID(f.dir, ""); err != nil || !ok || id != RUN {
		t.Errorf("from state: %q %v %v", id, ok, err)
	}
	if err := os.Remove(filepath.Join(f.dir, ".kalfa", "state.json")); err != nil {
		t.Fatal(err)
	}
	f.write(".kalfa/runs/20261202-000000/x", "")
	if id, ok, err := DefaultRunID(f.dir, ""); err != nil || !ok || id != "20261202-000000" {
		t.Errorf("newest directory: %q %v %v", id, ok, err)
	}
	f.write(".kalfa/state.json", "{")
	if _, _, err := DefaultRunID(f.dir, ""); err == nil {
		t.Error("an unreadable state.json was not an error")
	}
	if id, ok, err := DefaultRunID(t.TempDir(), ""); err != nil || ok || id != "" {
		t.Errorf("nothing has run: %q %v %v", id, ok, err)
	}
}

func TestMergeRunFindingsTagsReopenedFindingsOnlyWhenAdded(t *testing.T) {
	f := newFixture(t)
	collected := readRun(t, f)
	ledger := plan.Ledger{Version: 1, Findings: []plan.LedgerEntry{rejected(func(e *plan.LedgerEntry) { e.Line = ptr(57) })}}
	merged, err := MergeRunFindings(ledger, collected, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(merged.Added) != 4 {
		t.Fatalf("added %d entries, want 4", len(merged.Added))
	}
	first := merged.Added[0]
	if first.Reopens == nil || *first.Reopens != "old:T1:1" || first.Round != 2 || first.Attempt == nil || *first.Attempt != 2 {
		t.Errorf("first added = %+v", first)
	}
	if merged.Added[1].Reopens != nil {
		t.Errorf("a finding 50 lines away reopens %v", *merged.Added[1].Reopens)
	}
	// A rerun adds nothing and retags nothing.
	again, err := MergeRunFindings(merged.Ledger, collected, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Added) != 0 || !reflect.DeepEqual(again.Ledger.Findings, merged.Ledger.Findings) {
		t.Errorf("a rerun changed the ledger: added %d", len(again.Added))
	}
}
