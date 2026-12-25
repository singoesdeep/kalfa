// Package panel is the Go port of src/panel: the local HTTP API that the
// panel UI talks to on 127.0.0.1.
//
// route.go is the contract between the server and its route modules. A
// route module returns []Route built from a Context; the server owns
// everything that is the same for every route — the Host, Origin and token
// checks, the security headers, body parsing and limits, path matching and
// error formatting — so a route only says what it answers. See ADR 0025.
package panel

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

// Clock is the time, injectable so tests can fix it.
type Clock interface {
	// Now is milliseconds since the epoch, like Date.now().
	Now() int64
}

// SystemClock is the real Clock.
type SystemClock struct{}

// Now implements Clock.
func (SystemClock) Now() int64 { return time.Now().UnixMilli() }

// CliInvocation is how to start the same CLI that is running the panel: the
// Go form of the TypeScript's { execPath, execArgv, entry }. A Go binary has
// no interpreter or entry script, so it is one executable and the arguments
// that come before the subcommand. See ADR 0265.
type CliInvocation struct {
	// Path is the executable, os.Executable() by default.
	Path string
	// Args come before the subcommand's own arguments; none by default.
	Args []string
}

// DefaultCLI is the running executable with no leading arguments.
func DefaultCLI() (CliInvocation, error) {
	exe, err := os.Executable()
	if err != nil {
		return CliInvocation{}, err
	}
	return CliInvocation{Path: exe}, nil
}

// Context is what every route module is built from (PanelContext).
type Context struct {
	// Cwd is the repository the panel serves; every command runs here.
	Cwd string
	// StateDir is the state directory's name relative to Cwd (".kalfa"),
	// as the rest of the code base takes it.
	StateDir string
	// Version is Kalfa's version.
	Version string
	Clock   Clock
	CLI     CliInvocation
	// Spawner starts job processes; the jobs use DefaultSpawner when nil.
	Spawner Spawner
	// OnClose registers cleanup that must run when the server closes — a
	// file watcher, a timer, a child process. The server's close waits for
	// every one of them.
	OnClose func(fn func() error)
}

// Method is the HTTP method a route answers.
type Method string

// The methods a route can answer.
const (
	GET  Method = "GET"
	POST Method = "POST"
)

// Request is what a handler is given.
type Request struct {
	// Params are the route path's :name segments, percent-decoded.
	Params map[string]string
	Query  url.Values
	// Body is the parsed JSON body of a POST: nil when the body was empty,
	// and for GET. It is in jsstr.Parse's form — *jsstr.Object, []any,
	// string, json.Number, bool or nil — so key order and numbers survive
	// as JSON.parse keeps them (ADR 0270). Untrusted: validate it before
	// use.
	Body   any
	Header http.Header
	// Ctx is cancelled when the client disconnects or the server closes.
	Ctx context.Context
}

// ResponseKind says which of a Response's fields apply.
type ResponseKind int

// The kinds of Response.
const (
	KindJSON ResponseKind = iota
	KindText
	KindSSE
	KindBytes
)

// DefaultTextContentType is Text's content type when none is given.
const DefaultTextContentType = "text/plain; charset=utf-8"

// Response is a handler's answer: JSON, Text, SSE or Bytes.
type Response struct {
	Kind   ResponseKind
	Status int
	// Body is the JSON value (KindJSON), the string (KindText) or the []byte
	// (KindBytes).
	Body        any
	ContentType string
	// Disposition is the Content-Disposition of KindBytes; none when empty.
	Disposition string
	// Start writes the event stream (KindSSE).
	Start func(*SSEStream) error
}

// JSON answers with body as JSON.
func JSON(status int, body any) Response {
	return Response{Kind: KindJSON, Status: status, Body: body}
}

// Text answers with a string; an empty contentType is
// DefaultTextContentType.
func Text(status int, body, contentType string) Response {
	if contentType == "" {
		contentType = DefaultTextContentType
	}
	return Response{Kind: KindText, Status: status, Body: body, ContentType: contentType}
}

// Bytes answers with a file's bytes, as they are.
func Bytes(status int, body []byte, contentType, disposition string) Response {
	return Response{Kind: KindBytes, Status: status, Body: body, ContentType: contentType, Disposition: disposition}
}

// SSE answers with a server-sent-event stream that start writes to.
func SSE(start func(*SSEStream) error) Response {
	return Response{Kind: KindSSE, Status: http.StatusOK, Start: start}
}

// Route is one method and path the panel answers.
type Route struct {
	Method Method
	// Path is a path such as /api/runs/:runId/artifact; :name matches one
	// segment.
	Path string
	// Stream marks a server-sent-event endpoint. EventSource cannot send
	// headers, so these routes also accept the token as ?token=. No other
	// route does.
	Stream bool
	Handle func(Request) (Response, error)
}

// HttpError is returned from a handler to answer with an error status. The
// server turns it into { "error": { "code", "message" } }. Any other error
// is a 500.
type HttpError struct {
	Status  int
	Code    string
	Message string
}

func (e *HttpError) Error() string { return e.Message }

// MatchPath matches a request path against a route path, returning the
// decoded params, or false when it does not match (or a parameter does not
// decode).
func MatchPath(pattern, path string) (map[string]string, bool) {
	want := strings.Split(pattern, "/")
	got := strings.Split(path, "/")
	if len(want) != len(got) {
		return nil, false
	}
	params := map[string]string{}
	for i, w := range want {
		g := got[i]
		if strings.HasPrefix(w, ":") {
			if g == "" {
				return nil, false
			}
			v, ok := decodeURIComponent(g)
			if !ok {
				return nil, false
			}
			params[w[1:]] = v
		} else if w != g {
			return nil, false
		}
	}
	return params, true
}

// decodeURIComponent is JavaScript's decodeURIComponent: every %XX is
// decoded, '+' is left alone, and a malformed escape or a result that is not
// valid UTF-8 (which JavaScript throws a URIError for) fails.
// url.PathUnescape alone accepts "%E0".
func decodeURIComponent(s string) (string, bool) {
	v, err := url.PathUnescape(s)
	if err != nil || !utf8.ValidString(v) {
		return "", false
	}
	return v, true
}
