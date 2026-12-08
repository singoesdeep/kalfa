//go:build windows

package runner

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"syscall"
	"unsafe"
)

var procGetFinalPathNameByHandleW = syscall.NewLazyDLL("kernel32.dll").NewProc("GetFinalPathNameByHandleW")

// realpath is realpathSync.native as libuv implements it on Windows: open
// the path, following every link and junction, and ask the system for the
// final path of the handle. That expands 8.3 short names and resolves
// junctions, which filepath.EvalSymlinks no longer does since Go 1.23; see
// ADR 0209. A missing path fails with an error notExist recognises.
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

// stripVerbatim drops the `\\?\` prefix of a final path, as libuv does:
// `\\?\UNC\server\share` becomes `\\server\share`, `\\?\C:\x` becomes `C:\x`.
func stripVerbatim(path string) string {
	if strings.HasPrefix(path, `\\?\UNC\`) {
		return `\\` + path[len(`\\?\UNC\`):]
	}
	return strings.TrimPrefix(path, `\\?\`)
}

// enoent lists the Windows errors libuv reports as ENOENT (uv_translate_sys_error).
var enoent = []syscall.Errno{
	2,    // ERROR_FILE_NOT_FOUND
	3,    // ERROR_PATH_NOT_FOUND
	15,   // ERROR_INVALID_DRIVE
	123,  // ERROR_INVALID_NAME
	126,  // ERROR_MOD_NOT_FOUND
	161,  // ERROR_BAD_PATHNAME
	203,  // ERROR_ENVVAR_NOT_FOUND
	267,  // ERROR_DIRECTORY
	4392, // ERROR_INVALID_REPARSE_DATA
}

// notExist reports whether Node would see err as ENOENT. On Windows that is
// wider than fs.ErrNotExist: a name Windows rejects (`a?b`) is ENOENT too.
func notExist(err error) bool {
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	for _, e := range enoent {
		if errno == e {
			return true
		}
	}
	return false
}
