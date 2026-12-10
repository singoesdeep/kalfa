package gc

import (
	"encoding/json"
	"testing"

	"github.com/singoesdeep/kalfa/internal/config"
)

// Not from gc.test.ts: the helpers the CLI and the chain and queue ends print
// with, pinned against Node's output.
func TestFormatBytes(t *testing.T) {
	for _, c := range []struct {
		bytes int64
		want  string
	}{
		{0, "0 B"},
		{12, "12 B"},
		{1023, "1023 B"},
		{1024, "1.0 KB"},
		{1280, "1.3 KB"}, // (1.25).toFixed(1): a tie rounds up, not to even
		{340 * 1024 * 1024, "340.0 MB"},
		{1288490189, "1.2 GB"},
		{5 * 1024 * 1024 * 1024 * 1024 * 1024, "5120.0 TB"},
	} {
		if got := FormatBytes(c.bytes); got != c.want {
			t.Errorf("FormatBytes(%d) = %q, want %q", c.bytes, got, c.want)
		}
	}
}

func TestDefaults(t *testing.T) {
	if got := Defaults(nil); got.Keep != nil || got.OlderThanDays != nil || got.Artifacts {
		t.Fatalf("Defaults(nil) = %+v", got)
	}
	keep, days, artifacts := 0, 1.5, true
	got := Defaults(&config.GC{Keep: &keep, OlderThanDays: &days, Artifacts: &artifacts, Auto: true})
	if got.Keep == nil || *got.Keep != 0 || got.OlderThanDays == nil || *got.OlderThanDays != 1.5 || !got.Artifacts {
		t.Fatalf("Defaults = %+v", got)
	}
}

func TestPlanJSONShape(t *testing.T) {
	data, err := json.Marshal(GcPlan{Cwd: "c", Roots: []string{}, Candidates: []GcCandidate{
		{QueueID: "q", FinishedAt: "f", Paths: []GcPath{{Kind: KindWorktree, Path: "p", Bytes: 3}}},
	}, Kept: []GcKept{}})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"cwd":"c","roots":[],"candidates":[{"queueId":"q","finishedAt":"f","paths":[{"kind":"worktree","path":"p","bytes":3}]}],"kept":[]}`
	if string(data) != want {
		t.Fatalf("got %s\nwant %s", data, want)
	}
}
