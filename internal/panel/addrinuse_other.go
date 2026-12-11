//go:build !windows

package panel

import (
	"errors"
	"syscall"
)

// isAddrInUse reports whether a listen error is EADDRINUSE.
func isAddrInUse(err error) bool {
	return errors.Is(err, syscall.EADDRINUSE)
}
