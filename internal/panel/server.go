package panel

// server.go is the port of src/panel/server.ts: the HTTP server that admits
// every request (security headers, Host, Origin), authenticates and
// dispatches /api to the route table, and serves the UI's static files.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"

	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/panelui"
	"github.com/singoesdeep/kalfa/internal/state"
)

// MAX_BODY_BYTES is the largest request body accepted; a larger one is
// refused with 413.
const MAX_BODY_BYTES = 1024 * 1024

// CONTENT_TYPES are the only static file types served, by lower-case
// extension; any other file is 404.
var CONTENT_TYPES = map[string]string{
	".html": "text/html; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".js":   "text/javascript; charset=utf-8",
	".svg":  "image/svg+xml",
	".json": "application/json; charset=utf-8",
}

// ServerOptions configure NewServer (PanelServerOptions).
type ServerOptions struct {
	Cwd string
	// Port to listen on; 0 picks a free one.
	Port int
	// StateDir is the state directory's name relative to Cwd; ".kalfa" when
	// empty.
	StateDir string
	// Version is Kalfa's version as ping reports it. internal/panel cannot
	// import internal/cli, which holds the constant, so the caller passes
	// it; empty stays empty. See ADR 0271.
	Version string
	// Token is fixed in tests; a fresh CreateToken() when empty.
	Token string
	// Clock is SystemClock when nil.
	Clock Clock
	// CLI is DefaultCLI() when its Path is empty.
	CLI CliInvocation
	// Spawner starts job processes; DefaultSpawner when nil.
	Spawner Spawner
	// UI is the static file tree; the embedded internal/panelui/ui when nil.
	// It is trusted to keep its files inside it: give a UI on disk as an
	// (*os.Root).FS(). See ADR 0271.
	UI fs.FS
	// Routes replaces the route table (BuildRoutes); tests use it to
	// exercise the server's own rules.
	Routes func(*Context) []Route
}

// PortInUseError is Listen's error when the port is taken.
type PortInUseError struct {
	Port int
}

func (e *PortInUseError) Error() string {
	return fmt.Sprintf("port %d is already in use — pick another with --port <n>, or --port 0 for any free port", e.Port)
}

// Server is the panel's HTTP server (PanelServer). It is an http.Handler of
// its own: net/http's ServeMux would clean the path and redirect before the
// panel's guards could see it.
type Server struct {
	opts   ServerOptions
	token  string
	ui     fs.FS
	routes []Route

	// base is every request's parent context; Close cancels it, which
	// cancels in-flight handlers (the TypeScript's aborters).
	base       context.Context
	cancelBase context.CancelFunc

	mu        sync.Mutex
	port      int
	addr      net.Addr
	srv       *http.Server
	listening bool
	closed    bool
	cleanups  []func() error
	streams   map[*SSEStream]struct{}
}

// NewServer builds a server; Listen starts it.
func NewServer(opts ServerOptions) *Server {
	s := &Server{opts: opts, streams: map[*SSEStream]struct{}{}}
	s.token = opts.Token
	if s.token == "" {
		s.token = CreateToken()
	}
	s.ui = opts.UI
	if s.ui == nil {
		s.ui = panelui.FS()
	}
	s.base, s.cancelBase = context.WithCancel(context.Background())

	ctx := &Context{
		Cwd:      opts.Cwd,
		StateDir: opts.StateDir,
		Version:  opts.Version,
		Clock:    opts.Clock,
		CLI:      opts.CLI,
		Spawner:  opts.Spawner,
		OnClose: func(fn func() error) {
			s.mu.Lock()
			s.cleanups = append(s.cleanups, fn)
			s.mu.Unlock()
		},
	}
	if ctx.StateDir == "" {
		ctx.StateDir = state.StateDir
	}
	if ctx.Clock == nil {
		ctx.Clock = SystemClock{}
	}
	if ctx.CLI.Path == "" {
		if cli, err := DefaultCLI(); err == nil {
			ctx.CLI = cli
		}
	}
	build := opts.Routes
	if build == nil {
		build = BuildRoutes
	}
	s.routes = build(ctx)
	return s
}

// Listen starts listening on 127.0.0.1 and returns the bound port. A port
// that is taken is a *PortInUseError.
func (s *Server) Listen() (int, error) {
	ln, err := net.Listen("tcp", net.JoinHostPort(LOOPBACK, strconv.Itoa(s.opts.Port)))
	if err != nil {
		if isAddrInUse(err) {
			return 0, &PortInUseError{Port: s.opts.Port}
		}
		return 0, err
	}
	srv := &http.Server{
		Handler:     s,
		BaseContext: func(net.Listener) context.Context { return s.base },
		// Node hands `OPTIONS *` to the handler like any request; net/http
		// would answer it itself, past the panel's headers and checks.
		DisableGeneralOptionsHandler: true,
		// A dropped stream (http.ErrAbortHandler) and a client that went
		// away are routine, not log lines.
		ErrorLog: log.New(io.Discard, "", 0),
	}
	s.mu.Lock()
	s.port = ln.Addr().(*net.TCPAddr).Port
	s.addr = ln.Addr()
	s.srv = srv
	s.listening = true
	port := s.port
	s.mu.Unlock()
	go func() { _ = srv.Serve(ln) }()
	return port, nil
}

// Close stops the server: it ends every stream, cancels every in-flight
// handler, runs every OnClose cleanup (their errors ignored) and drops every
// connection. It does not wait for a handler that ignores its context.
func (s *Server) Close() error {
	s.mu.Lock()
	s.closed = true
	streams := make([]*SSEStream, 0, len(s.streams))
	for st := range s.streams {
		streams = append(streams, st)
	}
	cleanups := s.cleanups
	s.cleanups = nil
	srv := s.srv
	listening := s.listening
	s.listening = false
	s.mu.Unlock()

	for _, st := range streams {
		st.Close()
	}
	s.cancelBase()
	for _, fn := range cleanups {
		runCloseCleanup(fn)
	}
	if !listening {
		return nil
	}
	_ = srv.Close()
	return nil
}

// runCloseCleanup runs one cleanup; shutting down, one failing must not
// strand the rest.
func runCloseCleanup(fn func() error) {
	defer func() { _ = recover() }()
	_ = fn()
}

// Port is the bound port, once listening.
func (s *Server) Port() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.port
}

// Token is the per-launch token.
func (s *Server) Token() string { return s.token }

// Origin is http://127.0.0.1:<port>.
func (s *Server) Origin() string {
	return "http://" + LOOPBACK + ":" + strconv.Itoa(s.Port())
}

// URL is http://127.0.0.1:<port>/?token=<token>.
func (s *Server) URL() string {
	return s.Origin() + "/?token=" + encodeURIComponent(s.token)
}

// failFunc answers with the panel's JSON error.
type failFunc func(status int, code, message string)

// admit applies the checks every request passes before anything else:
// security headers and no-store, then Host (403), then Origin (403). It
// returns the request's fail function, or nil once the request has been
// answered.
func (s *Server) admit(w http.ResponseWriter, r *http.Request) failFunc {
	h := w.Header()
	for name, value := range SECURITY_HEADERS {
		h.Set(name, value)
	}
	h.Set("Cache-Control", "no-store")

	fail := func(status int, code, message string) {
		sendJSON(w, status, errorBody(code, message))
	}

	port := s.Port()
	if !HostAllowed(r.Host, port) {
		fail(http.StatusForbidden, "forbidden_host", "the Host header does not name this panel")
		return nil
	}
	// Node joins repeated Origin headers with ", ", so a second Origin
	// makes the value one no origin equals.
	var origin *string
	if values, ok := r.Header["Origin"]; ok && len(values) > 0 {
		joined := strings.Join(values, ", ")
		origin = &joined
	}
	if !OriginAllowed(origin, port, r.Host) {
		fail(http.StatusForbidden, "forbidden_origin", "requests from another origin are refused")
		return nil
	}
	return fail
}

type routeMatch struct {
	route  Route
	params map[string]string
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	fail := s.admit(w, r)
	if fail == nil {
		return
	}

	// The raw target, not r.URL: parsing would resolve nothing here, but
	// r.URL.Path is decoded, and the path guard must see the encoded form.
	target := r.RequestURI
	rawPath, rawQuery := target, ""
	if q := strings.IndexByte(target, '?'); q != -1 {
		rawPath, rawQuery = target[:q], target[q+1:]
	}

	if rawPath == "/api" || strings.HasPrefix(rawPath, "/api/") {
		s.serveAPI(w, r, fail, rawPath, parseSearchParams(rawQuery))
		return
	}
	s.serveStatic(w, r, fail, rawPath)
}

func (s *Server) serveAPI(w http.ResponseWriter, r *http.Request, fail failFunc, rawPath string, query url.Values) {
	var matches []routeMatch
	for _, route := range s.routes {
		if params, ok := MatchPath(route.Path, rawPath); ok {
			matches = append(matches, routeMatch{route, params})
		}
	}
	var match *routeMatch
	for i := range matches {
		if string(matches[i].route.Method) == r.Method {
			match = &matches[i]
			break
		}
	}

	// ?token= stands in for the header only on the stream route this method
	// selects: a POST sharing a stream's path must send the header.
	header := strings.Join(r.Header.Values("X-Kalfa-Token"), ", ")
	authorised := TokenMatches(s.token, header) ||
		(match != nil && match.route.Stream && TokenMatches(s.token, query.Get("token")))
	if !authorised {
		fail(http.StatusUnauthorized, "unauthorized", "missing or wrong token — open the URL `kalfa panel` printed")
		return
	}
	if len(matches) == 0 {
		fail(http.StatusNotFound, "not_found", "no such endpoint: "+rawPath)
		return
	}
	if match == nil {
		var allow []string
		seen := map[Method]bool{}
		for _, m := range matches {
			if !seen[m.route.Method] {
				seen[m.route.Method] = true
				allow = append(allow, string(m.route.Method))
			}
		}
		w.Header().Set("Allow", strings.Join(allow, ", "))
		fail(http.StatusMethodNotAllowed, "method_not_allowed", r.Method+" is not allowed here")
		return
	}

	var body any
	if r.Method == http.MethodPost {
		ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
		if strings.ToLower(strings.TrimSpace(ct)) != "application/json" {
			fail(http.StatusUnsupportedMediaType, "unsupported_media_type", "POST bodies must be content-type: application/json")
			return
		}
		raw, tooLarge, err := readBody(r.Body, MAX_BODY_BYTES)
		if err != nil {
			// As the TypeScript's outer catch: a body that could not be
			// read is 500, never an implicit 200.
			fail(http.StatusInternalServerError, "internal", err.Error())
			return
		}
		if tooLarge {
			fail(http.StatusRequestEntityTooLarge, "payload_too_large", fmt.Sprintf("request body is over %d bytes", MAX_BODY_BYTES))
			return
		}
		if len(raw) > 0 {
			v, err := parseBody(raw)
			if err != nil {
				fail(http.StatusBadRequest, "bad_json", "request body is not valid JSON: "+err.Error())
				return
			}
			body = v
		}
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	res, err := callHandler(match.route.Handle, Request{
		Params: match.params,
		Query:  query,
		Body:   body,
		Header: r.Header,
		Ctx:    ctx,
	})
	if err != nil {
		var he *HttpError
		if errors.As(err, &he) {
			fail(he.Status, he.Code, he.Message)
		} else {
			fail(http.StatusInternalServerError, "internal", err.Error())
		}
		return
	}

	// The client may have gone, or the server closed, while the handler
	// ran. A stream opened now would never be told, and anything Start
	// registered would leak; drop the connection instead of answering.
	if ctx.Err() != nil {
		panic(http.ErrAbortHandler)
	}

	switch res.Kind {
	case KindJSON:
		sendJSON(w, res.Status, res.Body)
	case KindText:
		text, _ := res.Body.(string)
		w.Header().Set("Content-Type", res.ContentType)
		w.Header().Set("Content-Length", strconv.Itoa(len(text)))
		w.WriteHeader(res.Status)
		_, _ = io.WriteString(w, text)
	case KindBytes:
		data, _ := res.Body.([]byte)
		w.Header().Set("Content-Type", res.ContentType)
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		if res.Disposition != "" {
			w.Header().Set("Content-Disposition", res.Disposition)
		}
		w.WriteHeader(res.Status)
		_, _ = w.Write(data)
	case KindSSE:
		s.serveStream(ctx, w, res.Start)
	default:
		fail(http.StatusInternalServerError, "internal", "unknown response kind")
	}
}

// serveStream opens the event stream, registers it so Close ends it, runs
// start, and holds the request open until the stream closes (ADR 0266).
func (s *Server) serveStream(ctx context.Context, w http.ResponseWriter, start func(*SSEStream) error) {
	stream := OpenSSE(w, nil)
	s.mu.Lock()
	closed := s.closed
	if !closed {
		s.streams[stream] = struct{}{}
	}
	s.mu.Unlock()
	stream.OnClose(func() {
		s.mu.Lock()
		delete(s.streams, stream)
		s.mu.Unlock()
	})
	if closed {
		stream.Close()
	}

	// The client going away, or the server closing, ends the stream.
	stop := context.AfterFunc(ctx, stream.Close)
	defer stop()

	if err := callStart(start, stream); err != nil {
		_ = stream.Send("error", errorBody("internal", err.Error()))
		stream.Close()
	}
	<-stream.Done()
	if stream.Aborted() {
		panic(http.ErrAbortHandler)
	}
}

func (s *Server) serveStatic(w http.ResponseWriter, r *http.Request, fail failFunc, rawPath string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		fail(http.StatusMethodNotAllowed, "method_not_allowed", "static files are GET only")
		return
	}
	name, ok := ResolveInsideFS(s.ui, rawPath)
	contentType := ""
	if ok {
		contentType = CONTENT_TYPES[strings.ToLower(path.Ext(name))]
	}
	if !ok || contentType == "" {
		fail(http.StatusNotFound, "not_found", "not found")
		return
	}
	content, err := fs.ReadFile(s.ui, name)
	if err != nil {
		fail(http.StatusNotFound, "not_found", "not found")
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(content)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(content)
	}
}

// callHandler runs a route handler; a panic is a 500, as a throw is in the
// TypeScript.
func callHandler(handle func(Request) (Response, error), req Request) (res Response, err error) {
	defer func() {
		if p := recover(); p != nil {
			if p == http.ErrAbortHandler {
				panic(p)
			}
			err = panicError(p)
		}
	}()
	return handle(req)
}

// callStart runs a stream's start; a panic is an error.
func callStart(start func(*SSEStream) error, stream *SSEStream) (err error) {
	defer func() {
		if p := recover(); p != nil {
			if p == http.ErrAbortHandler {
				panic(p)
			}
			err = panicError(p)
		}
	}()
	if start == nil {
		return nil
	}
	return start(stream)
}

func panicError(p any) error {
	if e, ok := p.(error); ok {
		return e
	}
	return fmt.Errorf("%v", p)
}

// errorBody is { "error": { "code", "message" } }, in that key order.
func errorBody(code, message string) *jsstr.Object {
	inner := jsstr.NewObject()
	inner.Set("code", code)
	inner.Set("message", message)
	outer := jsstr.NewObject()
	outer.Set("error", inner)
	return outer
}

// sendJSON writes body as JSON.stringify would.
func sendJSON(w http.ResponseWriter, status int, body any) {
	v, err := jsstr.FromGo(body)
	if err != nil {
		status = http.StatusInternalServerError
		v = errorBody("internal", err.Error())
	}
	payload := jsstr.Encode(v)
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Content-Length", strconv.Itoa(len(payload)))
	w.WriteHeader(status)
	_, _ = io.WriteString(w, payload)
}

// readBody reads a body up to limit bytes. Past the limit it keeps nothing
// but reads to the end, so the 413 reaches the client instead of a reset
// socket.
func readBody(body io.Reader, limit int64) ([]byte, bool, error) {
	raw, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(raw)) > limit {
		if _, err := io.Copy(io.Discard, body); err != nil {
			return nil, false, err
		}
		return nil, true, nil
	}
	return raw, false, nil
}

// parseBody is JSON.parse for a request body: the value in jsstr.Parse's
// form (*jsstr.Object, json.Number, ...). Validity is json.Valid's, which
// accepts what JSON.parse does, out-of-range numbers included; for a body
// that is not JSON the error is encoding/json's, whose text follows the
// bad_json prefix. See ADR 0270.
func parseBody(raw []byte) (any, error) {
	if !json.Valid(raw) {
		var probe any
		if err := json.Unmarshal(raw, &probe); err != nil {
			return nil, err
		}
	}
	return jsstr.Parse(raw)
}

// parseSearchParams is new URLSearchParams(query): '&'-separated pairs,
// split at the first '=', '+' as a space, and percent-escapes decoded
// leniently — a malformed one stays as written and bytes that are not UTF-8
// become U+FFFD. url.ParseQuery instead rejects ';' and bad escapes.
func parseSearchParams(query string) url.Values {
	values := url.Values{}
	for _, pair := range strings.Split(query, "&") {
		if pair == "" {
			continue
		}
		name, value, _ := strings.Cut(pair, "=")
		values.Add(decodeFormComponent(name), decodeFormComponent(value))
	}
	return values
}

func decodeFormComponent(s string) string {
	s = strings.ReplaceAll(s, "+", " ")
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2]) {
			b.WriteByte(unhex(s[i+1])<<4 | unhex(s[i+2]))
			i += 2
			continue
		}
		b.WriteByte(s[i])
	}
	return strings.ToValidUTF8(b.String(), "�")
}

func isHex(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

func unhex(c byte) byte {
	switch {
	case c >= 'a':
		return c - 'a' + 10
	case c >= 'A':
		return c - 'A' + 10
	default:
		return c - '0'
	}
}

// encodeURIComponent is JavaScript's: everything but A-Z a-z 0-9 and
// -_.!~*'() is percent-encoded as UTF-8.
func encodeURIComponent(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if 'A' <= c && c <= 'Z' || 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || strings.IndexByte("-_.!~*'()", c) != -1 {
			b.WriteByte(c)
			continue
		}
		fmt.Fprintf(&b, "%%%02X", c)
	}
	return b.String()
}
