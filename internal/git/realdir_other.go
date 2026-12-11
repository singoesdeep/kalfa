//go:build !windows

package git

import "path/filepath"

// realDir is the path git prints for a work tree rooted at dir: its
// absolute path with every symbolic link resolved, as realpath gives it.
func realDir(dir string) (string, bool) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", false
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", false
	}
	return real, true
}
