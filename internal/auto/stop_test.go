package auto

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/state"
)

// tests/stop.test.ts drives the autopilot's stop files through `kalfa stop`
// (src/runner/stop.ts), which has no Go port yet:
//
// describe('kalfa stop with a stale autopilot lock'):
//   it('does not suggest resuming a chain whose dead owner recorded no interruption')
//   it('suggests resuming when the dead owner acknowledged a stop before leaving its lock')
// The CLI half is G5.
//
// describe('kalfa stop with a live autopilot owner'):
//   it('reports the saved checkpoint to every stop waiting on the same owner')
// The CLI half is G5.
//
// The tests below exercise internal/auto directly.

const stateDir = ".kalfa"

var fixed = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func setup(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, stateDir), 0o777); err != nil {
		t.Fatal(err)
	}
	return dir
}

func lockAt(startedAt string) state.LockInfo {
	return state.LockInfo{Pid: 4242, RunID: "20261201-122808", StartedAt: startedAt, Command: "kalfa auto"}
}

func watch(t *testing.T, ctx context.Context, dir string, lock state.LockInfo) *StopWatch {
	t.Helper()
	w := WatchAutoStop(ctx, dir, stateDir, lock)
	t.Cleanup(func() { w.Close(false) })
	return w
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func TestAutoStop(t *testing.T) {
	lock := lockAt("2026-12-01T12:28:08.421Z")
	key := "4242-" + "323032362d31322d30315431323a32383a30382e3432315a"

	t.Run("exports the TypeScript constants", func(t *testing.T) {
		if AutoStopPollMs != 100 || AutoStopWaitAttempts != 300 || AutoStopAckTTLMs != 300000 {
			t.Fatalf("constants = %d, %d, %d", AutoStopPollMs, AutoStopWaitAttempts, AutoStopAckTTLMs)
		}
	})

	t.Run("a request creates the file, and a second request is not an error", func(t *testing.T) {
		dir := setup(t)
		if err := RequestAutoStop(dir, stateDir, lock, fixed); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, stateDir, "auto-stop-"+key)
		if !isFile(path) {
			t.Fatalf("%s was not created", path)
		}
		if err := RequestAutoStop(dir, stateDir, lock, fixed); err != nil {
			t.Fatalf("second request: %v", err)
		}
		if !isFile(path) {
			t.Fatalf("%s is gone after a second request", path)
		}
	})

	t.Run("a request without the state directory is an error", func(t *testing.T) {
		if err := RequestAutoStop(t.TempDir(), stateDir, lock, fixed); err == nil {
			t.Fatal("want an error")
		}
	})

	t.Run("two readers both see an ack", func(t *testing.T) {
		dir := setup(t)
		if ReadAutoStopAck(dir, stateDir, lock) {
			t.Fatal("ack before any stop")
		}
		if err := RequestAutoStop(dir, stateDir, lock, fixed); err != nil {
			t.Fatal(err)
		}
		w := watch(t, context.Background(), dir, lock)
		w.Close(true)
		if !ReadAutoStopAck(dir, stateDir, lock) || !ReadAutoStopAck(dir, stateDir, lock) {
			t.Fatal("the ack was not readable twice")
		}
		if !isFile(filepath.Join(dir, stateDir, "auto-stopped-"+key)) {
			t.Fatal("the ack file has the wrong name")
		}
	})

	t.Run("prune removes only acks older than the TTL", func(t *testing.T) {
		dir := setup(t)
		sd := filepath.Join(dir, stateDir)
		ttl := time.Duration(AutoStopAckTTLMs) * time.Millisecond
		files := map[string]time.Time{
			"auto-stopped-old":   fixed.Add(-ttl - time.Millisecond),
			"auto-stopped-edge":  fixed.Add(-ttl),
			"auto-stopped-fresh": fixed.Add(-time.Second),
			"auto-stop-old":      fixed.Add(-2 * ttl),
			"other-old":          fixed.Add(-2 * ttl),
		}
		for name, mtime := range files {
			path := filepath.Join(sd, name)
			if err := os.WriteFile(path, nil, 0o666); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, mtime, mtime); err != nil {
				t.Fatal(err)
			}
		}
		oldDir := filepath.Join(sd, "auto-stopped-dir")
		if err := os.Mkdir(oldDir, 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(oldDir, fixed.Add(-2*ttl), fixed.Add(-2*ttl)); err != nil {
			t.Fatal(err)
		}
		PruneAutoStopAcks(dir, stateDir, fixed)
		for name := range files {
			gone := !isFile(filepath.Join(sd, name))
			if gone != (name == "auto-stopped-old") {
				t.Errorf("%s: removed = %v", name, gone)
			}
		}
		if _, err := os.Stat(oldDir); err != nil {
			t.Errorf("a directory was removed: %v", err)
		}
		// A missing state directory is ignored.
		PruneAutoStopAcks(t.TempDir(), stateDir, fixed)
	})

	t.Run("a request prunes old acks", func(t *testing.T) {
		dir := setup(t)
		path := filepath.Join(dir, stateDir, "auto-stopped-old")
		if err := os.WriteFile(path, nil, 0o666); err != nil {
			t.Fatal(err)
		}
		old := fixed.Add(-time.Hour)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
		if err := RequestAutoStop(dir, stateDir, lock, fixed); err != nil {
			t.Fatal(err)
		}
		if isFile(path) {
			t.Fatal("the old ack was kept")
		}
	})

	t.Run("the watch context is cancelled within 1s after RequestAutoStop", func(t *testing.T) {
		dir := setup(t)
		w := watch(t, context.Background(), dir, lock)
		other := watch(t, context.Background(), dir, lockAt("2026-12-01T12:28:08.422Z"))
		if w.Context().Err() != nil {
			t.Fatal("cancelled before any request")
		}
		if err := RequestAutoStop(dir, stateDir, lock, time.Time{}); err != nil {
			t.Fatal(err)
		}
		select {
		case <-w.Context().Done():
		case <-time.After(time.Second):
			t.Fatal("not cancelled within 1s")
		}
		other.Check()
		if other.Context().Err() != nil {
			t.Fatal("a watch on another startedAt was cancelled")
		}
	})

	t.Run("Check cancels at once", func(t *testing.T) {
		dir := setup(t)
		w := watch(t, context.Background(), dir, lock)
		w.Check()
		if w.Context().Err() != nil {
			t.Fatal("cancelled without a request")
		}
		if err := RequestAutoStop(dir, stateDir, lock, fixed); err != nil {
			t.Fatal(err)
		}
		w.Check()
		if w.Context().Err() == nil {
			t.Fatal("Check did not cancel")
		}
	})

	t.Run("the watch context follows its parent", func(t *testing.T) {
		dir := setup(t)
		done, cancelDone := context.WithCancel(context.Background())
		cancelDone()
		if watch(t, done, dir, lock).Context().Err() == nil {
			t.Fatal("a done parent did not cancel the watch")
		}
		parent, cancel := context.WithCancel(context.Background())
		w := watch(t, parent, dir, lock)
		cancel()
		select {
		case <-w.Context().Done():
		case <-time.After(time.Second):
			t.Fatal("the parent's cancellation did not reach the watch")
		}
		late, cancelLate := context.WithCancel(context.Background())
		detached := WatchAutoStop(late, dir, stateDir, lock)
		detached.Close(false)
		cancelLate()
		time.Sleep(50 * time.Millisecond)
		if detached.Context().Err() != nil {
			t.Fatal("a closed watch followed its parent")
		}
	})

	t.Run("Close(true) writes an ack only when a request exists", func(t *testing.T) {
		dir := setup(t)
		ack := filepath.Join(dir, stateDir, "auto-stopped-"+key)
		watch(t, context.Background(), dir, lock).Close(true)
		if isFile(ack) {
			t.Fatal("ack written without a request")
		}
		if err := RequestAutoStop(dir, stateDir, lock, fixed); err != nil {
			t.Fatal(err)
		}
		watch(t, context.Background(), dir, lock).Close(false)
		if isFile(ack) {
			t.Fatal("ack written by Close(false)")
		}
		if err := RequestAutoStop(dir, stateDir, lock, fixed); err != nil {
			t.Fatal(err)
		}
		watch(t, context.Background(), dir, lock).Close(true)
		if !isFile(ack) {
			t.Fatal("no ack after Close(true) with a request")
		}
	})

	t.Run("Close removes the request", func(t *testing.T) {
		dir := setup(t)
		request := filepath.Join(dir, stateDir, "auto-stop-"+key)
		for _, saved := range []bool{false, true} {
			if err := RequestAutoStop(dir, stateDir, lock, fixed); err != nil {
				t.Fatal(err)
			}
			w := watch(t, context.Background(), dir, lock)
			w.Close(saved)
			if isFile(request) {
				t.Fatalf("Close(%v) left the request", saved)
			}
			// A second Close is harmless.
			w.Close(false)
		}
	})

	t.Run("different startedAt values give different keys", func(t *testing.T) {
		dir := setup(t)
		a := lockAt("2026-12-01T12:28:08.421Z")
		b := lockAt("2026-12-01T12:28:08.422Z")
		if ownerKey(a) == ownerKey(b) {
			t.Fatal("same key")
		}
		if ownerKey(a) != key {
			t.Fatalf("ownerKey = %s, want %s", ownerKey(a), key)
		}
		if err := RequestAutoStop(dir, stateDir, a, fixed); err != nil {
			t.Fatal(err)
		}
		watch(t, context.Background(), dir, a).Close(true)
		if !ReadAutoStopAck(dir, stateDir, a) || ReadAutoStopAck(dir, stateDir, b) {
			t.Fatal("an ack was read for the wrong owner")
		}
		if isFile(filepath.Join(dir, stateDir, "auto-stop-"+ownerKey(b))) {
			t.Fatal("a request exists for the other owner")
		}
	})
}
