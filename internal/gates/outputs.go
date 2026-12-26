package gates

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/prompts"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

// Declared outputs: the files a gate says it produces (docs/VISUAL.md V1,
// ADR 0336). They are build products, so they are handed to the caller to
// keep and removed from the worktree, where a later `git add --all` would
// commit them.

const (
	// deleteRetry is how long a failed delete is retried: on Windows a
	// process that was just killed can hold its files briefly.
	deleteRetry      = 2 * time.Second
	deleteRetryPause = 50 * time.Millisecond
)

// outputFile is one file matching a gate's outputs globs.
type outputFile struct {
	abs     string
	size    int64
	modTime time.Time
}

// outputRun is one gate's outputs, from before its command starts.
type outputRun struct {
	gate config.Gate
	root string
	// before is what already matched, by relative path. A builder may have
	// run the same command itself, and its files must not make a gate that
	// produced nothing pass.
	before map[string]outputFile
}

// startOutputs records what matches before the gate starts. It is nil for a
// gate without outputs.
func startOutputs(gate config.Gate, cwd string) *outputRun {
	if len(gate.Outputs) == 0 {
		return nil
	}
	root, err := filepath.Abs(cwd)
	if err != nil {
		root = cwd
	}
	return &outputRun{gate: gate, root: root, before: matchOutputs(root, gate.Outputs)}
}

// collect saves and removes what matches now that the gate is over, and
// fails a passing gate that produced nothing. save may be nil.
func (o *outputRun) collect(save func(gate config.Gate, rel, src string) (string, error), result *types.GateResult) {
	if o == nil {
		return
	}
	passed := result.Ok
	var problems []string

	headFiles, err := git.HeadFiles(o.root)
	if err != nil {
		// Without HEAD's files a committed file cannot be told from a
		// product, so nothing is removed.
		o.report(result, passed, []string{"declared outputs were left in the worktree: " + err.Error()})
		return
	}
	head := newCommitted(o.root, headFiles)

	after := matchOutputs(o.root, o.gate.Outputs)
	rels := make([]string, 0, len(after))
	for rel := range after {
		rels = append(rels, rel)
	}
	slices.Sort(rels)

	produced := false
	var saved int
	var savedBytes int64
	var remove []string
	for _, rel := range rels {
		file := after[rel]
		was, existed := o.before[rel]
		changed := !existed || was.size != file.size || !was.modTime.Equal(file.modTime)
		inHead := head.has(rel, file.abs)
		if inHead && !changed {
			continue
		}
		produced = produced || changed
		keep := inHead
		if save != nil {
			if saved >= o.gate.OutputFileCap() || savedBytes+file.size > o.gate.OutputByteCap() {
				result.SkippedOutputs = append(result.SkippedOutputs, rel)
			} else if copied, err := save(o.gate, rel, file.abs); err != nil {
				problems = append(problems, "could not save declared output "+rel+": "+err.Error())
				keep = true
			} else {
				result.Outputs = append(result.Outputs, copied)
				saved++
				savedBytes += file.size
			}
		}
		if !keep {
			remove = append(remove, rel)
		}
	}

	problems = append(problems, o.remove(remove)...)
	if passed && !produced {
		problems = slices.Insert(problems, 0, "declared outputs missing: "+strings.Join(o.gate.Outputs, ", "))
	}
	o.report(result, passed, problems)
}

// report fails the gate with problems. They lead the output of a command
// that passed, being the reason the gate failed, and follow the output of
// one that failed by itself. Output is already trimmed, so they are never
// trimmed away.
func (o *outputRun) report(result *types.GateResult, passed bool, problems []string) {
	if len(problems) == 0 {
		return
	}
	text := strings.Join(problems, "\n")
	result.Ok = false
	if passed {
		result.Output = text + "\n" + result.Output
	} else if result.Output == "" {
		result.Output = text
	} else {
		result.Output += "\n" + text
	}
}

// remove deletes the files, then the directories that left empty, and
// returns a message for each file that is still there.
func (o *outputRun) remove(rels []string) []string {
	var problems []string
	left := rels
	for deadline := time.Now().Add(deleteRetry); ; time.Sleep(deleteRetryPause) {
		problems = nil
		var failed []string
		for _, rel := range left {
			if err := os.Remove(o.abs(rel)); err != nil && !os.IsNotExist(err) {
				failed = append(failed, rel)
				problems = append(problems, "could not delete declared output "+rel+": "+err.Error())
			}
		}
		left = failed
		if len(left) == 0 || !time.Now().Before(deadline) {
			break
		}
	}
	for _, rel := range rels {
		// Removing a directory that is not empty fails, which ends the climb.
		for dir := path.Dir(rel); dir != "."; dir = path.Dir(dir) {
			if err := os.Remove(o.abs(dir)); err != nil && !os.IsNotExist(err) {
				break
			}
		}
	}
	return problems
}

// DeclaringImages is the gates of list with at least one output glob that ends
// in an image extension.
func DeclaringImages(list []config.Gate) []config.Gate {
	var out []config.Gate
	for _, gate := range list {
		if slices.ContainsFunc(gate.Outputs, prompts.IsImagePath) {
			out = append(out, gate)
		}
	}
	return out
}

// RemoveLeftOutputs deletes from the worktree at cwd what matches the outputs
// of list's gates although no gate has run: what a builder that ran their
// commands itself left behind (ADR 0365). Files in HEAD stay, and those keep
// reports true for, by their forward-slash path; keep may be nil. When HEAD's
// files cannot be read nothing is deleted, and a file that cannot be deleted
// is left for later checks to find.
func RemoveLeftOutputs(cwd string, list []config.Gate, keep func(rel string) bool) {
	var globs []string
	for _, gate := range list {
		globs = append(globs, gate.Outputs...)
	}
	root, err := filepath.Abs(cwd)
	if err != nil {
		return
	}
	found := matchOutputs(root, globs)
	if len(found) == 0 {
		return
	}
	headFiles, err := git.HeadFiles(root)
	if err != nil {
		return
	}
	head := newCommitted(root, headFiles)
	var left []string
	for rel, file := range found {
		if !head.has(rel, file.abs) && (keep == nil || !keep(rel)) {
			left = append(left, rel)
		}
	}
	(&outputRun{root: root}).remove(left)
}

func (o *outputRun) abs(rel string) string {
	return filepath.Join(o.root, filepath.FromSlash(rel))
}

// matchOutputs is the regular files under root that match any of globs, by
// forward-slash path relative to root. Links are neither followed nor
// matched. What cannot be read does not match.
//
// GlobToRegExp is used because it is the one `**` matcher here without a new
// dependency. It is case-insensitive, on every platform.
func matchOutputs(root string, globs []string) map[string]outputFile {
	found := map[string]outputFile{}
	for _, glob := range globs {
		// Paths have no `.` or empty segments, so `./a//*.png` needs them gone.
		glob = path.Clean(glob)
		segments := strings.Split(glob, "/")
		literal := 0
		for literal < len(segments) && !strings.ContainsAny(segments[literal], "*?") {
			literal++
		}
		// Only `**` crosses directories: without it nothing deeper than the
		// glob itself can match.
		depth := len(segments)
		if strings.Contains(glob, "**") {
			depth = -1
		}
		re := GlobToRegExp(glob)
		for _, start := range literalStarts(root, segments[:literal]) {
			walkOutputs(root, start, depth, re, found)
		}
	}
	return found
}

// literalStarts is the paths, relative to root, that a glob's leading
// literal segments name. They are read from the directories rather than
// joined from the glob, so they carry the case the disk has: HEAD's paths
// are compared with them. A case-sensitive disk may hold several.
func literalStarts(root string, segments []string) []string {
	starts := []string{"."}
	for _, segment := range segments {
		re := GlobToRegExp(segment)
		var next []string
		for _, start := range starts {
			entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(start)))
			if err != nil {
				continue
			}
			for _, entry := range entries {
				rel := path.Join(start, entry.Name())
				if !re.MatchString(entry.Name()) || reserved(rel) {
					continue
				}
				if info, err := entry.Info(); err != nil || git.IsLink(info) {
					continue
				}
				next = append(next, rel)
			}
		}
		starts = next
	}
	return starts
}

// reserved reports whether rel is the worktree's own .git, a file in a
// linked worktree, or Kalfa's state directory.
func reserved(rel string) bool {
	return strings.EqualFold(rel, ".git") || strings.EqualFold(rel, state.StateDir)
}

func walkOutputs(root, start string, depth int, re *regexp.Regexp, found map[string]outputFile) {
	from := filepath.Join(root, filepath.FromSlash(start))
	if start == "." {
		// The worktree itself may be reached through a link; with a trailing
		// separator WalkDir enters it.
		from += string(filepath.Separator)
	}
	_ = filepath.WalkDir(from, func(abs string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		native, err := filepath.Rel(root, abs)
		if err != nil {
			return nil
		}
		rel := filepath.ToSlash(native)
		if rel == "." {
			return nil
		}
		if d.IsDir() {
			info, err := d.Info()
			if err != nil || reserved(rel) || git.IsLink(info) || depth >= 0 && strings.Count(rel, "/")+1 >= depth {
				return fs.SkipDir
			}
			return nil
		}
		if reserved(rel) || !re.MatchString(rel) {
			return nil
		}
		// Not d.Info(): on Windows that is the directory's copy of the size
		// and time, which can lag behind the file's.
		info, err := os.Lstat(abs)
		if err != nil || !info.Mode().IsRegular() || git.IsLink(info) {
			return nil
		}
		found[rel] = outputFile{abs: abs, size: info.Size(), modTime: info.ModTime()}
		return nil
	})
}

// committed is the files in HEAD.
type committed struct {
	root   string
	exact  map[string]bool
	folded map[string][]string
}

func newCommitted(root string, files []string) committed {
	c := committed{root: root, exact: map[string]bool{}, folded: map[string][]string{}}
	for _, f := range files {
		c.exact[f] = true
		key := strings.ToLower(f)
		c.folded[key] = append(c.folded[key], f)
	}
	return c
}

// has reports whether HEAD has the file at rel. On a case-insensitive disk a
// file renamed only in case is still the committed one, which asking the
// disk settles without assuming what kind it is.
func (c committed) has(rel, abs string) bool {
	// git's output was decoded the same way.
	rel = decodeUTF8([]byte(rel))
	if c.exact[rel] {
		return true
	}
	for _, name := range c.folded[strings.ToLower(rel)] {
		a, errA := os.Lstat(filepath.Join(c.root, filepath.FromSlash(name)))
		b, errB := os.Lstat(abs)
		if errA == nil && errB == nil && os.SameFile(a, b) {
			return true
		}
	}
	return false
}
