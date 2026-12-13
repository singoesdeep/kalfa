package runner

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/singoesdeep/kalfa/internal/adr"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// Parallel lanes: the machinery that lets `policy.parallel` tasks run at
// once (src/runner/lanes.ts).
//
// The shape, end to end:
//
//	run worktree   on the run branch. Only ever moves forward, one landing at
//	               a time. TASKS.md, BLOCKED.md and the ADR index live here.
//	lane worktree  one per running task, beside the run worktree (never inside
//	               it — `git add --all` there would pick up a nested checkout),
//	               on a scratch branch cut from the run branch tip when the
//	               task starts. The builder, gates, reviewer and diff run here.
//
//	landing        under the lock: commit in the lane, rebase onto the run
//	               tip, fast-forward the run branch to it. If other tasks
//	               landed since the lane was cut, run the task's required
//	               gates again on the run branch, and revert on failure.
//
// In the TypeScript every git call was synchronous, so lanes interleaved only
// across awaits. Go lanes are goroutines: the host's shared bookkeeping sits
// behind its own mutex, and cutting or removing a lane worktree is serialized
// on the host so two lanes never touch the repository's worktree list at
// once (ADR 0325). The lane lock still exists for the sections that touch the
// run worktree for a while — landing (its gates) and replanning (the
// planner).

// laneLock is lanes.ts's Mutex: one holder at a time, in arrival order.
// sync.Mutex makes no promise about order; this one queues each caller
// behind the one that arrived before it, as the TypeScript's promise tail
// did.
type laneLock struct {
	mu   sync.Mutex
	tail chan struct{}
	held bool
}

// busy is true while some section holds the lock.
func (l *laneLock) busy() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.held
}

// run waits for every caller that arrived before it, then runs fn holding
// the lock. The lock is released when fn returns or panics.
func (l *laneLock) run(fn func()) {
	l.mu.Lock()
	previous := l.tail
	release := make(chan struct{})
	l.tail = release
	l.mu.Unlock()
	if previous != nil {
		<-previous
	}
	l.mu.Lock()
	l.held = true
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		l.held = false
		l.mu.Unlock()
		close(release)
	}()
	fn()
}

// landingKind is a landing's kind: the task landed, or a landing reverted.
type landingKind string

const (
	landingLanded   landingKind = "landed"
	landingReverted landingKind = "reverted"
)

// landing is one change to the run branch's code.
type landing struct {
	taskID string
	sha    string
	kind   landingKind
}

// laneHost is what every lane shares. One per parallel run.
type laneHost struct {
	parallel  int
	lock      laneLock
	runBranch string
	// The run worktree.
	runDir string
	// Where lane worktrees go: beside the run worktree.
	tasksRoot string

	// worktrees serializes cutting and removing lane worktrees: git's
	// worktree list is the repository's, shared by every lane (ADR 0325).
	worktrees sync.Mutex

	// mu guards landings, grants and running: lanes are goroutines.
	mu sync.Mutex
	// Every change to the run branch's code, in order: a task landing, or a
	// landing reverted. A lane compares its length now with its length when
	// the lane was cut to learn who landed while it worked.
	landings []landing
	// Money handed to in-flight invocations, plus what their attempt has
	// spent and not yet recorded, by task. See runShare.
	grants map[string]float64
	// Tasks in flight right now.
	running map[string]bool
}

// laneState is one running task's lane.
type laneState struct {
	worktree string
	branch   string
	// The run branch tip the lane was cut from.
	base string
	// len(landings) when the lane was cut.
	landedSeq int
	// Set after a failed landing: the next attempt starts from a new cut.
	fresh bool
	// How many times this task's lane has been cut in this invocation.
	cut int
	// Decision records already in the lane when it was cut.
	adrsBefore int
	// Set when a block committed the lane's work to a branch of its own.
	parkedBranch string
}

func newLaneHost(parallel int, runBranch, runDir string) *laneHost {
	return &laneHost{
		parallel:  parallel,
		runBranch: runBranch,
		runDir:    runDir,
		tasksRoot: TasksRootFor(runDir),
		landings:  []landing{},
		grants:    map[string]float64{},
		running:   map[string]bool{},
	}
}

// TasksRootFor is `<root>/<run-id>.tasks`: beside the run worktree, outside
// the repository. gc collects these directories, the TypeScript runner's
// included.
func TasksRootFor(runDir string) string {
	return filepath.Join(filepath.Dir(runDir), filepath.Base(runDir)+".tasks")
}

// start marks a task in flight.
func (h *laneHost) start(taskID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.running[taskID] = true
}

// finish marks a task no longer in flight and drops its grant.
func (h *laneHost) finish(taskID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.running, taskID)
	delete(h.grants, taskID)
}

// runningCount is how many tasks are in flight.
func (h *laneHost) runningCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.running)
}

// setGrant records what an invocation of taskID may spend.
func (h *laneHost) setGrant(taskID string, usd float64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.grants[taskID] = usd
}

// clearGrant drops taskID's grant: its spend is in the store by now.
func (h *laneHost) clearGrant(taskID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.grants, taskID)
}

// grantOf is taskID's grant, if it holds one.
func (h *laneHost) grantOf(taskID string) (float64, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	g, ok := h.grants[taskID]
	return g, ok
}

// spend takes a recorded cost off taskID's grant, never below zero. A task
// holding no grant is left without one.
func (h *laneHost) spend(taskID string, usd float64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if g, ok := h.grants[taskID]; ok {
		h.grants[taskID] = math.Max(0, g-usd)
	}
}

// addLanding records a change to the run branch's code.
func (h *laneHost) addLanding(taskID, sha string, kind landingKind) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.landings = append(h.landings, landing{taskID: taskID, sha: sha, kind: kind})
}

// landingCount is len(landings), as a lane records it when cut.
func (h *laneHost) landingCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.landings)
}

// landedSince is the tasks whose landings or reverts came at or after seq,
// each once, in order of first appearance.
func (h *laneHost) landedSince(seq int) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	seen := map[string]bool{}
	out := []string{}
	for _, l := range h.landings[min(max(seq, 0), len(h.landings)):] {
		if !seen[l.taskID] {
			seen[l.taskID] = true
			out = append(out, l.taskID)
		}
	}
	return out
}

// runShare is a lane's share of what is left of the run budget.
//
// left is the ceiling minus everything recorded minus this attempt's own
// unrecorded spend. Grants other lanes hold are subtracted — that money is
// promised — and what remains is split evenly between this task and every
// running task that holds no grant yet, so the first lane to ask cannot take
// it all. The sum of all grants never exceeds what is left, which bounds the
// run's overshoot by what each invocation can overrun its own budget by.
func (h *laneHost) runShare(taskID string, left float64) float64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	held := 0.0
	for id, amount := range h.grants {
		if id != taskID {
			held += amount
		}
	}
	free := math.Max(0, left-held)
	waiting := 0
	for id := range h.running {
		if _, granted := h.grants[id]; id != taskID && !granted {
			waiting++
		}
	}
	return free / float64(waiting+1)
}

// refSafe is a task id as a ref component. Ids are filename-safe already;
// refs further forbid `..`, a leading `.` and a trailing `.lock`.
func refSafe(id string) string {
	id = strings.ReplaceAll(id, "..", "_")
	if strings.HasPrefix(id, ".") {
		id = "_" + id[1:]
	}
	if strings.HasSuffix(id, ".lock") {
		id = id[:len(id)-len(".lock")] + "_lock"
	}
	return id
}

// laneBranch names a lane's scratch branch. Branch names hang off the run
// branch with `--`, not `/`: git cannot have a branch `kalfa/r1` and a
// branch `kalfa/r1/T1` at once — a ref cannot also be a directory of refs.
func laneBranch(runBranch, taskID string) string {
	return runBranch + "--" + refSafe(taskID)
}

// blockedBranchFor is where a blocked task's lane work is parked.
func blockedBranchFor(runBranch, taskID string) string {
	return runBranch + "--" + refSafe(taskID) + "-blocked"
}

// interruptedBranchFor is where an interrupted task's lane work is parked.
func interruptedBranchFor(runBranch, taskID string) string {
	return runBranch + "--" + refSafe(taskID) + "-interrupted"
}

// cutLane cuts a fresh lane for a task from the run branch's tip.
//
// The directory is per cut (`T3-2`), so a removal that failed on Windows — a
// file held open by a dying process — never blocks the next one.
//
// The caller holds the lane lock, as runner.ts's laneCut does: base and
// landedSeq are read one after the other, and a landing between them would
// hide itself from landedSince, skipping the gates' re-run on the run
// branch. The host's worktree mutex only keeps cuts and removals apart.
func (h *laneHost) cutLane(taskID string, cut int) (laneState, error) {
	h.worktrees.Lock()
	defer h.worktrees.Unlock()
	worktree, err := git.CheckedTreePath(filepath.Dir(h.runDir), filepath.Join(h.tasksRoot, taskID+"-"+strconv.Itoa(cut)), "directory")
	if err != nil {
		return laneState{}, err
	}
	branch := laneBranch(h.runBranch, taskID)
	if exists(worktree) {
		removeLaneDir(h.runDir, worktree)
	}
	if err := git.PruneWorktrees(h.runDir); err != nil {
		return laneState{}, err
	}
	if err := os.MkdirAll(h.tasksRoot, 0o777); err != nil {
		return laneState{}, err
	}
	base, err := git.HeadSha(h.runDir)
	if err != nil {
		return laneState{}, err
	}
	if err := git.AddWorktreeReset(h.runDir, worktree, branch, base); err != nil {
		return laneState{}, err
	}
	adrs, err := adr.ReadAdrs(worktree)
	if err != nil {
		return laneState{}, err
	}
	return laneState{
		worktree:   worktree,
		branch:     branch,
		base:       base,
		landedSeq:  h.landingCount(),
		cut:        cut,
		adrsBefore: len(adrs),
	}, nil
}

// discardLane removes a lane's worktree and scratch branch, serialized with
// the host's other worktree changes. Its work is elsewhere by now, or
// deliberately discarded.
func (h *laneHost) discardLane(worktree, branch string) error {
	h.worktrees.Lock()
	defer h.worktrees.Unlock()
	return discardLaneIn(h.runDir, worktree, branch)
}

// discardLaneIn is discardLane without a host: for lanes a previous
// invocation left behind, before any lane of this one runs.
func discardLaneIn(runDir, worktree, branch string) error {
	if err := checkLanePath(runDir, worktree); err != nil {
		return err
	}
	removeLaneDir(runDir, worktree)
	// Never created, or already gone.
	_ = git.DeleteBranch(runDir, branch)
	return nil
}

// checkLanePath refuses a lane worktree that is not a real directory under
// the run's tasks root.
func checkLanePath(runDir, worktree string) error {
	root, err := git.CheckedTreePath(filepath.Dir(runDir), TasksRootFor(runDir), "directory")
	if err != nil {
		return err
	}
	_, err = git.CheckedTreePath(root, worktree, "directory")
	return err
}

// removeLaneDir is lanes.ts's removeDir: best effort, never failing.
func removeLaneDir(runDir, path string) {
	if err := git.RemoveWorktreeForce(runDir, path); err != nil {
		// Not a registered worktree, or git could not delete every file.
		// Left on disk if this fails too; the per-cut directory name keeps
		// it out of the way.
		_ = os.RemoveAll(path)
	}
	// Metadata only.
	_ = git.PruneWorktrees(runDir)
}

// parkLaneWork commits whatever the lane holds onto a branch of its own, by
// name, and says which. Empty when the lane never got past its base: nothing
// to keep.
func parkLaneWork(runDir, worktree, base, branch, message string) string {
	if !exists(worktree) {
		return ""
	}
	clean, err := git.IsClean(worktree)
	if err != nil {
		return ""
	}
	if !clean {
		if _, err := git.CommitAll(worktree, message); err != nil {
			return ""
		}
	}
	head, err := git.HeadSha(worktree)
	if err != nil || head == base {
		return ""
	}
	if err := git.SetBranch(runDir, branch, head); err != nil {
		return ""
	}
	return branch
}

// parkTaskWork is parkLaneWork for a blocked task.
func (h *laneHost) parkTaskWork(lane laneState, taskID, message string) string {
	return parkLaneWork(h.runDir, lane.worktree, lane.base, blockedBranchFor(h.runBranch, taskID), message)
}

// bookkeepingFiles are Kalfa's own files: written in the run worktree only,
// never part of a task's commit.
var bookkeepingFiles = []string{"TASKS.md", "BLOCKED.md", filepath.Join(adr.Dir, "README.md")}

// restoreBookkeeping takes Kalfa's own files out of a lane's work before it
// is committed.
//
// The ADR index is regenerated in the run worktree after landing; two lanes
// that both rewrote it would otherwise conflict on every rebase. BLOCKED.md
// is the one a worker may legitimately append to — what it appended is
// returned, to be appended to the run's copy ("" for nothing).
func restoreBookkeeping(dir string) (string, error) {
	blockedNote := ""
	for _, rel := range bookkeepingFiles {
		// Checked before it is read, restored or removed: a linked directory
		// on the way would point the removal below at a file outside the
		// lane.
		path, err := git.CheckedTreePath(dir, rel, "")
		if err != nil {
			return "", err
		}
		tracked := git.InHead(dir, rel)
		if rel == "BLOCKED.md" && exists(path) {
			b, err := os.ReadFile(path)
			if err != nil {
				return "", err
			}
			now := string(b)
			before := ""
			if tracked {
				if before, err = git.ShowHead(dir, rel); err != nil {
					return "", err
				}
			}
			if jsstr.Trim(now) != jsstr.Trim(before) {
				if prefix := jsstr.TrimEnd(before); strings.HasPrefix(now, prefix) {
					blockedNote = now[len(prefix):]
				} else {
					blockedNote = now
				}
			}
		}
		if tracked {
			if err := git.RestoreFromHead(dir, rel); err != nil {
				return "", err
			}
		} else if exists(path) {
			if err := os.Remove(path); err != nil {
				return "", err
			}
		}
	}
	if jsstr.Trim(blockedNote) == "" {
		return "", nil
	}
	return blockedNote, nil
}

// adrName is lanes.ts's ADR_NAME, /^(\d{4})-(.+)\.md$/, with JavaScript's
// `.` (anything but a line terminator) spelled out.
var adrName = regexp.MustCompile(`^(\d{4})-([^\n\r\x{2028}\x{2029}]+)\.md$`)

// fourDigitWord is /\b\d{4}\b/g.
var fourDigitWord = regexp.MustCompile(`\b\d{4}\b`)

// renumberAdrs gives a lane's new decision records numbers nobody on the
// run branch has.
//
// Two lanes cut from the same tip are both told the same next number. Files
// `0007-a.md` and `0007-b.md` rebase without a conflict and then collide in
// the index; files both called `0007-x.md` conflict. So at landing, under
// the lock, a lane's new records are checked against the run branch and, if
// any number is taken, all of them are renumbered from the next free one —
// filename, heading, and the lane's own references to the old numbers.
func renumberAdrs(laneDir, runDir string) ([]adr.AdrRenumbering, error) {
	dir, err := git.CheckedTreePath(laneDir, adr.Dir, "directory")
	if err != nil {
		return nil, err
	}
	if !exists(dir) {
		return []adr.AdrRenumbering{}, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	added := []string{}
	for _, e := range entries {
		if adrName.MatchString(e.Name()) && !git.InHead(laneDir, filepath.Join(adr.Dir, e.Name())) {
			added = append(added, e.Name())
		}
	}
	sort.SliceStable(added, func(i, j int) bool { return utf16Less(added[i], added[j]) })
	if len(added) == 0 {
		return []adr.AdrRenumbering{}, nil
	}

	isAdded := map[string]bool{}
	for _, name := range added {
		isAdded[name] = true
	}
	taken := map[int]bool{}
	runAdrs, err := adr.ReadAdrs(runDir)
	if err != nil {
		return nil, err
	}
	for _, a := range runAdrs {
		taken[a.Number] = true
	}
	laneAdrs, err := adr.ReadAdrs(laneDir)
	if err != nil {
		return nil, err
	}
	for _, a := range laneAdrs {
		if !isAdded[a.File] {
			taken[a.Number] = true
		}
	}
	clash := false
	seen := map[int]bool{}
	for _, name := range added {
		n, _ := strconv.Atoi(adrName.FindStringSubmatch(name)[1])
		if taken[n] || seen[n] {
			clash = true
		}
		seen[n] = true
	}
	if !clash {
		return []adr.AdrRenumbering{}, nil
	}

	// All of them, from above everything taken, in the order the lane wrote
	// them.
	next := 0
	for n := range taken {
		next = max(next, n)
	}
	next++
	type move struct {
		source, output, from, to, slug, content string
	}
	plan := make([]move, 0, len(added))
	for _, name := range added {
		m := adrName.FindStringSubmatch(name)
		to := fmt.Sprintf("%04d", next)
		next++
		source, err := git.CheckedTreePath(laneDir, filepath.Join(dir, name), "")
		if err != nil {
			return nil, err
		}
		output, err := git.CheckedTreePath(laneDir, filepath.Join(dir, to+"-"+m[2]+".md"), "")
		if err != nil {
			return nil, err
		}
		content, err := os.ReadFile(source)
		if err != nil {
			return nil, err
		}
		plan = append(plan, move{source: source, output: output, from: m[1], to: to, slug: m[2], content: string(content)})
	}
	// One pass over every four-digit number, through a map: replacing number
	// by number would chain (0001 -> 0002, then that 0002 -> 0003).
	mapping := map[string]string{}
	for _, p := range plan {
		mapping[p.from] = p.to
	}
	// A two-step rename: 0007 -> 0009 while 0008 -> 0010 must not overwrite.
	for _, p := range plan {
		path, err := git.CheckedTreePath(laneDir, p.source, "")
		if err != nil {
			return nil, err
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	for _, p := range plan {
		// Only the lane's own new records are rewritten, and only their
		// numbers in the padded form a record is referred to by.
		content := fourDigitWord.ReplaceAllStringFunc(p.content, func(n string) string {
			if to, ok := mapping[n]; ok {
				return to
			}
			return n
		})
		path, err := git.CheckedTreePath(laneDir, p.output, "")
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, []byte(content), 0o666); err != nil {
			return nil, err
		}
	}
	out := make([]adr.AdrRenumbering, len(plan))
	for i, p := range plan {
		out[i] = adr.AdrRenumbering{From: p.from + "-" + p.slug + ".md", To: p.to + "-" + p.slug + ".md"}
	}
	return out, nil
}

// rewriteAdrReferences runs after renumberAdrs: it rewrites references to
// the old numbers in every text file the lane added or modified since base
// — source comments, tests, docs.
//
// Only reference-shaped occurrences change (see adr.ApplyAdrRenumbering); a
// bare four-digit number in code is left alone. The renumbered records
// themselves are skipped: renumberAdrs already rewrote them, and a second
// pass would chain (0001 -> 0002, then that 0002 -> 0003). Files outside the
// lane's change set are never touched. Returns the paths rewritten, as git
// prints them.
func rewriteAdrReferences(laneDir, base string, renumbered []adr.AdrRenumbering) ([]string, error) {
	rewritten := []string{}
	if len(renumbered) == 0 {
		return rewritten, nil
	}
	adrDir := filepath.ToSlash(adr.Dir)
	records := map[string]bool{}
	for _, r := range renumbered {
		records[adrDir+"/"+r.From] = true
		records[adrDir+"/"+r.To] = true
	}
	rootReal, err := realpath(laneDir)
	if err != nil {
		return nil, err
	}
	changed, err := git.FilesChangedSince(laneDir, base)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(changed, func(i, j int) bool { return utf16Less(changed[i], changed[j]) })
	for _, rel := range changed {
		if records[rel] {
			continue
		}
		path := filepath.Join(laneDir, rel)
		content, skip, err := readLaneFile(rootReal, path)
		if err != nil {
			// The lane deleted it (or replaced a parent directory with a
			// file): nothing left to cite the old number. Anything else —
			// permissions, I/O — would leave a stale reference behind, so it
			// stops the landing.
			if isMissing(err) {
				continue
			}
			return nil, fmt.Errorf("rewriting ADR references: cannot read %s: %w", rel, err)
		}
		if skip {
			continue
		}
		// Binary: a NUL byte near the start, as git itself decides.
		if bytes.IndexByte(content[:min(len(content), 8000)], 0) >= 0 {
			continue
		}
		// Not UTF-8: rewriting would mangle the bytes around the reference.
		if !utf8.Valid(content) {
			continue
		}
		before := string(content)
		after := adr.ApplyAdrRenumbering(before, renumbered)
		if after != before {
			target, err := git.CheckedTreePath(laneDir, rel, "")
			if err == nil {
				err = os.WriteFile(target, []byte(after), 0o666)
			}
			if err != nil {
				return nil, fmt.Errorf("rewriting ADR references: cannot write %s: %w", rel, err)
			}
			rewritten = append(rewritten, rel)
		}
	}
	return rewritten, nil
}

// readLaneFile reads a changed file for rewriteAdrReferences. skip is set
// for anything that is not a regular file whose real location is inside the
// lane: lstat, not stat, so a symlink the lane added is never followed — the
// rewrite would land on its target, possibly outside the lane — and a parent
// directory that is itself a link is caught by the real path.
func readLaneFile(rootReal, path string) (content []byte, skip bool, err error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, true, nil
	}
	resolved, err := realpath(path)
	if err != nil {
		return nil, false, err
	}
	inside, err := filepath.Rel(rootReal, resolved)
	if err != nil || inside == "." || inside == "" || strings.HasPrefix(inside, "..") || filepath.IsAbs(inside) {
		return nil, true, nil
	}
	content, err = os.ReadFile(path)
	return content, false, err
}

// isMissing is a path that no longer exists, as opposed to one that could
// not be read: Node's ENOENT or ENOTDIR.
func isMissing(err error) bool {
	return notExist(err) || errors.Is(err, syscall.ENOTDIR)
}

// restoreTree puts back whatever a command left in the run worktree: tracked
// files it changed, and files it created that git does not ignore. Used
// after gates run there, so their output never rides into a bookkeeping
// commit. before is git.StatusLines(dir) taken before the command ran.
func restoreTree(dir string, before map[string]bool) error {
	entries, err := git.StatusEntries(dir, nil)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if before[git.FormatStatusLine(entry)] {
			continue
		}
		// Best effort; the next bookkeeping commit would show it.
		if git.InHead(dir, entry.Path) {
			_ = git.RestoreFromHead(dir, entry.Path)
		} else {
			_ = os.RemoveAll(filepath.Join(dir, entry.Path))
		}
	}
	return nil
}

// utf16Less is JavaScript's default sort order: by UTF-16 code unit.
func utf16Less(a, b string) bool {
	ua, ub := utf16.Encode([]rune(a)), utf16.Encode([]rune(b))
	for i := 0; i < len(ua) && i < len(ub); i++ {
		if ua[i] != ub[i] {
			return ua[i] < ub[i]
		}
	}
	return len(ua) < len(ub)
}
