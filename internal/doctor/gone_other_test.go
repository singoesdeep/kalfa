//go:build !windows

package doctor

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// gone reports whether pid has exited within d. A zombie counts as gone:
// it has exited and only waits for its new parent to reap it.
func gone(pid int, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return true
		}
		if stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err == nil {
			// The state follows the parenthesised command name.
			s := string(stat)
			if i := strings.LastIndexByte(s, ')'); i >= 0 && (strings.HasPrefix(s[i+1:], " Z") || strings.HasPrefix(s[i+1:], " X")) {
				return true
			}
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
}
