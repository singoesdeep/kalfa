package audit

import (
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/singoesdeep/kalfa/internal/followup"
	"github.com/singoesdeep/kalfa/internal/plan"
)

func merge(t *testing.T, ledger plan.Ledger, results []CheckResult) followup.LedgerMerge {
	t.Helper()
	merged, err := followup.MergeIntoLedger(ledger, Findings(results, ledger))
	if err != nil {
		t.Fatal(err)
	}
	return merged
}

func idFor(problem, command string) string {
	return fmt.Sprintf("audit:%s:%.4x", problem, sha256.Sum256([]byte(command)))
}

func ids(entries []plan.LedgerEntry) []string {
	out := []string{}
	for _, e := range entries {
		out = append(out, e.ID)
	}
	return out
}

func TestFindings(t *testing.T) {
	results := []CheckResult{
		withOutcome(OutcomeFailed, KindFormat, "fmt"),
		withOutcome(OutcomeTimedOut, KindLint, "lint"),
		withOutcome(OutcomeFailed, KindTypecheck, "typecheck"),
		withOutcome(OutcomeFailed, KindBuild, "build"),
		withOutcome(OutcomeTimedOut, KindTest, "slow"),
		withOutcome(OutcomeFailed, KindE2E, "e2e"),
		withOutcome(OutcomeFlaky, KindTest, "flaky"),
		withOutcome(OutcomeFlaky, KindLint, "flaky-lint"),
		withOutcome(OutcomePassed, KindTest, "ok"),
		withOutcome(OutcomeMissingTool, KindTest, "missing"),
		withOutcome(OutcomeNeedsSetup, KindTest, "setup"),
	}
	results[3].Candidate.Dir = "web"
	results[4].Candidate.Sources[0].Line = 0
	results[5].Candidate.Sources = nil

	merged := merge(t, plan.Ledger{Version: 1}, results)
	got := []string{}
	for _, e := range merged.Added {
		got = append(got, e.ID+" "+e.Severity)
		if e.Round != 1 || e.RunID != "audit" || e.Task != "audit" || e.Status != plan.FindingOpen ||
			e.Suggestion == nil || !strings.Contains(*e.Suggestion, "passes") {
			t.Errorf("entry %+v", e)
		}
	}
	want := []string{
		idFor("failing-check", "fmt") + " minor",
		idFor("failing-check", "lint") + " minor",
		idFor("failing-check", "typecheck") + " major",
		idFor("failing-check", `cd "web" && build`) + " major",
		idFor("failing-check", "slow") + " major",
		idFor("failing-check", "e2e") + " major",
		idFor("flaky-check", "flaky") + " major",
		idFor("flaky-check", "flaky-lint") + " major",
	}
	equal(t, "entries", got, want)

	if e := merged.Added[0]; e.File == nil || *e.File != "Makefile" || e.Line == nil || *e.Line != 3 {
		t.Errorf("source of %+v", e)
	}
	if e := merged.Added[4]; e.File == nil || e.Line != nil {
		t.Errorf("a source without a line: %+v", e)
	}
	if e := merged.Added[5]; e.File != nil || e.Line != nil {
		t.Errorf("no source: %+v", e)
	}
	if s := *merged.Added[6].Suggestion; !strings.Contains(s, "repeatedly") {
		t.Errorf("flaky suggestion %q", s)
	}

	byCommand := FindingIDs(merged.Added, results)
	equal(t, "commands with an id", len(byCommand), len(want))
	equal(t, "id of a command in a directory", byCommand[`cd "web" && build`], merged.Added[3].ID)
	equal(t, "nothing", Findings(nil, plan.Ledger{}), []plan.LedgerEntry{})
}

func TestFindingMessage(t *testing.T) {
	r := withOutcome(OutcomeFailed, KindTest, "go test")
	r.ExitCode = 2
	r.Tail = "one\r\ntwo\n3\n4\n5\n\x1b[31msix\x1b[0m\n"
	equal(t, "failed", findingMessage(r), "`go test` failed with exit code 2.\n\nThe end of its output:\ntwo\n3\n4\n5\nsix")

	r.ExitCode, r.Tail = -1, ""
	equal(t, "no exit code", findingMessage(r), "`go test` failed without an exit code.")

	r.Outcome, r.DurationMs = OutcomeTimedOut, 1_200_000
	equal(t, "timed out", findingMessage(r), "`go test` timed out after 20 min.")

	r.Outcome, r.ExitCode, r.FlakyTests = OutcomeFlaky, 1, []string{"TestA", "TestB"}
	equal(t, "flaky", findingMessage(r),
		"`go test` is flaky: it passed, and run again without a change it failed with exit code 1. Changed tests: TestA, TestB.")

	for _, run := range []string{"x", strings.Repeat("é", 900), strings.Repeat("`", 900)} {
		r.Candidate.Run, r.FlakyTests = run, []string{strings.Repeat("T", 900)}
		for _, tail := range []string{strings.Repeat("ü", 3000) + "END", strings.Repeat("line\n", 900) + "END"} {
			r.Tail = tail
			message := findingMessage(r)
			if !utf8.ValidString(message) || run[0] != '`' && (utf8.RuneCountInString(message) > 600 || !strings.HasSuffix(message, "END")) {
				t.Errorf("message of %d characters: %q", utf8.RuneCountInString(message), message)
			}
		}
	}
}

func TestFindingsMergeOnce(t *testing.T) {
	dir := t.TempDir()
	const foreign = `{"version":1,"findings":[{"id":"r1:T1:1","round":3,"runId":"r1","task":"T1","severity":"minor",` +
		`"message":"m","status":"open","note":{"by":"hand"}}],"owner":"me"}`
	if err := os.WriteFile(plan.LedgerPath(dir), []byte(foreign), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := plan.ReadLedger(dir)
	if err != nil {
		t.Fatal(err)
	}

	results := []CheckResult{withOutcome(OutcomeFailed, KindTest, "a"), withOutcome(OutcomeFlaky, KindTest, "b")}
	first := merge(t, before, results)
	equal(t, "added", len(first.Added), 2)
	if err := plan.WriteLedger(dir, first.Ledger); err != nil {
		t.Fatal(err)
	}
	reread, err := plan.ReadLedger(dir)
	if err != nil {
		t.Fatal(err)
	}

	// The same problems, with other output.
	results[0].Tail, results[0].DurationMs = "different", 99
	second := merge(t, reread, results)
	equal(t, "added the second time", ids(second.Added), []string{})
	text := plan.RenderLedger(second.Ledger)
	equal(t, "ledger", text, plan.RenderLedger(first.Ledger))
	second.Ledger.Findings = second.Ledger.Findings[:1]
	equal(t, "the foreign entry", plan.RenderLedger(second.Ledger), plan.RenderLedger(before))
	if !strings.Contains(text, `"by": "hand"`) || !strings.Contains(text, `"owner": "me"`) {
		t.Errorf("lost unknown keys:\n%s", text)
	}
}

func TestFindingsThatComeBack(t *testing.T) {
	results := []CheckResult{withOutcome(OutcomeFailed, KindTest, "a")}
	base := idFor("failing-check", "a")
	ledger := merge(t, plan.Ledger{Version: 1}, results).Ledger

	settle := func(status plan.FindingStatus) {
		ledger.Findings[len(ledger.Findings)-1].Status = status
	}
	for _, want := range []string{base + ":2", base + ":3"} {
		settle(plan.FindingFixed)
		merged := merge(t, ledger, results)
		equal(t, "added after a fix", ids(merged.Added), []string{want})
		equal(t, "id from the entries", FindingIDs(merged.Added, results)["a"], want)
		equal(t, "id from the ledger", FindingIDs(merged.Ledger.Findings, results)["a"], want)
		ledger = merged.Ledger
	}

	settle(plan.FindingRejected)
	merged := merge(t, ledger, results)
	equal(t, "added after a rejection", ids(merged.Added), []string{})
	equal(t, "id of a rejected finding", FindingIDs(Findings(results, ledger), results)["a"], base+":3")
}
