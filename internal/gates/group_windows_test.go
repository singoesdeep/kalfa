package gates

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/process"
)

// docs/HANDOFF.md H3c 'A kill can miss a process that is being created'
// (ADR 0311). The gate is cancelled before it starts, so the kill is issued
// while cmd.exe is still creating its child. taskkill /T can list the tree
// before that child exists; the stand-in makes the miss certain: it waits
// for the child's pid file, kills nothing and exits 1, and the fallback
// then kills only the shell. The child must still be gone once RunGate
// returns.
func TestRunGateCancelledWhileTheShellCreatesItsChild(t *testing.T) {
	withTaskkill(t, testBinary)
	t.Setenv(taskkillWaitEnv, "1")
	pidFile := filepath.Join(tempDir(t, "kalfa-orphan-"), "pid")
	t.Setenv(pidFileEnv, pidFile)
	t.Setenv(helperEnv, "pidfile")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result := RunGate(ctx, gate(func(g *config.Gate) { g.Name, g.Run, g.TimeoutMs = "orphan", bin(), 30_000 }), cwd(t), nil)
	if result.Ok {
		t.Error("ok = true")
	}
	if !strings.Contains(result.Output, `Gate "orphan" was aborted.`) {
		t.Errorf("output = %q", result.Output)
	}

	var pid int
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		data, err := os.ReadFile(pidFile)
		if err == nil {
			if pid, err = strconv.Atoi(string(data)); err == nil {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the shell never created its child: the kill did not miss it, and the test proves nothing")
		}
	}
	defer killPid(pid)
	if !settleDeath(pid) {
		t.Errorf("child %d of the cancelled shell survived the gate", pid)
	}
}

// Without a job object only the tree kill reaches the server (ADR 0337).
func TestServerIsGoneWithoutAJobObject(t *testing.T) {
	process.JobObjects = false
	t.Cleanup(func() { process.JobObjects = true })
	w := &serveWatch{}
	if result := RunGate(context.Background(), serveGate(t, "listen {port}", ""), cwd(t), w.observer()); !result.Ok {
		t.Errorf("result = %+v", result)
	}
	w.serverGone(t)
}
