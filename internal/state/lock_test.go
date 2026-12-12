package state

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"github.com/singoesdeep/kalfa/internal/git"
)

// Ports tests/lock.test.ts, tests/lock-exclusive.test.ts,
// tests/lock-partial-write.test.ts and the cases of
// tests/status-liveness.test.ts that call readLock, readLockStrict or
// isRunLive directly. Subtests are named after the it(...) strings.
//
// The TypeScript tests mock node:fs; here the package's test seams
// (linkFile, removeTemp, removeLock, writeTemp) are swapped instead, and
// restored by t.Cleanup. Every test works in t.TempDir(), never in a real
// .kalfa/.

func lockTestDir(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}

func lockFileIn(dir string) string { return filepath.Join(dir, ".kalfa", "run.lock") }

func writeLockFile(t *testing.T, dir, runID string, pid int) {
	t.Helper()
	data, err := json.Marshal(LockInfo{Pid: pid, RunID: runID, StartedAt: "x", Command: "kalfa run"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lockFileIn(dir), data, 0o666); err != nil {
		t.Fatal(err)
	}
}

func mustAcquire(t *testing.T, dir string, opts AcquireOptions) *Lock {
	t.Helper()
	lock, err := AcquireLock(dir, opts)
	if err != nil {
		t.Fatalf("AcquireLock: %v", err)
	}
	return lock
}

func always(v bool) func(int) bool { return func(int) bool { return v } }

func asLockError(t *testing.T, err error) *LockError {
	t.Helper()
	var lockErr *LockError
	if !errors.As(err, &lockErr) {
		t.Fatalf("want *LockError, got %T: %v", err, err)
	}
	return lockErr
}

func lockEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, ".kalfa"))
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "run.lock") {
			names = append(names, e.Name())
		}
	}
	return names
}

// swap replaces a test seam for the rest of the test.
func swap[T any](t *testing.T, seam *T, replacement T) {
	t.Helper()
	original := *seam
	*seam = replacement
	t.Cleanup(func() { *seam = original })
}

// tests/lock.test.ts

func TestAcquireLock(t *testing.T) {
	t.Run("writes a lock recording who holds it and why", func(t *testing.T) {
		dir := lockTestDir(t)
		mustAcquire(t, dir, AcquireOptions{RunID: "r1", Command: "kalfa run"})
		info := ReadLock(dir, "")
		if info == nil || info.Pid != os.Getpid() || info.RunID != "r1" || info.Command != "kalfa run" || info.StartedAt == "" {
			t.Fatalf("lock = %+v", info)
		}
	})

	t.Run("refuses a second run while a live process holds the lock", func(t *testing.T) {
		dir := lockTestDir(t)
		mustAcquire(t, dir, AcquireOptions{RunID: "r1", Command: "kalfa run", IsAlive: always(true)})
		_, err := AcquireLock(dir, AcquireOptions{RunID: "r2", Command: "kalfa run", IsAlive: always(true)})
		asLockError(t, err)
	})

	t.Run("explains what to do rather than just failing", func(t *testing.T) {
		dir := lockTestDir(t)
		first := mustAcquire(t, dir, AcquireOptions{RunID: "r1", Command: "kalfa run", IsAlive: always(true)})
		_, err := AcquireLock(dir, AcquireOptions{RunID: "r2", Command: "kalfa run", IsAlive: always(true)})
		lockErr := asLockError(t, err)
		for _, want := range []string{"r1", "corrupt each other", "--force"} {
			if !strings.Contains(lockErr.Message, want) {
				t.Errorf("message %q lacks %q", lockErr.Message, want)
			}
		}
		if lockErr.Held.RunID != "r1" {
			t.Errorf("held = %+v", lockErr.Held)
		}
		// The exact four lines of heldError in lock.ts.
		info := first.Info()
		want := "another kalfa run is already active in this repository:\n" +
			"  run r1, pid " + itoa(info.Pid) + ", started " + info.StartedAt + "\n" +
			"Two runs in one working tree corrupt each other's commits and state.\n" +
			"Wait for it, stop that process, or pass --force if you are certain it is gone."
		if lockErr.Error() != want {
			t.Errorf("message =\n%s\nwant\n%s", lockErr.Error(), want)
		}
	})

	t.Run("takes over a lock whose process is gone, so a crash does not block forever", func(t *testing.T) {
		dir := lockTestDir(t)
		mustEnsure(t, dir)
		writeLockFile(t, dir, "dead", 999999)
		mustAcquire(t, dir, AcquireOptions{RunID: "r2", Command: "kalfa run", IsAlive: always(false)})
		if got := ReadLock(dir, ""); got == nil || got.RunID != "r2" {
			t.Fatalf("lock = %+v", got)
		}
	})

	t.Run("takes over on --force even when the holder looks alive", func(t *testing.T) {
		dir := lockTestDir(t)
		mustAcquire(t, dir, AcquireOptions{RunID: "r1", Command: "kalfa run", IsAlive: always(true)})
		mustAcquire(t, dir, AcquireOptions{RunID: "r2", Command: "kalfa run", Force: true, IsAlive: always(true)})
		if got := ReadLock(dir, ""); got == nil || got.RunID != "r2" {
			t.Fatalf("lock = %+v", got)
		}
	})

	t.Run("treats an unparseable lock as absent rather than refusing to run", func(t *testing.T) {
		dir := lockTestDir(t)
		mustEnsure(t, dir)
		writeFile(t, lockFileIn(dir), "not json at all")
		if got := ReadLock(dir, ""); got != nil {
			t.Fatalf("ReadLock = %+v, want nil", got)
		}
		mustAcquire(t, dir, AcquireOptions{RunID: "r2", Command: "kalfa run"})
		if got := ReadLock(dir, ""); got == nil || got.RunID != "r2" {
			t.Fatalf("lock = %+v", got)
		}
	})

	t.Run("creates the state directory if the run is the first thing to touch it", func(t *testing.T) {
		dir := lockTestDir(t)
		mustAcquire(t, dir, AcquireOptions{RunID: "r1", Command: "kalfa run"})
		if _, err := os.Stat(filepath.Join(dir, ".kalfa", ".gitignore")); err != nil {
			t.Fatal(err)
		}
	})
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestRelease(t *testing.T) {
	t.Run("removes the lock so the next run can start", func(t *testing.T) {
		dir := lockTestDir(t)
		mustAcquire(t, dir, AcquireOptions{RunID: "r1", Command: "kalfa run"}).Release()
		if _, err := os.Stat(lockFileIn(dir)); !os.IsNotExist(err) {
			t.Fatalf("lock still there: %v", err)
		}
	})

	t.Run("is idempotent — release runs from both a finally block and process exit", func(t *testing.T) {
		dir := lockTestDir(t)
		lock := mustAcquire(t, dir, AcquireOptions{RunID: "r1", Command: "kalfa run"})
		lock.Release()
		lock.Release()
	})

	t.Run("does not free a lock that a --force takeover has since claimed", func(t *testing.T) {
		dir := lockTestDir(t)
		lock := mustAcquire(t, dir, AcquireOptions{RunID: "r1", Command: "kalfa run"})
		writeLockFile(t, dir, "r2", 424242)
		lock.Release()
		var onDisk LockInfo
		if err := json.Unmarshal([]byte(readFile(t, lockFileIn(dir))), &onDisk); err != nil || onDisk.RunID != "r2" {
			t.Fatalf("lock = %+v, %v", onDisk, err)
		}
	})
}

func TestIsProcessAlive(t *testing.T) {
	t.Run("sees this process", func(t *testing.T) {
		if !IsProcessAlive(os.Getpid()) {
			t.Fatal("IsProcessAlive(os.Getpid()) = false")
		}
	})

	t.Run("does not see an implausible pid", func(t *testing.T) {
		if IsProcessAlive(999999) {
			t.Fatal("IsProcessAlive(999999) = true")
		}
	})

	t.Run("rejects nonsense rather than throwing", func(t *testing.T) {
		if IsProcessAlive(0) || IsProcessAlive(-1) {
			t.Fatal("IsProcessAlive(0) or IsProcessAlive(-1) = true")
		}
	})

	// Go port: a child that has exited and been waited for is gone.
	t.Run("does not see a child process that has exited", func(t *testing.T) {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(exe, "-test.run=^$")
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
		if IsProcessAlive(cmd.Process.Pid) {
			t.Fatalf("IsProcessAlive(%d) = true after the child exited", cmd.Process.Pid)
		}
	})
}

// describe('git calls do not leak to the terminal'): probing a branch that
// does not exist makes git print "fatal: ..." to stderr, which must be
// captured, not forwarded to this process's stderr.
func TestGitCallsDoNotLeakToTheTerminal(t *testing.T) {
	t.Run("captures stderr rather than forwarding it", func(t *testing.T) {
		repo := lockTestDir(t)
		gitRun(t, repo, "init", "-q")

		captured, err := os.CreateTemp(t.TempDir(), "stderr")
		if err != nil {
			t.Fatal(err)
		}
		defer captured.Close()
		original := os.Stderr
		os.Stderr = captured
		exists := git.BranchExists(repo, "no-such-branch")
		os.Stderr = original

		if exists {
			t.Fatal("BranchExists(no-such-branch) = true")
		}
		if written := readFile(t, captured.Name()); strings.Contains(written, "fatal") {
			t.Fatalf("stderr = %q", written)
		}
	})
}

// describe('resuming versus starting over'), on a record StateStore wrote and
// ReadRunRecord read back.
func TestResumingVersusStartingOver(t *testing.T) {
	const runID = "20260816-010101"
	record := func(t *testing.T, finishedAt *string) *RunRecord {
		t.Helper()
		dir := lockTestDir(t)
		store, err := NewStateStore(dir, runID, "kalfa.plan.json", "", StoreOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SetStatus("T1", TaskDone, func(r *TaskRecord) { r.CostUsd = 1; r.DurationMs = 1 }); err != nil {
			t.Fatal(err)
		}
		if err := store.SetStatus("T2", TaskPending, nil); err != nil {
			t.Fatal(err)
		}
		if finishedAt != nil {
			if err := store.SetRunMeta(RunMeta{FinishedAt: finishedAt}); err != nil {
				t.Fatal(err)
			}
		}
		run, err := ReadRunRecord(dir, "")
		if err != nil || run == nil {
			t.Fatalf("ReadRunRecord = %v, %v", run, err)
		}
		return run
	}

	t.Run("an interrupted run is one with no finishedAt", func(t *testing.T) {
		if got := record(t, nil).FinishedAt; got != nil {
			t.Fatalf("finishedAt = %q", *got)
		}
		y := "y"
		if got := record(t, &y).FinishedAt; got == nil || *got != "y" {
			t.Fatalf("finishedAt = %v", got)
		}
	})

	t.Run("counts what a fresh run would redo", func(t *testing.T) {
		done := 0
		for _, task := range record(t, nil).Tasks.Values() {
			if task.Status == TaskDone {
				done++
			}
		}
		if done != 1 {
			t.Fatalf("done = %d", done)
		}
	})

	t.Run("treats --run-id as resuming only when it names the stored run", func(t *testing.T) {
		stored := record(t, nil)
		if stored.RunID != runID {
			t.Fatalf("runId = %q", stored.RunID)
		}
		if stored.RunID == "other" {
			t.Fatal("resumes a run it does not name")
		}
	})
}

// tests/lock-exclusive.test.ts: removeLock is wrapped so that, right after
// AcquireLock removes a stale lock, a "winner" writes its own lock.
func TestAcquireLockTakesTheLockWithAnExclusiveCreate(t *testing.T) {
	setup := func(t *testing.T) (string, *func(path string)) {
		t.Helper()
		dir := lockTestDir(t)
		mustEnsure(t, dir)
		var afterUnlink func(path string)
		original := removeLock
		swap(t, &removeLock, func(path string) error {
			err := original(path)
			hook := afterUnlink
			afterUnlink = nil
			if hook != nil {
				hook(path)
			}
			return err
		})
		return dir, &afterUnlink
	}

	t.Run("does not overwrite a lock that appears between the stale check and the create", func(t *testing.T) {
		dir, afterUnlink := setup(t)
		writeLockFile(t, dir, "dead", 999999)
		*afterUnlink = func(string) { writeLockFile(t, dir, "winner", 424242) }

		_, err := AcquireLock(dir, AcquireOptions{RunID: "r2", Command: "kalfa run", IsAlive: func(pid int) bool { return pid == 424242 }})
		lockErr := asLockError(t, err)
		if lockErr.Held.RunID != "winner" {
			t.Errorf("held = %+v", lockErr.Held)
		}
		if !strings.Contains(lockErr.Message, "\n  run winner, pid 424242, started x\n") {
			t.Errorf("message = %q", lockErr.Message)
		}
		if got := ReadLock(dir, ""); got == nil || got.RunID != "winner" {
			t.Errorf("lock = %+v", got)
		}
	})

	t.Run("does not overwrite a lock that appears after a forced removal either", func(t *testing.T) {
		dir, afterUnlink := setup(t)
		writeLockFile(t, dir, "r1", 111111)
		*afterUnlink = func(string) { writeLockFile(t, dir, "winner", 424242) }

		_, err := AcquireLock(dir, AcquireOptions{RunID: "r2", Command: "kalfa run", Force: true, IsAlive: always(true)})
		asLockError(t, err)
		if got := ReadLock(dir, ""); got == nil || got.RunID != "winner" {
			t.Errorf("lock = %+v", got)
		}
	})

	t.Run("reports a winner whose lock cannot be parsed yet without overwriting it", func(t *testing.T) {
		dir, afterUnlink := setup(t)
		writeFile(t, lockFileIn(dir), "not json")
		*afterUnlink = func(path string) { writeFile(t, path, "") }

		_, err := AcquireLock(dir, AcquireOptions{RunID: "r2", Command: "kalfa run", IsAlive: always(false)})
		lockErr := asLockError(t, err)
		if want := (LockInfo{Pid: 0, RunID: "unknown", StartedAt: "unknown", Command: "unknown"}); lockErr.Held != want {
			t.Errorf("held = %+v", lockErr.Held)
		}
		if got := ReadLock(dir, ""); got != nil {
			t.Errorf("lock = %+v, want nil", got)
		}
	})

	t.Run("still takes over a stale lock when no one races it", func(t *testing.T) {
		dir, _ := setup(t)
		writeLockFile(t, dir, "dead", 999999)
		mustAcquire(t, dir, AcquireOptions{RunID: "r2", Command: "kalfa run", IsAlive: always(false)})
		if got := ReadLock(dir, ""); got == nil || got.RunID != "r2" || got.Pid != os.Getpid() {
			t.Errorf("lock = %+v", got)
		}
	})
}

// tests/lock-partial-write.test.ts: writeTemp is modelled as the two steps it
// really is — create the file, then write its bytes — and a rival AcquireLock
// runs between them, exactly once.
type partialWriteHooks struct {
	betweenCreateAndWrite func()
	// pauseOnly, when set, limits the pause to matching paths.
	pauseOnly func(path string) bool
	// linkErr, when set, is what linkFile fails with.
	linkErr error
	// rmTempErr, when set, is what removing a .tmp file fails with.
	rmTempErr error
}

func installPartialWriteHooks(t *testing.T) (string, *partialWriteHooks) {
	t.Helper()
	dir := lockTestDir(t)
	mustEnsure(t, dir)
	hooks := &partialWriteHooks{}

	originalWrite := writeTemp
	swap(t, &writeTemp, func(path string, data []byte) error {
		hook := hooks.betweenCreateAndWrite
		if hook == nil || (hooks.pauseOnly != nil && !hooks.pauseOnly(path)) {
			return originalWrite(path, data)
		}
		hooks.betweenCreateAndWrite = nil
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
		if err != nil {
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
		hook()
		return os.WriteFile(path, data, 0o666)
	})
	originalLink := linkFile
	swap(t, &linkFile, func(oldname, newname string) error {
		if hooks.linkErr != nil {
			return &os.LinkError{Op: "link", Old: oldname, New: newname, Err: hooks.linkErr}
		}
		return originalLink(oldname, newname)
	})
	originalRemove := removeTemp
	swap(t, &removeTemp, func(path string) error {
		if hooks.rmTempErr != nil && strings.HasSuffix(path, ".tmp") {
			return &os.PathError{Op: "remove", Path: path, Err: hooks.rmTempErr}
		}
		return originalRemove(path)
	})
	return dir, hooks
}

func TestAcquireLockNeverExposesAHalfWrittenLock(t *testing.T) {
	t.Run("lets only one of two runs take the lock when the second arrives mid-write", func(t *testing.T) {
		dir, hooks := installPartialWriteHooks(t)
		// Both "runs" are this process, so the lock's pid is alive for both.
		isAlive := func(pid int) bool { return pid == os.Getpid() }
		var rival *Lock
		var rivalErr error
		hooks.betweenCreateAndWrite = func() {
			rival, rivalErr = AcquireLock(dir, AcquireOptions{RunID: "rival", Command: "kalfa run", IsAlive: isAlive})
		}
		first, firstErr := AcquireLock(dir, AcquireOptions{RunID: "first", Command: "kalfa run", IsAlive: isAlive})

		if (first == nil) == (rival == nil) {
			t.Fatalf("want exactly one winner: first=%v (%v), rival=%v (%v)", first, firstErr, rival, rivalErr)
		}
		winnerRunID, loserErr := "first", rivalErr
		if rival != nil {
			winnerRunID, loserErr = "rival", firstErr
		}
		lockErr := asLockError(t, loserErr)
		if got := ReadLock(dir, ""); got == nil || got.RunID != winnerRunID {
			t.Errorf("lock = %+v, want %s", got, winnerRunID)
		}
		if lockErr.Held.RunID != winnerRunID {
			t.Errorf("held = %+v, want %s", lockErr.Held, winnerRunID)
		}
	})

	for _, c := range []struct {
		code  string
		errno syscall.Errno
	}{
		{"EPERM", syscall.EPERM},
		{"ENOTSUP", syscall.ENOTSUP},
		{"ENOSYS", syscall.ENOSYS},
		{"EXDEV", syscall.EXDEV},
	} {
		t.Run("never lets two runs both take the lock when hard links fail with "+c.code, func(t *testing.T) {
			neverTwoWinners(t, c.errno, c.code)
		})
	}

	// Go port: the Win32 errors mapped to a Node code (ADR 0192). Empty
	// outside Windows.
	for _, c := range nativeNoHardLinkErrors {
		t.Run("never lets two runs both take the lock when hard links fail with Windows error "+itoa(int(c.errno)), func(t *testing.T) {
			neverTwoWinners(t, c.errno, c.code)
		})
	}

	t.Run("still returns a working release when the temp file cannot be removed after publishing", func(t *testing.T) {
		dir, hooks := installPartialWriteHooks(t)
		hooks.rmTempErr = errors.New("EBUSY")
		lock := mustAcquire(t, dir, AcquireOptions{RunID: "r1", Command: "kalfa run", IsAlive: always(false)})
		if got := ReadLock(dir, ""); got == nil || got.RunID != "r1" {
			t.Fatalf("lock = %+v", got)
		}
		lock.Release()
		if got := ReadLock(dir, ""); got != nil {
			t.Fatalf("lock = %+v after release", got)
		}
	})

	t.Run("reports the hard-link failure, not the temp-file cleanup failure", func(t *testing.T) {
		dir, hooks := installPartialWriteHooks(t)
		hooks.linkErr = syscall.ENOTSUP
		hooks.rmTempErr = errors.New("EBUSY")
		_, err := AcquireLock(dir, AcquireOptions{RunID: "r1", Command: "kalfa run", IsAlive: always(false)})
		if err == nil || !strings.Contains(err.Error(), "hard links (ENOTSUP)") {
			t.Fatalf("err = %v", err)
		}
		if got := ReadLock(dir, ""); got != nil {
			t.Fatalf("lock = %+v", got)
		}
	})

	t.Run("leaves no temp files beside the lock", func(t *testing.T) {
		dir, _ := installPartialWriteHooks(t)
		mustAcquire(t, dir, AcquireOptions{RunID: "r1", Command: "kalfa run", IsAlive: always(false)})
		if got := lockEntries(t, dir); !reflect.DeepEqual(got, []string{"run.lock"}) {
			t.Fatalf("entries = %v", got)
		}
	})
}

func neverTwoWinners(t *testing.T, errno syscall.Errno, code string) {
	t.Helper()
	dir, hooks := installPartialWriteHooks(t)
	// Without hard links there is no way to publish the lock whole. A
	// fallback to a direct exclusive write would expose the empty file again:
	// pause exactly that write (not the temp file's) and race a rival in.
	hooks.linkErr = errno
	hooks.pauseOnly = func(path string) bool { return strings.HasSuffix(path, "run.lock") }
	isAlive := func(pid int) bool { return pid == os.Getpid() }
	var rival *Lock
	hooks.betweenCreateAndWrite = func() {
		rival, _ = AcquireLock(dir, AcquireOptions{RunID: "rival", Command: "kalfa run", IsAlive: isAlive})
	}
	first, err := AcquireLock(dir, AcquireOptions{RunID: "first", Command: "kalfa run", IsAlive: isAlive})

	if first != nil && rival != nil {
		t.Fatal("both runs took the lock")
	}
	if err == nil {
		t.Fatal("acquisition succeeded without hard links")
	}
	path := lockFileIn(dir)
	want := "cannot take the run lock at " + path + ": this filesystem does not support hard links (" + code +
		"), which the lock needs to appear on disk only when complete"
	if err.Error() != want {
		t.Errorf("err = %q\nwant %q", err.Error(), want)
	}
	if !errors.Is(err, errno) {
		t.Errorf("err does not wrap %v", errno)
	}
	if got := ReadLock(dir, ""); got != nil {
		t.Errorf("lock = %+v", got)
	}
	if got := lockEntries(t, dir); len(got) != 0 {
		t.Errorf("entries = %v", got)
	}
}

// tests/status-liveness.test.ts, the cases that call isRunLive directly, on
// the interrupted tohum run's real lock. The cases that run `kalfa status`
// or `status --watch` are ported in internal/cli/status_test.go:
//   - reports the run as interrupted, lists R1 and R5, and prints the resume command
//   - --json carries live: false alongside the unchanged record
//   - leaves the state and the lock byte-for-byte as they were, and the state still loads
//   - still says in progress while the lock holder is alive
//   - is interrupted when no lock exists at all
//   - a finished run stays finished and is never live
//   - renders the same report from a record directly
//   - exits 1 with a message when there is no run state
//   - reports the fixture run as died when its pid is not alive
//   - keeps watching while the injected check says the pid is alive
//   - the four "status while a queue is unfinished" cases
func TestStatusLivenessOnTheInterruptedTohumRun(t *testing.T) {
	const runID = "20261201-152808"
	setup := func(t *testing.T) string {
		t.Helper()
		dir := lockTestDir(t)
		mustEnsure(t, dir)
		data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "fixtures", "state", "stale.run.lock"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(lockFileIn(dir), data, 0o666); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	t.Run("is interrupted when a live process holds the lock for a different run", func(t *testing.T) {
		dir := setup(t)
		writeFile(t, lockFileIn(dir), `{"pid":777,"runId":"someone-else","startedAt":"","command":"kalfa run"}`)
		if IsRunLive(dir, runID, LiveOptions{IsAlive: always(true)}) {
			t.Fatal("live for a lock naming another run")
		}
	})

	// Go port: the liveness half of the status cases above, on isRunLive.
	t.Run("asks the injected check about the lock's pid", func(t *testing.T) {
		dir := setup(t)
		var checked []int
		live := IsRunLive(dir, runID, LiveOptions{IsAlive: func(pid int) bool { checked = append(checked, pid); return false }})
		if live || !reflect.DeepEqual(checked, []int{45632}) {
			t.Fatalf("live = %v, checked = %v", live, checked)
		}
		if !IsRunLive(dir, runID, LiveOptions{IsAlive: always(true)}) {
			t.Fatal("not live while the holder is alive")
		}
	})

	t.Run("does not ask about a pid when no lock exists", func(t *testing.T) {
		dir := setup(t)
		if err := os.Remove(lockFileIn(dir)); err != nil {
			t.Fatal(err)
		}
		asked := false
		if IsRunLive(dir, runID, LiveOptions{IsAlive: func(int) bool { asked = true; return true }}) || asked {
			t.Fatalf("live without a lock, asked = %v", asked)
		}
	})

	t.Run("reads the fixture lock strictly and leniently alike", func(t *testing.T) {
		dir := setup(t)
		want := LockInfo{Pid: 45632, RunID: runID, StartedAt: "2026-12-01T12:28:08.421Z", Command: "kalfa run"}
		strict, err := ReadLockStrict(dir, "")
		if err != nil || strict == nil || *strict != want {
			t.Fatalf("ReadLockStrict = %+v, %v", strict, err)
		}
		if lenient := ReadLock(dir, ""); lenient == nil || *lenient != want {
			t.Fatalf("ReadLock = %+v", lenient)
		}
	})
}

// Go port: ReadLockStrict's checks (ADR 0072), ReadLock's lenient fields
// (ADR 0193), and SetRunID.
func TestReadLockStrictGoPort(t *testing.T) {
	t.Run("is nil when there is no lock", func(t *testing.T) {
		got, err := ReadLockStrict(lockTestDir(t), "")
		if got != nil || err != nil {
			t.Fatalf("= %+v, %v", got, err)
		}
	})

	for _, text := range []string{
		"not json",
		"null",
		"[]",
		`"lock"`,
		`{"runId":"r","startedAt":"s","command":"c"}`,
		`{"pid":"1","runId":"r","startedAt":"s","command":"c"}`,
		`{"pid":1.5,"runId":"r","startedAt":"s","command":"c"}`,
		`{"pid":0,"runId":"r","startedAt":"s","command":"c"}`,
		`{"pid":-3,"runId":"r","startedAt":"s","command":"c"}`,
		`{"pid":1,"runId":1,"startedAt":"s","command":"c"}`,
		`{"pid":1,"runId":"r","command":"c"}`,
		`{"pid":1,"runId":"r","startedAt":"s"}`,
	} {
		t.Run("rejects "+text, func(t *testing.T) {
			dir := lockTestDir(t)
			mustEnsure(t, dir)
			writeFile(t, lockFileIn(dir), text)
			got, err := ReadLockStrict(dir, "")
			var malformed *MalformedLockError
			if got != nil || !errors.As(err, &malformed) || err.Error() != "the run lock exists but is not a valid lock" {
				t.Fatalf("= %+v, %v", got, err)
			}
		})
	}

	t.Run("accepts an integer-valued pid written with a fraction or exponent", func(t *testing.T) {
		dir := lockTestDir(t)
		mustEnsure(t, dir)
		writeFile(t, lockFileIn(dir), `{"pid":1e3,"runId":"r","startedAt":"s","command":"c","extra":true}`)
		got, err := ReadLockStrict(dir, "")
		if err != nil || got == nil || *got != (LockInfo{Pid: 1000, RunID: "r", StartedAt: "s", Command: "c"}) {
			t.Fatalf("= %+v, %v", got, err)
		}
	})

	t.Run("ReadLock reads mistyped fields as zero values and non-objects as nil", func(t *testing.T) {
		dir := lockTestDir(t)
		mustEnsure(t, dir)
		writeFile(t, lockFileIn(dir), `{"pid":1.5,"runId":7,"startedAt":"s"}`)
		if got := ReadLock(dir, ""); got == nil || *got != (LockInfo{StartedAt: "s"}) {
			t.Fatalf("ReadLock = %+v", got)
		}
		writeFile(t, lockFileIn(dir), "null")
		if got := ReadLock(dir, ""); got != nil {
			t.Fatalf("ReadLock = %+v", got)
		}
	})
}

func TestLockFileFormatGoPort(t *testing.T) {
	t.Run("writes JSON.stringify(info, null, 2)", func(t *testing.T) {
		dir := lockTestDir(t)
		lock := mustAcquire(t, dir, AcquireOptions{RunID: "r1", Command: "kalfa run <&>"})
		info := lock.Info()
		want := "{\n  \"pid\": " + itoa(info.Pid) + ",\n  \"runId\": \"r1\",\n  \"startedAt\": \"" + info.StartedAt +
			"\",\n  \"command\": \"kalfa run <&>\"\n}"
		if got := readFile(t, lockFileIn(dir)); got != want {
			t.Fatalf("lock file =\n%s\nwant\n%s", got, want)
		}
	})

	t.Run("SetRunID rewrites the lock minified and leaves no temp file", func(t *testing.T) {
		dir := lockTestDir(t)
		lock := mustAcquire(t, dir, AcquireOptions{RunID: "r1", Command: "kalfa auto"})
		if err := lock.SetRunID("r2"); err != nil {
			t.Fatal(err)
		}
		info := lock.Info()
		want := `{"pid":` + itoa(info.Pid) + `,"runId":"r2","startedAt":"` + info.StartedAt + `","command":"kalfa auto"}`
		if got := readFile(t, lockFileIn(dir)); got != want {
			t.Fatalf("lock file = %s, want %s", got, want)
		}
		if got := lockEntries(t, dir); !reflect.DeepEqual(got, []string{"run.lock"}) {
			t.Fatalf("entries = %v", got)
		}
		// Still ours by pid and start time, so release removes it.
		lock.Release()
		if got := ReadLock(dir, ""); got != nil {
			t.Fatalf("lock = %+v after release", got)
		}
	})

	t.Run("SetRunID fails after release or a takeover", func(t *testing.T) {
		const msg = "the run lock is no longer held by this invocation"
		dir := lockTestDir(t)
		lock := mustAcquire(t, dir, AcquireOptions{RunID: "r1", Command: "kalfa auto"})
		lock.Release()
		if err := lock.SetRunID("r2"); err == nil || err.Error() != msg {
			t.Fatalf("after release: %v", err)
		}

		lock = mustAcquire(t, dir, AcquireOptions{RunID: "r1", Command: "kalfa auto"})
		info := lock.Info()
		info.StartedAt = "later"
		data, _ := json.Marshal(info)
		writeFile(t, lockFileIn(dir), string(data))
		if err := lock.SetRunID("r2"); err == nil || err.Error() != msg {
			t.Fatalf("after takeover: %v", err)
		}
		if got := ReadLock(dir, ""); got == nil || got.RunID != "r1" {
			t.Fatalf("lock = %+v", got)
		}
	})
}
