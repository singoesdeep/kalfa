//go:build !windows

package doctor

import "os"

// parentAlive reports whether the process that started this fake is still
// running: an orphan is re-parented, so its parent pid changes away from the
// one it started with.
func parentAlive() bool { return os.Getppid() == startPpid }

var startPpid = os.Getppid()
