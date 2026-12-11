package journal

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The tail is exercised in full by internal/cli's TestJournalTail; this is
// the case that needs its unexported checkpoint, moved here with the tail.

func tailTypes(t *testing.T, tail *Tail) []string {
	t.Helper()
	out, err := tail.ReadDetailed()
	if err != nil {
		t.Fatal(err)
	}
	types := []string{}
	for _, e := range out.Entries {
		m, _ := e.Value.(map[string]any)
		s, _ := m["type"].(string)
		types = append(types, s)
	}
	return types
}

func TestTailCheckpoint(t *testing.T) {
	t.Run("keeps only the last JOURNAL_CHECKPOINT_BYTES consumed as its checkpoint", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "journal.jsonl")
		line := `{"type":"x","pad":"` + strings.Repeat("p", 300) + `"}` + "\n"
		if err := os.WriteFile(path, []byte(line), 0o644); err != nil {
			t.Fatal(err)
		}
		tail := NewTail(path)
		tailTypes(t, tail)
		if len(tail.checkpoint) != checkpointBytes || string(tail.checkpoint) != line[len(line)-256:] {
			t.Fatalf("checkpoint has %d bytes", len(tail.checkpoint))
		}
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = f.WriteString(`{"type":"y"}` + "\n")
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		if got := tailTypes(t, tail); !reflect.DeepEqual(got, []string{"y"}) {
			t.Fatalf("read = %v", got)
		}
	})
}
