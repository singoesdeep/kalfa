package git

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// CheckedTreePath validates a generated path before any mkdir, truncation or
// append (src/git/tree-path.ts). kind is "file" (also when empty) or
// "directory". It returns the resolved path.
//
// Every existing component below root must be a real directory, and the
// last one, for kind "file", a regular file with one link. A symbolic link
// is os.ModeSymlink or, on Windows, any reparse point (junctions included);
// see ADR 0164.
func CheckedTreePath(root, file, kind string) (string, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	path, err := resolve(absRoot, file)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(absRoot, path)
	if err != nil {
		// node's relative() returns the absolute target here: isAbsolute.
		rel = path
	}
	if rel == "." {
		rel = ""
	}
	sep := string(filepath.Separator)
	if rel == "" || rel == ".." || strings.HasPrefix(rel, ".."+sep) || filepath.IsAbs(rel) {
		return "", errors.New("generated path is outside the worktree: " + file)
	}

	parts := strings.Split(rel, sep)
	current := root
	for index, part := range parts {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				break
			}
			return "", err
		}
		if isLink(info) {
			return "", errors.New("generated path contains a symbolic link: " + rel)
		}
		directory := index < len(parts)-1 || kind == "directory"
		if directory {
			if !info.IsDir() {
				return "", errors.New("generated path is not a directory: " + rel)
			}
			continue
		}
		bad := !info.Mode().IsRegular()
		if !bad {
			n, err := linkCount(current, info)
			if err != nil {
				return "", err
			}
			bad = n != 1
		}
		if bad {
			return "", errors.New("generated path is not a regular file with one link: " + rel)
		}
	}
	return path, nil
}

// resolve is Node's path.resolve(absRoot, file). On Windows it keeps
// path.win32 semantics for the two forms filepath.Join gets wrong: a rooted
// path without a volume (`\x`, `/x`) resolves on root's volume, and a
// drive-relative path (`C:x`) resolves against root when the drive is
// root's, otherwise against that drive's current directory.
func resolve(absRoot, file string) (string, error) {
	if filepath.IsAbs(file) {
		return filepath.Clean(file), nil
	}
	if vol := filepath.VolumeName(file); vol != "" {
		if strings.EqualFold(vol, filepath.VolumeName(absRoot)) {
			return filepath.Join(absRoot, file[len(vol):]), nil
		}
		return filepath.Abs(file)
	}
	if file != "" && os.IsPathSeparator(file[0]) {
		return filepath.Clean(filepath.VolumeName(absRoot) + file), nil
	}
	return filepath.Join(absRoot, file), nil
}

// IsLink reports whether info, from os.Lstat, is a link as CheckedTreePath
// sees one: a symbolic link, or on Windows any reparse point, junctions
// included (ADR 0164).
func IsLink(info os.FileInfo) bool {
	return isLink(info)
}
