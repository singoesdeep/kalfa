// Package git is a port of src/git/git.ts and src/git/tree-path.ts: every
// git invocation Kalfa makes, with the exact argument lists of the
// TypeScript, plus the generated-path check.
//
// A few read-only queries (HeadSha, HasCommits, CurrentBranch,
// BranchExists, TopLevel, HeadTreeHash) and a no-op PruneWorktrees are
// answered from the repository's files when the repository is in its plain
// shape, and CommitAll commits before checking what is staged when a
// commit with nothing staged is known to fail. Any other case runs the
// TypeScript's git command, so its answer and its errors are git's
// (fastref.go, ADR 0301).
//
// Error conventions: a TypeScript function that throws returns an error (a
// *GitError for a failed git command); one that swallows the failure
// returns a bare bool; where the TypeScript returns undefined, the Go
// function returns an empty string and a nil error.
package git

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// GitError is a failed git command. Its message is
// `git <args joined by spaces> failed: <trimmed stderr>`.
type GitError struct {
	Message string
}

func (e *GitError) Error() string { return e.Message }

// noHooks points hooks at a directory that does not exist, for Kalfa's own
// landing operations (git.ts:501).
var noHooks = []string{"-c", "core.hooksPath=" + filepath.Join(os.TempDir(), "kalfa-no-hooks", strconv.Itoa(os.Getpid()))}

// longPaths is set per command, never in the user's config (git.ts:355).
var longPaths = []string{"-c", "core.longpaths=true"}

func concat(parts ...[]string) []string {
	var out []string
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// run is git() in git.ts: gitRaw, trimmed.
func run(args []string, cwd string) (string, error) {
	out, err := runRaw(args, cwd)
	if err != nil {
		return "", err
	}
	return jsstr.Trim(out), nil
}

// runRaw is gitRaw in git.ts: stdin empty, stdout and stderr captured, and
// output decoded as UTF-8 with invalid bytes as U+FFFD.
func runRaw(args []string, cwd string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = cwd
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		detail := err.Error()
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			// git ran: its stderr is the detail, even when empty.
			detail = decode(stderr.Bytes())
		}
		return "", &GitError{Message: "git " + strings.Join(args, " ") + " failed: " + jsstr.Trim(detail)}
	}
	return decode(stdout.Bytes()), nil
}

func decode(b []byte) string {
	return jsstr.DecodeUTF8(b)
}

// IsRepo reports whether cwd is inside a work tree.
func IsRepo(cwd string) bool {
	out, err := run([]string{"rev-parse", "--is-inside-work-tree"}, cwd)
	return err == nil && out == "true"
}

// CurrentBranch is the short name of HEAD (`HEAD` when detached).
func CurrentBranch(cwd string) (string, error) {
	if branch, ok := fastCurrentBranch(cwd); ok {
		return branch, nil
	}
	return run([]string{"rev-parse", "--abbrev-ref", "HEAD"}, cwd)
}

// HeadSha is the full sha of HEAD.
func HeadSha(cwd string) (string, error) {
	if sha, ok := fastHeadSha(cwd); ok {
		return sha, nil
	}
	return run([]string{"rev-parse", "HEAD"}, cwd)
}

// HasCommits reports whether HEAD names a commit.
func HasCommits(cwd string) bool {
	if _, ok := fastHeadSha(cwd); ok {
		return true
	}
	_, err := run([]string{"rev-parse", "HEAD"}, cwd)
	return err == nil
}

// TreeHash is a content hash of the working tree, untracked files included.
// It stages everything as a side effect.
func TreeHash(cwd string) (string, error) {
	if _, err := run([]string{"add", "--all"}, cwd); err != nil {
		return "", err
	}
	return run([]string{"write-tree"}, cwd)
}

// HeadTreeHash is the tree of the last commit.
func HeadTreeHash(cwd string) (string, error) {
	if tree, ok := fastHeadTreeHash(cwd); ok {
		return tree, nil
	}
	return run([]string{"rev-parse", "HEAD^{tree}"}, cwd)
}

// SoftResetTo undoes commits back to sha, keeping every change in the tree.
func SoftResetTo(cwd, sha string) error {
	_, err := run([]string{"reset", "--soft", sha}, cwd)
	return err
}

// CreateBranch creates and checks out a new branch.
func CreateBranch(cwd, name string) error {
	_, err := run([]string{"checkout", "-b", name}, cwd)
	return err
}

// BranchExists reports whether refs/heads/<name> exists.
func BranchExists(cwd, name string) bool {
	if exists, ok := fastBranchExists(cwd, name); ok {
		return exists
	}
	_, err := run([]string{"rev-parse", "--verify", "refs/heads/" + name}, cwd)
	return err == nil
}

// CommitAll stages everything and commits. It returns the new sha, or ""
// when nothing was staged.
func CommitAll(cwd, message string) (string, error) {
	if _, err := run([]string{"add", "--all"}, cwd); err != nil {
		return "", err
	}
	commit := []string{"commit", "--no-verify", "-m", message}
	if commitFailsWhenNothingStaged(cwd) {
		// Commit first and ask whether anything was staged only when the
		// commit fails: in the states commitFailsWhenNothingStaged allows,
		// the same outcome as the check-then-commit below, with one git
		// process fewer on every real commit (ADR 0301).
		_, commitErr := run(commit, cwd)
		if commitErr == nil {
			return HeadSha(cwd)
		}
		staged, err := run([]string{"diff", "--cached", "--name-only"}, cwd)
		if err != nil {
			return "", err
		}
		if len(staged) == 0 {
			return "", nil
		}
		return "", commitErr
	}
	staged, err := run([]string{"diff", "--cached", "--name-only"}, cwd)
	if err != nil {
		return "", err
	}
	if len(staged) == 0 {
		return "", nil
	}
	if _, err := run(commit, cwd); err != nil {
		return "", err
	}
	return HeadSha(cwd)
}

// CommitFiles commits the named files without sweeping in other work.
func CommitFiles(cwd string, files []string, message string) (string, error) {
	if _, err := run(concat([]string{"add", "--force", "--"}, files), cwd); err != nil {
		return "", err
	}
	if _, err := run(concat(noHooks, []string{"commit", "--only", "-m", message, "--"}, files), cwd); err != nil {
		return "", err
	}
	return HeadSha(cwd)
}

// CommitSubject is the subject line of rev.
func CommitSubject(cwd, rev string) (string, error) {
	return run([]string{"show", "-s", "--format=%s", rev, "--"}, cwd)
}

// StashAll parks the tree's work, untracked files included, and returns the
// stash sha; "" when the tree was clean or the stash cannot be read back.
func StashAll(cwd, message string) (string, error) {
	clean, err := IsClean(cwd)
	if err != nil {
		return "", err
	}
	if clean {
		return "", nil
	}
	if _, err := run([]string{"stash", "push", "--include-untracked", "-m", message}, cwd); err != nil {
		return "", err
	}
	sha, err := run([]string{"rev-parse", "stash@{0}"}, cwd)
	if err != nil {
		return "", nil
	}
	return sha, nil
}

// ChangedFiles names the files changed in sinceSha..HEAD.
func ChangedFiles(cwd, sinceSha string) ([]string, error) {
	out, err := run([]string{"diff", "--name-only", sinceSha + "..HEAD"}, cwd)
	if err != nil {
		return nil, err
	}
	files := []string{}
	for _, line := range strings.Split(out, "\n") {
		if len(jsstr.Trim(line)) > 0 {
			files = append(files, line)
		}
	}
	return files, nil
}

func splitNul(out string) []string {
	parts := []string{}
	for _, p := range strings.Split(out, "\x00") {
		if len(p) > 0 {
			parts = append(parts, p)
		}
	}
	return parts
}

// FilesChangedSince lists the files the working tree adds or changes
// relative to sinceSha: tracked changes first, then untracked files,
// deduplicated with the first occurrence kept.
func FilesChangedSince(cwd, sinceSha string) ([]string, error) {
	// TODO(port): git.ts trims this -z output, so a first path with leading
	// whitespace (or a last one with trailing whitespace) loses it. Ported
	// as is; see ADR 0166.
	trackedOut, err := run([]string{"diff", "--name-only", "-z", sinceSha}, cwd)
	if err != nil {
		return nil, err
	}
	untrackedOut, err := run([]string{"ls-files", "--others", "--exclude-standard", "-z"}, cwd)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	files := []string{}
	for _, p := range append(splitNul(trackedOut), splitNul(untrackedOut)...) {
		if !seen[p] {
			seen[p] = true
			files = append(files, p)
		}
	}
	return files, nil
}

// DefaultPendingDiffMaxChars is pendingDiff's default maxChars.
const DefaultPendingDiffMaxChars = 2000000

// PendingDiff is `git diff HEAD`, cut at maxChars UTF-16 units with a
// truncation line.
func PendingDiff(cwd string, maxChars int) (string, error) {
	diff, err := run([]string{"diff", "HEAD"}, cwd)
	if err != nil {
		return "", err
	}
	n := jsstr.Len(diff)
	if n > maxChars {
		return jsstr.Slice(diff, 0, maxChars) + "\n[... " + strconv.Itoa(n-maxChars) + " characters truncated ...]", nil
	}
	return diff, nil
}

// PendingDiffStat is `git diff HEAD --stat`.
func PendingDiffStat(cwd string) (string, error) {
	return run([]string{"diff", "HEAD", "--stat"}, cwd)
}

// DiffStat is `git diff --stat <sinceSha>..HEAD`.
func DiffStat(cwd, sinceSha string) (string, error) {
	return run([]string{"diff", "--stat", sinceSha + "..HEAD"}, cwd)
}

// DeleteBranch is `git branch -D`.
func DeleteBranch(cwd, name string) error {
	_, err := run([]string{"branch", "-D", name}, cwd)
	return err
}

// SetBranch points name at sha, creating it if need be.
func SetBranch(cwd, name, sha string) error {
	_, err := run([]string{"branch", "-f", name, sha}, cwd)
	return err
}

// RevParse is `git rev-parse <rev>`.
func RevParse(cwd, rev string) (string, error) {
	return run([]string{"rev-parse", rev}, cwd)
}

// VerifyCommit is the full sha of the commit rev names; an error when there
// is none.
func VerifyCommit(cwd, rev string) (string, error) {
	return run([]string{"rev-parse", "--verify", "--quiet", rev + "^{commit}"}, cwd)
}

// IsAncestor reports whether ancestor is reachable from descendant.
func IsAncestor(cwd, ancestor, descendant string) bool {
	_, err := run([]string{"merge-base", "--is-ancestor", ancestor, descendant}, cwd)
	return err == nil
}

func slashed(path string) string {
	return strings.ReplaceAll(path, "\\", "/")
}

// InHead reports whether HEAD has a file at path.
func InHead(cwd, path string) bool {
	_, err := run([]string{"cat-file", "-e", "HEAD:" + slashed(path)}, cwd)
	return err == nil
}

// RestoreFromHead puts path back as HEAD has it, staged and on disk.
func RestoreFromHead(cwd, path string) error {
	_, err := run([]string{"checkout", "HEAD", "--", slashed(path)}, cwd)
	return err
}

// ShowHead is a file's content as HEAD has it.
func ShowHead(cwd, path string) (string, error) {
	return ShowHeadAt(cwd, "HEAD", path)
}

// ShowHeadAt is a file's content as rev has it.
func ShowHeadAt(cwd, rev, path string) (string, error) {
	return run([]string{"show", rev + ":" + slashed(path)}, cwd)
}

// RebaseResult is the outcome of RebaseOnto. When OK is false, Files lists
// the conflicted files and Conflict holds the conflicted diff, or the
// failure message when there were no conflicted files.
type RebaseResult struct {
	OK       bool
	Files    []string
	Conflict string
}

func nonEmptyLines(out string) []string {
	lines := []string{}
	for _, l := range strings.Split(out, "\n") {
		if l != "" {
			lines = append(lines, l)
		}
	}
	return lines
}

// RebaseOnto replays the current branch onto onto. On a failure it reports
// the conflict and aborts, leaving the branch as it was.
func RebaseOnto(cwd, onto string) RebaseResult {
	_, err := run(concat(noHooks, []string{"-c", "core.editor=true", "rebase", "--no-verify", onto}), cwd)
	if err == nil {
		return RebaseResult{OK: true}
	}
	files := []string{}
	conflict := err.Error()
	if out, derr := run([]string{"diff", "--name-only", "--diff-filter=U"}, cwd); derr == nil {
		files = nonEmptyLines(out)
		if len(files) > 0 {
			if diff, cerr := run([]string{"diff"}, cwd); cerr == nil {
				conflict = diff
			}
		}
	}
	// Nothing to abort is fine.
	_, _ = run([]string{"rebase", "--abort"}, cwd)
	return RebaseResult{OK: false, Files: files, Conflict: conflict}
}

// MergeFastForward moves the checked-out branch forward to rev; it refuses
// anything but a fast-forward.
func MergeFastForward(cwd, rev string) error {
	_, err := run(concat(noHooks, []string{"merge", "--ff-only", "-q", rev}), cwd)
	return err
}

// RevertCommit undoes sha with a new commit and returns its sha.
func RevertCommit(cwd, sha, message string) (string, error) {
	if _, err := run(concat(noHooks, []string{"revert", "--no-commit", sha}), cwd); err != nil {
		return "", err
	}
	if _, err := run([]string{"commit", "--no-verify", "-m", message}, cwd); err != nil {
		return "", err
	}
	return HeadSha(cwd)
}

// FilesIn lists the files committed in sha.
func FilesIn(cwd, sha string) ([]string, error) {
	out, err := run([]string{"show", "--name-only", "--format=", sha}, cwd)
	if err != nil {
		return nil, err
	}
	return nonEmptyLines(out), nil
}

// TopLevel is the top of the working tree cwd is in.
func TopLevel(cwd string) (string, error) {
	if top, ok := fastTopLevel(cwd); ok {
		return top, nil
	}
	return run([]string{"rev-parse", "--show-toplevel"}, cwd)
}
