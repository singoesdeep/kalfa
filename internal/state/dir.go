package state

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// StateDir is STATE_DIR: the directory, relative to the repository, that
// holds Kalfa's own bookkeeping.
const StateDir = ".kalfa"

const ignoreBody = "# Kalfa run state. Not part of your project.\n*\n"

// EnsureStateDir creates `<cwd>/<stateDir>` and makes it invisible to git,
// and returns its path.
//
// This is not tidiness, it is correctness. Kalfa's own bookkeeping lives
// inside the repository it is modifying, and three operations would otherwise
// swallow it or trip over it:
//
//   - `git add --all` on commit would commit run state into the user's history
//   - `git stash --include-untracked` on a blocked task would stash the state
//     file away mid-run, and the next write would fail with ENOENT
//   - the clean-tree preflight would count Kalfa's own operator logs as the
//     user's uncommitted work and refuse to start
//
// A `.gitignore` containing `*` inside the directory ignores the directory
// from within — including itself — so this holds without touching the user's
// own .gitignore.
//
// The ignore file is repaired, not merely created. The documented detached
// launch redirects stdout to `.kalfa/run.log`, which means an operator creates
// this directory before Kalfa has ever run; a `.kalfa/` that exists without a
// working ignore file is exactly the state that failed a run before it began.
func EnsureStateDir(cwd, stateDir string) (string, error) {
	dir := filepath.Join(cwd, stateDir)
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return "", err
	}
	ignorePath := filepath.Join(dir, ".gitignore")
	if !ignoresEverything(ignorePath) {
		if err := os.WriteFile(ignorePath, []byte(ignoreBody), 0o666); err != nil {
			return "", err
		}
	}
	return dir, nil
}

func ignoresEverything(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		if jsstr.Trim(line) == "*" {
			return true
		}
	}
	return false
}

// RunDir returns `<cwd>/<stateDir>/runs/<runID>`, creating it: everything one
// run leaves behind, beyond the shared state and journal files. Keyed by run
// id so a resumed run appends to its own evidence and a new run never
// overwrites the last one's.
func RunDir(cwd, runID, stateDir string) (string, error) {
	if _, err := EnsureStateDir(cwd, stateDir); err != nil {
		return "", err
	}
	dir := filepath.Join(cwd, stateDir, "runs", runID)
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return "", err
	}
	return dir, nil
}

// IsStatePath reports whether path is inside Kalfa's own state directory.
//
// Used to keep Kalfa's bookkeeping out of dirty-tree reports. The gitignore
// normally handles this, but a `.kalfa/` path that was committed before the
// ignore existed stays tracked forever, and that must not strand a run.
//
// Both slash styles are accepted on every platform, as the TypeScript does.
func IsStatePath(path, stateDir string) bool {
	normalized := strings.TrimPrefix(strings.ReplaceAll(path, `\`, "/"), "./")
	prefix := strings.TrimSuffix(strings.ReplaceAll(stateDir, `\`, "/"), "/") + "/"
	return normalized == stateDir || strings.HasPrefix(normalized, prefix)
}

// IsStateEntry reports whether a git status entry is wholly inside Kalfa's
// own state directory. origPath is "" unless the entry is a rename or copy,
// as in git.StatusEntry.
//
// A rename has two endpoints, and it only belongs to Kalfa when both do:
// moving `docs/SPEC.md` into `.kalfa/` removes a project file, and moving one
// out of `.kalfa/` adds one. Filtering on the destination alone would report
// the first as a clean tree.
//
// Both paths are raw git status paths, and are matched on `/` only.
func IsStateEntry(path, origPath, stateDir string) bool {
	return isGitStatePath(path, stateDir) && (origPath == "" || isGitStatePath(origPath, stateDir))
}

// isGitStatePath is IsStatePath for a path exactly as git reports it.
//
// Git separates path components with `/` on every platform, so a `\` in a
// status path is part of a file name — on POSIX a root-level file can be
// called `.kalfa\SPEC.md`. Translating it to `/` the way IsStatePath does
// would place that project file inside the state directory.
func isGitStatePath(path, stateDir string) bool {
	dirName := strings.TrimSuffix(strings.ReplaceAll(stateDir, `\`, "/"), "/")
	return path == dirName || strings.HasPrefix(path, dirName+"/")
}

// RepoRelative is path relative to cwd, written the way git and humans both
// read it: with `/` separators on every platform. Like Node's
// path.relative, the same directory is "" and a path that has no relative
// form (another drive on Windows) is returned absolute.
func RepoRelative(cwd, path string) string {
	from, errFrom := filepath.Abs(cwd)
	to, errTo := filepath.Abs(path)
	if err := errors.Join(errFrom, errTo); err != nil {
		return filepath.ToSlash(path)
	}
	rel, err := filepath.Rel(from, to)
	if err != nil {
		rel = to
	}
	if rel == "." {
		rel = ""
	}
	return filepath.ToSlash(rel)
}
