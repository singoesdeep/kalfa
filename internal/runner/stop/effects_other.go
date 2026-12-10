//go:build !windows

package stop

import (
	"errors"
	"os/exec"
	"syscall"
)

func hideWindow(*exec.Cmd) {}

// realSignal is process.kill(pid, signal): ESRCH is a process already gone,
// any other failure an error worded as Node's ("kill EPERM").
func realSignal(pid int, signal string) (string, error) {
	sig := syscall.SIGTERM
	if signal == SIGKILL {
		sig = syscall.SIGKILL
	}
	err := syscall.Kill(pid, sig)
	if err == nil {
		return SignalSent, nil
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch errno {
		case syscall.ESRCH:
			return SignalGone, nil
		case syscall.EPERM:
			return "", errors.New("kill EPERM")
		case syscall.EINVAL:
			return "", errors.New("kill EINVAL")
		}
	}
	return "", err
}
