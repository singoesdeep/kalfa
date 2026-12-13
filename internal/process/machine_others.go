//go:build !windows && !linux && !darwin

package process

import "context"

func readMemory(context.Context) (totalMB, freeMB uint64, ok bool) { return 0, 0, false }

func readCPUTimes() (cpuTimes, bool) { return cpuTimes{}, false }
