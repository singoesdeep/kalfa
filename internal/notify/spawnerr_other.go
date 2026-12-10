//go:build !windows

package notify

import (
	"errors"
	"os/exec"
	"syscall"
)

// nodeSpawnCode is the libuv error code Node's spawn would carry for err,
// and whether Node reports it on the 'error' event (true) or throws it
// synchronously (false). ok is false when err has no known code (ADR 0285).
func nodeSpawnCode(err error) (code string, deferred bool, ok bool) {
	switch {
	case errors.Is(err, syscall.ENOENT), errors.Is(err, exec.ErrNotFound):
		return "ENOENT", true, true
	case errors.Is(err, syscall.EACCES):
		return "EACCES", true, true
	case errors.Is(err, syscall.EAGAIN):
		return "EAGAIN", true, true
	case errors.Is(err, syscall.EMFILE):
		return "EMFILE", true, true
	case errors.Is(err, syscall.ENFILE):
		return "ENFILE", true, true
	case errors.Is(err, syscall.ENOTDIR):
		// Not in Node's run-time list: the ChildProcess throws it.
		return "ENOTDIR", false, true
	}
	return "", false, false
}
