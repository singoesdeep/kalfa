package process

import (
	"os"
	"os/exec"
	"strconv"
	"sync"
)

// TaskkillCommand is the program KillTree runs on Windows as
// `<TaskkillCommand> /PID <pid> /T /F`. Tests replace it.
var TaskkillCommand = "taskkill"

func killTree(p *os.Process, opts KillTreeOptions) {
	var once sync.Once
	fallBack := func() {
		if !opts.Fallback {
			return
		}
		once.Do(func() {
			// An already finished child makes Kill fail; nothing to do then.
			kill := func() bool { return p.Kill() == nil }
			if opts.OnFallbackKill != nil {
				opts.OnFallbackKill(kill)
				return
			}
			kill()
		})
	}
	// stdio is left nil: taskkill's output goes to the null device.
	taskkill := exec.Command(TaskkillCommand, "/PID", strconv.Itoa(p.Pid), "/T", "/F")
	if err := taskkill.Start(); err != nil {
		fallBack()
		return
	}
	go func() {
		if err := taskkill.Wait(); err != nil {
			fallBack()
		}
	}()
}
