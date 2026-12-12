//go:build windows

package doctor

import (
	"context"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/process"
)

// Windows only: it replaces process.TaskkillCommand, which exists only there.
// Regression (ADR 0306): the probe used to start the shell and kill it at
// once, and on Windows the shell could spawn the CLI after taskkill had
// listed the tree, orphaning it. taskkill is made a no-op here, so a
// probe that starts anything leaves the hung fake running and fails.
func TestProbeCliStartsNothingForAnAlreadyCancelledContext(t *testing.T) {
	ready := installFakeNode(t, fakeCLIHang)
	shortenProbeTimeout(t, 60_000)
	original := process.TaskkillCommand
	process.TaskkillCommand = testBinary
	t.Cleanup(func() { process.TaskkillCommand = original })

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result := probeWithin(t, ctx)
	want := ProbeResult{Found: true, Error: "probe cancelled: context canceled"}
	if result != want {
		t.Errorf("got %+v, want %+v", result, want)
	}
	time.Sleep(time.Second)
	if started(ready) {
		t.Errorf("the CLI was started for an already-cancelled context")
	}
}
