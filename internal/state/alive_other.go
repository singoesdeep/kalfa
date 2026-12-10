//go:build !windows

package state

import (
	"errors"
	"syscall"
)

// processAlive is process.kill(pid, 0): signal 0 tests for existence without
// signalling, and EPERM means the process exists but belongs to someone else
// — still alive, still holding the lock.
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
