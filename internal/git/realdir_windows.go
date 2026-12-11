//go:build windows

package git

import (
	"strings"
	"syscall"
	"unsafe"
)

var procGetFinalPathNameByHandleW = syscall.NewLazyDLL("kernel32.dll").NewProc("GetFinalPathNameByHandleW")

// realDir is the path git prints for a work tree rooted at dir: Git for
// Windows resolves it with GetFinalPathNameByHandleW (normalized, DOS volume
// name), strips the \\?\ prefix and turns backslashes into slashes. ok is
// false for anything but a plain drive-letter path, which then goes to git.
func realDir(dir string) (string, bool) {
	p, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return "", false
	}
	h, err := syscall.CreateFile(p, 0,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", false
	}
	defer syscall.CloseHandle(h)
	buf := make([]uint16, syscall.MAX_PATH)
	n, _, _ := procGetFinalPathNameByHandleW.Call(uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0)
	if n == 0 || int(n) >= len(buf) {
		return "", false
	}
	path := syscall.UTF16ToString(buf[:n])
	rest, found := strings.CutPrefix(path, `\\?\`)
	if !found || len(rest) < 3 || rest[1] != ':' || rest[2] != '\\' {
		return "", false
	}
	if c := rest[0]; !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z') {
		return "", false
	}
	return strings.ReplaceAll(rest, `\`, "/"), true
}
