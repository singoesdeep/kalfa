//go:build !windows

package process

import (
	"os"
	"syscall"
)

func killTree(p *os.Process, opts KillTreeOptions) {
	if opts.Descendants {
		var descendants []int
		// Listed before anything is killed: once the shell dies its children
		// are reparented and no longer show up under its pid. Without ps the
		// child itself is still killed below, and the bounded drain keeps a
		// surviving descendant from holding the caller hostage.
		if text, err := ListProcesses(); err == nil {
			descendants = DescendantsOf(p.Pid, ParseProcessTable(text))
		}
		for i := len(descendants) - 1; i >= 0; i-- {
			// Already gone, or not ours to signal: nothing more to do here.
			_ = syscall.Kill(descendants[i], syscall.SIGKILL)
		}
	}
	_ = p.Kill()
}
