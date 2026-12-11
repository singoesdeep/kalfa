package panel

import (
	"errors"
	"syscall"
)

// wsaeaddrinuse is Winsock's WSAEADDRINUSE. syscall.EADDRINUSE on Windows is
// an invented value that a bind error never carries.
const wsaeaddrinuse = syscall.Errno(10048)

// isAddrInUse reports whether a listen error is WSAEADDRINUSE.
func isAddrInUse(err error) bool {
	return errors.Is(err, wsaeaddrinuse) || errors.Is(err, syscall.EADDRINUSE)
}
