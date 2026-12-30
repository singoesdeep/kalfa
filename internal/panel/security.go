package panel

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The panel's defences. A server that can start commands on this machine is
// a remote-code-execution hole unless every one of these holds; see
// docs/PANEL.md, P1 "Security".

// LOOPBACK is the only address the panel ever listens on. There is no option
// to change it.
const LOOPBACK = "127.0.0.1"

// SECURITY_HEADERS are the headers every response carries, whatever its
// status. The name is the TypeScript's, kept so the port can be grepped.
// blob: is for the images a task made, which the page fetches with its token
// and then shows (ADR 0351).
var SECURITY_HEADERS = map[string]string{
	"Content-Security-Policy": "default-src 'self'; img-src 'self' blob:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'",
	"X-Content-Type-Options":  "nosniff",
	"Referrer-Policy":         "no-referrer",
}

// CreateToken is a per-launch token: 256 bits from the system CSPRNG,
// base64url without padding (43 characters), as randomBytes(32)
// .toString('base64url').
func CreateToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand.Read never returns an error on supported platforms.
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// TokenMatches is a constant-time token comparison. Both sides are hashed
// first, so the comparison takes the same time whatever the length of the
// guess. An empty given token — Go's form of a missing one — never matches.
func TokenMatches(expected, given string) bool {
	if given == "" {
		return false
	}
	a := sha256.Sum256([]byte(expected))
	b := sha256.Sum256([]byte(given))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

// HostAllowed reports whether the Host header names this server by its
// loopback address or by localhost, with the port it is listening on.
// Anything else is a page on another name that resolved to us — DNS
// rebinding — and gets 403. An empty host (no header) is refused.
func HostAllowed(host string, port int) bool {
	if host == "" {
		return false
	}
	h := strings.ToLower(host)
	p := strconv.Itoa(port)
	return h == LOOPBACK+":"+p || h == "localhost:"+p
}

// OriginAllowed reports whether a request's Origin is acceptable. A request
// without an Origin header (origin nil: a same-origin GET, curl) is
// allowed; a request whose Origin is anything but the panel's own — an empty
// one included — is refused.
//
// 127.0.0.1 and localhost are different origins to a browser, so when the
// request's (already validated) host is given, the Origin must be the one
// that Host names. An empty host means "not given", the TypeScript's
// undefined; the server always passes it.
func OriginAllowed(origin *string, port int, host string) bool {
	if origin == nil {
		return true
	}
	o := strings.ToLower(*origin)
	p := strconv.Itoa(port)
	own := o == "http://"+LOOPBACK+":"+p || o == "http://localhost:"+p
	if !own {
		return false
	}
	return host == "" || o == "http://"+strings.ToLower(host)
}

// ResolveInside resolves a request path to a file inside root, or returns
// false.
//
// Refused before touching the disk: a path that does not decode, or that
// contains a backslash, a NUL, a colon (a drive letter or an NTFS stream),
// an empty segment (// — an absolute path once joined on some platforms) or
// a . or .. segment, raw or percent-encoded. What is left is joined onto the
// root and must still be inside it after following symlinks (and, on
// Windows, junctions), and be a file.
//
// rawPath is the request target's path, still percent-encoded, with the
// query string already removed.
func ResolveInside(root, rawPath string) (string, bool) {
	segments, ok := requestSegments(rawPath)
	if !ok {
		return "", false
	}

	candidate := filepath.Join(append([]string{root}, segments...)...)
	if !contained(root, candidate) {
		return "", false
	}

	realRoot, err := realpath(root)
	if err != nil {
		return "", false
	}
	real, err := realpath(candidate)
	if err != nil {
		return "", false
	}
	if !contained(realRoot, real) {
		return "", false
	}
	info, err := os.Stat(real)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	return real, true
}

// ResolveInsideFS is ResolveInside for a UI held in an fs.FS, such as the
// embedded one: the same lexical rules, then the name must be a regular file
// in fsys. It returns the slash-separated name within fsys.
//
// An fs.FS has no realpath, so the symlink half of ResolveInside is the
// file system's job: an embed.FS has no links, and a UI on disk should be
// given as an (*os.Root).FS(), which refuses links that leave the root. See
// ADR 0271.
func ResolveInsideFS(fsys fs.FS, rawPath string) (string, bool) {
	segments, ok := requestSegments(rawPath)
	if !ok {
		return "", false
	}
	name := strings.Join(segments, "/")
	if !fs.ValidPath(name) {
		return "", false
	}
	info, err := fs.Stat(fsys, name)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	return name, true
}

// requestSegments is the lexical half of ResolveInside: the request path's
// decoded segments below the root, index.html for a directory, or false for
// any path refused before touching a file system.
func requestSegments(rawPath string) ([]string, bool) {
	if !strings.HasPrefix(rawPath, "/") || strings.Contains(rawPath, `\`) {
		return nil, false
	}
	decoded, ok := decodeURIComponent(rawPath)
	if !ok {
		return nil, false
	}
	if strings.ContainsAny(decoded, "\\\x00:") {
		return nil, false
	}

	rel := decoded[1:]
	if rel == "" || strings.HasSuffix(rel, "/") {
		rel += "index.html"
	}
	segments := strings.Split(rel, "/")
	for _, s := range segments {
		if s == "" || s == "." || s == ".." {
			return nil, false
		}
	}
	return segments, true
}

// contained is path.relative(root, path) naming something strictly inside
// root: not root itself, not above it, not on another volume.
func contained(root, path string) bool {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(absRoot, absPath)
	if err != nil {
		return false
	}
	sep := string(filepath.Separator)
	return rel != "." && rel != "" && rel != ".." && !strings.HasPrefix(rel, ".."+sep) && !filepath.IsAbs(rel)
}
