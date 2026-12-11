//go:build !windows

package e2e

// shortPath is the 8.3 short form of a Windows path; other platforms have none.
func shortPath(string) string { return "" }
