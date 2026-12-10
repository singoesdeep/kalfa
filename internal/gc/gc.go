// Package gc is `kalfa gc`: what finished runs left on disk, and its removal
// (QUEUE.md Q3). It ports src/gc/gc.ts.
//
// Planning reads and never writes. Applying removes only what the plan named,
// re-checking each path's containment immediately before it goes. Branches
// are never touched: `git worktree remove` leaves them, and nothing here
// calls `git branch`.
package gc

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/runner"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// GcPathKind is what a GcPath is: "worktree", "task-worktree" or
// "artifacts".
type GcPathKind string

const (
	KindWorktree     GcPathKind = "worktree"
	KindTaskWorktree GcPathKind = "task-worktree"
	KindArtifacts    GcPathKind = "artifacts"
)

// GcPath is one path a candidate would free.
type GcPath struct {
	Kind  GcPathKind `json:"kind"`
	Path  string     `json:"path"`
	Bytes int64      `json:"bytes"`
	// Set when the path stays: why.
	Skip string `json:"skip,omitempty"`
}

// GcCandidate is a finished run, or an ended queue, and its paths.
type GcCandidate struct {
	// The finished run whose paths these are; empty for an ended queue's
	// planning worktree.
	RunID string `json:"runId,omitempty"`
	// Set for an ended queue's leftover planning worktree (QUEUE.md Q3).
	QueueID    string   `json:"queueId,omitempty"`
	FinishedAt string   `json:"finishedAt"`
	Paths      []GcPath `json:"paths"`
}

// GcKept is a run gc keeps, and why.
type GcKept struct {
	RunID string `json:"runId"`
	Why   string `json:"why"`
}

// GcPlan is what PlanGc found.
type GcPlan struct {
	Cwd string `json:"cwd"`
	// Real paths of the worktree root and the state directory, when they
	// exist; lowercased on Windows.
	Roots      []string      `json:"roots"`
	Candidates []GcCandidate `json:"candidates"`
	Kept       []GcKept      `json:"kept"`
}

// GcResult is what ApplyGc did with one path.
type GcResult struct {
	RunID   string     `json:"runId,omitempty"`
	QueueID string     `json:"queueId,omitempty"`
	Kind    GcPathKind `json:"kind"`
	Path    string     `json:"path"`
	// `removed`, or `skipped: <why>`.
	Result string `json:"result"`
}

// GcTotals is what CollectGarbage removed.
type GcTotals struct {
	// Run and task worktrees removed.
	Worktrees int `json:"worktrees"`
	// Bytes the plan measured for every path that was removed.
	FreedBytes int64      `json:"freedBytes"`
	Results    []GcResult `json:"results"`
}

// Options are GcOptions.
type Options struct {
	// nil means 3.
	Keep *int
	// nil means no age limit.
	OlderThanDays *float64
	Artifacts     bool
	// The zero time means time.Now().
	Now time.Time
	// Runs a caller knows must stay, beyond those gc protects itself.
	ProtectedRunIDs map[string]bool
	// Injection seam for tests: is the lock's pid alive. nil means
	// state.IsProcessAlive.
	IsAlive func(pid int) bool
}

// The skip reasons a test or a caller may compare against.
const (
	OUTSIDE_ROOTS   = "resolves outside the worktree root and state directory"
	UNCOMMITTED     = "uncommitted changes"
	NOT_QUEUE_OWNED = "not a planning worktree its queue created"
	THROUGH_LINK    = "reached through a link"
)

// queueOwnerFile is the marker a queue writes into a planning worktree's git
// admin dir (ADR 0132).
const queueOwnerFile = "kalfa-queue-owner"

const dayMs = 24 * 60 * 60 * 1000

// PlanGc finds what finished runs left on disk. It writes nothing.
//
// Protection is fail-closed: an unreadable current state, chain file, run
// lock or queue file is returned as an error before anything is chosen (ADR
// 0138); a malformed run lock is a *state.MalformedLockError.
func PlanGc(cwd string, isolation config.Isolation, opts Options) (GcPlan, error) {
	repo, err := filepath.Abs(cwd)
	if err != nil {
		return GcPlan{}, err
	}
	keep := 3
	if opts.Keep != nil {
		keep = *opts.Keep
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	isAlive := opts.IsAlive
	if isAlive == nil {
		isAlive = state.IsProcessAlive
	}

	current, err := state.ReadRunRecord(repo, state.StateDir)
	if err != nil {
		return GcPlan{}, err
	}
	chains, err := state.ReadChains(repo, state.StateDir)
	if err != nil {
		return GcPlan{}, err
	}
	lock, err := state.ReadLockStrict(repo, state.StateDir)
	if err != nil {
		return GcPlan{}, err
	}
	liveLockRun, hasLiveLock := "", false
	if lock != nil && isAlive(lock.Pid) {
		liveLockRun, hasLiveLock = lock.RunID, true
	}
	chainOf := map[string]string{}
	for _, chain := range chains {
		if chain.EndReason != nil {
			continue
		}
		for _, round := range chain.Runs {
			chainOf[round.RunID] = chain.ChainID
		}
	}
	// Every run of an unfinished queue stays, its finished goals' chains
	// included: later goals stack on their branches and the queue's report
	// reads them. An unreadable queue file fails, like a chain file.
	queues, err := state.ReadQueues(repo)
	if err != nil {
		return GcPlan{}, err
	}
	queueOf := map[string]string{}
	for _, queue := range queues {
		if queue.EndReason != nil {
			continue
		}
		chainIDs := map[string]bool{}
		if queue.InitialPlan != nil {
			chainIDs[queue.InitialPlan.ChainID] = true
		}
		if queue.Current != nil && queue.Current.ChainID != nil && *queue.Current.ChainID != "" {
			chainIDs[*queue.Current.ChainID] = true
		}
		for _, goal := range queue.Goals {
			if goal.ChainID != nil && *goal.ChainID != "" {
				chainIDs[*goal.ChainID] = true
			}
		}
		for _, chain := range chains {
			if !chainIDs[chain.ChainID] {
				continue
			}
			for _, round := range chain.Runs {
				if _, ok := queueOf[round.RunID]; !ok {
					queueOf[round.RunID] = queue.QueueID
				}
			}
		}
	}

	kept := []GcKept{}
	// records keeps insertion order, as a Map does.
	var order []string
	records := map[string]*state.RunRecord{}
	if current != nil {
		records[current.RunID] = current
		order = append(order, current.RunID)
	}
	archived, err := archivedRunIDs(repo)
	if err != nil {
		return GcPlan{}, err
	}
	for _, runID := range archived {
		if _, ok := records[runID]; ok {
			continue
		}
		loaded, err := state.ReadStateFile(filepath.Join(repo, state.StateDir, "runs", runID, "state.json"))
		if err != nil {
			kept = append(kept, GcKept{RunID: runID, Why: "state unreadable: " + err.Error()})
			continue
		}
		if loaded == nil {
			continue
		}
		record := loaded.Record
		if record.RunID == runID {
			records[runID] = &record
			order = append(order, runID)
		} else {
			kept = append(kept, GcKept{RunID: runID, Why: "state names run " + record.RunID})
		}
	}

	var finished []*state.RunRecord
	for _, runID := range order {
		record := records[runID]
		if record.FinishedAt == nil {
			kept = append(kept, GcKept{RunID: record.RunID, Why: "not finished"})
		} else {
			finished = append(finished, record)
		}
	}
	// TODO(port): ADR 0221 — the tie-break is a byte comparison, not localeCompare.
	sort.SliceStable(finished, func(i, j int) bool {
		a, b := finished[i], finished[j]
		ta, tb := finishedTime(a), finishedTime(b)
		if ta != tb {
			return ta > tb
		}
		return a.RunID > b.RunID
	})

	var cutoff float64
	hasCutoff := opts.OlderThanDays != nil
	if hasCutoff {
		cutoff = float64(now.UnixMilli()) - *opts.OlderThanDays*dayMs
	}
	root := runner.WorktreeRoot(repo, isolation)
	roots := existingRealPaths([]string{root, filepath.Join(repo, state.StateDir)})
	registered, err := registeredWorktrees(repo)
	if err != nil {
		return GcPlan{}, err
	}
	candidates := []GcCandidate{}

	for index, record := range finished {
		runID := record.RunID
		why := ""
		switch {
		case current != nil && runID == current.RunID:
			why = "current run"
		case hasLiveLock && runID == liveLockRun:
			why = "held by a live lock"
		case hasKey(chainOf, runID):
			why = "in unfinished chain " + chainOf[runID]
		case hasKey(queueOf, runID):
			why = "in unfinished queue " + queueOf[runID]
		case opts.ProtectedRunIDs[runID]:
			why = "protected"
		case index < keep:
			why = "among the newest " + strconv.Itoa(keep) + " finished runs"
		case hasCutoff && !(finishedTime(record) < cutoff):
			why = "finished within " + validation.FormatNumber(*opts.OlderThanDays) + " days"
		}
		if why != "" {
			kept = append(kept, GcKept{RunID: runID, Why: why})
			continue
		}
		paths, err := runPaths(repo, isolation, record, roots, registered, opts.Artifacts)
		if err != nil {
			return GcPlan{}, err
		}
		candidates = append(candidates, GcCandidate{RunID: runID, FinishedAt: *record.FinishedAt, Paths: paths})
	}

	// Planning worktrees (`<root>/<queueId>-<goalId>-plan`) stay while their
	// queue is unfinished; once it has ended, any left behind are candidates,
	// whatever keep and the age limit say: they belong to no run.
	for _, queue := range queues {
		if queue.EndReason == nil {
			continue
		}
		paths := []GcPath{}
		for _, goal := range queue.Goals {
			path := filepath.Join(root, queue.QueueID+"-"+goal.ID+"-plan")
			info, err := lstat(path)
			if err != nil {
				return GcPlan{}, err
			}
			if info == nil {
				continue
			}
			entry, err := describe(KindWorktree, path, roots, registered)
			if err != nil {
				return GcPlan{}, err
			}
			// ADRs 0131/0132: only a worktree the queue proved it created is removed.
			if entry.Skip == "" && !ownedPlanWorktree(path, queue.QueueID, registered) {
				entry.Skip = NOT_QUEUE_OWNED
			}
			paths = append(paths, entry)
		}
		if len(paths) > 0 {
			finishedAt := queue.StartedAt
			if queue.FinishedAt != nil {
				finishedAt = *queue.FinishedAt
			}
			candidates = append(candidates, GcCandidate{QueueID: queue.QueueID, FinishedAt: finishedAt, Paths: paths})
		}
	}

	return GcPlan{Cwd: repo, Roots: roots, Candidates: candidates, Kept: kept}, nil
}

func hasKey(m map[string]string, k string) bool {
	_, ok := m[k]
	return ok
}

// ApplyGc removes what plan names, re-checking each path's containment and
// links immediately before it goes.
func ApplyGc(plan GcPlan) []GcResult {
	results := []GcResult{}
	touched := false
	for _, candidate := range plan.Candidates {
		var tasksRoots []string
		seen := map[string]bool{}
		for _, entry := range candidate.Paths {
			result := func(r string) {
				results = append(results, GcResult{
					RunID: candidate.RunID, QueueID: candidate.QueueID,
					Kind: entry.Kind, Path: entry.Path, Result: r,
				})
			}
			if entry.Skip != "" {
				result("skipped: " + entry.Skip)
				continue
			}
			info, err := lstat(entry.Path)
			if err != nil {
				// TODO(port): ADR 0221 — the TypeScript throws out of applyGc here.
				result("skipped: " + failure(err))
				continue
			}
			if info == nil {
				result("skipped: already gone")
				continue
			}
			// Checked again: the plan may be old, and a link may have appeared.
			if !strictlyInsideRoots(plan.Roots, entry.Path) {
				result("skipped: " + OUTSIDE_ROOTS)
				continue
			}
			if !reachedWithoutLinks(plan.Roots, entry.Path) {
				result("skipped: " + THROUGH_LINK)
				continue
			}
			if r, removed := removeEntry(plan.Cwd, candidate, entry); !removed {
				result(r)
				continue
			}
			touched = true
			result("removed")
			if entry.Kind == KindTaskWorktree {
				dir := filepath.Dir(absPath(entry.Path))
				if !seen[dir] {
					seen[dir] = true
					tasksRoots = append(tasksRoots, dir)
				}
			}
		}
		for _, dir := range tasksRoots {
			// Only when empty: anything left in it stays. Not empty, or
			// already gone, is fine.
			rmdir(dir)
		}
	}
	if touched {
		// Metadata only; the next prune catches up.
		_ = git.PruneWorktrees(plan.Cwd)
	}
	return results
}

// removeEntry removes one path that passed its checks. It returns the
// result text and false when the path stays.
func removeEntry(cwd string, candidate GcCandidate, entry GcPath) (string, bool) {
	registeredNow := false
	if entry.Kind != KindArtifacts {
		registered, err := registeredWorktrees(cwd)
		if err != nil {
			return "skipped: " + failure(err), false
		}
		registeredNow = isRegistered(registered, entry.Path)
	}
	// A planning worktree goes only through git, never by a recursive delete (ADR 0131).
	if candidate.QueueID != "" && !registeredNow {
		return "skipped: " + NOT_QUEUE_OWNED, false
	}
	if registeredNow {
		if entry.Kind == KindWorktree {
			d, err := dirty(entry.Path, true)
			if err != nil {
				return "skipped: " + failure(err), false
			}
			if d {
				return "skipped: " + UNCOMMITTED, false
			}
		}
		if err := forceRemoveWorktree(cwd, entry.Path); err != nil {
			return "skipped: " + failure(err), false
		}
		return "", true
	}
	if err := removeAll(entry.Path); err != nil {
		return "skipped: " + failure(err), false
	}
	return "", true
}

// Defaults is gcDefaults: isolation.gc as the options it supplies defaults
// for. Only Keep, OlderThanDays and Artifacts are set.
func Defaults(gc *config.GC) Options {
	var opts Options
	if gc == nil {
		return opts
	}
	if gc.Keep != nil {
		keep := *gc.Keep
		opts.Keep = &keep
	}
	if gc.OlderThanDays != nil {
		days := *gc.OlderThanDays
		opts.OlderThanDays = &days
	}
	if gc.Artifacts != nil {
		opts.Artifacts = *gc.Artifacts
	}
	return opts
}

type resultKey struct {
	runID, queueID string
	kind           GcPathKind
	path           string
}

// CollectGarbage plans and applies in one step, as `kalfa gc --yes` does,
// with the totals of what went.
func CollectGarbage(cwd string, isolation config.Isolation, opts Options) (GcTotals, error) {
	plan, err := PlanGc(cwd, isolation, opts)
	if err != nil {
		return GcTotals{}, err
	}
	results := ApplyGc(plan)
	sizes := map[resultKey]int64{}
	for _, c := range plan.Candidates {
		for _, p := range c.Paths {
			sizes[resultKey{c.RunID, c.QueueID, p.Kind, p.Path}] = p.Bytes
		}
	}
	totals := GcTotals{Results: results}
	for _, r := range results {
		if r.Result != "removed" {
			continue
		}
		if r.Kind != KindArtifacts {
			totals.Worktrees++
		}
		totals.FreedBytes += sizes[resultKey{r.RunID, r.QueueID, r.Kind, r.Path}]
	}
	return totals, nil
}

// PathBytes is the bytes under path, by lstat: links are counted as
// themselves and never followed.
//
// TODO(port): ADR 0221 — a path that cannot be lstat'ed counts as 0 bytes
// here; the TypeScript throws.
func PathBytes(path string) int64 {
	n, _ := pathBytes(path)
	return n
}

// pathBytes is pathBytes in gc.ts, with the lstat errors the TypeScript
// throws returned, so PlanGc still fails on them.
func pathBytes(path string) (int64, error) {
	info, err := lstat(path)
	if err != nil || info == nil {
		return 0, err
	}
	if !info.IsDir() || git.IsLink(info) {
		return info.Size(), nil
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return 0, nil
	}
	var total int64
	for _, e := range entries {
		n, err := pathBytes(filepath.Join(path, e.Name()))
		if err != nil {
			return 0, err
		}
		total += n
	}
	return total, nil
}

// FormatBytes is `1.2 GB`, `340.0 MB`, `12 B`.
func FormatBytes(bytes int64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	value := float64(bytes)
	unit := 0
	for value >= 1024 && unit < len(units)-1 {
		value /= 1024
		unit++
	}
	if unit == 0 {
		return validation.FormatNumber(value) + " B"
	}
	return jsstr.ToFixed(value, 1) + " " + units[unit]
}

func runPaths(repo string, isolation config.Isolation, record *state.RunRecord, roots, registered []string, artifacts bool) ([]GcPath, error) {
	paths := []GcPath{}
	recIsolation := ""
	if record.Isolation != nil {
		recIsolation = *record.Isolation
	}
	if recIsolation != "none" && (recIsolation == "worktree" || record.Worktree != nil) {
		worktree := runner.WorktreePathFor(repo, isolation, record.RunID)
		if record.Worktree != nil {
			worktree = *record.Worktree
		}
		worktree = absPath(worktree)
		// Task worktrees first: they sit beside the run worktree and go even
		// when it stays.
		tasksRoot := runner.TasksRootFor(worktree)
		info, err := lstat(tasksRoot)
		if err != nil {
			return nil, err
		}
		if info != nil && info.IsDir() && !git.IsLink(info) {
			names, err := readdirNames(tasksRoot)
			if err != nil {
				return nil, err
			}
			for _, name := range names {
				entry, err := describe(KindTaskWorktree, filepath.Join(tasksRoot, name), roots, registered)
				if err != nil {
					return nil, err
				}
				paths = append(paths, entry)
			}
		}
		info, err = lstat(worktree)
		if err != nil {
			return nil, err
		}
		if info != nil {
			entry, err := describe(KindWorktree, worktree, roots, registered)
			if err != nil {
				return nil, err
			}
			paths = append(paths, entry)
		}
	}
	if artifacts {
		dir := filepath.Join(repo, state.StateDir, "runs", record.RunID, "artifacts")
		info, err := lstat(dir)
		if err != nil {
			return nil, err
		}
		if info != nil {
			entry, err := describe(KindArtifacts, dir, roots, registered)
			if err != nil {
				return nil, err
			}
			paths = append(paths, entry)
		}
	}
	return paths, nil
}

// readdirNames is readdirSync(dir).sort(): every name, in UTF-16 code unit
// order.
func readdirNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	sort.SliceStable(names, func(i, j int) bool { return utf16Less(names[i], names[j]) })
	return names, nil
}

func utf16Less(a, b string) bool {
	ua, ub := utf16.Encode([]rune(a)), utf16.Encode([]rune(b))
	for i := 0; i < len(ua) && i < len(ub); i++ {
		if ua[i] != ub[i] {
			return ua[i] < ub[i]
		}
	}
	return len(ua) < len(ub)
}

// describe checks one path in order: containment first, and only then
// anything that looks inside it (git status, the size walk), so nothing is
// read through a link that leads elsewhere.
func describe(kind GcPathKind, path string, roots, registered []string) (GcPath, error) {
	if !strictlyInsideRoots(roots, path) {
		return GcPath{Kind: kind, Path: path, Skip: OUTSIDE_ROOTS}, nil
	}
	if !reachedWithoutLinks(roots, path) {
		return GcPath{Kind: kind, Path: path, Skip: THROUGH_LINK}, nil
	}
	skip := ""
	if kind == KindWorktree && isRegistered(registered, path) {
		// Planning writes nothing: no index refresh in the worktree.
		d, err := dirty(path, false)
		if err != nil {
			skip = "cannot read git status: " + failure(err)
		} else if d {
			skip = UNCOMMITTED
		}
	}
	n, err := pathBytes(path)
	if err != nil {
		return GcPath{}, err
	}
	return GcPath{Kind: kind, Path: path, Bytes: n, Skip: skip}, nil
}

// ownedPlanWorktree reports whether path is a planning worktree that queue
// queueID created: git must list it, and its admin dir must hold the
// queue's owner token, `<queueId>-<uuid>`. Called only after path was found
// inside the roots.
func ownedPlanWorktree(path, queueID string, registered []string) bool {
	if !isRegistered(registered, path) {
		return false
	}
	gitDir, err := git.AbsoluteGitDir(path)
	if err != nil {
		return false
	}
	data, err := os.ReadFile(filepath.Join(gitDir, queueOwnerFile))
	if err != nil {
		return false
	}
	token := jsstr.Trim(strings.ToValidUTF8(string(data), "�"))
	return strings.HasPrefix(token, queueID+"-") && jsstr.Len(token) > jsstr.Len(queueID)+1
}

func dirty(path string, optionalLocks bool) (bool, error) {
	entries, err := git.StatusEntries(path, &optionalLocks)
	if err != nil {
		return false, err
	}
	return len(entries) > 0, nil
}

// isoDate is the ECMAScript date time string format that Date.parse reads.
var isoDate = regexp.MustCompile(`^([+-]\d{6}|\d{4})(?:-(\d{2})(?:-(\d{2}))?)?(?:[Tt](\d{2}):(\d{2})(?::(\d{2})(?:\.(\d+))?)?([Zz]|[+-]\d{2}:\d{2})?)?$`)

// finishedTime is Date.parse(finishedAt) in milliseconds, 0 when it does
// not parse.
//
// TODO(port): ADR 0221 — only the ISO format is read; V8's fallback formats
// count as 0.
func finishedTime(record *state.RunRecord) float64 {
	if record.FinishedAt == nil {
		return 0
	}
	m := isoDate.FindStringSubmatch(*record.FinishedAt)
	if m == nil {
		return 0
	}
	num := func(s string, def int) int {
		if s == "" {
			return def
		}
		n, _ := strconv.Atoi(s)
		return n
	}
	year := num(m[1], 0)
	if m[1] == "-000000" {
		return 0
	}
	month, day := num(m[2], 1), num(m[3], 1)
	hour, minute, second := num(m[4], 0), num(m[5], 0), num(m[6], 0)
	milli := 0
	if m[7] != "" {
		milli, _ = strconv.Atoi((m[7] + "00")[:3])
	}
	if month < 1 || month > 12 || day < 1 || day > 31 || hour > 24 || minute > 59 || second > 59 {
		return 0
	}
	if hour == 24 && (minute != 0 || second != 0 || milli != 0) {
		return 0
	}
	loc := time.UTC
	zone := m[8]
	if m[4] != "" && zone == "" {
		// A date-time without an offset is local time; a date alone is UTC.
		loc = time.Local
	}
	t := time.Date(year, time.Month(month), day, hour, minute, second, milli*int(time.Millisecond), loc)
	ms := t.UnixMilli()
	if zone != "" && zone != "Z" && zone != "z" {
		offH, _ := strconv.Atoi(zone[1:3])
		offM, _ := strconv.Atoi(zone[4:6])
		if offH > 23 || offM > 59 {
			return 0
		}
		off := int64(offH*60+offM) * 60 * 1000
		if zone[0] == '-' {
			ms += off
		} else {
			ms -= off
		}
	}
	return float64(ms)
}

// archivedRunIDs is every directory under `.kalfa/runs`; none when it does
// not exist.
func archivedRunIDs(repo string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(repo, state.StateDir, "runs"))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return []string{}, nil
		}
		return nil, err
	}
	ids := []string{}
	for _, e := range entries {
		// A Dirent for a link or junction is not a directory, as in Node.
		if e.IsDir() && e.Type()&(fs.ModeSymlink|fs.ModeIrregular) == 0 {
			ids = append(ids, e.Name())
		}
	}
	return ids, nil
}

// lstat is lstatSync(path, { throwIfNoEntry: false }): nil, nil when the
// path or one of its parents does not exist (ENOENT, ENOTDIR).
func lstat(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err == nil {
		return info, nil
	}
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil, nil
	}
	return nil, err
}

// absPath is path.resolve(path).
func absPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	return abs
}

// real is a real path compared the way the filesystem does:
// case-insensitively on Windows.
func real(path string) (string, error) {
	r, err := runner.RealPath(path)
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "windows" {
		return strings.ToLower(r), nil
	}
	return r, nil
}

func existingRealPaths(paths []string) []string {
	out := []string{}
	for _, p := range paths {
		// A root that does not exist holds nothing to remove.
		if r, err := real(p); err == nil {
			out = append(out, r)
		}
	}
	return out
}

// strictlyInsideRoots reports whether path, after resolving every link, is
// strictly inside one of roots (never a root itself).
func strictlyInsideRoots(roots []string, path string) bool {
	target, err := real(path)
	if err != nil {
		// Dangling link or unreadable: its destination is unknown.
		return false
	}
	sep := string(filepath.Separator)
	for _, root := range roots {
		rel, err := filepath.Rel(root, target)
		if err != nil {
			// Node's relative() returns the absolute target here: isAbsolute.
			continue
		}
		if rel == "." {
			rel = ""
		}
		if rel != "" && rel != ".." && !strings.HasPrefix(rel, ".."+sep) && !filepath.IsAbs(rel) {
			return true
		}
	}
	return false
}

// reachedWithoutLinks reports whether path is reached from its root without
// passing through a link or junction. Containment alone would let
// `<root>/<a>` lead to `<root>/<b>`, another run's worktree, and gc would
// hand that to `git worktree remove --force`.
//
// It walks up from path: every component below the root must not be a link.
// The root itself may be one (a configured isolation.dir can be), unless
// the link sits inside a root, as a link from `<root>/x` back to `<root>`
// does.
func reachedWithoutLinks(roots []string, path string) bool {
	start := absPath(path)
	cur := start
	for {
		target, err := real(cur)
		if err != nil {
			return false
		}
		info, err := os.Lstat(cur)
		if err != nil {
			return false
		}
		isLink := git.IsLink(info)
		if cur != start && contains(roots, target) {
			if !isLink {
				return true
			}
			parent, err := real(filepath.Dir(cur))
			if err != nil {
				return false
			}
			for _, root := range roots {
				if parent == root || strictlyInsideRoots([]string{root}, parent) {
					return false
				}
			}
			return true
		}
		if isLink {
			return false
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func registeredWorktrees(repo string) ([]string, error) {
	entries, err := git.WorktreeList(repo)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, entry := range entries {
		// A registered worktree whose directory is gone: prune's business.
		if r, err := real(entry.Path); err == nil {
			out = append(out, r)
		}
	}
	return out, nil
}

func isRegistered(registered []string, path string) bool {
	r, err := real(path)
	if err != nil {
		return false
	}
	return contains(registered, r)
}

// execError is a failed execFileSync: Node's message and the child's stderr.
type execError struct {
	message string
	stderr  string
}

func (e *execError) Error() string { return e.message }

// forceRemoveWorktree is `git -c core.longpaths=true worktree remove --force
// <path>`, with --force once so a locked worktree stays (ADR 0139).
func forceRemoveWorktree(cwd, path string) error {
	args := []string{"-c", "core.longpaths=true", "worktree", "remove", "--force", path}
	cmd := exec.Command("git", args...)
	cmd.Dir = cwd
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		message := "Command failed: git " + strings.Join(args, " ")
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			message = err.Error()
		} else if stderr.Len() > 0 {
			message += "\n" + stderr.String()
		}
		return &execError{message: message, stderr: stderr.String()}
	}
	return nil
}

// removeAll is rmSync(path, { recursive: true, force: true, maxRetries: 3 }):
// a busy or locked entry is retried up to three times, waiting 100 ms longer
// each time.
func removeAll(path string) error {
	var err error
	for attempt := 0; attempt <= 3; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 100 * time.Millisecond)
		}
		if err = os.RemoveAll(path); err == nil {
			return nil
		}
	}
	return err
}

// rmdir is rmdirSync(dir) with its error ignored: it removes dir only when
// it is an empty directory.
func rmdir(dir string) {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || git.IsLink(info) {
		return
	}
	_ = os.Remove(dir)
}

// failure is the first line of a failed command's stderr, or of the error's
// message.
func failure(err error) string {
	text := ""
	var e *execError
	if errors.As(err, &e) {
		text = jsstr.Trim(e.stderr)
	}
	if text == "" {
		text = err.Error()
	}
	first, _, _ := strings.Cut(text, "\n")
	return first
}
