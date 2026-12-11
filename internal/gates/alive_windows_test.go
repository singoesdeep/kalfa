package gates

import (
	"syscall"

	"github.com/singoesdeep/kalfa/internal/process"
)

const (
	processQueryLimitedInformation = 0x1000
	waitTimeout                    = 0x102
)

// alive reports whether pid is still running: a process that can be opened
// and has not been signalled. One that cannot be opened for lack of rights
// still exists.
func alive(pid int) bool {
	h, err := syscall.OpenProcess(syscall.SYNCHRONIZE|processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return err == syscall.ERROR_ACCESS_DENIED
	}
	defer func() { _ = syscall.CloseHandle(h) }()
	ev, err := syscall.WaitForSingleObject(h, 0)
	return err == nil && ev == waitTimeout
}

// setTaskkill points process.TaskkillCommand at command and returns what
// restores it.
func setTaskkill(command string) func() {
	old := process.TaskkillCommand
	process.TaskkillCommand = command
	return func() { process.TaskkillCommand = old }
}
