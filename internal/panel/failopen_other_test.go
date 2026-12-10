//go:build !windows

package panel

import (
	"os"
	"testing"
	"time"
)

// rewriteJournalFailingOpens puts a directory in the journal's place for
// hold, so a poll sees the journal shrink and fails to read it, then writes
// content as the journal (ADR 0276).
func rewriteJournalFailingOpens(t *testing.T, path, content string, hold time.Duration) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	time.Sleep(hold)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
