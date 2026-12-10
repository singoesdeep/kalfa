package stop

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// hideWindow is spawnSync's windowsHide.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

// errorInvalidParameter is what OpenProcess reports for a pid that names no
// process.
const errorInvalidParameter syscall.Errno = 87

// realSignal is process.kill(pid, signal) on Windows, where every signal
// terminates the process. The Windows plan never signals (it runs
// taskkill), so this exists for an explicitly requested POSIX plan only.
func realSignal(pid int, _ string) (string, error) {
	p, err := os.FindProcess(pid)
	if err != nil {
		var errno syscall.Errno
		if errors.As(err, &errno) && errno == errorInvalidParameter {
			return SignalGone, nil
		}
		return "", err
	}
	defer func() { _ = p.Release() }()
	if err := p.Kill(); err != nil {
		if errors.Is(err, os.ErrProcessDone) {
			return SignalGone, nil
		}
		return "", err
	}
	return SignalSent, nil
}
