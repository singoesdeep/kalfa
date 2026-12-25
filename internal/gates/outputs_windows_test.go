package gates

import (
	"context"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/config"
)

// hold opens file without sharing deletion, as a process still ending does.
func hold(t *testing.T, file string) (release func()) {
	t.Helper()
	p, err := syscall.UTF16PtrFromString(file)
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return func() { _ = syscall.CloseHandle(h) }
}

func TestHeldOutputs(t *testing.T) {
	t.Run("a file let go in time is deleted", func(t *testing.T) {
		dir := tempDir(t, "kalfa-outputs-")
		obs := &GateObserver{SaveOutput: func(_ config.Gate, rel, src string) (string, error) {
			time.AfterFunc(300*time.Millisecond, hold(t, src))
			return rel, nil
		}}
		r := RunGate(context.Background(), outputGate(t, []string{"out/*.png"}, "out/a.png"), dir, obs)
		if !r.Ok {
			t.Errorf("result = %+v", r)
		}
		wantGone(t, dir, "out")
	})

	t.Run("a file held for longer fails the gate", func(t *testing.T) {
		dir := tempDir(t, "kalfa-outputs-")
		put(t, dir, "out/a.png", "x")
		defer hold(t, filepath.Join(dir, "out", "a.png"))()
		r := RunGate(context.Background(), outputGate(t, []string{"out/*.png"}, "out/b.png"), dir, nil)
		if r.Ok || r.ExitCode != 0 || !strings.HasPrefix(r.Output, "could not delete declared output out/a.png: ") {
			t.Errorf("result = %+v", r)
		}
		wantGone(t, dir, "out/b.png")
	})
}
