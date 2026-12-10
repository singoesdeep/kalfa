package notify

import (
	"errors"
	"io/fs"
	"os/exec"
	"syscall"
)

// errorDirectory is ERROR_DIRECTORY, what CreateProcess returns for a
// working directory that is missing or is not a directory. libuv reports
// it as ENOENT.
const errorDirectory syscall.Errno = 267

// nodeSpawnCode is the libuv error code Node's spawn would carry for err,
// and whether Node reports it on the 'error' event (true) or throws it
// synchronously (false). ok is false when err has no known code (ADR 0285).
func nodeSpawnCode(err error) (code string, deferred bool, ok bool) {
	switch {
	case errors.Is(err, errorDirectory), errors.Is(err, fs.ErrNotExist), errors.Is(err, exec.ErrNotFound):
		return "ENOENT", true, true
	}
	return "", false, false
}
