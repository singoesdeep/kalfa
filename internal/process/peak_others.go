//go:build !windows && !linux && !darwin

package process

// maxrssBytes is unknown here: the unit of Maxrss differs between systems.
func maxrssBytes(uint64) (uint64, bool) { return 0, false }
