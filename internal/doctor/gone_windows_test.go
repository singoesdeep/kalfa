package doctor

import (
	"syscall"
	"time"
)

// gone reports whether pid has exited within d: it can no longer be
// opened, or it can and has exited. Windows keeps an exited process's
// object while handles to it are open, so the wait, not OpenProcess, says so.
func gone(pid int, d time.Duration) bool {
	const synchronize = 0x00100000
	h, err := syscall.OpenProcess(synchronize, false, uint32(pid))
	if err != nil {
		return err != syscall.ERROR_ACCESS_DENIED
	}
	defer func() { _ = syscall.CloseHandle(h) }()
	ev, err := syscall.WaitForSingleObject(h, uint32(d/time.Millisecond))
	return err == nil && ev == syscall.WAIT_OBJECT_0
}
