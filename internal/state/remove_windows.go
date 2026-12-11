//go:build windows

package state

import (
	"errors"
	"syscall"
)

// errSharingViolation is ERROR_SHARING_VIOLATION: the file is open in a
// process that did not share delete access, here usually another kalfa
// command reading the lock to see who holds it.
const errSharingViolation = syscall.Errno(32)

// transientRemoveError reports whether a failed remove may succeed once a
// reader closes the file. Go opens files without FILE_SHARE_DELETE, so a
// remove that races another process's read fails on Windows where it would
// succeed on POSIX.
func transientRemoveError(err error) bool {
	return errors.Is(err, errSharingViolation) || errors.Is(err, syscall.ERROR_ACCESS_DENIED)
}
