package process

import (
	"os/exec"
	"runtime"
	"testing"
	"time"
)

// The second Ctrl-C's hard exit ends every group still running.
func TestKillAllEndsEveryLiveGroup(t *testing.T) {
	long := func() *exec.Cmd {
		if runtime.GOOS == "windows" {
			return exec.Command("ping", "-n", "60", "127.0.0.1")
		}
		return exec.Command("sleep", "60")
	}
	var groups []*Group
	var done []chan struct{}
	for i := 0; i < 2; i++ {
		cmd := long()
		g, err := Start(cmd)
		if err != nil {
			t.Fatal(err)
		}
		groups = append(groups, g)
		ch := make(chan struct{})
		go func() { _ = cmd.Wait(); close(ch) }()
		done = append(done, ch)
	}
	KillAll()
	for i, ch := range done {
		select {
		case <-ch:
		case <-time.After(10 * time.Second):
			groups[i].cmd.Process.Kill()
			t.Fatalf("group %d still running after KillAll", i)
		}
	}
	live.Lock()
	defer live.Unlock()
	for _, g := range groups {
		if _, ok := live.groups[g]; ok {
			t.Errorf("killed group still registered")
		}
	}
}
