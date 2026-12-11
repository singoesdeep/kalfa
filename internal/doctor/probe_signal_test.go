//go:build !windows

package doctor

import (
	"context"
	"os"
	"strings"
	"syscall"
	"testing"
)

// killSelf ends the fake CLI with SIGKILL, so its exit is a signal's.
func killSelf() {
	_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
	select {}
}

// A CLI ended by a signal has Node's close code null (ADR 0243).
func TestProbeCliReportsASignalAsExitedNull(t *testing.T) {
	installFakeNode(t, fakeCLISignal)
	result := ProbeCli(context.Background(), "node")
	if !result.Found || result.Version != "" || !strings.HasPrefix(result.Error, "`node --version` exited null") {
		t.Errorf("got %+v, want found with error \"`node --version` exited null\"", result)
	}
}
