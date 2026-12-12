package process

import (
	"bufio"
	"context"
	"strconv"
	"strings"
	"time"
)

// Load is one reading of the machine: physical memory and how busy the CPUs
// were over a short window (HANDOFF H3c, ADR 0314). A field the platform
// could not read is reported unknown, and an unknown figure never holds
// anything back.
type Load struct {
	// MemKnown says TotalMB and FreeMB were read.
	MemKnown bool
	TotalMB  uint64
	// FreeMB is the memory available to a new process without swapping:
	// MemAvailable on Linux, ullAvailPhys on Windows.
	FreeMB uint64
	// CPUKnown says CPUBusy was read.
	CPUKnown bool
	// CPUBusy is the fraction of all CPUs' time, 0 to 1, that was not idle
	// over the probe's window.
	CPUBusy float64
}

// UsedMB is TotalMB - FreeMB, or 0 when memory is unknown.
func (l Load) UsedMB() uint64 {
	if !l.MemKnown || l.FreeMB > l.TotalMB {
		return 0
	}
	return l.TotalMB - l.FreeMB
}

// Probe reads the machine's load. Tests inject one that reports what they
// need; production uses SystemProbe.
type Probe interface {
	Sample(ctx context.Context) Load
}

// DefaultCPUWindow is how long SystemProbe watches the CPUs per sample.
const DefaultCPUWindow = 250 * time.Millisecond

// SystemProbe reads this machine: GlobalMemoryStatusEx and GetSystemTimes on
// Windows, /proc/meminfo and /proc/stat on Linux, sysctl and vm_stat on
// macOS, and nothing (all unknown) elsewhere.
type SystemProbe struct {
	// Window is how long the CPU is watched; 0 means DefaultCPUWindow.
	Window time.Duration
}

// Sample reads memory once and the CPU counters twice, Window apart. A ctx
// done during the window leaves the CPU unknown.
func (p SystemProbe) Sample(ctx context.Context) Load {
	var load Load
	load.TotalMB, load.FreeMB, load.MemKnown = readMemory(ctx)
	window := p.Window
	if window <= 0 {
		window = DefaultCPUWindow
	}
	before, ok := readCPUTimes()
	if !ok {
		return load
	}
	timer := time.NewTimer(window)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return load
	case <-timer.C:
	}
	after, ok := readCPUTimes()
	if !ok {
		return load
	}
	load.CPUBusy, load.CPUKnown = before.busySince(after)
	return load
}

// cpuTimes are cumulative CPU counters, all CPUs together, in any unit.
type cpuTimes struct {
	idle, total uint64
}

// busySince is the busy fraction between two readings; unknown when no
// time passed or a counter went backwards.
func (c cpuTimes) busySince(later cpuTimes) (float64, bool) {
	if later.total <= c.total || later.idle < c.idle {
		return 0, false
	}
	total := later.total - c.total
	idle := later.idle - c.idle
	if idle > total {
		idle = total
	}
	return float64(total-idle) / float64(total), true
}

// parseMeminfo reads /proc/meminfo: MemTotal, and MemAvailable or, on a
// kernel older than 3.14, MemFree + Buffers + Cached.
func parseMeminfo(text string) (totalMB, freeMB uint64, ok bool) {
	kb := map[string]uint64{}
	scanner := bufio.NewScanner(strings.NewReader(text))
	for scanner.Scan() {
		name, rest, found := strings.Cut(scanner.Text(), ":")
		if !found {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		n, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			continue
		}
		kb[name] = n
	}
	total, hasTotal := kb["MemTotal"]
	if !hasTotal || total == 0 {
		return 0, 0, false
	}
	free, hasAvail := kb["MemAvailable"]
	if !hasAvail {
		memFree, hasFree := kb["MemFree"]
		if !hasFree {
			return 0, 0, false
		}
		free = memFree + kb["Buffers"] + kb["Cached"]
	}
	return total / 1024, free / 1024, true
}

// parseProcStat reads the aggregate "cpu" line of /proc/stat. idle and
// iowait count as not busy; guest time is already inside user and nice.
func parseProcStat(text string) (cpuTimes, bool) {
	scanner := bufio.NewScanner(strings.NewReader(text))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 5 || fields[0] != "cpu" {
			continue
		}
		var t cpuTimes
		// user nice system idle iowait irq softirq steal [guest guest_nice]
		for i, f := range fields[1:] {
			if i >= 8 {
				break
			}
			n, err := strconv.ParseUint(f, 10, 64)
			if err != nil {
				return cpuTimes{}, false
			}
			t.total += n
			if i == 3 || i == 4 {
				t.idle += n
			}
		}
		return t, true
	}
	return cpuTimes{}, false
}

// parseVMStat reads macOS vm_stat output: the pages free, inactive,
// speculative and purgeable are what a new process can have without
// swapping. The page size comes from its first line.
func parseVMStat(text string) (freeBytes uint64, ok bool) {
	pageSize := uint64(4096)
	pages := map[string]uint64{}
	scanner := bufio.NewScanner(strings.NewReader(text))
	first := true
	for scanner.Scan() {
		line := scanner.Text()
		if first {
			first = false
			// Mach Virtual Memory Statistics: (page size of 16384 bytes)
			if _, rest, found := strings.Cut(line, "page size of "); found {
				if f := strings.Fields(rest); len(f) > 0 {
					if n, err := strconv.ParseUint(f[0], 10, 64); err == nil && n > 0 {
						pageSize = n
					}
				}
			}
			continue
		}
		name, rest, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		n, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(rest), "."), 10, 64)
		if err != nil {
			continue
		}
		pages[strings.TrimSpace(name)] = n
	}
	free, hasFree := pages["Pages free"]
	if !hasFree {
		return 0, false
	}
	free += pages["Pages inactive"] + pages["Pages speculative"] + pages["Pages purgeable"]
	return free * pageSize, true
}
