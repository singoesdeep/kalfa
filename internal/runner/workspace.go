package runner

// Where a run does its work (src/runner/workspace.ts).
//
// Two directories, two jobs:
//
//	repo     the user's checkout. Holds `.kalfa/` — state, journal, artifacts,
//	         lock — so `kalfa status`, `status --watch` and `doctor` keep
//	         working from where the user is. Never switched, never edited.
//	workDir  where the agents, gates, commits, TASKS.md, BLOCKED.md and
//	         docs/adr happen. With worktree isolation, a git worktree outside
//	         the repository on the run's own branch.
//
// The worktree lives outside the repository on purpose. Nested under it, the
// user's own vitest, jest, tsc or eslint would discover a second copy of the
// whole project — tests included — the next time they ran it.

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/state"
)

// WorkspaceError is an actionable refusal to prepare a run's workspace.
type WorkspaceError struct {
	Message string
}

func (e *WorkspaceError) Error() string { return e.Message }

// Workspace is where a run works.
type Workspace struct {
	// "worktree" or "none".
	Mode string
	// The user's checkout. `.kalfa/` lives here.
	Repo string
	// Where the run works. Equal to Repo in mode "none".
	WorkDir string
	// The run branch; empty (undefined) in mode "none", where the Runner
	// cuts it.
	Branch string
	// What happened to the worktree: "created", "recreated", "attached",
	// "reused" or "in-place". "created" and "recreated" are fresh checkouts
	// that need isolation.setup; "reused" already had it.
	Action string
}

// absolute is Node's path.resolve(p): absolute and clean.
func absolute(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return filepath.Clean(p)
}

// resolveFrom is Node's path.resolve(abs, p) for an absolute abs. On Windows
// it keeps path.win32 semantics for the two forms filepath.Join gets wrong: a
// rooted path without a volume (`\x`, `/x`) resolves on abs's volume, and a
// drive-relative path (`C:x`) resolves against abs when the drive is abs's,
// otherwise against that drive's current directory.
func resolveFrom(abs, p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	if vol := filepath.VolumeName(p); vol != "" {
		if strings.EqualFold(vol, filepath.VolumeName(abs)) {
			return filepath.Join(abs, p[len(vol):])
		}
		return absolute(p)
	}
	if p != "" && os.IsPathSeparator(p[0]) {
		return filepath.Clean(filepath.VolumeName(abs) + p)
	}
	return filepath.Join(abs, p)
}

// WorktreeRoot is where run worktrees live. Default:
// `<repo-parent>/.kalfa-worktrees/<repo-name>`.
func WorktreeRoot(repo string, isolation config.Isolation) string {
	abs := absolute(repo)
	if isolation.Dir != nil && *isolation.Dir != "" {
		return resolveFrom(abs, *isolation.Dir)
	}
	return filepath.Join(filepath.Dir(abs), ".kalfa-worktrees", filepath.Base(abs))
}

// WorktreePathFor is the worktree of run runID.
func WorktreePathFor(repo string, isolation config.Isolation, runID string) string {
	return filepath.Join(WorktreeRoot(repo, isolation), runID)
}

// RunBranch is policy.branch with its first `{run_id}` replaced by runID,
// as String.prototype.replace with a string pattern does — including its
// `$` replacement patterns.
func RunBranch(policy config.Policy, runID string) string {
	const pattern = "{run_id}"
	i := strings.Index(policy.Branch, pattern)
	if i < 0 {
		return policy.Branch
	}
	before, after := policy.Branch[:i], policy.Branch[i+len(pattern):]
	return before + expandReplacement(runID, pattern, before, after) + after
}

// expandReplacement applies GetSubstitution's patterns for a string search:
// `$$`, `$&`, "$`" and `$'`. Anything else after `$` stays as written.
func expandReplacement(replacement, matched, before, after string) string {
	if !strings.Contains(replacement, "$") {
		return replacement
	}
	var b strings.Builder
	for i := 0; i < len(replacement); i++ {
		c := replacement[i]
		if c == '$' && i+1 < len(replacement) {
			switch replacement[i+1] {
			case '$':
				b.WriteByte('$')
				i++
				continue
			case '&':
				b.WriteString(matched)
				i++
				continue
			case '`':
				b.WriteString(before)
				i++
				continue
			case '\'':
				b.WriteString(after)
				i++
				continue
			}
		}
		b.WriteByte(c)
	}
	return b.String()
}

// canonical resolves the existing prefix of path even when the worktree
// directory is still missing, and lowercases the result on Windows.
func canonical(path string) (string, error) {
	ancestor := absolute(path)
	var missing []string
	for {
		real, err := realpath(ancestor)
		if err == nil {
			real = filepath.Join(append([]string{real}, missing...)...)
			if runtime.GOOS == "windows" {
				return strings.ToLower(real), nil
			}
			return real, nil
		}
		parent := filepath.Dir(ancestor)
		if !notExist(err) || parent == ancestor {
			return "", err
		}
		// A dangling link can report ENOENT through realpath but still
		// occupies this path. Its destination is unknown, so fail the
		// containment check.
		if _, lerr := os.Lstat(ancestor); lerr == nil {
			return "", err
		} else if !notExist(lerr) {
			return "", lerr
		}
		missing = append([]string{filepath.Base(ancestor)}, missing...)
		ancestor = parent
	}
}

// IsInside reports whether child is the same as or inside parent, after
// resolving links through the existing part of each path.
func IsInside(parent, child string) (bool, error) {
	p, err := canonical(parent)
	if err != nil {
		return false, err
	}
	c, err := canonical(child)
	if err != nil {
		return false, err
	}
	rel, err := filepath.Rel(p, c)
	if err != nil {
		// Node's relative() returns the absolute target here: isAbsolute.
		return false, nil
	}
	sep := string(filepath.Separator)
	return rel != ".." && !strings.HasPrefix(rel, ".."+sep) && !filepath.IsAbs(rel), nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// isCheckoutRoot reports whether a git checkout is rooted exactly at path.
func isCheckoutRoot(path string) bool {
	if !exists(filepath.Join(path, ".git")) {
		return false
	}
	top, err := git.TopLevel(path)
	if err != nil {
		return false
	}
	a, err := canonical(top)
	if err != nil {
		return false
	}
	b, err := canonical(path)
	if err != nil {
		return false
	}
	return a == b
}

// PrepareOptions are PrepareWorktree's options.
type PrepareOptions struct {
	Repo      string
	RunID     string
	Policy    config.Policy
	Isolation config.Isolation
	// The path an earlier attempt at this run id recorded, if any.
	RecordedPath string
	// Start point for a new branch. Empty means HEAD of Repo.
	StartPoint string
}

var alreadyCheckedOut = regexp.MustCompile(`(?i)already (checked out|used by worktree)`)

// PrepareWorktree creates, reuses or recreates the run's worktree.
//
//	new run                     -> `git worktree add -b <branch> <path> HEAD`
//	resume, directory present   -> reuse it, after checking it is on the branch
//	resume, directory deleted   -> prune git's stale entry, re-add from the branch
//
// It returns a *WorkspaceError with something actionable rather than letting
// a raw git error be the last line of an unattended run's log.
func PrepareWorktree(opts PrepareOptions) (Workspace, error) {
	repo := absolute(opts.Repo)
	branch := RunBranch(opts.Policy, opts.RunID)
	path := opts.RecordedPath
	if path == "" {
		path = WorktreePathFor(repo, opts.Isolation, opts.RunID)
	}
	path = absolute(path)

	inside, err := IsInside(path, repo)
	if err != nil {
		return Workspace{}, err
	}
	if inside {
		return Workspace{}, &WorkspaceError{
			"the worktree path " + path + " contains the repository itself — set isolation.dir to somewhere else",
		}
	}

	if isCheckoutRoot(path) {
		onBranch, err := git.CurrentBranch(path)
		if err != nil {
			return Workspace{}, err
		}
		if onBranch != branch {
			return Workspace{}, &WorkspaceError{
				path + " is a checkout of " + onBranch + ", not of the run branch " + branch + ".\n" +
					"  Move it aside, or check out " + branch + " in it, then resume.",
			}
		}
		return Workspace{Mode: "worktree", Repo: repo, WorkDir: path, Branch: branch, Action: "reused"}, nil
	}

	if exists(path) {
		entries, err := os.ReadDir(path)
		if err != nil {
			return Workspace{}, err
		}
		if len(entries) > 0 {
			return Workspace{}, &WorkspaceError{
				path + " exists and is not a git checkout — kalfa will not write a worktree over it.\n" +
					"  Move it aside, or point isolation.dir somewhere else.",
			}
		}
	}

	// A worktree directory deleted by hand is still registered with git, and
	// git refuses to check its branch out anywhere else until that record is
	// dropped. Pruning only removes records of directories that are gone.
	if err := git.PruneWorktrees(repo); err != nil {
		return Workspace{}, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		return Workspace{}, err
	}

	if git.BranchExists(repo, branch) {
		if err := git.AddWorktreeForBranch(repo, path, branch); err != nil {
			return Workspace{}, worktreeError(err, path, branch)
		}
		action := "attached"
		if opts.RecordedPath != "" {
			action = "recreated"
		}
		return Workspace{Mode: "worktree", Repo: repo, WorkDir: path, Branch: branch, Action: action}, nil
	}
	startPoint := opts.StartPoint
	if startPoint == "" {
		startPoint = "HEAD"
	}
	if err := git.AddWorktree(repo, path, branch, startPoint); err != nil {
		return Workspace{}, worktreeError(err, path, branch)
	}
	return Workspace{Mode: "worktree", Repo: repo, WorkDir: path, Branch: branch, Action: "created"}, nil
}

// worktreeError turns a failed `git worktree add` into a WorkspaceError;
// any other error is returned as it is.
func worktreeError(err error, path, branch string) error {
	var gitErr *git.GitError
	if !errors.As(err, &gitErr) {
		return err
	}
	msg := "could not create the run worktree at " + path + ":\n  " + gitErr.Message
	if alreadyCheckedOut.MatchString(gitErr.Message) {
		msg += "\n  " + branch + " is checked out somewhere else — probably your own checkout. " +
			"Switch that checkout to another branch, then resume."
	}
	return &WorkspaceError{msg}
}

// RemoveRunWorktree removes a finished run's worktree, for
// `isolation.keep: false`.
//
// Never forced: `git worktree remove` refuses a tree with uncommitted
// changes, and that refusal is the right answer — it is returned as a
// warning and the directory stays. The branch is never touched. An empty
// result means the worktree is gone.
func RemoveRunWorktree(repo, path string) string {
	if err := git.RemoveWorktree(repo, path); err != nil {
		return "kept the worktree at " + path + ": " + err.Error()
	}
	return ""
}

// UncommittedChanges is what the user has not committed, minus Kalfa's own
// state directory.
//
// In worktree mode these are simply not part of the run — the worktree
// starts from HEAD — and the user needs telling, because the common case is
// a just-written docs/SPEC.md or plan the agents will then never see.
func UncommittedChanges(repo string) ([]git.StatusEntry, error) {
	entries, err := git.StatusEntries(repo, nil)
	if err != nil {
		return nil, err
	}
	kept := []git.StatusEntry{}
	for _, entry := range entries {
		var orig *string
		if entry.OrigPath != "" {
			orig = &entry.OrigPath
		}
		if !state.IsStateEntry(entry.Path, orig, state.StateDir) {
			kept = append(kept, entry)
		}
	}
	return kept, nil
}

// UncommittedWarning is the lines worth saying about uncommitted changes a
// worktree run leaves out.
func UncommittedWarning(entries []git.StatusEntry) string {
	lines := make([]string, 0, len(entries))
	var docs []string
	for _, entry := range entries {
		lines = append(lines, git.FormatStatusLine(entry))
		// Git status paths: `/` separates components on every platform.
		if strings.HasPrefix(entry.Path, "docs/") || strings.HasPrefix(entry.Path, "kalfa.") {
			docs = append(docs, entry.Path)
		}
	}
	var b strings.Builder
	b.WriteString("warning: uncommitted changes in your checkout are NOT part of this run — the\n")
	b.WriteString("worktree starts from your last commit (HEAD):\n")
	for i, l := range lines {
		if i == 10 {
			break
		}
		b.WriteString("  " + l + "\n")
	}
	if len(lines) > 10 {
		b.WriteString("  ... and " + strconv.Itoa(len(lines)-10) + " more\n")
	}
	if len(docs) > 0 {
		named := docs
		if len(named) > 3 {
			named = named[:3]
		}
		more := ""
		if len(docs) > 3 {
			more = ", ..."
		}
		b.WriteString("The agents will not see " + strings.Join(named, ", ") + more + ".\n")
		b.WriteString("If they should, stop now (Ctrl-C), commit, and start again.\n")
	}
	b.WriteString("\n")
	return b.String()
}

// ReviewHintsOptions are ReviewHints' options. Kept pointing at false says
// the caller is about to remove the worktree (autopilot's cleanup), so it is
// described as removed even while it still exists; nil is undefined.
type ReviewHintsOptions struct {
	Kept *bool
}

// ReviewHints says where the result is and how to look at it.
//
// With worktree isolation the morning review no longer happens in the
// user's checkout, and `cat TASKS.md` in the wrong directory prints the
// previous run's board — or nothing. So the location is said every time,
// with commands that read the result from anywhere in the repository.
func ReviewHints(run *state.RunRecord, options ReviewHintsOptions) []string {
	lines := []string{}
	if run.Branch == nil || *run.Branch == "" {
		return lines
	}
	branch := *run.Branch
	// baseBranch ?? baseCommit?.slice(0, 8): only an absent baseBranch
	// falls through.
	var base *string
	if run.BaseBranch != nil {
		base = run.BaseBranch
	} else if run.BaseCommit != nil {
		short := jsstr.Slice(*run.BaseCommit, 0, 8)
		base = &short
	}
	differs := base != nil && *base != branch
	worktree := ""
	if run.Worktree != nil {
		worktree = *run.Worktree
	}
	kept := options.Kept == nil || *options.Kept
	present := worktree != "" && kept && exists(worktree)

	if worktree != "" {
		suffix := ""
		if !present {
			suffix = "  (removed — the branch still has everything)"
		}
		lines = append(lines, "worktree  "+worktree+suffix)
	}
	from := ""
	if differs {
		from = "  (from " + *base + ")"
	}
	lines = append(lines, "branch    "+branch+from)
	if differs {
		lines = append(lines, "  git log --oneline "+*base+".."+branch+"    what it committed")
		lines = append(lines, "  git diff "+*base+"..."+branch+"    everything it changed")
	}
	if worktree != "" && present {
		lines = append(lines, `  cd "`+worktree+`"    TASKS.md, BLOCKED.md and docs/adr are there`)
	}
	return lines
}

// LockfileSetup lists, in order, the lockfiles that mean a worktree needs an
// install before any gate can pass, each with its install command.
var LockfileSetup = [][2]string{
	{"package-lock.json", "npm ci"},
	{"pnpm-lock.yaml", "pnpm install --frozen-lockfile"},
	{"yarn.lock", "yarn install --frozen-lockfile"},
	{"bun.lockb", "bun install"},
	{"bun.lock", "bun install"},
}

// DetectSetup is the install command for the first lockfile found in dir,
// if any.
func DetectSetup(dir string) []string {
	for _, pair := range LockfileSetup {
		if exists(filepath.Join(dir, pair[0])) {
			return []string{pair[1]}
		}
	}
	return []string{}
}

// SetupWarning is the trap worktree isolation sets for an existing config:
// a bare checkout with no installed dependencies, and gates that fail on
// every attempt of every task for a reason that has nothing to do with the
// work. Empty means nothing to warn about.
func SetupWarning(setup []string, workDir string) string {
	suggested := DetectSetup(workDir)
	if len(setup) > 0 || len(suggested) == 0 {
		return ""
	}
	return "warning: isolation.setup is empty, but this project has a lockfile. The worktree is a\n" +
		"bare checkout with no installed dependencies, so gates that need them will fail on\n" +
		"every attempt. Add to kalfa.yaml:\n" +
		"  isolation:\n" +
		"    setup: [\"" + suggested[0] + "\"]\n" +
		"\n"
}

// RealPath is realpathSync.native: the path with every link resolved, and on
// Windows every junction too (ADR 0209). It does not lowercase. internal/gc
// uses it so there is one implementation of the Windows syscall.
func RealPath(path string) (string, error) {
	return realpath(path)
}
