package state

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// Recognising a crashed chain or queue (docs/HANDOFF.md H3, ADR 0318).
//
// A chain or queue that is not ended, recorded no resumable stop, and that
// no live process holds was left behind by a process that died: it crashed.
// A chain is held by the run lock: a live pid whose lock names one of the
// chain's rounds, or was taken by `kalfa auto` and names no round yet. A
// queue is held by its owner file, <stateDir>/queue/<queueId>.lock, which
// RunQueue keeps for its whole lifetime, planning included.

// Condition is what a chain or queue is doing, as far as its saved state and
// its lock tell.
type Condition string

const (
	// ConditionRunning: a live process holds it.
	ConditionRunning Condition = "running"
	// ConditionCrashed: not ended, no recorded stop, and no live holder.
	ConditionCrashed Condition = "crashed"
	// ConditionStopped: it recorded a resumable stop (lastStop).
	ConditionStopped Condition = "stopped"
	// ConditionEnded: it ended for good.
	ConditionEnded Condition = "ended"
)

// HolderOptions are the options of the chain and queue condition checks.
type HolderOptions struct {
	// StateDir is the state directory, ".kalfa" when empty.
	StateDir string
	// IsAlive replaces IsProcessAlive when set. Injection seam for tests.
	IsAlive func(pid int) bool
}

func (o HolderOptions) alive() func(int) bool {
	if o.IsAlive != nil {
		return o.IsAlive
	}
	return IsProcessAlive
}

// ChainHolder is the live run lock holding chain, or nil when no live
// process holds it.
func ChainHolder(cwd string, chain ChainState, opts HolderOptions) *LockInfo {
	lock := ReadLock(cwd, opts.StateDir)
	if lock == nil || !opts.alive()(lock.Pid) {
		return nil
	}
	for _, round := range chain.Runs {
		if round.RunID == lock.RunID {
			return lock
		}
	}
	// Autopilot takes the lock under a throwaway id and renames it to the
	// round it runs; until then only its command says it is autopilot.
	if lock.Command == "kalfa auto" {
		return lock
	}
	return nil
}

// ChainCondition is what chain is doing. An older version's
// provider_unavailable end is a stop, not an end (ADR 0316).
func ChainCondition(cwd string, chain ChainState, opts HolderOptions) Condition {
	switch {
	case chain.Ended():
		return ConditionEnded
	case chain.LegacyProviderStop() || (chain.LastStop != nil && *chain.LastStop != ""):
		return ConditionStopped
	case ChainHolder(cwd, chain, opts) != nil:
		return ConditionRunning
	}
	return ConditionCrashed
}

// QueueCondition is what queue is doing.
func QueueCondition(cwd string, queue QueueState, opts HolderOptions) Condition {
	switch {
	case queue.EndReason != nil:
		return ConditionEnded
	case queue.LastStop != nil:
		return ConditionStopped
	case QueueHolder(cwd, queue.QueueID, opts) != nil:
		return ConditionRunning
	}
	return ConditionCrashed
}

// CrashedChainLine is what `kalfa status` says of a crashed chain. resume is
// the command that continues it.
func CrashedChainLine(chainID, resume string) string {
	return "chain " + chainID + " stopped without ending (process gone); resume with " + resume
}

// CrashedQueueLine is what `kalfa status` says of a crashed queue.
func CrashedQueueLine(queueID string) string {
	return "queue " + queueID + " stopped without ending (process gone); resume with kalfa auto --queue --resume"
}

// QueueOwnerPath is <cwd>/.kalfa/queue/<queueId>.lock: the file the process
// running a queue holds for its whole lifetime. Queue states are only the
// <id>.json files beside it, so nothing reads it as one.
func QueueOwnerPath(cwd, queueID string) string {
	return filepath.Join(QueueDir(cwd), queueID+".lock")
}

// QueueHolder is the live process holding queueID's owner file, or nil when
// there is no owner file, it does not read, or its pid is not running.
func QueueHolder(cwd, queueID string, opts HolderOptions) *LockInfo {
	data, err := os.ReadFile(QueueOwnerPath(cwd, queueID))
	if err != nil {
		return nil
	}
	var info LockInfo
	if err := json.Unmarshal(data, &info); err != nil || info.Pid <= 0 || !opts.alive()(info.Pid) {
		return nil
	}
	return &info
}

// QueueOwner is a held queue owner file.
type QueueOwner struct {
	path string
	info LockInfo
	once sync.Once
}

// ClaimQueue takes queueID's owner file for this process. It fails when a
// live process already holds it: two processes running one queue would plan
// and run its goals twice. A stale owner file is replaced.
func ClaimQueue(cwd, queueID string, opts HolderOptions) (*QueueOwner, error) {
	if held := QueueHolder(cwd, queueID, opts); held != nil {
		return nil, fmt.Errorf("queue %s is already running (pid %d, started %s); "+
			"if no such kalfa process is running, remove %s", queueID, held.Pid, held.StartedAt, QueueOwnerPath(cwd, queueID))
	}
	if err := os.MkdirAll(QueueDir(cwd), 0o777); err != nil {
		return nil, err
	}
	info := LockInfo{Pid: os.Getpid(), RunID: queueID, StartedAt: jsstr.ISOString(time.Now()), Command: "kalfa auto --queue"}
	content, err := stringifyLock(info, "  ")
	if err != nil {
		return nil, err
	}
	path := QueueOwnerPath(cwd, queueID)
	temp, err := tempLockPath(path)
	if err != nil {
		return nil, err
	}
	defer removeTempFile(temp)
	if err := writeTemp(temp, []byte(content)); err != nil {
		return nil, err
	}
	if err := os.Rename(temp, path); err != nil {
		return nil, err
	}
	return &QueueOwner{path: path, info: info}, nil
}

// Release removes the owner file if it is still this claim's. It is
// idempotent and best effort: a stale owner file reads as a crash only while
// the queue is unfinished, and a later claim replaces it.
func (o *QueueOwner) Release() {
	o.once.Do(func() {
		data, err := os.ReadFile(o.path)
		if err != nil {
			return
		}
		var current LockInfo
		if json.Unmarshal(data, &current) != nil || current.Pid != o.info.Pid || current.StartedAt != o.info.StartedAt {
			return
		}
		_ = removeRetrying(o.path, os.Remove)
	})
}
