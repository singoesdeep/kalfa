package git

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// ErrNoFile is FileAtCommit's error when the commit has no regular file at the
// path.
var ErrNoFile = errors.New("no such file in the commit")

// FileTooLargeError is FileAtCommit's error for a file above the limit.
type FileTooLargeError struct {
	Size, Limit int64
}

func (e *FileTooLargeError) Error() string {
	return fmt.Sprintf("the file is %d bytes, over the limit of %d", e.Size, e.Limit)
}

var commitSha = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)

// FileAtCommit is the exact bytes of the regular file that commit, a sha, has
// at path. path is relative to the top of the repository, has forward slashes
// and is taken literally. The size is checked before anything is read, and no
// filter, such as an end-of-line conversion, is applied.
func FileAtCommit(cwd, commit, path string, limit int64) ([]byte, error) {
	if !commitSha.MatchString(commit) {
		return nil, fmt.Errorf("not a commit sha: %q", commit)
	}
	out, err := runBytes([]string{"--literal-pathspecs", "ls-tree", "-z", "-l", "--full-tree", "--", commit, path}, cwd)
	if err != nil {
		return nil, err
	}
	// <mode> SP <type> SP <object> SP+ <size> TAB <path> NUL
	info, name, _ := strings.Cut(strings.TrimSuffix(string(out), "\x00"), "\t")
	fields := strings.Fields(info)
	// 100644 and 100755 are the regular files; 120000 is a symbolic link.
	if name != path || len(fields) != 4 || !strings.HasPrefix(fields[0], "100") {
		return nil, ErrNoFile
	}
	size, err := strconv.ParseInt(fields[3], 10, 64)
	if err != nil {
		return nil, fmt.Errorf("git ls-tree gave no size for %s: %w", path, err)
	}
	if size > limit {
		return nil, &FileTooLargeError{Size: size, Limit: limit}
	}
	return runBytes([]string{"cat-file", "blob", fields[2]}, cwd)
}
