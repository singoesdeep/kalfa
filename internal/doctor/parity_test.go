package doctor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// testdata/parity/doctor: renderReport over each report of cases.json,
// compared byte for byte with <name>.txt.
func TestRenderReportParity(t *testing.T) {
	root := filepath.Join("..", "..", "testdata", "parity", "doctor")
	data, err := os.ReadFile(filepath.Join(root, "cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name   string       `json:"name"`
		Report DoctorReport `json:"report"`
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) != 5 {
		t.Fatalf("cases.json has %d cases, want 5", len(cases))
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			want, err := os.ReadFile(filepath.Join(root, c.Name+".txt"))
			if err != nil {
				t.Fatal(err)
			}
			if got := RenderReport(c.Report); got != string(want) {
				t.Errorf("RenderReport mismatch\n got: %q\nwant: %q", got, want)
			}
		})
	}
}
