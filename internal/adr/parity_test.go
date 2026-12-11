package adr

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var adrParityDir = filepath.Join("..", "..", "testdata", "parity", "adr")

// adrCases is testdata/parity/adr/cases.json.
type adrCases struct {
	ParseAdr []struct {
		Name     string `json:"name"`
		FileName string `json:"fileName"`
		Content  string `json:"content"`
	} `json:"parseAdr"`
	RenderAdrIndex []struct {
		Name    string     `json:"name"`
		Entries []AdrEntry `json:"entries"`
	} `json:"renderAdrIndex"`
	AdrInstructions []struct {
		Name   string `json:"name"`
		Next   int    `json:"next"`
		TaskID string `json:"taskId"`
	} `json:"adrInstructions"`
	ApplyAdrRenumbering []struct {
		Name    string           `json:"name"`
		Text    string           `json:"text"`
		Mapping []AdrRenumbering `json:"mapping"`
	} `json:"applyAdrRenumbering"`
	CitesAdr []struct {
		Name string `json:"name"`
		Text string `json:"text"`
		Num  string `json:"num"`
	} `json:"citesAdr"`
}

// normalized round-trips v through json.Marshal so it compares with a decoded
// golden value.
func normalized(t *testing.T, v any) any {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestAdrParity(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(adrParityDir, "cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases adrCases
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	raw, err = os.ReadFile(filepath.Join(adrParityDir, "expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}

	got := map[string]any{}

	var parsed []any
	for _, c := range cases.ParseAdr {
		var entry any
		if e, ok := ParseAdr(c.FileName, c.Content); ok {
			entry = e
		}
		parsed = append(parsed, map[string]any{"name": c.Name, "entry": entry})
	}
	got["parseAdr"] = parsed

	var rendered []any
	for _, c := range cases.RenderAdrIndex {
		rendered = append(rendered, map[string]any{"name": c.Name, "text": RenderAdrIndex(c.Entries)})
	}
	got["renderAdrIndex"] = rendered

	// The golden writes ADR_DIR as docs/adr on every platform (ADR 0208). Put
	// this platform's Dir back into the golden rather than normalising the Go
	// output, so a Go port that hard-coded either spelling still fails on
	// Windows.
	instructions, _ := want["adrInstructions"].([]any)
	for _, w := range instructions {
		if m, ok := w.(map[string]any); ok {
			if text, ok := m["text"].(string); ok {
				m["text"] = strings.ReplaceAll(text, "docs/adr", Dir)
			}
		}
	}
	var instructed []any
	for _, c := range cases.AdrInstructions {
		instructed = append(instructed, map[string]any{"name": c.Name, "text": AdrInstructions(c.Next, c.TaskID)})
	}
	got["adrInstructions"] = instructed

	var renumbered []any
	for _, c := range cases.ApplyAdrRenumbering {
		renumbered = append(renumbered, map[string]any{"name": c.Name, "text": ApplyAdrRenumbering(c.Text, c.Mapping)})
	}
	got["applyAdrRenumbering"] = renumbered

	var cites []any
	for _, c := range cases.CitesAdr {
		cites = append(cites, map[string]any{"name": c.Name, "cites": CitesAdr(c.Text, c.Num)})
	}
	got["citesAdr"] = cites

	if len(want) != len(got) {
		t.Fatalf("golden has sections %v, Go produced %d", reflect.ValueOf(want).MapKeys(), len(got))
	}
	for section, w := range want {
		g := normalized(t, got[section])
		wl, _ := w.([]any)
		gl, _ := g.([]any)
		if len(wl) != len(gl) {
			t.Errorf("%s: %d entries, golden has %d", section, len(gl), len(wl))
			continue
		}
		for i := range wl {
			if !reflect.DeepEqual(gl[i], wl[i]) {
				gj, _ := json.Marshal(gl[i])
				wj, _ := json.Marshal(wl[i])
				t.Errorf("%s[%d]:\n got: %s\nwant: %s", section, i, gj, wj)
			}
		}
	}
}
