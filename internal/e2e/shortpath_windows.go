package e2e

import "syscall"

// shortPath is the 8.3 short form of a Windows path, or "" when it has none.
func shortPath(path string) string {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return ""
	}
	n, err := syscall.GetShortPathName(p, nil, 0)
	if err != nil || n == 0 {
		return ""
	}
	buf := make([]uint16, n)
	n, err = syscall.GetShortPathName(p, &buf[0], n)
	if err != nil || n == 0 || int(n) > len(buf) {
		return ""
	}
	return syscall.UTF16ToString(buf[:n])
}
