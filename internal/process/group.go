package process

import (
	"os/exec"
	"sync"
)

// Group is a started command together with every process it starts: on
// Windows a job object the command was placed in before it ran, on POSIX
// the process group it leads (ADR 0311).
//
// The attempt that started the command ends the group with Kill once
// cmd.Wait has returned, however the attempt ended, so nothing the command
// left running in the background outlives it.
type Group struct {
	cmd  *exec.Cmd
	once sync.Once
	sys  groupSys
}

// Start starts cmd as exec.Cmd.Start does, in a new group. A cmd whose
// SysProcAttr is set keeps it; Start only adds to it.
//
// On Windows the command is created suspended, assigned to a job object
// with JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE, and only then resumed, so every
// process it creates is in the job from the start. When the job cannot be
// created or assigned, the command still runs, outside any job, and Kill
// does nothing: the timeout and abort paths still have KillTree.
//
// On POSIX the command is started with Setpgid and leads its own process
// group.
func Start(cmd *exec.Cmd) (*Group, error) {
	g := &Group{cmd: cmd}
	if err := g.start(); err != nil {
		return nil, err
	}
	return g, nil
}

// Kill kills every process still in the group and releases it. It is
// idempotent and never reports an error: it runs when the attempt is over,
// and a failure here must not replace the attempt's real outcome. Call it
// after cmd.Wait has returned; on POSIX the group outlives its leader only
// as long as one of its members does.
func (g *Group) Kill() {
	if g == nil {
		return
	}
	g.once.Do(g.kill)
}
