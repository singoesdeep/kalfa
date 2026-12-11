package git

import (
	"compress/zlib"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// The ref reads below answer HeadSha, HasCommits, CurrentBranch and
// BranchExists from the repository's files when the repository is in its
// plain shape, instead of starting a git process (ADR 0301). Whenever
// anything is not the plain case they report ok=false and the caller runs
// the same git command it always ran, so every unusual case, and every
// error, still comes from git itself. Nothing is cached: the files are read
// again on every call.

// redirectingEnv are the environment variables that make git look for the
// repository, or its refs, somewhere other than <cwd>/.git.
var redirectingEnv = []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_NAMESPACE"}

// repoDirs is the git directory and the common directory of the work tree
// whose top is cwd: <cwd>/.git itself, or for a linked worktree the
// directory its .git file names and that directory's commondir. ok is false
// when cwd has no .git of its own, the environment redirects git, the
// directories do not look like a repository, or refs are not stored as
// files.
func repoDirs(cwd string) (gitDir, commonDir string, ok bool) {
	for _, name := range redirectingEnv {
		if _, set := os.LookupEnv(name); set {
			return "", "", false
		}
	}
	dotGit := filepath.Join(cwd, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		return "", "", false
	}
	if info.IsDir() {
		gitDir, commonDir = dotGit, dotGit
	} else {
		data, err := os.ReadFile(dotGit)
		if err != nil {
			return "", "", false
		}
		text := strings.TrimRight(string(data), "\r\n")
		target, found := strings.CutPrefix(text, "gitdir: ")
		if !found || target == "" || strings.ContainsAny(target, "\r\n") {
			return "", "", false
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(cwd, target)
		}
		gitDir = target
		data, err = os.ReadFile(filepath.Join(gitDir, "commondir"))
		if err != nil {
			return "", "", false
		}
		common := strings.TrimRight(string(data), "\r\n")
		if common == "" || strings.ContainsAny(common, "\r\n") {
			return "", "", false
		}
		if !filepath.IsAbs(common) {
			common = filepath.Join(gitDir, common)
		}
		commonDir = common
	}
	if !isDir(filepath.Join(commonDir, "objects")) || !isDir(filepath.Join(commonDir, "refs")) {
		return "", "", false
	}
	// A reftable repository keeps its refs in reftable/, not in files.
	if exists(filepath.Join(commonDir, "reftable")) || exists(filepath.Join(gitDir, "reftable")) {
		return "", "", false
	}
	return gitDir, commonDir, true
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// isSha reports whether s is a full lowercase SHA-1 object name, the only
// form these reads accept.
func isSha(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// plainBranchName reports whether name is a branch name these reads handle:
// slash-separated components of letters, digits, '-', '_' and '.', none
// empty, none starting with '.' or ending with ".lock", and no "..". Any
// other name goes to git.
func plainBranchName(name string) bool {
	if name == "" || strings.Contains(name, "..") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || part[0] == '.' || part[0] == '-' || strings.HasSuffix(part, ".lock") || strings.HasSuffix(part, ".") {
			return false
		}
		for i := 0; i < len(part); i++ {
			c := part[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
				return false
			}
		}
	}
	return true
}

// readLooseRef is the object name in the loose ref file dir/<ref>: ok only
// when the file holds exactly a full sha and an optional newline.
func readLooseRef(dir, ref string) (sha string, ok bool) {
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(ref)))
	if err != nil {
		return "", false
	}
	text := strings.TrimSuffix(string(data), "\n")
	if !isSha(text) {
		return "", false
	}
	return text, true
}

// headState is what HEAD holds: a detached sha, or the branch it points at
// with that branch's sha read from its loose ref. ok is false for anything
// else (an unborn or packed branch, a symref outside refs/heads, an
// unusual name or file content).
func headState(cwd string) (gitDir, commonDir, branch, sha string, ok bool) {
	gitDir, commonDir, ok = repoDirs(cwd)
	if !ok {
		return "", "", "", "", false
	}
	data, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return "", "", "", "", false
	}
	text := strings.TrimSuffix(string(data), "\n")
	if isSha(text) {
		return gitDir, commonDir, "", text, true
	}
	ref, found := strings.CutPrefix(text, "ref: refs/heads/")
	if !found || !plainBranchName(ref) {
		return "", "", "", "", false
	}
	sha, ok = readLooseRef(commonDir, "refs/heads/"+ref)
	if !ok {
		return "", "", "", "", false
	}
	return gitDir, commonDir, ref, sha, true
}

// fastHeadSha is `git rev-parse HEAD` read from the files.
func fastHeadSha(cwd string) (string, bool) {
	_, _, _, sha, ok := headState(cwd)
	return sha, ok
}

// refExists reports whether anything is stored under ref, loose (as a file
// or a directory, in the git directory or the common directory) or in
// packed-refs. It errs on the side of "exists": callers use it to prove a
// ref absent, and fall back to git when it says the ref may be there.
func refExists(gitDir, commonDir string, packed map[string]bool, ref string) bool {
	path := filepath.FromSlash(ref)
	return exists(filepath.Join(gitDir, path)) || exists(filepath.Join(commonDir, path)) || packed[ref]
}

// packedRefs is the set of ref names in the common directory's packed-refs
// file; ok is false when the file exists but cannot be read.
func packedRefs(commonDir string) (map[string]bool, bool) {
	data, err := os.ReadFile(filepath.Join(commonDir, "packed-refs"))
	if os.IsNotExist(err) {
		return nil, true
	}
	if err != nil {
		return nil, false
	}
	refs := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" || line[0] == '#' || line[0] == '^' {
			continue
		}
		if _, name, found := strings.Cut(line, " "); found {
			refs[name] = true
		}
	}
	return refs, true
}

// fastCurrentBranch is `git rev-parse --abbrev-ref HEAD` read from the
// files: "HEAD" when HEAD is detached, and the branch name when HEAD points
// at a branch with a loose ref and no other ref the strict abbreviation
// rules check (x, refs/x, refs/tags/x, refs/remotes/x, refs/remotes/x/HEAD)
// exists, so the short name is the branch name itself.
func fastCurrentBranch(cwd string) (string, bool) {
	gitDir, commonDir, branch, _, ok := headState(cwd)
	if !ok {
		return "", false
	}
	if branch == "" {
		return "HEAD", true
	}
	packed, ok := packedRefs(commonDir)
	if !ok {
		return "", false
	}
	for _, rule := range []string{"%s", "refs/%s", "refs/tags/%s", "refs/remotes/%s", "refs/remotes/%s/HEAD"} {
		if refExists(gitDir, commonDir, packed, strings.Replace(rule, "%s", branch, 1)) {
			return "", false
		}
	}
	return branch, true
}

// fastBranchExists is `git rev-parse --verify refs/heads/<name>` read from
// the files. It answers true when refs/heads/<name> is a loose ref holding
// a sha, and false when neither that ref nor any other ref the lookup
// rules would try for the same text exists, loose or packed.
func fastBranchExists(cwd, name string) (exists, ok bool) {
	if !plainBranchName(name) {
		return false, false
	}
	gitDir, commonDir, ok := repoDirs(cwd)
	if !ok {
		return false, false
	}
	ref := "refs/heads/" + name
	if _, ok := readLooseRef(commonDir, ref); ok {
		return true, true
	}
	packed, ok := packedRefs(commonDir)
	if !ok {
		return false, false
	}
	for _, rule := range []string{"%s", "refs/%s", "refs/tags/%s", "refs/heads/%s", "refs/remotes/%s", "refs/remotes/%s/HEAD"} {
		if refExists(gitDir, commonDir, packed, strings.Replace(rule, "%s", ref, 1)) {
			return false, false
		}
	}
	return false, true
}

// configMayMoveWorkTree reports whether a config file of the repository
// might set core.worktree or core.bare = true, or include another file
// that might: then the top of the work tree is not simply cwd, and git
// answers. It reads the text without parsing it, erring towards "might".
func configMayMoveWorkTree(gitDir, commonDir string) bool {
	for _, path := range []string{
		filepath.Join(commonDir, "config"), filepath.Join(gitDir, "config"), filepath.Join(gitDir, "config.worktree"),
	} {
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return true
		}
		text := strings.ToLower(strings.NewReplacer(" ", "", "\t", "").Replace(string(data)))
		if strings.Contains(text, "worktree") || strings.Contains(text, "bare=true") ||
			strings.Contains(text, "bare\n") || strings.Contains(text, "bare\r") || strings.Contains(text, "include") {
			return true
		}
	}
	return false
}

// fastTopLevel is `git rev-parse --show-toplevel` for a cwd that holds the
// repository's .git itself: git takes cwd as the top of the work tree and
// prints its real path.
func fastTopLevel(cwd string) (string, bool) {
	gitDir, commonDir, ok := repoDirs(cwd)
	if !ok {
		return "", false
	}
	data, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return "", false
	}
	head := strings.TrimSuffix(string(data), "\n")
	if !isSha(head) && !strings.HasPrefix(head, "ref: refs/") {
		return "", false
	}
	if configMayMoveWorkTree(gitDir, commonDir) {
		return "", false
	}
	return realDir(cwd)
}

// fastHeadTreeHash is `git rev-parse HEAD^{tree}` read from the files:
// HEAD's commit read as a loose object, and the tree its first line names.
// A packed commit, a repository with replace refs, or anything unusual goes
// to git.
func fastHeadTreeHash(cwd string) (string, bool) {
	_, commonDir, _, sha, ok := headState(cwd)
	if !ok {
		return "", false
	}
	if exists(filepath.Join(commonDir, "refs", "replace")) {
		return "", false
	}
	packed, ok := packedRefs(commonDir)
	if !ok {
		return "", false
	}
	for name := range packed {
		if strings.HasPrefix(name, "refs/replace/") {
			return "", false
		}
	}
	file, err := os.Open(filepath.Join(commonDir, "objects", sha[:2], sha[2:]))
	if err != nil {
		return "", false
	}
	defer file.Close()
	z, err := zlib.NewReader(file)
	if err != nil {
		return "", false
	}
	defer z.Close()
	// "commit <size>\x00tree <sha>\n" fits well within 128 bytes.
	head := make([]byte, 128)
	n, err := io.ReadFull(z, head)
	if err != nil && err != io.ErrUnexpectedEOF {
		return "", false
	}
	header, body, found := strings.Cut(string(head[:n]), "\x00")
	if !found || !strings.HasPrefix(header, "commit ") {
		return "", false
	}
	tree, found := strings.CutPrefix(body, "tree ")
	if !found || len(tree) < 41 || tree[40] != '\n' || !isSha(tree[:40]) {
		return "", false
	}
	return tree[:40], true
}

// fastPruneWorktreesIsNoop reports whether `git worktree prune` in cwd has
// nothing to do: the repository has no worktrees directory at all.
func fastPruneWorktreesIsNoop(cwd string) bool {
	_, commonDir, ok := repoDirs(cwd)
	if !ok {
		return false
	}
	_, err := os.Lstat(filepath.Join(commonDir, "worktrees"))
	return os.IsNotExist(err)
}

// commitFailsWhenNothingStaged reports whether a plain `git commit` in cwd
// is known to fail when nothing is staged, so CommitAll may try the commit
// before checking. A merge, cherry-pick, revert or rebase in progress can
// make a commit with nothing staged succeed, submodules' ignore settings
// may weigh a change differently for git commit and git diff, and an
// unusual repository shape is not known; CommitAll then checks first, as it
// always did.
func commitFailsWhenNothingStaged(cwd string) bool {
	gitDir, _, ok := repoDirs(cwd)
	if !ok || exists(filepath.Join(cwd, ".gitmodules")) {
		return false
	}
	for _, name := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply", "sequencer"} {
		if exists(filepath.Join(gitDir, name)) {
			return false
		}
	}
	return true
}
