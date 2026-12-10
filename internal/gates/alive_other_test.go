//go:build !windows

package gates

import (
	"errors"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

// alive reports whether pid is still running. Signal 0 also succeeds for a
// zombie, which has stopped and released its pipes but waits for its parent
// to reap it: a descendant reparented to a slow or non-reaping PID 1 (a
// container's init) stays one. On Linux the state field of /proc/<pid>/stat
// tells the two apart (review finding 20261203-124337:R1:5).
func alive(pid int) bool {
	if err := syscall.Kill(pid, 0); err != nil {
		return false
	}
	if runtime.GOOS != "linux" {
		return true
	}
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		// An unreadable /proc entry is no evidence of death: probe again and
		// count the process alive unless the probe shows it has disappeared.
		err := syscall.Kill(pid, 0)
		return err == nil || !errors.Is(err, syscall.ESRCH)
	}
	// The command name is in parentheses and may itself hold ") ".
	stat := string(data)
	rest := stat[strings.LastIndex(stat, ")")+2:]
	if rest == "" {
		return true
	}
	// Only an observed Z or X counts as terminated.
	return rest[0] != 'Z' && rest[0] != 'X'
}

// setTaskkill does nothing: only Windows kills through taskkill.
func setTaskkill(string) func() { return func() {} }
