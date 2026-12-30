//go:build !windows

package process

import "syscall"

// groupSys is the process group the command leads: its pgid is its pid.
type groupSys struct {
	pgid int
}

func (g *Group) start() error {
	if g.cmd.SysProcAttr == nil {
		g.cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	// Pgid 0: the child's own pid. The child calls setpgid before exec, and
	// Start returns only after the exec, so the group exists by then.
	g.cmd.SysProcAttr.Setpgid = true
	g.cmd.SysProcAttr.Pgid = 0
	if err := g.cmd.Start(); err != nil {
		return err
	}
	g.sys.pgid = g.cmd.Process.Pid
	return nil
}

func (g *Group) kill() {
	if g.sys.pgid <= 0 {
		return
	}
	// ESRCH: the group is already empty. While the group has a member its
	// number cannot be handed to a new process, so it names no one else's.
	_ = syscall.Kill(-g.sys.pgid, syscall.SIGKILL)
}

func (g *Group) peakMemory() (uint64, bool) {
	if g.cmd == nil || g.cmd.ProcessState == nil {
		return 0, false
	}
	usage, ok := g.cmd.ProcessState.SysUsage().(*syscall.Rusage)
	if !ok || usage == nil || usage.Maxrss <= 0 {
		return 0, false
	}
	return maxrssBytes(uint64(usage.Maxrss))
}
