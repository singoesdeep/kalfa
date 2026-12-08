//go:build windows

package state

import (
	"math"
	"syscall"
)

const (
	processQueryLimitedInformation = 0x1000
	stillActive                    = 259
)

// processAlive mirrors libuv's uv_kill(pid, 0), which is what
// process.kill(pid, 0) runs on Windows: a process that cannot be opened
// because access is denied exists and is alive; one that cannot be opened for
// any other reason is not; one that can be opened is alive while its exit
// code is STILL_ACTIVE.
func processAlive(pid int) bool {
	if int64(pid) > math.MaxUint32 {
		return false
	}
	h, err := syscall.OpenProcess(processQueryLimitedInformation|syscall.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return err == syscall.ERROR_ACCESS_DENIED
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == stillActive
}
