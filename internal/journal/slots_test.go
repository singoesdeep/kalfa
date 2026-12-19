package journal

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// ADR 0312: the slot wait as `kalfa status --watch` prints it.
func TestDescribeGateSlotEvents(t *testing.T) {
	t.Parallel()
	cases := []struct {
		event map[string]any
		want  string
	}{
		{map[string]any{"type": "gate_slot_wait", "taskId": "T2", "attempt": 1.0, "name": "test", "inUse": 1.0, "slots": 1.0},
			"T2/1 waiting for a gate slot for test — 1 of 1 in use"},
		{map[string]any{"type": "gate_slot_acquired", "taskId": "T2", "attempt": 1.0, "name": "test", "waitedMs": 12345.0, "acquired": true},
			"T2/1 gate slot for test after 12.3s"},
		{map[string]any{"type": "gate_slot_acquired", "taskId": "T2", "attempt": 2.0, "name": "test", "waitedMs": 400.0, "acquired": false},
			"T2/2 gave up waiting for a gate slot for test after 0.4s"},
	}
	for _, tc := range cases {
		got, ok := Describe(tc.event)
		if !ok || got != tc.want {
			t.Errorf("Describe(%v) = %q, %v; want %q", tc.event, got, ok, tc.want)
		}
	}
}

// ADR 0312: `kalfa status` lists the waits the journal has not seen end.
func TestSlotWaits(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "journal.jsonl")
	if waits, err := SlotWaits(path, "r1"); err != nil || waits != nil {
		t.Fatalf("missing journal: %v, %v", waits, err)
	}
	lines := []string{
		`{"at":"t0","runId":"r1","type":"run_start"}`,
		`{"at":"t1","runId":"r1","type":"gate_slot_wait","taskId":"T1","attempt":1,"name":"test"}`,
		`{"at":"t2","runId":"r1","type":"gate_slot_wait","taskId":"T2","attempt":1,"name":"test"}`,
		`not json`,
		`{"at":"t3","runId":"other","type":"gate_slot_wait","taskId":"T9","attempt":1,"name":"test"}`,
		`{"at":"t4","runId":"r1","type":"gate_slot_acquired","taskId":"T1","attempt":1,"name":"test","acquired":true}`,
		`{"at":"t5","runId":"r1","type":"gate_slot_wait","taskId":"T3","attempt":2,"name":"build"}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waits, err := SlotWaits(path, "r1")
	if err != nil {
		t.Fatal(err)
	}
	want := []SlotWait{{TaskID: "T2", Attempt: 1, Gate: "test", Since: "t2"}, {TaskID: "T3", Attempt: 2, Gate: "build", Since: "t5"}}
	if !reflect.DeepEqual(waits, want) {
		t.Fatalf("waits = %+v, want %+v", waits, want)
	}
	// A resume starts over.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"at":"t6","runId":"r1","type":"run_start"}` + "\n")
	_ = f.Close()
	if waits, err := SlotWaits(path, "r1"); err != nil || len(waits) != 0 {
		t.Fatalf("after a resume: %v, %v", waits, err)
	}
}

// ADR 0314: the load waits as `kalfa status --watch` prints them.
func TestDescribeLoadEvents(t *testing.T) {
	t.Parallel()
	cases := []struct {
		event map[string]any
		want  string
	}{
		{map[string]any{"type": "load_wait", "taskId": "T2", "kind": "lane", "reason": "free memory 900 MB is below 4000 MB"},
			"T2 lane waits for the machine: free memory 900 MB is below 4000 MB"},
		{map[string]any{"type": "load_wait", "taskId": "T2", "attempt": 1.0, "kind": "gate", "name": "test", "reason": "CPU 97% busy is above 90%"},
			"T2/1 gate test waits for the machine: CPU 97% busy is above 90%"},
		{map[string]any{"type": "load_admitted", "taskId": "T2", "kind": "lane", "waitedMs": 12345.0, "admitted": true},
			"T2 lane admitted after 12.3s"},
		{map[string]any{"type": "load_admitted", "taskId": "T2", "attempt": 1.0, "kind": "gate", "name": "test", "waitedMs": 400.0, "admitted": false},
			"T2/1 gate test gave up waiting for the machine after 0.4s"},
		{map[string]any{"type": "load_admitted", "taskId": "T1", "attempt": 1.0, "kind": "gate", "name": "test", "waitedMs": 1800000.0,
			"admitted": true, "underLoad": true, "reason": "free memory 900 MB is below 4000 MB"},
			"T1/1 gate test started under load after waiting 1800s (policy.gate_load_wait_max_ms): free memory 900 MB is below 4000 MB"},
	}
	for _, tc := range cases {
		got, ok := Describe(tc.event)
		if !ok || got != tc.want {
			t.Errorf("Describe(%v) = %q, %v; want %q", tc.event, got, ok, tc.want)
		}
	}
}

// ADR 0314: `kalfa status` lists the load waits the journal has not seen end.
func TestLoadWaits(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	if waits, err := LoadWaits(path, "r1"); err != nil || waits != nil {
		t.Fatalf("missing journal: %v, %v", waits, err)
	}
	lines := []string{
		`{"at":"t0","runId":"r1","type":"run_start"}`,
		`{"at":"t1","runId":"r1","type":"load_wait","taskId":"T1","kind":"lane","reason":"low"}`,
		`{"at":"t2","runId":"r1","type":"load_wait","taskId":"T2","attempt":1,"kind":"gate","name":"test","reason":"hot"}`,
		`{"at":"t3","runId":"other","type":"load_wait","taskId":"T9","kind":"lane"}`,
		`{"at":"t4","runId":"r1","type":"load_admitted","taskId":"T1","kind":"lane","admitted":true}`,
		`{"at":"t5","runId":"r1","type":"gate_slot_wait","taskId":"T3","attempt":1,"name":"test"}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waits, err := LoadWaits(path, "r1")
	if err != nil {
		t.Fatal(err)
	}
	want := []LoadWait{{TaskID: "T2", Attempt: 1, Kind: "gate", Gate: "test", Since: "t2", Reason: "hot"}}
	if !reflect.DeepEqual(waits, want) {
		t.Fatalf("waits = %+v, want %+v", waits, want)
	}
}
