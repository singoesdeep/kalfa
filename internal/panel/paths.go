package panel

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// paths.go is the port of src/panel/data/paths.ts: confining client-supplied
// paths to a root, and reading capped text.

// confine resolves a client-supplied relative path (/-separated) inside
// root, or returns false.
//
// Refused before touching the disk: an empty path, an absolute one (POSIX,
// drive letter or UNC), a backslash, a NUL, a colon (a drive or an NTFS
// stream), and any empty, . or .. segment. What is left must still be
// inside root after realpath on both sides — so a symlink or junction that
// points out of the root is refused too — and must be a regular file.
func confine(root, rel string) (string, bool) {
	if rel == "" || strings.HasPrefix(rel, "/") || filepath.IsAbs(rel) || strings.ContainsAny(rel, "\\\x00:") {
		return "", false
	}
	segments := strings.Split(rel, "/")
	for _, s := range segments {
		if s == "" || s == "." || s == ".." {
			return "", false
		}
	}
	realRoot, err := realpath(root)
	if err != nil {
		return "", false
	}
	real, err := realpath(filepath.Join(append([]string{root}, segments...)...))
	if err != nil || !inside(realRoot, real) {
		return "", false
	}
	info, err := os.Stat(real)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	return real, true
}

// confineExact is a writer-named file at its exact relative path, including
// every ancestor: confine, and no link anywhere on the way.
func confineExact(root, rel string) (string, bool) {
	file, ok := confine(root, rel)
	if !ok {
		return "", false
	}
	realRoot, err := realpath(root)
	if err != nil {
		return "", false
	}
	if file != filepath.Join(append([]string{realRoot}, strings.Split(rel, "/")...)...) {
		return "", false
	}
	return file, true
}

// inside reports whether path is strictly inside root: root itself is not
// inside root.
func inside(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		// On another volume: path.relative gives an absolute path.
		return false
	}
	sep := string(filepath.Separator)
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+sep) && !filepath.IsAbs(rel)
}

// notFound is the 404 every confined read answers with.
func notFound(what string) *HttpError {
	return &HttpError{Status: 404, Code: "not_found", Message: what}
}

// openFile opens a file the panel serves or reads a document from. It is a
// variable only so a test can see every path the panel opens, as the
// TypeScript tests spy on openSync and readFileSync (ADR 0276). Production
// code never reassigns it.
var openFile = os.Open

// TextFile is the first bytes of a file as text.
type TextFile struct {
	Text string `json:"text"`
	// Size is the file's full size in bytes.
	Size int64 `json:"size"`
	// Truncated is true when only the first limit bytes were read.
	Truncated bool `json:"truncated"`
}

// readTextCapped reads at most limit bytes of a file as UTF-8, decoded as
// Buffer.toString('utf8') decodes, so a cut inside a character becomes
// U+FFFD.
func readTextCapped(path string, limit int64) (TextFile, error) {
	info, err := os.Stat(path)
	if err != nil {
		return TextFile{}, err
	}
	size := info.Size()
	length := min(size, limit)
	buf := make([]byte, length)
	f, err := openFile(path)
	if err != nil {
		return TextFile{}, err
	}
	defer f.Close()
	read := int64(0)
	for read < length {
		n, err := f.ReadAt(buf[read:], read)
		read += int64(n)
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return TextFile{}, err
		}
		if n == 0 {
			break
		}
	}
	return TextFile{Text: decodeUTF8(buf[:read]), Size: size, Truncated: size > limit}, nil
}

// isDir is existsSync(path) && statSync(path).isDirectory(), links
// followed.
func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// posixRel is a path relative to root, /-separated whatever the platform.
func posixRel(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		rel = path
	}
	if rel == "." {
		rel = ""
	}
	return filepath.ToSlash(rel)
}

// decodeUTF8 is Buffer.toString('utf8'): b decoded with each maximal
// invalid subpart replaced by one U+FFFD, as V8 and the WHATWG decoder do.
// Each package that decodes keeps its own copy, as internal/agents,
// internal/gates and internal/notify do.
func decodeUTF8(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	out := make([]byte, 0, len(b)+8)
	for len(b) > 0 {
		r, size := utf8.DecodeRune(b)
		if r != utf8.RuneError || size > 1 {
			out = append(out, b[:size]...)
			b = b[size:]
			continue
		}
		skip := invalidPrefixLen(b)
		if skip == 0 {
			skip = 1
		}
		out = utf8.AppendRune(out, utf8.RuneError)
		b = b[skip:]
	}
	return string(out)
}

// invalidPrefixLen is the length of the maximal subpart of an ill-formed
// sequence at the start of b: the lead byte and the continuation bytes that
// could still have completed it.
func invalidPrefixLen(b []byte) int {
	lead := b[0]
	var n int
	switch {
	case lead >= 0xC2 && lead <= 0xDF:
		n = 2
	case lead >= 0xE0 && lead <= 0xEF:
		n = 3
	case lead >= 0xF0 && lead <= 0xF4:
		n = 4
	default:
		return 0
	}
	i := 1
	for i < n && i < len(b) {
		c := b[i]
		lo, hi := byte(0x80), byte(0xBF)
		if i == 1 {
			switch lead {
			case 0xE0:
				lo = 0xA0
			case 0xED:
				hi = 0x9F
			case 0xF0:
				lo = 0x90
			case 0xF4:
				hi = 0x8F
			}
		}
		if c < lo || c > hi {
			break
		}
		i++
	}
	return i
}
