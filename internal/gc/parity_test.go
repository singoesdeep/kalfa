package gc

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// testdata/parity/gc/format-bytes.json: formatBytes over fixed sizes.
func TestFormatBytesParity(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "parity", "gc", "format-bytes.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Bytes int64  `json:"bytes"`
		Text  string `json:"text"`
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) != 9 {
		t.Fatalf("golden has %d cases, want 9", len(cases))
	}
	for _, c := range cases {
		if got := FormatBytes(c.Bytes); got != c.Text {
			t.Errorf("FormatBytes(%d) = %q, want %q", c.Bytes, got, c.Text)
		}
	}
}
