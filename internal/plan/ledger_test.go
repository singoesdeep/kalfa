package plan

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeLedgerText(t *testing.T, text string) string {
	t.Helper()
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, LedgerFile), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return cwd
}

func ledgerError(t *testing.T, text string) string {
	t.Helper()
	_, err := ReadLedger(writeLedgerText(t, text))
	var lerr *LedgerError
	if !errors.As(err, &lerr) {
		t.Fatalf("got %v, want *LedgerError", err)
	}
	return lerr.Message
}

const validEntry = `{"id":"r:T1:1","round":1,"runId":"r","task":"T1","severity":"major","message":"m","status":"open"}`

// The findings ledger cases. tests/followup.test.ts, which also exercises
// mergeIntoLedger and the follow-up command, is ported with G4.
func TestLedger(t *testing.T) {
	t.Run("a missing file reads as an empty ledger", func(t *testing.T) {
		ledger, err := ReadLedger(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(ledger, Ledger{Version: 1, Findings: []LedgerEntry{}}) {
			t.Errorf("got %+v", ledger)
		}
		if got, want := RenderLedger(ledger), "{\n  \"version\": 1,\n  \"findings\": []\n}\n"; got != want {
			t.Errorf("rendered %q, want %q", got, want)
		}
	})

	t.Run("findings defaults to []", func(t *testing.T) {
		ledger, err := ReadLedger(writeLedgerText(t, `{"version":1}`))
		if err != nil {
			t.Fatal(err)
		}
		if ledger.Findings == nil || len(ledger.Findings) != 0 {
			t.Errorf("findings = %#v", ledger.Findings)
		}
		if got := RenderLedger(ledger); !strings.Contains(got, `"findings": []`) {
			t.Errorf("rendered %q", got)
		}
	})

	t.Run("unknown keys on the root and on entries survive a read and render round trip after the known keys", func(t *testing.T) {
		// Known keys shuffled, unknown keys interleaved in non-sorted order.
		text := `{"zeta":{"b":1,"a":[1,2]},"findings":[{"note":"keep","status":"fixed","message":"m","severity":"minor",` +
			`"alpha":null,"task":"T1","runId":"r","round":2,"id":"r:T1:1","file":"","test":"x > y","landedOverReview":true,` +
			`"line":-3,"attempt":1,"7":"int"}],"version":1,"beta":"b"}`
		cwd := writeLedgerText(t, text)
		ledger, err := ReadLedger(cwd)
		if err != nil {
			t.Fatal(err)
		}
		e := ledger.Findings[0]
		if e.File == nil || *e.File != "" || e.Line == nil || *e.Line != -3 || !e.LandedOverReview {
			t.Errorf("entry %+v", e)
		}
		if err := WriteLedger(cwd, ledger); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(LedgerPath(cwd))
		if err != nil {
			t.Fatal(err)
		}
		// What JSON.stringify(LedgerSchema.parse(JSON.parse(text)), null, 2)
		// writes: schema keys in schema order, then the passed-through keys
		// in document order, with an integer-like key first as JavaScript
		// orders it.
		want := `{
  "version": 1,
  "findings": [
    {
      "7": "int",
      "id": "r:T1:1",
      "round": 2,
      "runId": "r",
      "task": "T1",
      "attempt": 1,
      "severity": "minor",
      "file": "",
      "line": -3,
      "message": "m",
      "status": "fixed",
      "landedOverReview": true,
      "test": "x > y",
      "note": "keep",
      "alpha": null
    }
  ],
  "zeta": {
    "b": 1,
    "a": [
      1,
      2
    ]
  },
  "beta": "b"
}
`
		if string(got) != want {
			t.Errorf("got\n%s\nwant\n%s", got, want)
		}
		again, err := ReadLedger(cwd)
		if err != nil {
			t.Fatal(err)
		}
		if RenderLedger(again) != want {
			t.Error("a second round trip changed the file")
		}
	})

	t.Run("__proto__ is dropped as zod drops it", func(t *testing.T) {
		ledger, err := ReadLedger(writeLedgerText(t, `{"version":1,"__proto__":{"x":1},"k":1}`))
		if err != nil {
			t.Fatal(err)
		}
		if got, want := RenderLedger(ledger), "{\n  \"version\": 1,\n  \"findings\": [],\n  \"k\": 1\n}\n"; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})

	t.Run("each validation message", func(t *testing.T) {
		const header = LedgerFile + " is not a valid findings ledger:\n"
		for _, c := range []struct{ text, want string }{
			{`[]`, "  (root): Expected object, received array"},
			{`{"version":2}`, "  version: Invalid literal value, expected 1"},
			{`{}`, "  version: Invalid literal value, expected 1"},
			{`{"version":1,"findings":{}}`, "  findings: Expected array, received object"},
			{`{"version":1,"findings":[1]}`, "  findings.0: Expected object, received number"},
			{`{"version":1,"findings":[{}]}`, strings.Join([]string{
				"  findings.0.id: Required",
				"  findings.0.round: Required",
				"  findings.0.runId: Required",
				"  findings.0.task: Required",
				"  findings.0.severity: Required",
				"  findings.0.message: Required",
				"  findings.0.status: Required",
			}, "\n")},
			{`{"version":1,"findings":[{"id":"","round":0.5,"runId":"","task":"","attempt":0,"severity":"huge","file":1,` +
				`"line":1.5,"message":null,"suggestion":{},"status":"closed","landedOverReview":false,"test":[],"adr":7,"reopens":true}]}`,
				strings.Join([]string{
					"  findings.0.id: String must contain at least 1 character(s)",
					"  findings.0.round: Expected integer, received float",
					"  findings.0.round: Number must be greater than or equal to 1",
					"  findings.0.runId: String must contain at least 1 character(s)",
					"  findings.0.task: String must contain at least 1 character(s)",
					"  findings.0.attempt: Number must be greater than or equal to 1",
					"  findings.0.severity: Invalid enum value. Expected 'blocker' | 'major' | 'minor', received 'huge'",
					"  findings.0.file: Expected string, received number",
					"  findings.0.line: Expected integer, received float",
					"  findings.0.message: Expected string, received null",
					"  findings.0.suggestion: Expected string, received object",
					"  findings.0.status: Invalid enum value. Expected 'open' | 'fixed' | 'rejected', received 'closed'",
					"  findings.0.landedOverReview: Invalid literal value, expected true",
					"  findings.0.test: Expected string, received array",
					"  findings.0.adr: Expected string, received number",
					"  findings.0.reopens: Expected string, received boolean",
				}, "\n")},
			{`{"version":1,"findings":[{"id":"a","round":"1","runId":"r","task":"t","severity":1,"message":"m","status":"open"}]}`,
				"  findings.0.round: Expected number, received string\n" +
					"  findings.0.severity: Expected 'blocker' | 'major' | 'minor', received number"},
			{`{"version":1,"findings":[{"id":"a","round":1e309,"runId":"r","task":"t","severity":"minor","message":"m","status":"open"}]}`,
				"  findings.0.round: Expected integer, received float"},
			// ADR 0199: an integer past Number.MAX_SAFE_INTEGER is refused.
			{`{"version":1,"findings":[{"id":"a","round":1e300,"runId":"r","task":"t","severity":"minor","message":"m","status":"open","line":-1e17}]}`,
				"  findings.0.round: Number must be less than or equal to 9007199254740991\n" +
					"  findings.0.line: Number must be greater than or equal to -9007199254740991"},
		} {
			if got := ledgerError(t, c.text); got != header+c.want {
				t.Errorf("%s:\ngot  %q\nwant %q", c.text, got, header+c.want)
			}
		}
	})

	t.Run("invalid JSON is reported with the fixed prefix", func(t *testing.T) {
		for _, text := range []string{`{"version":1,`, `{"version":1} x`, ``} {
			if got := ledgerError(t, text); !strings.HasPrefix(got, LedgerFile+" is not valid JSON: ") || len(got) == len(LedgerFile+" is not valid JSON: ") {
				t.Errorf("%q: got %q", text, got)
			}
		}
		cwd := writeLedgerText(t, `{`)
		_, err := ReadLedger(cwd)
		var lerr *LedgerError
		if !errors.As(err, &lerr) || lerr.Path != LedgerPath(cwd) {
			t.Errorf("got %v", err)
		}
	})

	t.Run("rendering ends with a newline", func(t *testing.T) {
		ledger, err := ReadLedger(writeLedgerText(t, `{"version":1,"findings":[`+validEntry+`]}`))
		if err != nil {
			t.Fatal(err)
		}
		got := RenderLedger(ledger)
		if !strings.HasSuffix(got, "}\n") || strings.HasSuffix(got, "\n\n") {
			t.Errorf("got %q", got)
		}
		want := "{\n  \"version\": 1,\n  \"findings\": [\n    {\n      \"id\": \"r:T1:1\",\n      \"round\": 1,\n" +
			"      \"runId\": \"r\",\n      \"task\": \"T1\",\n      \"severity\": \"major\",\n      \"message\": \"m\",\n" +
			"      \"status\": \"open\"\n    }\n  ]\n}\n"
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})
}
