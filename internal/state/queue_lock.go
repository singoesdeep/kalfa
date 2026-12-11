package state

import (
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// The queue lock, ported from withQueueLock in src/queue/file.ts. It lives
// here rather than with the queue file in internal/plan because it needs
// EnsureStateDir and IsProcessAlive, and plan must not import state
// (ADR 0200).

// QueueLockTimeout is how long a queue edit waits for another one to finish
// before giving up.
const QueueLockTimeout = 10 * time.Second

const queueLockRetry = 25 * time.Millisecond

// Test seams. queueLockTimeout drives both the wait's deadline and the age
// past which a lock holding no pid counts as stale. readQueueLock is how the
// holder's text is read.
var (
	queueLockTimeout = QueueLockTimeout
	readQueueLock    = os.ReadFile
)

// QueueLockPath is the lock every queue edit holds from its read to its
// rename: the absolute path of <cwd>/.kalfa/queue.lock, holding the owner's
// pid.
func QueueLockPath(cwd string) string {
	path := filepath.Join(cwd, StateDir, "queue.lock")
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

// WithQueueLock runs body while holding the queue lock, an exclusively
// created file holding this process's pid, and always removes the lock
// afterwards. A lock whose pid is not running, or that holds no pid and is
// older than the timeout, is stale and is taken over. It waits up to
// QueueLockTimeout for a live holder, then fails.
func WithQueueLock(cwd string, body func() error) (err error) {
	if _, err := EnsureStateDir(cwd, StateDir); err != nil {
		return err
	}
	path := QueueLockPath(cwd)
	timeout := queueLockTimeout
	deadline := time.Now().Add(timeout)
	for {
		f, openErr := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
		if openErr != nil && !errors.Is(openErr, fs.ErrExist) {
			return openErr
		}
		if openErr == nil {
			_, werr := f.WriteString(strconv.Itoa(os.Getpid()) + "\n")
			cerr := f.Close()
			if werr != nil {
				return werr
			}
			if cerr != nil {
				return cerr
			}
			defer func() {
				// rmSync(path, { force: true }) in a finally: a failure to
				// remove replaces body's outcome, a missing file does not.
				if rmErr := removeQueueLock(path); rmErr != nil {
					err = rmErr
				}
			}()
			return body()
		}
		holder, err := queueLockHolder(path, timeout)
		if err != nil {
			return err
		}
		// Released between the create and the read: retry the create, and
		// remove nothing.
		if holder.missing {
			continue
		}
		if holder.stale {
			// Re-read just before removing, so a lock a live process took in
			// between is left alone. Only a lock whose text was read and
			// judged stale both times is removed: a missing file is a normal
			// release, and removing "it" could delete a lock created since.
			again, err := queueLockHolder(path, timeout)
			if err != nil {
				return err
			}
			if !again.missing && again.stale && again.text == holder.text {
				if rmErr := removeQueueLock(path); rmErr != nil {
					return rmErr
				}
			}
			continue
		}
		if !time.Now().Before(deadline) {
			who := "unknown pid"
			if trimmed := jsstr.Trim(holder.text); trimmed != "" {
				who = "pid " + trimmed
			}
			return errors.New("the queue is locked by another kalfa queue command (" + who + "); " +
				"try again, or remove " + path + " if no such process is running")
		}
		time.Sleep(queueLockRetry)
	}
}

// queueLockState is the lock file's text and whether its owner is gone. A
// file that is not there is missing: its holder released it.
type queueLockState struct {
	missing bool
	text    string
	stale   bool
}

// queueLockHolder reads the lock. A pid that is not a positive integer counts
// as stale once the file is older than timeout; otherwise the lock is stale
// when its pid is not running.
func queueLockHolder(path string, timeout time.Duration) (queueLockState, error) {
	data, err := readQueueLock(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return queueLockState{missing: true}, nil // released: retry now
		}
		return queueLockState{}, err
	}
	text := string(data)
	pid := jsstr.Number(jsstr.Trim(text))
	if math.IsNaN(pid) || math.IsInf(pid, 0) || pid != math.Trunc(pid) || pid <= 0 {
		var age time.Duration
		if info, err := os.Stat(path); err == nil {
			age = time.Since(info.ModTime())
		}
		return queueLockState{text: text, stale: age > timeout}, nil
	}
	return queueLockState{text: text, stale: !queueLockPidAlive(pid)}, nil
}

// queueLockPidAlive is process.kill(pid, 0) succeeding (or failing with
// EPERM). A pid past what a process id can be names no process.
func queueLockPidAlive(pid float64) bool {
	if pid > math.MaxInt32 {
		return false
	}
	return IsProcessAlive(int(pid))
}

// removeWaitLimit bounds how long removeQueueLock retries a remove that a
// concurrent reader blocks. Readers hold the file for a single read.
const removeWaitLimit = 2 * time.Second

// removeQueueLock removes the queue lock. A file already gone is not an
// error. On Windows a remove fails while another kalfa command has the lock
// open to read its holder; that read is brief, so the remove is retried for
// up to removeWaitLimit instead of failing the edit and leaving the lock.
func removeQueueLock(path string) error {
	deadline := time.Now().Add(removeWaitLimit)
	for {
		err := os.Remove(path)
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if !transientRemoveError(err) || !time.Now().Before(deadline) {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
}
