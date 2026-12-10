//go:build !windows

package git

import (
	"fmt"
	"os"
	"syscall"
)

func isLink(info os.FileInfo) bool {
	return info.Mode()&os.ModeSymlink != 0
}

// linkCount is lstat's st_nlink.
func linkCount(path string, info os.FileInfo) (uint64, error) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fmt.Errorf("cannot read the link count of %s", path)
	}
	return uint64(st.Nlink), nil
}
