package process

import (
	"context"
	"encoding/binary"
	"os/exec"
	"syscall"
	"time"
)

// readMemory is hw.memsize and vm_stat: a best effort. Either failing
// leaves memory unknown, which holds nothing back.
func readMemory(ctx context.Context) (totalMB, freeMB uint64, ok bool) {
	raw, err := syscall.Sysctl("hw.memsize")
	if err != nil || len(raw) == 0 || len(raw) > 8 {
		return 0, 0, false
	}
	// syscall.Sysctl drops a trailing NUL byte, which for a little-endian
	// integer is its most significant byte.
	var buf [8]byte
	copy(buf[:], raw)
	total := binary.LittleEndian.Uint64(buf[:])
	if total == 0 {
		return 0, 0, false
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "vm_stat").Output()
	if err != nil {
		return 0, 0, false
	}
	free, ok := parseVMStat(string(out))
	if !ok {
		return 0, 0, false
	}
	return total >> 20, free >> 20, true
}

// readCPUTimes is unknown on macOS: its CPU counters need host_statistics,
// which takes cgo.
func readCPUTimes() (cpuTimes, bool) { return cpuTimes{}, false }
