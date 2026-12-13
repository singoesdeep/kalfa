//go:build windows

package state

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A remove that races another process's read of the lock waits for the read
// to end instead of failing: the open file below shares no delete access,
// like a waiting kalfa command reading the holder.
func TestRemoveQueueLockWaitsForAReader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queue.lock")
	if err := os.WriteFile(path, []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reader, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err == nil || !transientRemoveError(err) {
		reader.Close()
		t.Fatalf("a plain remove of an open file = %v, want a sharing violation", err)
	}
	go func() {
		time.Sleep(100 * time.Millisecond)
		reader.Close()
	}()
	if err := removeQueueLock(path); err != nil {
		t.Fatalf("removeQueueLock = %v, want nil once the reader closed", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the lock is still there: %v", err)
	}
}

// Releasing the run lock while another kalfa command has it open to read
// (status, stop, a rival AcquireLock) waits for the read instead of leaving
// a lock behind that names this, now finished, process.
func TestReleaseRunLockWaitsForAReader(t *testing.T) {
	dir := t.TempDir()
	lock, err := AcquireLock(dir, AcquireOptions{RunID: "r1", Command: "kalfa run"})
	if err != nil {
		t.Fatal(err)
	}
	path := lockPath(dir, "")
	reader, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err == nil || !transientRemoveError(err) {
		reader.Close()
		t.Fatalf("a plain remove of an open lock = %v, want a sharing violation", err)
	}
	go func() {
		time.Sleep(100 * time.Millisecond)
		reader.Close()
	}()
	lock.Release()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the run lock is still there after Release: %v", err)
	}
}
