package process

// maxrssBytes converts a Rusage's Maxrss, which is in bytes on macOS.
func maxrssBytes(maxrss uint64) (uint64, bool) { return maxrss, true }
