package state

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// The run lock: one run at a time, per repository (src/state/lock.ts).
//
// Two concurrent runs in one working tree is not a race to lose gracefully —
// it is data loss. They interleave commits, each `git add --all` sweeps up the
// other's half-finished work, one's `git stash` swallows the other's edits,
// and both write `.kalfa/state.json` with a last-writer-wins clobber.
//
// The lock records the pid so a crashed run does not block the next one
// forever — a lock whose process is gone is stale and gets taken over.

// LockInfo is the content of `<stateDir>/run.lock`.
type LockInfo struct {
	Pid       int    `json:"pid"`
	RunID     string `json:"runId"`
	StartedAt string `json:"startedAt"`
	// Command is free text so a human reading the file knows what holds it.
	Command string `json:"command"`
}

// LockError is returned when another run holds the lock. Held is the lock
// that was on disk, or the unreadable placeholder (ADR 0017).
type LockError struct {
	Message string
	Held    LockInfo
}

func (e *LockError) Error() string { return e.Message }

// MalformedLockError is returned by ReadLockStrict for a lock file that
// exists but is not a lock. Its text is fixed on purpose: a parser message
// would quote the file, and the lock's contents beyond pid and start time are
// not for display.
type MalformedLockError struct{}

func (*MalformedLockError) Error() string { return "the run lock exists but is not a valid lock" }

// Test seams. Each stands in for one node:fs call that the TypeScript tests
// mock, so lock_test.go can open the same race windows deterministically.
// Production code never reassigns them.
var (
	// linkFile publishes the fully written temp file as the lock (linkSync).
	linkFile = os.Link
	// removeTemp removes the private temp file, best effort (rmSync with force).
	removeTemp = func(path string) error {
		err := os.Remove(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	// removeLock removes run.lock itself (unlinkSync): on a takeover and on
	// release.
	removeLock = os.Remove
	// writeTemp creates path exclusively and writes data to it
	// (writeFileSync with flag 'wx').
	writeTemp = func(path string, data []byte) error {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
		if err != nil {
			return err
		}
		_, werr := f.Write(data)
		cerr := f.Close()
		if werr != nil {
			return werr
		}
		return cerr
	}
)

func lockPath(cwd, stateDir string) string {
	if stateDir == "" {
		stateDir = StateDir
	}
	return filepath.Join(cwd, stateDir, "run.lock")
}

// ReadLock returns the lock in `<cwd>/<stateDir>` (".kalfa" when empty), or
// nil when there is none or it cannot be parsed. A corrupt lock is treated as
// no lock: refusing to run because we cannot parse our own bookkeeping would
// be worse than the race it guards.
//
// A JSON value that is not an object reads as nil; a field of the wrong type
// reads as its zero value, and a pid that is not an integer as 0 (ADR 0193).
func ReadLock(cwd, stateDir string) *LockInfo {
	data, err := os.ReadFile(lockPath(cwd, stateDir))
	if err != nil {
		return nil
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return nil
	}
	info := &LockInfo{}
	if pid, ok := integerPid(fields["pid"]); ok {
		info.Pid = pid
	}
	info.RunID, _ = fields["runId"].(string)
	info.StartedAt, _ = fields["startedAt"].(string)
	info.Command, _ = fields["command"].(string)
	return info
}

// integerPid is a JSON number that Number.isInteger accepts and an int holds.
func integerPid(v any) (int, bool) {
	f, ok := v.(float64)
	if !ok || f != math.Trunc(f) || f < math.MinInt32 || f > math.MaxInt32 {
		return 0, false
	}
	return int(f), true
}

// ReadLockStrict tells the lock apart three ways: nil when there is none, the
// lock when it is one, and *MalformedLockError when the file exists but is not
// a JSON object with a positive integer pid and string runId, startedAt and
// command (ADR 0072). Other read errors are returned as they are.
//
// For reporting only. Liveness and acquisition keep using ReadLock, which
// treats a corrupt lock as no lock.
func ReadLockStrict(cwd, stateDir string) (*LockInfo, error) {
	data, err := os.ReadFile(lockPath(cwd, stateDir))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return nil, &MalformedLockError{}
	}
	pid, ok := integerPid(fields["pid"])
	runID, okRun := fields["runId"].(string)
	startedAt, okStarted := fields["startedAt"].(string)
	command, okCommand := fields["command"].(string)
	if !ok || pid <= 0 || !okRun || !okStarted || !okCommand {
		return nil, &MalformedLockError{}
	}
	return &LockInfo{Pid: pid, RunID: runID, StartedAt: startedAt, Command: command}, nil
}

// IsProcessAlive reports whether a process with this pid is running. It is
// false for pid <= 0. The platform check is in alive_other.go and
// alive_windows.go.
func IsProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	return processAlive(pid)
}

// LiveOptions are the options of IsRunLive.
type LiveOptions struct {
	// StateDir is the state directory, ".kalfa" when empty.
	StateDir string
	// IsAlive replaces IsProcessAlive when set. Injection seam for tests.
	IsAlive func(pid int) bool
}

// IsRunLive reports whether a process is still running runID: only if the
// lock exists, names that run, and its pid is alive (ADR 0003). A run that has
// no finishedAt but fails this check was killed, crashed, or lost its machine.
// A lock naming another run means that run took over, which also says nothing
// is running this one.
func IsRunLive(cwd, runID string, opts LiveOptions) bool {
	lock := ReadLock(cwd, opts.StateDir)
	if lock == nil || lock.RunID != runID {
		return false
	}
	alive := opts.IsAlive
	if alive == nil {
		alive = IsProcessAlive
	}
	return alive(lock.Pid)
}

// AcquireOptions are the options of AcquireLock.
type AcquireOptions struct {
	RunID   string
	Command string
	// StateDir is the state directory, ".kalfa" when empty.
	StateDir string
	// Force takes the lock even if a live process holds it. For --force only.
	Force bool
	// IsAlive replaces IsProcessAlive when set. Injection seam for tests.
	IsAlive func(pid int) bool
}

// Lock is a held run lock.
type Lock struct {
	cwd, stateDir, path string
	info                LockInfo

	mu       sync.Mutex
	released bool
}

// Info is the lock as this invocation took it.
func (l *Lock) Info() LockInfo { return l.info }

// Release drops the lock. It is idempotent and never fails: a failure to
// clean up must not mask the run's own outcome. The lock is removed only
// while its pid is still ours — after a --force takeover someone else owns
// it, and releasing would free it wrongly.
func (l *Lock) Release() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.released {
		return
	}
	l.released = true
	if current := ReadLock(l.cwd, l.stateDir); current != nil && current.Pid == os.Getpid() {
		// A stale lock is recoverable; failing here is not worth it. A reader
		// that has it open on Windows only delays the remove (removeRetrying).
		_ = removeRetrying(l.path, removeLock)
	}
}

// SetRunID rewrites the lock to name runID, through an exclusive temp file
// renamed over it. It fails after Release, or when the lock on disk no longer
// carries this invocation's pid and start time.
func (l *Lock) SetRunID(runID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	current := ReadLock(l.cwd, l.stateDir)
	if l.released || current == nil || current.Pid != l.info.Pid || current.StartedAt != l.info.StartedAt {
		return errors.New("the run lock is no longer held by this invocation")
	}
	next := l.info
	next.RunID = runID
	content, err := stringifyLock(next, "")
	if err != nil {
		return err
	}
	temp, err := tempLockPath(l.path)
	if err != nil {
		return err
	}
	defer removeTempFile(temp)
	if err := writeTemp(temp, []byte(content)); err != nil {
		return err
	}
	return os.Rename(temp, l.path)
}

// AcquireLock takes the run lock in `<cwd>/<opts.StateDir>`, or returns an
// error with enough detail to act on: a *LockError when another run holds it.
//
// The lock is published by hard-linking a fully written temp file (ADR 0023),
// so it never appears half-written; on EEXIST the lock actually on disk is
// judged. A stale, unreadable or forced lock is removed and the create is
// tried exactly once more. If that also hits EEXIST another process took the
// lock in the meantime — it won the race, and its lock is not replaced
// (ADR 0017).
func AcquireLock(cwd string, opts AcquireOptions) (*Lock, error) {
	stateDir := opts.StateDir
	if stateDir == "" {
		stateDir = StateDir
	}
	alive := opts.IsAlive
	if alive == nil {
		alive = IsProcessAlive
	}
	if _, err := EnsureStateDir(cwd, stateDir); err != nil {
		return nil, err
	}

	path := lockPath(cwd, stateDir)
	info := LockInfo{
		Pid:       os.Getpid(),
		RunID:     opts.RunID,
		StartedAt: jsstr.ISOString(time.Now()),
		Command:   opts.Command,
	}

	created, err := tryCreateLock(path, info)
	if err != nil {
		return nil, err
	}
	if !created {
		existing := ReadLock(cwd, stateDir)
		if existing != nil && !opts.Force && alive(existing.Pid) {
			return nil, heldError(*existing)
		}
		if err := removeLockFile(path); err != nil {
			return nil, err
		}
		created, err = tryCreateLock(path, info)
		if err != nil {
			return nil, err
		}
		if !created {
			held := unreadableLock()
			if now := ReadLock(cwd, stateDir); now != nil {
				held = *now
			}
			return nil, heldError(held)
		}
	}
	return &Lock{cwd: cwd, stateDir: stateDir, path: path, info: info}, nil
}

// tryCreateLock creates the lock only if none exists: false on EEXIST, an
// error otherwise.
//
// The lock must never be visible half-written. A plain exclusive write creates
// the file empty and fills it afterwards, and a rival that hits EEXIST in
// between reads an empty lock, judges it stale, removes it and takes the lock
// itself. So the JSON is written in full to a private temp file first and then
// published with a hard link, which fails with EEXIST if the lock exists but
// makes the complete file appear in one step.
func tryCreateLock(path string, info LockInfo) (bool, error) {
	content, err := stringifyLock(info, "  ")
	if err != nil {
		return false, err
	}
	temp, err := tempLockPath(path)
	if err != nil {
		return false, err
	}
	defer removeTempFile(temp)
	if err := writeTemp(temp, []byte(content)); err != nil {
		return false, err
	}
	err = linkFile(temp, path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	// No fallback to a direct exclusive write: that would expose the empty,
	// half-written lock this function exists to hide (ADR 0024).
	if code := noHardLinkCode(err); code != "" {
		return false, &noHardLinksError{
			message: fmt.Sprintf("cannot take the run lock at %s: this filesystem does not support hard links "+
				"(%s), which the lock needs to appear on disk only when complete", path, code),
			cause: err,
		}
	}
	return false, err
}

// noHardLinksError carries the TypeScript's message exactly, with the link
// error as its cause.
type noHardLinksError struct {
	message string
	cause   error
}

func (e *noHardLinksError) Error() string { return e.message }
func (e *noHardLinksError) Unwrap() error { return e.cause }

// noHardLinkErrors are the link errors that mean the filesystem cannot
// hard-link, with the Node code each is reported as. On Windows the native
// errors of nativeNoHardLinkErrors are added (ADR 0192).
var noHardLinkErrors = append([]noHardLinkError{
	{syscall.EPERM, "EPERM"},
	{syscall.ENOTSUP, "ENOTSUP"},
	{syscall.ENOSYS, "ENOSYS"},
	{syscall.EXDEV, "EXDEV"},
}, nativeNoHardLinkErrors...)

type noHardLinkError struct {
	errno syscall.Errno
	code  string
}

// noHardLinkCode is the Node error code for a link error that means the
// filesystem cannot hard-link, or "" for any other error.
func noHardLinkCode(err error) string {
	for _, c := range noHardLinkErrors {
		if errors.Is(err, c.errno) {
			return c.code
		}
	}
	return ""
}

// stringifyLock is JSON.stringify(info, null, indent).
func stringifyLock(info LockInfo, indent string) (string, error) {
	raw, err := json.Marshal(info)
	if err != nil {
		return "", err
	}
	return jsstr.StringifyIndent(raw, indent)
}

// tempLockPath is `<path>.<pid>.<random hex>.tmp`.
func tempLockPath(path string) (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s.%d.%s.tmp", path, os.Getpid(), hex.EncodeToString(b[:])), nil
}

// removeTempFile is the best-effort removal of the private temp file. Once
// the link has published the lock the caller must get its Lock; when
// publication failed, its error is the one worth reporting. A stray temp file
// is harmless either way: nothing reads `run.lock.*.tmp`.
func removeTempFile(temp string) {
	_ = removeTemp(temp)
}

// removeLockFile removes a lock being taken over. Already gone is fine — the
// retry decides. A reader holding it open on Windows is waited out.
func removeLockFile(path string) error {
	return removeRetrying(path, removeLock)
}

// unreadableLock stands in for a lock that exists but cannot be parsed when
// it must be reported — the winner of a race may not have finished writing it.
func unreadableLock() LockInfo {
	return LockInfo{Pid: 0, RunID: "unknown", StartedAt: "unknown", Command: "unknown"}
}

func heldError(existing LockInfo) *LockError {
	return &LockError{
		Message: "another kalfa run is already active in this repository:\n" +
			fmt.Sprintf("  run %s, pid %d, started %s\n", existing.RunID, existing.Pid, existing.StartedAt) +
			"Two runs in one working tree corrupt each other's commits and state.\n" +
			"Wait for it, stop that process, or pass --force if you are certain it is gone.",
		Held: existing,
	}
}
