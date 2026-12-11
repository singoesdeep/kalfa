package state

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// Tests for queue_lock.go (withQueueLock in src/queue/file.ts): a port of
// tests/queue-lock-race.test.ts, and the three describe('queue lock') cases
// of tests/queue-file.test.ts adapted to call WithQueueLock directly, since
// the queue commands are ported with G4. The engine-level cases of
// tests/queue-engine.test.ts are ported with G4 too.
//
// The TypeScript mocks node:fs and Date.now; here the package's seams
// (readQueueLock, queueLockTimeout) are swapped instead. Tests that swap a
// seam do not run in parallel.

// exitedPid is the pid of a child process that has exited and been waited
// for: a lock left by a process that is gone.
func exitedPid(t *testing.T) int {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

func queueLockDir(t *testing.T) string {
	t.Helper()
	cwd := t.TempDir()
	if _, err := EnsureStateDir(cwd, StateDir); err != nil {
		t.Fatal(err)
	}
	return cwd
}

func writeQueueLock(t *testing.T, cwd, text string) string {
	t.Helper()
	path := QueueLockPath(cwd)
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func lockExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// tests/queue-lock-race.test.ts. Finding 20261208-123741:F1.3:1: a waiter
// that found the queue lock missing (an ordinary release) treated it as
// stale, re-read it, and then removed "it". A lock another edit created
// between that re-read and the removal was deleted while live, and both edits
// ran at once. The window is opened deterministically by wrapping the read.
func TestWithQueueLockWhenTheLockIsReleasedWhileAWaiterReadsIt(t *testing.T) {
	t.Run("never removes a lock another edit created after the release, so two edits do not run at once", func(t *testing.T) {
		cwd := queueLockDir(t)
		lock := QueueLockPath(cwd)
		// Edit A holds the lock under a live pid (this process), so the
		// waiter's exclusive create fails.
		writeQueueLock(t, cwd, strconv.Itoa(os.Getpid())+"\n")

		var beforeRead, afterMissingRead func(path string)
		real := readQueueLock
		swap(t, &readQueueLock, func(path string) ([]byte, error) {
			if beforeRead != nil {
				beforeRead(path)
			}
			data, err := real(path)
			if err != nil && errors.Is(err, fs.ErrNotExist) && afterMissingRead != nil {
				afterMissingRead(path)
			}
			return data, err
		})

		// A finishes and releases the lock just before the waiter's first
		// read of it.
		releasedA := false
		beforeRead = func(path string) {
			if path != lock || releasedA {
				return
			}
			releasedA = true
			if err := os.Remove(lock); err != nil {
				t.Error(err)
			}
		}
		// After the second read of the missing lock, edit C takes the lock
		// with its own exclusive create.
		cText := strconv.Itoa(os.Getpid()) + "\nC\n"
		missingReads := 0
		cHolds := false
		afterMissingRead = func(path string) {
			if path != lock {
				return
			}
			missingReads++
			if missingReads != 2 {
				return
			}
			f, err := os.OpenFile(lock, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
			if err != nil {
				t.Error(err)
				return
			}
			_, _ = f.WriteString(cText)
			_ = f.Close()
			cHolds = true
		}

		bodyRanWhileCHolds := false
		cLockGone := false
		ran := false
		err := WithQueueLock(cwd, func() error {
			beforeRead, afterMissingRead = nil, nil
			ran = true
			bodyRanWhileCHolds = cHolds
			if cHolds {
				data, err := os.ReadFile(lock)
				cLockGone = err != nil || string(data) != cText
			}
			return nil
		})

		if err != nil || !ran {
			t.Fatalf("WithQueueLock = %v, body ran: %v", err, ran)
		}
		if !releasedA {
			t.Fatal("edit A never released the lock")
		}
		if cLockGone {
			t.Fatal("the waiter removed the lock edit C created")
		}
		if bodyRanWhileCHolds {
			t.Fatal("the waiter's edit ran while edit C held the lock")
		}
	})
}

// describe('queue lock') in tests/queue-file.test.ts, adapted: the queue
// commands are G4's, so WithQueueLock is called directly.
func TestQueueLock(t *testing.T) {
	t.Run("add, remove and skip wait for an edit another live process holds, then give up leaving the file byte-identical", func(t *testing.T) {
		swap(t, &queueLockTimeout, 150*time.Millisecond)
		cwd := queueLockDir(t)
		// The test process itself is a live holder.
		holderText := strconv.Itoa(os.Getpid()) + "\n"
		path := writeQueueLock(t, cwd, holderText)
		want := "the queue is locked by another kalfa queue command (pid " + strconv.Itoa(os.Getpid()) + "); " +
			"try again, or remove " + path + " if no such process is running"
		for _, command := range []string{"add", "remove", "skip"} {
			ran := false
			start := time.Now()
			err := WithQueueLock(cwd, func() error { ran = true; return nil })
			if err == nil || err.Error() != want {
				t.Fatalf("%s: err = %v, want %s", command, err, want)
			}
			if ran {
				t.Fatalf("%s: body ran while another process held the lock", command)
			}
			if waited := time.Since(start); waited < 150*time.Millisecond {
				t.Fatalf("%s: gave up after %v, before the timeout", command, waited)
			}
			if got := readText(t, path); got != holderText {
				t.Fatalf("%s: lock file changed to %q", command, got)
			}
		}
	})

	t.Run("add reads the queue only once the holder of the lock has written and released it, so no edit is lost", func(t *testing.T) {
		cwd := queueLockDir(t)
		lock := writeQueueLock(t, cwd, strconv.Itoa(os.Getpid())+"\n")
		queue := filepath.Join(cwd, "kalfa.queue.json")
		// Another edit in progress: it holds the lock, writes its queue after
		// a pause, then releases.
		released := make(chan error, 1)
		go func() {
			time.Sleep(300 * time.Millisecond)
			if err := os.WriteFile(queue, []byte("theirs\n"), 0o644); err != nil {
				released <- err
				return
			}
			// The other process releases as a kalfa command would: a
			// remove that races this waiter's read is retried on Windows.
			released <- removeQueueLock(lock)
		}()
		var seen string
		err := WithQueueLock(cwd, func() error {
			data, err := os.ReadFile(queue)
			seen = string(data)
			if err != nil {
				return err
			}
			return os.WriteFile(queue, []byte(seen+"mine\n"), 0o644)
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := <-released; err != nil {
			t.Fatal(err)
		}
		if seen != "theirs\n" || readText(t, queue) != "theirs\nmine\n" {
			t.Fatalf("body saw %q, queue is %q", seen, readText(t, queue))
		}
		if lockExists(lock) {
			t.Fatal("the lock is still there after the edit")
		}
	})

	t.Run("takes over a lock left by a process that is gone, and releases it after the edit", func(t *testing.T) {
		cwd := queueLockDir(t)
		gone := exitedPid(t)
		lock := writeQueueLock(t, cwd, strconv.Itoa(gone)+"\n")
		for i := 0; i < 2; i++ {
			var during string
			if err := WithQueueLock(cwd, func() error { during = readText(t, lock); return nil }); err != nil {
				t.Fatal(err)
			}
			if want := strconv.Itoa(os.Getpid()) + "\n"; during != want {
				t.Fatalf("lock held %q during the edit, want %q", during, want)
			}
			if lockExists(lock) {
				t.Fatal("the lock is still there after the edit")
			}
		}
	})
}

// Go port: the lock's other paths.
func TestWithQueueLockGoPort(t *testing.T) {
	t.Run("removes the lock when the body fails, and returns the body's error", func(t *testing.T) {
		cwd := queueLockDir(t)
		failure := errors.New("edit failed")
		if err := WithQueueLock(cwd, func() error { return failure }); !errors.Is(err, failure) {
			t.Fatalf("err = %v", err)
		}
		if lockExists(QueueLockPath(cwd)) {
			t.Fatal("the lock is still there after a failed edit")
		}
	})

	t.Run("removes the lock when the body panics", func(t *testing.T) {
		cwd := queueLockDir(t)
		func() {
			defer func() { _ = recover() }()
			_ = WithQueueLock(cwd, func() error { panic("boom") })
		}()
		if lockExists(QueueLockPath(cwd)) {
			t.Fatal("the lock is still there after a panicking edit")
		}
	})

	t.Run("makes the state dir when there is none", func(t *testing.T) {
		cwd := t.TempDir()
		if err := WithQueueLock(cwd, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(QueueLockPath(cwd)); !os.IsNotExist(err) {
			t.Fatalf("lock left behind: %v", err)
		}
	})

	// One timeout drives both the deadline and the staleness of a lock with
	// no pid, so such a lock goes stale no later than the deadline. Only one
	// whose mtime is ahead of the clock outlasts the wait.
	t.Run("an empty lock that is not old names an unknown pid when it times out", func(t *testing.T) {
		swap(t, &queueLockTimeout, 100*time.Millisecond)
		cwd := queueLockDir(t)
		path := writeQueueLock(t, cwd, "")
		ahead := time.Now().Add(time.Hour)
		if err := os.Chtimes(path, ahead, ahead); err != nil {
			t.Fatal(err)
		}
		want := "the queue is locked by another kalfa queue command (unknown pid); try again, or remove " + path + " if no such process is running"
		if err := WithQueueLock(cwd, func() error { return nil }); err == nil || err.Error() != want {
			t.Fatalf("err = %v", err)
		}
		if !lockExists(path) {
			t.Fatal("a fresh lock with no pid was removed")
		}
	})

	t.Run("a lock with no pid is taken over once it is older than the timeout", func(t *testing.T) {
		swap(t, &queueLockTimeout, 100*time.Millisecond)
		cwd := queueLockDir(t)
		path := writeQueueLock(t, cwd, "not a pid\n")
		old := time.Now().Add(-time.Hour)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
		ran := false
		if err := WithQueueLock(cwd, func() error { ran = true; return nil }); err != nil || !ran {
			t.Fatalf("err = %v, ran = %v", err, ran)
		}
	})

	t.Run("QueueLockPath is absolute", func(t *testing.T) {
		if p := QueueLockPath("rel"); !filepath.IsAbs(p) {
			t.Fatalf("QueueLockPath(rel) = %s", p)
		}
	})
}
