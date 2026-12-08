package git

import (
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// StatusEntry is one entry of `git status --porcelain`: the two-character
// status column, the path relative to the top of the tree, and for a rename
// or copy the path it came from. An empty OrigPath means absent.
type StatusEntry struct {
	Code     string
	Path     string
	OrigPath string
}

// StatusEntries is the working tree's status, parsed; empty means clean,
// untracked files included. optionalLocks pointing at false adds
// --no-optional-locks.
func StatusEntries(cwd string, optionalLocks *bool) ([]StatusEntry, error) {
	args := []string{"status", "--porcelain", "-z", "--untracked-files=all"}
	if optionalLocks != nil && !*optionalLocks {
		args = append([]string{"--no-optional-locks"}, args...)
	}
	out, err := runRaw(args, cwd)
	if err != nil {
		return nil, err
	}
	fields := strings.Split(out, "\x00")
	entries := []StatusEntry{}
	for i := 0; i < len(fields); i++ {
		field := fields[i]
		if jsstr.Len(field) < 4 {
			continue
		}
		entry := StatusEntry{Code: jsstr.Slice(field, 0, 2), Path: jsstr.SliceFrom(field, 3)}
		// A rename or copy is followed by its original path as a field of its own.
		if strings.ContainsAny(entry.Code, "RC") {
			i++
			if i < len(fields) && fields[i] != "" {
				entry.OrigPath = fields[i]
			}
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// unsafeInLine is UNSAFE_IN_LINE in git.ts: /[\x00-\x1f\x7f"\\]/.
func unsafeInLine(c byte) bool {
	return c <= 0x1f || c == 0x7f || c == '"' || c == '\\'
}

// quoteStatusPath is quoteStatusPath in git.ts (git.ts:127-159).
func quoteStatusPath(path string) string {
	unsafe := false
	for i := 0; i < len(path); i++ {
		if unsafeInLine(path[i]) {
			unsafe = true
			break
		}
	}
	if !unsafe && !strings.Contains(path, " ->") && !strings.Contains(path, "-> ") {
		return path
	}
	var b strings.Builder
	b.WriteByte('"')
	// Every unsafe character is ASCII, so a byte walk never splits one.
	for i := 0; i < len(path); i++ {
		c := path[i]
		if !unsafeInLine(c) {
			b.WriteByte(c)
			continue
		}
		switch c {
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		case '\r':
			b.WriteString(`\r`)
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		default:
			oct := strconv.FormatInt(int64(c), 8)
			b.WriteByte('\\')
			b.WriteString(strings.Repeat("0", 3-len(oct)))
			b.WriteString(oct)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// FormatStatusLine is an entry as one line: `XY path` or `XY orig -> path`.
func FormatStatusLine(entry StatusEntry) string {
	orig := ""
	if entry.OrigPath != "" {
		orig = quoteStatusPath(entry.OrigPath) + " -> "
	}
	return entry.Code + " " + orig + quoteStatusPath(entry.Path)
}

// StatusLines is the status as formatted lines; empty means clean.
func StatusLines(cwd string) ([]string, error) {
	entries, err := StatusEntries(cwd, nil)
	if err != nil {
		return nil, err
	}
	lines := make([]string, 0, len(entries))
	for _, e := range entries {
		lines = append(lines, FormatStatusLine(e))
	}
	return lines, nil
}

// IsClean reports whether the status is empty, untracked files included.
func IsClean(cwd string) (bool, error) {
	entries, err := StatusEntries(cwd, nil)
	if err != nil {
		return false, err
	}
	return len(entries) == 0, nil
}

// PendingFiles lists the files the working tree changes relative to HEAD,
// untracked included; for a rename, the new path.
func PendingFiles(cwd string) ([]string, error) {
	entries, err := StatusEntries(cwd, nil)
	if err != nil {
		return nil, err
	}
	files := make([]string, 0, len(entries))
	for _, e := range entries {
		files = append(files, e.Path)
	}
	return files, nil
}
