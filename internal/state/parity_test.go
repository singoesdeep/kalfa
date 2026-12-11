package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/validation"
)

var stateParityDir = filepath.Join("..", "..", "testdata", "parity", "state")

// TestStateParity follows stateCases in scripts/parity.mjs for every
// testdata/parity/state/<name>.state.json: what readStateFile loads, the text
// StateStore writes after a load and a no-op setRunMeta({}) (ADR 0160), and
// the record's cost as JavaScript prints it (README "Numbers").
func TestStateParity(t *testing.T) {
	entries, err := os.ReadDir(stateParityDir)
	if err != nil {
		t.Fatal(err)
	}
	var inputs []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".state.json") {
			inputs = append(inputs, e.Name())
		}
	}
	sort.Strings(inputs)
	if len(inputs) != 4 {
		t.Fatalf("found %d state cases, want 4: %v", len(inputs), inputs)
	}
	for _, file := range inputs {
		t.Run(strings.TrimSuffix(file, ".state.json"), func(t *testing.T) {
			input, err := filepath.Abs(filepath.Join(stateParityDir, file))
			if err != nil {
				t.Fatal(err)
			}
			goldenRaw, err := os.ReadFile(filepath.Join(stateParityDir, strings.TrimSuffix(file, ".state.json")+".expected.json"))
			if err != nil {
				t.Fatal(err)
			}
			var golden struct {
				Loaded    any             `json:"loaded"`
				Rewritten string          `json:"rewritten"`
				CostUsd   json.RawMessage `json:"costUsd"`
			}
			if err := json.Unmarshal(goldenRaw, &golden); err != nil {
				t.Fatal(err)
			}

			loaded, err := ReadStateFile(input)
			if err != nil || loaded == nil {
				t.Fatalf("ReadStateFile = %v, %v", loaded, err)
			}

			// loaded: JSON.stringify(loaded) with the input path scrubbed.
			record, err := loaded.Record.Stringify()
			if err != nil {
				t.Fatal(err)
			}
			text := `{"record":` + record + `,"diskVersion":` + validation.FormatNumber(float64(loaded.DiskVersion)) +
				`,"migrated":` + map[bool]string{true: "true", false: "false"}[loaded.Migrated] + `}`
			// scrub(JSON.stringify(loaded), [input]), on the text as is.
			text = strings.ReplaceAll(text, input, "<PATH>")
			var got any
			if err := json.Unmarshal([]byte(text), &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, golden.Loaded) {
				t.Errorf("loaded differs:\n got %s\nwant %s", text, mustMarshal(t, golden.Loaded))
			}

			// rewritten: load through the store, save with SetRunMeta({}).
			tmp := t.TempDir()
			statePath := filepath.Join(tmp, ".kalfa", "state.json")
			if err := os.MkdirAll(filepath.Dir(statePath), 0o777); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(input)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(statePath, data, 0o666); err != nil {
				t.Fatal(err)
			}
			store, err := NewStateStore(tmp, loaded.Record.RunID, loaded.Record.PlanPath, "", StoreOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if store.Run().RunID != loaded.Record.RunID || store.Run().StartedAt != loaded.Record.StartedAt {
				t.Fatal("StateStore did not load the record")
			}
			if err := store.SetRunMeta(RunMeta{}); err != nil {
				t.Fatal(err)
			}
			rewritten, err := os.ReadFile(statePath)
			if err != nil {
				t.Fatal(err)
			}
			if string(rewritten) != golden.Rewritten {
				t.Errorf("rewritten differs:\n got %q\nwant %q", rewritten, golden.Rewritten)
			}

			// costUsd: compared as JavaScript number text.
			if got, want := validation.FormatNumber(RecordCostUsd(&loaded.Record)), string(golden.CostUsd); got != want {
				t.Errorf("costUsd = %s, want %s", got, want)
			}
		})
	}
}

func mustMarshal(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
