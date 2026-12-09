// Package auto ports src/auto: the autopilot's stop requests and
// acknowledgements (stop.ts) and its REPORT.md (report.ts).
package auto

import (
	"context"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/singoesdeep/kalfa/internal/state"
)

// AutoStopPollMs is how often a watch polls for a stop request.
const AutoStopPollMs = 100

// AutoStopWaitAttempts is how many polls `kalfa stop` waits for the owner to
// release its lock.
const AutoStopWaitAttempts = 300

// AutoStopAckTTLMs is how long an acknowledgement stays readable. Every
// `kalfa stop` waiting on the same owner must be able to read it, so it
// outlives the wait window by a wide margin for slow polling; only older ones
// are pruned.
const AutoStopAckTTLMs = 10 * AutoStopWaitAttempts * AutoStopPollMs

const ackPrefix = "auto-stopped-"

func ownerKey(lock state.LockInfo) string {
	return strconv.Itoa(lock.Pid) + "-" + hex.EncodeToString([]byte(lock.StartedAt))
}

func requestPath(cwd, stateDir string, lock state.LockInfo) string {
	return filepath.Join(cwd, stateDir, "auto-stop-"+ownerKey(lock))
}

// ackPath is written by the lock owner once a requested stop is saved as an
// interruption.
func ackPath(cwd, stateDir string, lock state.LockInfo) string {
	return filepath.Join(cwd, stateDir, ackPrefix+ownerKey(lock))
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// ReadAutoStopAck reports whether the owner named by lock acknowledged a stop
// request by saving an interruption checkpoint. The acknowledgement is not
// consumed: concurrent `kalfa stop` calls wait on the same owner and each
// must read it. It is keyed by that owner alone, so a leftover cannot
// acknowledge another invocation.
func ReadAutoStopAck(cwd, stateDir string, lock state.LockInfo) bool {
	return exists(ackPath(cwd, stateDir, lock))
}

// PruneAutoStopAcks removes acknowledgements older than AutoStopAckTTLMs.
// Best effort. A zero now means time.Now(), the TypeScript default (ADR 0237).
func PruneAutoStopAcks(cwd, stateDir string, now time.Time) {
	if now.IsZero() {
		now = time.Now()
	}
	dir := filepath.Join(cwd, stateDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	nowMs := float64(now.UnixNano()) / 1e6
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, ackPrefix) {
			continue
		}
		// A stray acknowledgement only costs a file; it cannot acknowledge
		// another owner, so every error is ignored.
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		mtimeMs := float64(info.ModTime().UnixNano()) / 1e6
		if nowMs-mtimeMs <= AutoStopAckTTLMs {
			continue
		}
		// rmSync without recursive refuses a directory; os.Remove would
		// delete an empty one.
		if l, err := os.Lstat(path); err != nil || l.IsDir() {
			continue
		}
		_ = os.Remove(path)
	}
}

// RequestAutoStop asks the owner named by lock to stop, by creating its
// request file. A request that already exists is not an error. A zero now
// means time.Now().
func RequestAutoStop(cwd, stateDir string, lock state.LockInfo, now time.Time) error {
	PruneAutoStopAcks(cwd, stateDir, now)
	f, err := os.OpenFile(requestPath(cwd, stateDir, lock), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil
		}
		return err
	}
	return f.Close()
}

// StopWatch watches for a stop request addressed to one lock owner.
type StopWatch struct {
	ctx      context.Context
	cancel   context.CancelFunc
	path     string
	ackPath  string
	detach   func() bool
	done     chan struct{}
	stopped  chan struct{}
	stopOnce sync.Once
}

// WatchAutoStop starts watching for a stop request addressed to lock. The
// watch's Context is cancelled when ctx is done, or when a poll every
// AutoStopPollMs (or Check) finds the request. Close detaches from ctx but
// never cancels Context, as the TypeScript's close leaves its signal alone
// (ADR 0237).
func WatchAutoStop(ctx context.Context, cwd, stateDir string, lock state.LockInfo) *StopWatch {
	child, cancel := context.WithCancel(context.Background())
	w := &StopWatch{
		ctx:     child,
		cancel:  cancel,
		path:    requestPath(cwd, stateDir, lock),
		ackPath: ackPath(cwd, stateDir, lock),
		detach:  func() bool { return false },
		done:    make(chan struct{}),
		stopped: make(chan struct{}),
	}
	if ctx != nil {
		if ctx.Err() != nil {
			cancel()
		} else {
			w.detach = context.AfterFunc(ctx, cancel)
		}
	}
	go w.poll()
	return w
}

func (w *StopWatch) poll() {
	defer close(w.stopped)
	ticker := time.NewTicker(AutoStopPollMs * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-w.done:
			return
		case <-ticker.C:
			w.Check()
		}
	}
}

// Context is done once a stop is requested or the parent context is done.
func (w *StopWatch) Context() context.Context { return w.ctx }

// Check cancels Context now if the request file exists.
func (w *StopWatch) Check() {
	if w.ctx.Err() == nil && exists(w.path) {
		w.cancel()
	}
}

// Close ends the watch. With interruptionSaved, a pending stop request is
// acknowledged before the caller releases its lock. The request is always
// removed, best effort. Close may be called more than once.
func (w *StopWatch) Close(interruptionSaved bool) {
	w.stopOnce.Do(func() {
		close(w.done)
		<-w.stopped
		w.detach()
	})
	if interruptionSaved && exists(w.path) {
		// Unacknowledged, `kalfa stop` reports that no interruption was
		// recorded.
		_ = os.WriteFile(w.ackPath, nil, 0o666)
	}
	// A request for this invocation cannot stop a later one.
	if l, err := os.Lstat(w.path); err == nil && !l.IsDir() {
		_ = os.Remove(w.path)
	}
}
