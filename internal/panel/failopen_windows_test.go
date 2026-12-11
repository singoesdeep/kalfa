package panel

import (
	"syscall"
	"testing"
	"time"
)

// rewriteJournalFailingOpens truncates path to content through a handle
// that shares nothing, and holds it for hold: every open of the journal a
// poll makes meanwhile fails with a sharing violation (ADR 0276).
func rewriteJournalFailingOpens(t *testing.T, path, content string, hold time.Duration) {
	t.Helper()
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_WRITE, 0, nil, syscall.TRUNCATE_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.CloseHandle(h)
	var written uint32
	if err := syscall.WriteFile(h, []byte(content), &written, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(hold)
}
