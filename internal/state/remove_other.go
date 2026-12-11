//go:build !windows

package state

// transientRemoveError is false off Windows: POSIX removes a file another
// process has open, so a failed remove will not succeed by waiting.
func transientRemoveError(error) bool { return false }
