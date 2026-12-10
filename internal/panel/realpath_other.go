//go:build !windows

package panel

import "path/filepath"

// realpath is realpathSync: the path with every symbolic link resolved.
func realpath(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}
