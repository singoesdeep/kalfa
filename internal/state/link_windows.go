//go:build windows

package state

import "syscall"

// nativeNoHardLinkErrors are the Win32 errors CreateHardLink fails with when
// the filesystem cannot hard-link, with the Node code each is reported as
// (ADR 0192). ERROR_ACCESS_DENIED and ERROR_PRIVILEGE_NOT_HELD are what libuv
// turns into EPERM, and ERROR_NOT_SAME_DEVICE into EXDEV.
var nativeNoHardLinkErrors = []noHardLinkError{
	{syscall.ERROR_ACCESS_DENIED, "EPERM"},
	{syscall.Errno(1314), "EPERM"}, // ERROR_PRIVILEGE_NOT_HELD
	{syscall.Errno(50), "ENOTSUP"}, // ERROR_NOT_SUPPORTED
	{syscall.Errno(1), "ENOSYS"},   // ERROR_INVALID_FUNCTION
	{syscall.Errno(17), "EXDEV"},   // ERROR_NOT_SAME_DEVICE
}
