package panel

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/state"
)

// auto.go is the port of src/panel/data/auto.ts: autopilot chains as the
// panel serves them.

// repo is Repo: the checkout and its state directory.
type repo struct {
	cwd      string
	stateDir string
}

// stateFile is a file under the state directory, at exactly that path:
// confineExact, so no link anywhere on the way.
func stateFile(r repo, parts ...string) (string, bool) {
	abs := filepath.Join(append([]string{r.cwd, r.stateDir}, parts...)...)
	return confineExact(r.cwd, posixRel(r.cwd, abs))
}

// panelChain is a chain checkpoint as read: the checked state, and the
// document as it is on disk, which is what GET /api/auto serves (ADR 0275).
type panelChain struct {
	state state.ChainState
	doc   *jsstr.Object
}

// chainState is the checkpoint of chain id: null when id is not a chain id
// or there is no confined checkpoint, a problem when it does not read.
func chainState(r repo, id string) Field[panelChain] {
	if !state.IsAutoRunId(id) {
		return Field[panelChain]{}
	}
	file, ok := stateFile(r, "auto", id+".json")
	if !ok {
		return Field[panelChain]{}
	}
	return attempt(func() (*panelChain, error) {
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		chain, err := state.ParseChainFile(data, file, id)
		if err != nil {
			return nil, err
		}
		parsed, err := jsstr.Parse(data)
		if err != nil {
			return nil, err
		}
		doc, ok := parsed.(*jsstr.Object)
		if !ok {
			// ParseChainFile accepts only an object.
			return nil, errors.New("invalid autopilot chain state at " + file)
		}
		return &panelChain{state: chain, doc: doc}, nil
	})
}

// autoDirEntries is the entries of <stateDir>/auto, only when it is a real
// directory inside the repository: none when it is missing, a link, or
// resolves elsewhere.
func autoDirEntries(r repo) ([]os.DirEntry, error) {
	root, err := realpath(r.cwd)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	dir := filepath.Join(root, r.stateDir, "auto")
	if !inside(root, dir) {
		return nil, nil
	}
	real, err := realpath(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if real != dir {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return entries, nil
}

// panelChains is every readable chain, newest first, and the first problem
// met among the rest.
func panelChains(r repo) ([]panelChain, *Problem) {
	entries, err := autoDirEntries(r)
	if err != nil {
		return nil, problem(err)
	}
	chains := []panelChain{}
	var first *Problem
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || !strings.HasSuffix(name, ".json") {
			continue
		}
		chain := chainState(r, strings.TrimSuffix(name, ".json"))
		if chain.IsProblem() {
			if first == nil {
				first = chain.Problem
			}
		} else if chain.Value != nil {
			chains = append(chains, *chain.Value)
		}
	}
	slices.SortStableFunc(chains, func(a, b panelChain) int { return state.NewestChainFirst(a.state, b.state) })
	return chains, first
}

// latestChain is the newest chain, without its round-zero plan snapshot.
// That snapshot is resume state: it can be a custom plan from outside the
// repository, and it stays on disk after the source plan is removed, so the
// panel does not serve it.
func latestChain(r repo) Field[jsstr.Object] {
	chains, first := panelChains(r)
	if len(chains) == 0 {
		if first != nil {
			return problemField[jsstr.Object](first)
		}
		return Field[jsstr.Object]{}
	}
	shown := jsstr.NewObject()
	doc := chains[0].doc
	for _, key := range doc.Keys() {
		if key == "plan" {
			continue
		}
		value, _ := doc.Get(key)
		shown.Set(key, value)
	}
	return fieldOf(shown)
}

func reportFile(r repo, id string) (string, bool) {
	return stateFile(r, "auto", id, "REPORT.md")
}

// autoReportAvailable is whether autoReport would serve this chain's
// report: a readable checkpoint and a confined REPORT.md.
func autoReportAvailable(r repo, id string) bool {
	chain := chainState(r, id)
	if chain.Value == nil {
		return false
	}
	_, ok := reportFile(r, id)
	return ok
}

// autoReport is GET /api/auto/:chainId/report.
func autoReport(r repo, id string) (TextFile, error) {
	chain := chainState(r, id)
	if chain.Value == nil {
		return TextFile{}, notFound("no such autopilot chain")
	}
	file, ok := reportFile(r, id)
	if !ok {
		return TextFile{}, notFound("no report for this autopilot chain")
	}
	return readTextCapped(file, DOC_LIMIT)
}

// autoEventIndex is the latest autopilot event of each chain in one
// journal, kept up to date by reading only what was appended since the last
// look (ADR 0084, ADR 0094). The overview polls every few seconds;
// rereading and describing the whole journal on each poll to find one event
// grows with the journal's history.
type autoEventIndex struct {
	tail *journal.Tail
	// file is the journal the tail is reading, so a journal replaced by
	// another file starts the index over.
	file os.FileInfo
	// seq is how many valid events the tail has read: the seq of the last
	// one.
	seq int
	// read is how many entries the tail has handed over since the index
	// started, valid or not: the parsing the index has done.
	read   int
	latest map[string]indexedEvent
}

type indexedEvent struct {
	seq   int
	entry journal.TailEntry
}

// autoEventIndexes is keyed by the journal's confined path. The lock is
// held for a whole lookup: concurrent overview requests share an index.
var autoEventIndexes = struct {
	sync.Mutex
	byPath map[string]*autoEventIndex
}{byPath: map[string]*autoEventIndex{}}

// journalIdentity is the journal's identity now. It is taken from an open
// handle, so on Windows the file id is read at once rather than later by
// path, when the path may name another file.
func journalIdentity(path string) (os.FileInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Stat()
}

func latestAutoEvent(path, chainID string) *DescribedEvent {
	autoEventIndexes.Lock()
	defer autoEventIndexes.Unlock()

	file, err := journalIdentity(path)
	if err != nil {
		// No journal (or none readable now): nothing to show, and nothing
		// to keep.
		delete(autoEventIndexes.byPath, path)
		return nil
	}
	index := autoEventIndexes.byPath[path]
	if index == nil || !os.SameFile(index.file, file) {
		index = &autoEventIndex{tail: journal.NewTail(path), file: file, latest: map[string]indexedEvent{}}
		autoEventIndexes.byPath[path] = index
	}
	read, err := index.tail.ReadDetailed()
	if err == nil {
		// Truncated, or rewritten in place (ADR 0094): what the index held
		// may be gone.
		if read.Reset {
			index.seq = 0
			clear(index.latest)
		}
		index.read += len(read.Entries)
		for _, entry := range read.Entries {
			if !isJournalEvent(entry.Value) {
				continue
			}
			index.seq++
			value := entry.Value.(map[string]any)
			kind, _ := value["type"].(string)
			// auto_recovered is a later invocation's judgement of the chain,
			// not something the chain did (ADR 0319).
			if id, ok := value["chainId"].(string); ok && strings.HasPrefix(kind, "auto_") && kind != "auto_recovered" {
				index.latest[id] = indexedEvent{seq: index.seq, entry: entry}
			}
		}
	}
	// A read that failed leaves the tail's offset where it was: serve what
	// is known, and the tail reads the rest next time.
	found, ok := index.latest[chainID]
	if !ok {
		return nil
	}
	e := described(found.seq, found.entry)
	return &e
}

// autopilotView is the overview's autopilot field.
type autopilotView struct {
	ChainID     string          `json:"chainId"`
	Round       int             `json:"round"`
	LatestEvent *DescribedEvent `json:"latestEvent"`
	HasReport   bool            `json:"hasReport"`
	// Crashed: unfinished, no recorded stop, and no live process holds it,
	// as `kalfa status` says (ADR 0318). Written only when true.
	Crashed bool `json:"crashed,omitempty"`
}

// autopilotForRun is the chain that ran runID as one of its rounds, with
// its latest autopilot event; nil when no chain did.
func autopilotForRun(r repo, runID string, isAlive func(pid int) bool) *autopilotView {
	chains, _ := panelChains(r)
	for _, chain := range chains {
		round := slices.IndexFunc(chain.state.Runs, func(run state.AutoRound) bool { return run.RunID == runID })
		if round < 0 {
			continue
		}
		var latest *DescribedEvent
		if journalFile, ok := stateFile(r, "journal.jsonl"); ok {
			latest = latestAutoEvent(journalFile, chain.state.ChainID)
		}
		_, hasReport := reportFile(r, chain.state.ChainID)
		crashed := state.ChainCondition(r.cwd, chain.state,
			state.HolderOptions{StateDir: r.stateDir, IsAlive: isAlive}) == state.ConditionCrashed
		return &autopilotView{ChainID: chain.state.ChainID, Round: round, LatestEvent: latest, HasReport: hasReport, Crashed: crashed}
	}
	return nil
}
