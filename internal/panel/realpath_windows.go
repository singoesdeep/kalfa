//go:build windows

package panel

import (
	"os"
	"strings"
	"syscall"
	"unsafe"
)

var procGetFinalPathNameByHandleW = syscall.NewLazyDLL("kernel32.dll").NewProc("GetFinalPathNameByHandleW")

// realpath resolves every link and junction on the way to path, as Node's
// realpathSync does on Windows. filepath.EvalSymlinks no longer follows
// junctions since Go 1.23, which would let a junction inside the UI
// directory serve a file outside it; this is the same approach as
// internal/runner's realpath (ADR 0209).
func realpath(path string) (string, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	h, err := syscall.CreateFile(p, 0,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", &os.PathError{Op: "realpath", Path: path, Err: err}
	}
	defer syscall.CloseHandle(h)

	buf := make([]uint16, 260)
	for {
		// VOLUME_NAME_DOS is 0.
		n, _, callErr := procGetFinalPathNameByHandleW.Call(uintptr(h),
			uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0)
		if n == 0 {
			return "", &os.PathError{Op: "realpath", Path: path, Err: callErr}
		}
		if int(n) < len(buf) {
			return stripVerbatim(syscall.UTF16ToString(buf[:n])), nil
		}
		buf = make([]uint16, n)
	}
}

// stripVerbatim drops the `\?\` prefix of a final path, as libuv does.
func stripVerbatim(path string) string {
	if strings.HasPrefix(path, `\?\UNC\`) {
		return `\` + path[len(`\?\UNC\`):]
	}
	return strings.TrimPrefix(path, `\?\`)
}
