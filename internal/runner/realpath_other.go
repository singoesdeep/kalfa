//go:build !windows

package runner

import (
	"errors"
	"io/fs"
	"path/filepath"
)

// realpath is realpathSync.native: the path with every symbolic link
// resolved. A missing path fails with an error that is fs.ErrNotExist.
func realpath(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}

// notExist reports whether Node would see err as ENOENT.
func notExist(err error) bool {
	return errors.Is(err, fs.ErrNotExist)
}
