//go:build windows

package doctor

import (
	"os"
	"syscall"
)

// parentAlive reports whether the process that started this fake is still
// running. Windows keeps an exited process's object while handles to it are
// open, so the exit code is checked, not just OpenProcess.
func parentAlive() bool {
	const stillActive = 259
	h, err := syscall.OpenProcess(syscall.PROCESS_QUERY_INFORMATION, false, uint32(os.Getppid()))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == stillActive
}
