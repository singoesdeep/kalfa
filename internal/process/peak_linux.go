package process

// maxrssBytes converts a Rusage's Maxrss, which is in KiB on Linux.
func maxrssBytes(maxrss uint64) (uint64, bool) { return maxrss * 1024, true }
