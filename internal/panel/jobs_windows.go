package panel

import (
	"os"
	"syscall"
)

// The process creation flags Node's spawn uses on Windows.
const (
	createNewProcessGroup = 0x00000200
	detachedProcess       = 0x00000008
	createNoWindow        = 0x08000000
)

// jobSysProcAttr is Node's windowsHide: true, plus detached: true's
// DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP for a detached job: no
// console of its own, and out of the panel's console group, so the panel's
// Ctrl+C does not reach it.
func jobSysProcAttr(detached bool) *syscall.SysProcAttr {
	if detached {
		return &syscall.SysProcAttr{HideWindow: true, CreationFlags: detachedProcess | createNewProcessGroup}
	}
	return &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}

// exitStatusOf is Node's (code, signal) for an exited process. Windows has
// no signals: a killed process has an exit code.
func exitStatusOf(ps *os.ProcessState) ExitStatus {
	code := ps.ExitCode()
	return ExitStatus{Code: &code}
}
