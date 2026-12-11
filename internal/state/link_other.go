//go:build !windows

package state

// nativeNoHardLinkErrors adds nothing outside Windows: the errno values in
// noHardLinkErrors are the native ones.
var nativeNoHardLinkErrors []noHardLinkError
