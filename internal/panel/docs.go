package panel

import (
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/singoesdeep/kalfa/internal/adr"
	"github.com/singoesdeep/kalfa/internal/followup"
	"github.com/singoesdeep/kalfa/internal/state"
)

// docs.go is the port of src/panel/data/docs.ts: the operator documents the
// panel may serve, and nothing else.
//
// The list is the allow-list: GET /api/docs/file looks the request up in it
// by {root, path} and refuses anything it does not find, so the route can
// never become a way to read arbitrary repository files.

// DocRoot is which directory a document is relative to: "repo" or
// "worktree".
type DocRoot string

// DocKind is what a document is: adr, spec, prd, review, tasks or blocked.
type DocKind string

// DocEntry is one listed document. Its keys are in the order the TypeScript
// spreads them: the entry, then its size.
type DocEntry struct {
	Root DocRoot `json:"root"`
	// Path is relative to the root, /-separated.
	Path string  `json:"path"`
	Kind DocKind `json:"kind"`
	// Number, Title and Status are set for ADRs only.
	Number *int    `json:"number,omitempty"`
	Title  *string `json:"title,omitempty"`
	Status *string `json:"status,omitempty"`
	Size   int64   `json:"size"`
}

// DOC_LIMIT is how much of a document is served: documents are operator
// prose; anything past this is cut and flagged.
const DOC_LIMIT = 2 * 1024 * 1024

var (
	adrPosix    = filepath.ToSlash(adr.Dir)
	reviewPosix = filepath.ToSlash(followup.ReviewDir)
)

// locate is confineExact: a document is listed only when it is a regular
// file at exactly the path it is listed under. A symlink is refused even
// when it points inside the root: docs/review/x.md -> ../../.env would
// otherwise serve .env.
func locate(base, rel string) (string, bool) {
	return confineExact(base, rel)
}

func addDoc(out []DocEntry, base string, entry DocEntry) []DocEntry {
	file, ok := locate(base, entry.Path)
	if !ok {
		return out
	}
	info, err := os.Stat(file)
	if err != nil {
		// Gone since it was located: not listed.
		return out
	}
	entry.Size = info.Size()
	return append(out, entry)
}

// readDocText reads a located document whole, as readFileSync(file, 'utf8').
func readDocText(file string) (string, error) {
	f, err := openFile(file)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return "", err
	}
	return decodeUTF8(data), nil
}

// approvedAdrs is the numbered records in <base>/docs/adr/, each read only
// after locate approved its path — never through a link. A docs/adr that is
// missing, a file, or unreadable has no records.
func approvedAdrs(base string) []adr.AdrEntry {
	entries, err := os.ReadDir(filepath.Join(base, adr.Dir))
	if err != nil {
		return nil
	}
	found := []adr.AdrEntry{}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() {
			continue
		}
		if _, ok := adr.ParseAdr(name, ""); !ok {
			continue
		}
		file, ok := locate(base, adrPosix+"/"+name)
		if !ok {
			continue
		}
		text, err := readDocText(file)
		if err != nil {
			// Gone or unreadable since it was located: not listed.
			continue
		}
		if parsed, ok := adr.ParseAdr(name, text); ok {
			found = append(found, parsed)
		}
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].Number < found[j].Number })
	return found
}

func addAdrs(out []DocEntry, base string, root DocRoot) []DocEntry {
	for _, record := range approvedAdrs(base) {
		number, title, status := record.Number, record.Title, record.Status
		out = addDoc(out, base, DocEntry{
			Root:   root,
			Path:   adrPosix + "/" + record.File,
			Kind:   "adr",
			Number: &number,
			Title:  &title,
			Status: &status,
		})
	}
	return out
}

// docRoots is the directory each root names, for the current run.
func docRoots(cwd string, run Field[state.RunRecord]) map[DocRoot]string {
	roots := map[DocRoot]string{"repo": cwd}
	if run.Value != nil && run.Value.Worktree != nil && *run.Value.Worktree != "" && isDir(*run.Value.Worktree) {
		roots["worktree"] = *run.Value.Worktree
	}
	return roots
}

// listDocs is every document the panel serves. An error is where
// readdirSync throws on the review directory.
func listDocs(cwd string, run Field[state.RunRecord]) ([]DocEntry, error) {
	out := []DocEntry{}
	roots := docRoots(cwd, run)

	out = addAdrs(out, cwd, "repo")
	out = addDoc(out, cwd, DocEntry{Root: "repo", Path: "docs/SPEC.md", Kind: "spec"})
	out = addDoc(out, cwd, DocEntry{Root: "repo", Path: "docs/PRD.md", Kind: "prd"})
	reviews := filepath.Join(cwd, followup.ReviewDir)
	if isDir(reviews) {
		entries, err := os.ReadDir(reviews)
		if err != nil {
			return nil, err
		}
		names := []string{}
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".md") {
				names = append(names, entry.Name())
			}
		}
		sort.Strings(names)
		for _, name := range names {
			out = addDoc(out, cwd, DocEntry{Root: "repo", Path: reviewPosix + "/" + name, Kind: "review"})
		}
	}

	// A worktree run keeps its bookkeeping in the worktree; a run made in
	// the checkout itself (isolation: none) keeps it here.
	worktree, hasWorktree := roots["worktree"]
	var base string
	var root DocRoot
	switch {
	case hasWorktree:
		base, root = worktree, "worktree"
	case run.Value != nil && (run.Value.Worktree == nil || *run.Value.Worktree == ""):
		base, root = cwd, "repo"
	}
	if base != "" {
		out = addDoc(out, base, DocEntry{Root: root, Path: "TASKS.md", Kind: "tasks"})
		out = addDoc(out, base, DocEntry{Root: root, Path: "BLOCKED.md", Kind: "blocked"})
	}
	if hasWorktree {
		out = addAdrs(out, worktree, "worktree")
	}
	return out, nil
}

// DocBody is one document as text.
type DocBody struct {
	Root DocRoot `json:"root"`
	Path string  `json:"path"`
	Kind DocKind `json:"kind"`
	TextFile
}

// readDoc is one listed document; 404 for anything listDocs would not
// list. An absent root or path is the empty string, which no entry has.
func readDoc(cwd string, run Field[state.RunRecord], root, path string) (DocBody, error) {
	docs, err := listDocs(cwd, run)
	if err != nil {
		return DocBody{}, err
	}
	missing := notFound("no such document — only the documents GET /api/docs lists are served")
	for _, entry := range docs {
		if string(entry.Root) != root || entry.Path != path {
			continue
		}
		base, ok := docRoots(cwd, run)[entry.Root]
		if !ok {
			return DocBody{}, missing
		}
		file, ok := locate(base, entry.Path)
		if !ok {
			return DocBody{}, missing
		}
		text, err := readTextCapped(file, DOC_LIMIT)
		if err != nil {
			return DocBody{}, err
		}
		return DocBody{Root: entry.Root, Path: entry.Path, Kind: entry.Kind, TextFile: text}, nil
	}
	return DocBody{}, missing
}
