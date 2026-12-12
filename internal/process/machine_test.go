package process

import (
	"context"
	"runtime"
	"testing"
	"time"
)

func TestParseMeminfo(t *testing.T) {
	t.Parallel()
	total, free, ok := parseMeminfo("MemTotal:       16384000 kB\nMemFree:          100000 kB\nMemAvailable:    8192000 kB\nBuffers: 1 kB\n")
	if !ok || total != 16000 || free != 8000 {
		t.Fatalf("got %d %d %v", total, free, ok)
	}
	// A kernel without MemAvailable.
	total, free, ok = parseMeminfo("MemTotal: 2048 kB\nMemFree: 512 kB\nBuffers: 256 kB\nCached: 256 kB\n")
	if !ok || total != 2 || free != 1 {
		t.Fatalf("old kernel: got %d %d %v", total, free, ok)
	}
	if _, _, ok := parseMeminfo("nonsense"); ok {
		t.Fatal("parsed nonsense")
	}
}

func TestParseProcStat(t *testing.T) {
	t.Parallel()
	a, ok := parseProcStat("cpu  100 0 100 700 100 0 0 0 0 0\ncpu0 1 2 3 4 5\n")
	if !ok || a.total != 1000 || a.idle != 800 {
		t.Fatalf("got %+v %v", a, ok)
	}
	b, _ := parseProcStat("cpu  400 0 200 1000 200 0 0 0 0 0\n")
	busy, ok := a.busySince(b)
	if !ok || busy != 0.5 {
		t.Fatalf("busy %v %v", busy, ok)
	}
	if _, ok := b.busySince(a); ok {
		t.Fatal("counters going backwards gave a reading")
	}
	if _, ok := parseProcStat("intr 1 2 3\n"); ok {
		t.Fatal("parsed a stat with no cpu line")
	}
}

func TestParseVMStat(t *testing.T) {
	t.Parallel()
	text := "Mach Virtual Memory Statistics: (page size of 16384 bytes)\n" +
		"Pages free:                               10.\n" +
		"Pages active:                            999.\n" +
		"Pages inactive:                           20.\n" +
		"Pages speculative:                         5.\n" +
		"Pages purgeable:                           5.\n"
	free, ok := parseVMStat(text)
	if !ok || free != 40*16384 {
		t.Fatalf("got %d %v", free, ok)
	}
	if _, ok := parseVMStat("nothing"); ok {
		t.Fatal("parsed nothing")
	}
}

// The real probe on the platforms it supports reads something sane.
func TestSystemProbe(t *testing.T) {
	t.Parallel()
	load := SystemProbe{Window: 50 * time.Millisecond}.Sample(context.Background())
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("memory and CPU are a best effort on " + runtime.GOOS)
	}
	if !load.MemKnown || load.TotalMB == 0 || load.FreeMB > load.TotalMB || load.UsedMB() == 0 {
		t.Fatalf("memory: %+v", load)
	}
	if !load.CPUKnown || load.CPUBusy < 0 || load.CPUBusy > 1 {
		t.Fatalf("cpu: %+v", load)
	}
}
