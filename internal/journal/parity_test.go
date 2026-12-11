package journal

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var journalParityDir = filepath.Join("..", "..", "testdata", "parity", "journal")

// goldenDescribedTypes is the set of event types in
// testdata/parity/journal/events.jsonl whose golden line is not null.
func goldenDescribedTypes(t *testing.T) map[string]bool {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(journalParityDir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var types []any
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("events.jsonl: %v: %s", err, line)
		}
		types = append(types, event["type"])
	}
	golden, err := os.ReadFile(filepath.Join(journalParityDir, "describe.expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	var expected []struct {
		Index int     `json:"index"`
		Line  *string `json:"line"`
	}
	if err := json.Unmarshal(golden, &expected); err != nil {
		t.Fatal(err)
	}
	described := map[string]bool{}
	for _, e := range expected {
		if e.Line == nil {
			continue
		}
		if e.Index < 0 || e.Index >= len(types) {
			t.Fatalf("golden index %d out of range of %d events", e.Index, len(types))
		}
		if typ, ok := types[e.Index].(string); ok {
			described[typ] = true
		}
	}
	return described
}

// TestJournalDescribeParity follows journalCases in scripts/parity.mjs:
// describe(event) for every non-blank line of
// testdata/parity/journal/events.jsonl, null where it returns undefined.
func TestJournalDescribeParity(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(journalParityDir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var events []map[string]any
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("events.jsonl: %v: %s", err, line)
		}
		events = append(events, event)
	}

	golden, err := os.ReadFile(filepath.Join(journalParityDir, "describe.expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	var expected []struct {
		Index int     `json:"index"`
		Line  *string `json:"line"`
	}
	if err := json.Unmarshal(golden, &expected); err != nil {
		t.Fatal(err)
	}
	if len(events) == 0 || len(expected) != len(events) {
		t.Fatalf("%d events but %d golden entries", len(events), len(expected))
	}

	for i, want := range expected {
		if want.Index != i {
			t.Fatalf("golden entry %d has index %d", i, want.Index)
		}
		got, ok := Describe(events[i])
		switch {
		case want.Line == nil && ok:
			t.Errorf("event %d (%v): got %q, want null", i, events[i]["type"], got)
		case want.Line != nil && !ok:
			t.Errorf("event %d (%v): got null, want %q", i, events[i]["type"], *want.Line)
		case want.Line != nil && got != *want.Line:
			t.Errorf("event %d (%v):\n got  %q\n want %q", i, events[i]["type"], got, *want.Line)
		}
	}
}
