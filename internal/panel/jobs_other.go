//go:build !windows

package panel

import (
	"os"
	"strconv"
	"syscall"
)

// jobSysProcAttr is Node's detached: true for a detached job: setsid, so it
// leaves the panel's process group and terminal and outlives the panel.
func jobSysProcAttr(detached bool) *syscall.SysProcAttr {
	if detached {
		return &syscall.SysProcAttr{Setsid: true}
	}
	return nil
}

// signalNames are the names Node reports for the signals a job may die of.
var signalNames = map[syscall.Signal]string{
	syscall.SIGHUP:  "SIGHUP",
	syscall.SIGINT:  "SIGINT",
	syscall.SIGQUIT: "SIGQUIT",
	syscall.SIGILL:  "SIGILL",
	syscall.SIGTRAP: "SIGTRAP",
	syscall.SIGABRT: "SIGABRT",
	syscall.SIGBUS:  "SIGBUS",
	syscall.SIGFPE:  "SIGFPE",
	syscall.SIGKILL: "SIGKILL",
	syscall.SIGUSR1: "SIGUSR1",
	syscall.SIGSEGV: "SIGSEGV",
	syscall.SIGUSR2: "SIGUSR2",
	syscall.SIGPIPE: "SIGPIPE",
	syscall.SIGALRM: "SIGALRM",
	syscall.SIGTERM: "SIGTERM",
}

// exitStatusOf is Node's (code, signal) for an exited process: a process a
// signal ended has no code, and the signal's name.
func exitStatusOf(ps *os.ProcessState) ExitStatus {
	if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		name, ok := signalNames[ws.Signal()]
		if !ok {
			name = "SIG" + strconv.Itoa(int(ws.Signal()))
		}
		return ExitStatus{Signal: &name}
	}
	code := ps.ExitCode()
	return ExitStatus{Code: &code}
}
