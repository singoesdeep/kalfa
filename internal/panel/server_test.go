package panel

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The port of tests/panel-server.test.ts ('panel server' describe), the
// server cases of tests/panel-security.test.ts that security_test.go defers
// here, and the 'panel UI: served' case of tests/panel-ui-static.test.ts.
// Every server listens for real on 127.0.0.1:0 with a fixed token.

const testVersion = "9.9.9-test"

// rawResponse is tests/panel-http.ts's RawResponse.
type rawResponse struct {
	status int
	header http.Header
	body   string
}

// rawSocket sends text as is over a plain TCP connection and parses the
// answer, skipping interim 1xx responses. Like tests/panel-http.ts, it is
// not an HTTP client: a client would clean the target and refuse a forged
// Host.
func rawSocket(t *testing.T, port int, text string) rawResponse {
	t.Helper()
	conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	go func() { _, _ = io.WriteString(conn, text) }()
	br := bufio.NewReader(conn)
	method, _, _ := strings.Cut(text, " ")
	for {
		res, err := http.ReadResponse(br, &http.Request{Method: method})
		if err != nil {
			t.Fatalf("reading the response to %q: %v", firstLine(text), err)
		}
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil {
			t.Fatalf("reading the body of the response to %q: %v", firstLine(text), err)
		}
		if res.StatusCode >= 100 && res.StatusCode < 200 {
			continue
		}
		return rawResponse{status: res.StatusCode, header: res.Header, body: string(body)}
	}
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\r\n")
	return line
}

type rawOpts struct {
	method  string
	headers map[string]string
	body    []byte
	hasBody bool
}

// raw is tests/panel-http.ts's raw(): one request with Host
// 127.0.0.1:<port> unless headers name another, and Connection: close.
func raw(t *testing.T, port int, target string, opts rawOpts) rawResponse {
	t.Helper()
	method := opts.method
	if method == "" {
		method = "GET"
	}
	headers := map[string]string{"host": fmt.Sprintf("127.0.0.1:%d", port)}
	for k, v := range opts.headers {
		headers[strings.ToLower(k)] = v
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s HTTP/1.1\r\n", method, target)
	names := make([]string, 0, len(headers))
	for k := range headers {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		fmt.Fprintf(&b, "%s: %s\r\n", k, headers[k])
	}
	if opts.hasBody || opts.body != nil {
		fmt.Fprintf(&b, "content-length: %d\r\n", len(opts.body))
	}
	b.WriteString("connection: close\r\n\r\n")
	b.Write(opts.body)
	return rawSocket(t, port, b.String())
}

func withBody(method string, headers map[string]string, body string) rawOpts {
	return rawOpts{method: method, headers: headers, body: []byte(body), hasBody: true}
}

func hdr(kv ...string) map[string]string {
	m := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return m
}

// startServer starts a server and closes it when the test ends.
func startServer(t *testing.T, opts ServerOptions) (*Server, int) {
	t.Helper()
	s := NewServer(opts)
	port, err := s.Listen()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, port
}

// decodeJSON parses a body, failing the test when it is not JSON.
func decodeJSON(t *testing.T, body string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("not JSON: %v: %q", err, body)
	}
	return v
}

// errorOf checks body is exactly {"error":{"code","message"}} with a string
// message and returns the code and message.
func errorOf(t *testing.T, body string) (string, string) {
	t.Helper()
	v, ok := decodeJSON(t, body).(map[string]any)
	if !ok || len(v) != 1 {
		t.Fatalf("not an error body: %q", body)
	}
	inner, ok := v["error"].(map[string]any)
	if !ok || len(inner) != 2 {
		t.Fatalf("not an error body: %q", body)
	}
	code, ok1 := inner["code"].(string)
	message, ok2 := inner["message"].(string)
	if !ok1 || !ok2 {
		t.Fatalf("not an error body: %q", body)
	}
	return code, message
}

func expectError(t *testing.T, res rawResponse, status int, code string) string {
	t.Helper()
	if res.status != status {
		t.Fatalf("status = %d, want %d (%q)", res.status, status, res.body)
	}
	got, message := errorOf(t, res.body)
	if got != code {
		t.Fatalf("code = %q, want %q", got, code)
	}
	return message
}

func expectJSON(t *testing.T, body string, want any) {
	t.Helper()
	got := decodeJSON(t, body)
	wantJSON, _ := json.Marshal(want)
	var w any
	_ = json.Unmarshal(wantJSON, &w)
	if !reflect.DeepEqual(got, w) {
		t.Fatalf("body = %s, want %s", body, wantJSON)
	}
}

// ---------------------------------------------------------------------------
// tests/panel-server.test.ts: 'panel server'

func TestPanelServer(t *testing.T) {
	t.Run("serves the shipped UI from next to its own module, and ping through fetch", func(t *testing.T) {
		cwd := t.TempDir()
		// Go: the version is passed in, not defaulted (ADR 0271).
		s, port := startServer(t, ServerOptions{Cwd: cwd, Version: testVersion})
		if host, _, _ := net.SplitHostPort(s.addr.String()); host != "127.0.0.1" {
			t.Fatalf("listening on %s", s.addr)
		}

		page, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/", port))
		if err != nil {
			t.Fatal(err)
		}
		text, _ := io.ReadAll(page.Body)
		page.Body.Close()
		if page.StatusCode != 200 || page.Header.Get("Content-Type") != "text/html; charset=utf-8" {
			t.Fatalf("GET / = %d %q", page.StatusCode, page.Header.Get("Content-Type"))
		}
		if !strings.Contains(string(text), "/js/main.js") {
			t.Fatal("index.html does not load /js/main.js")
		}

		js, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/js/main.js", port))
		if err != nil {
			t.Fatal(err)
		}
		js.Body.Close()
		if js.Header.Get("Content-Type") != "text/javascript; charset=utf-8" {
			t.Fatalf("main.js Content-Type = %q", js.Header.Get("Content-Type"))
		}

		req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/api/ping", port), nil)
		req.Header.Set("x-kalfa-token", s.Token())
		ping, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(ping.Body)
		ping.Body.Close()
		if ping.StatusCode != 200 {
			t.Fatalf("ping = %d", ping.StatusCode)
		}
		// Key order too: JSON.stringify of { ok, version, cwd }.
		want := `{"ok":true,"version":"` + testVersion + `","cwd":` + string(mustJSON(cwd)) + `}`
		if string(body) != want {
			t.Fatalf("ping body = %s, want %s", body, want)
		}
	})

	t.Run("makes a token of at least 128 bits, different on every launch", func(t *testing.T) {
		a := NewServer(ServerOptions{Cwd: t.TempDir()}).Token()
		b := NewServer(ServerOptions{Cwd: t.TempDir()}).Token()
		if a == b {
			t.Fatal("two launches made the same token")
		}
		if len(a) < 22 { // 16 bytes of base64url
			t.Fatalf("token %q is under 128 bits", a)
		}
	})

	t.Run("close() resolves with an event stream still open, and runs registered cleanups", func(t *testing.T) {
		var cleaned, streamClosed atomic.Int32
		s, port := startServer(t, ServerOptions{
			Cwd:   t.TempDir(),
			Token: testToken,
			Routes: func(ctx *Context) []Route {
				ctx.OnClose(func() error { cleaned.Add(1); return nil })
				return []Route{{
					Method: GET, Path: "/api/forever", Stream: true,
					Handle: func(Request) (Response, error) {
						return SSE(func(stream *SSEStream) error {
							stream.KeepAlive(10 * time.Millisecond)
							stream.OnClose(func() { streamClosed.Add(1) })
							return nil
						}), nil
					},
				}}
			},
		})
		res, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/api/forever?token=%s", port, testToken))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatalf("status = %d", res.StatusCode)
		}
		buf := make([]byte, 64)
		if _, err := res.Body.Read(buf); err != nil {
			t.Fatal(err)
		}

		done := make(chan error, 1)
		go func() { done <- s.Close() }()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("Close() did not return with a stream open")
		}
		if cleaned.Load() != 1 {
			t.Fatalf("cleanups run %d times", cleaned.Load())
		}
		if streamClosed.Load() != 1 {
			t.Fatal("the stream's cleanup did not run")
		}
	})

	t.Run("never starts the stream of a handler that resolves after its client disconnected", func(t *testing.T) {
		entered := make(chan struct{})
		resolved := make(chan struct{})
		var started atomic.Bool
		s, port := startServer(t, ServerOptions{
			Cwd:   t.TempDir(),
			Token: testToken,
			Routes: func(*Context) []Route {
				return []Route{{
					Method: GET, Path: "/api/late", Stream: true,
					Handle: func(req Request) (Response, error) {
						close(entered)
						<-req.Ctx.Done()
						close(resolved)
						return SSE(func(stream *SSEStream) error {
							started.Store(true)
							stream.KeepAlive(10 * time.Millisecond)
							return nil
						}), nil
					},
				}}
			},
		})
		conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(conn, "GET /api/late HTTP/1.1\r\nHost: 127.0.0.1:%d\r\nx-kalfa-token: %s\r\n\r\n", port, s.Token())
		<-entered
		conn.Close()
		select {
		case <-resolved:
		case <-time.After(10 * time.Second):
			t.Fatal("the handler's context was not cancelled when its client went away")
		}
		// Let the server act on the handler's answer.
		time.Sleep(50 * time.Millisecond)
		if started.Load() {
			t.Fatal("the stream was started for a client that had gone")
		}
	})

	t.Run("passes path parameters and the query string to a route", func(t *testing.T) {
		_, port := startServer(t, ServerOptions{
			Cwd:   t.TempDir(),
			Token: testToken,
			Routes: func(*Context) []Route {
				return []Route{{
					Method: GET, Path: "/api/things/:id/part",
					Handle: func(req Request) (Response, error) {
						return JSON(201, map[string]any{"id": req.Params["id"], "q": req.Query.Get("q")}), nil
					},
				}}
			},
		})
		res := raw(t, port, "/api/things/a%20b/part?q=x", rawOpts{headers: hdr("x-kalfa-token", testToken)})
		if res.status != 201 {
			t.Fatalf("status = %d", res.status)
		}
		expectJSON(t, res.body, map[string]any{"id": "a b", "q": "x"})
	})

	t.Run("gives the route modules the context, and the table includes both", func(t *testing.T) {
		// The data and job route modules are ported by later tasks; until
		// then the table is the panel's own routes, and ping is among them.
		ctx := &Context{Cwd: t.TempDir(), StateDir: ".kalfa", Version: testVersion, Clock: SystemClock{}, OnClose: func(func() error) {}}
		var table []string
		for _, r := range BuildRoutes(ctx) {
			table = append(table, string(r.Method)+" "+r.Path)
		}
		found := false
		for _, k := range table {
			found = found || k == "GET /api/ping"
		}
		if !found {
			t.Fatalf("table %v has no GET /api/ping", table)
		}
	})
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// ---------------------------------------------------------------------------
// Server behaviour the TypeScript tests reach only through other routes.

func TestPanelServerDispatch(t *testing.T) {
	routes := func(*Context) []Route {
		return []Route{
			{Method: GET, Path: "/api/teapot", Handle: func(Request) (Response, error) {
				return Response{}, &HttpError{Status: 418, Code: "teapot", Message: "short and stout"}
			}},
			{Method: GET, Path: "/api/boom", Handle: func(Request) (Response, error) {
				return Response{}, errors.New("it broke")
			}},
			{Method: GET, Path: "/api/panic", Handle: func(Request) (Response, error) {
				panic("it panicked")
			}},
			{Method: GET, Path: "/api/text", Handle: func(Request) (Response, error) {
				return Text(202, "plain words", ""), nil
			}},
			{Method: GET, Path: "/api/failing-stream", Stream: true, Handle: func(Request) (Response, error) {
				return SSE(func(stream *SSEStream) error { return errors.New("could not start") }), nil
			}},
			{Method: GET, Path: "/api/both", Handle: func(Request) (Response, error) { return JSON(200, nil), nil }},
			{Method: POST, Path: "/api/both", Handle: func(Request) (Response, error) { return JSON(200, nil), nil }},
			{Method: POST, Path: "/api/post-only", Handle: func(Request) (Response, error) { return JSON(200, nil), nil }},
			{Method: POST, Path: "/api/echo", Handle: func(req Request) (Response, error) {
				return JSON(200, map[string]any{"got": req.Body}), nil
			}},
		}
	}
	_, port := startServer(t, ServerOptions{Cwd: t.TempDir(), Token: testToken, Routes: routes})
	auth := hdr("x-kalfa-token", testToken)

	t.Run("a handler's HttpError gives its status, code and message", func(t *testing.T) {
		res := raw(t, port, "/api/teapot", rawOpts{headers: auth})
		if msg := expectError(t, res, 418, "teapot"); msg != "short and stout" {
			t.Fatalf("message = %q", msg)
		}
	})

	t.Run("any other handler error is 500 internal with its message", func(t *testing.T) {
		res := raw(t, port, "/api/boom", rawOpts{headers: auth})
		if msg := expectError(t, res, 500, "internal"); msg != "it broke" {
			t.Fatalf("message = %q", msg)
		}
		res = raw(t, port, "/api/panic", rawOpts{headers: auth})
		if msg := expectError(t, res, 500, "internal"); msg != "it panicked" {
			t.Fatalf("message = %q", msg)
		}
	})

	t.Run("a text answer has its status, content type and body", func(t *testing.T) {
		res := raw(t, port, "/api/text", rawOpts{headers: auth})
		if res.status != 202 || res.header.Get("Content-Type") != "text/plain; charset=utf-8" || res.body != "plain words" {
			t.Fatalf("got %d %q %q", res.status, res.header.Get("Content-Type"), res.body)
		}
	})

	t.Run("a stream whose start fails sends an error event and closes", func(t *testing.T) {
		res := raw(t, port, "/api/failing-stream", rawOpts{headers: auth})
		if res.status != 200 {
			t.Fatalf("status = %d", res.status)
		}
		want := "event: error\ndata: {\"error\":{\"code\":\"internal\",\"message\":\"could not start\"}}\n\n"
		if !strings.Contains(res.body, want) {
			t.Fatalf("body = %q", res.body)
		}
	})

	t.Run("an unknown /api path is 404 naming the path", func(t *testing.T) {
		res := raw(t, port, "/api/nope/deeper?x=1", rawOpts{headers: auth})
		if msg := expectError(t, res, 404, "not_found"); msg != "no such endpoint: /api/nope/deeper" {
			t.Fatalf("message = %q", msg)
		}
		expectError(t, raw(t, port, "/api", rawOpts{headers: auth}), 404, "not_found")
	})

	t.Run("a wrong method is 405 with Allow listing the path's methods", func(t *testing.T) {
		res := raw(t, port, "/api/post-only", rawOpts{headers: auth})
		if msg := expectError(t, res, 405, "method_not_allowed"); msg != "GET is not allowed here" {
			t.Fatalf("message = %q", msg)
		}
		if res.header.Get("Allow") != "POST" {
			t.Fatalf("Allow = %q", res.header.Get("Allow"))
		}
		res = raw(t, port, "/api/both", withBody("PUT", auth, ""))
		expectError(t, res, 405, "method_not_allowed")
		if res.header.Get("Allow") != "GET, POST" {
			t.Fatalf("Allow = %q", res.header.Get("Allow"))
		}
	})

	t.Run("content-type parameters and case do not matter, other types are 415", func(t *testing.T) {
		res := raw(t, port, "/api/echo", withBody("POST", hdr("x-kalfa-token", testToken, "content-type", "Application/JSON; charset=utf-8"), `{"a":1}`))
		if res.status != 200 {
			t.Fatalf("status = %d", res.status)
		}
		res = raw(t, port, "/api/echo", withBody("POST", auth, `{"a":1}`))
		if msg := expectError(t, res, 415, "unsupported_media_type"); msg != "POST bodies must be content-type: application/json" {
			t.Fatalf("message = %q", msg)
		}
	})

	t.Run("an empty POST body reaches the route as nil", func(t *testing.T) {
		res := raw(t, port, "/api/echo", withBody("POST", hdr("x-kalfa-token", testToken, "content-type", "application/json"), ""))
		if res.status != 200 || res.body != `{"got":null}` {
			t.Fatalf("got %d %q", res.status, res.body)
		}
	})

	t.Run("the body keeps its key order through to the answer", func(t *testing.T) {
		res := raw(t, port, "/api/echo", withBody("POST", hdr("x-kalfa-token", testToken, "content-type", "application/json"), `{"b":1,"a":[true,null,"x"],"2":1.50}`))
		if res.body != `{"got":{"2":1.5,"b":1,"a":[true,null,"x"]}}` {
			t.Fatalf("body = %q", res.body)
		}
	})

	t.Run("bad_json's message is the prefix and encoding/json's error", func(t *testing.T) {
		// The text after the prefix is encoding/json's, not V8's: ADR 0270.
		res := raw(t, port, "/api/echo", withBody("POST", hdr("x-kalfa-token", testToken, "content-type", "application/json"), `{"a": `))
		msg := expectError(t, res, 400, "bad_json")
		var probe any
		want := "request body is not valid JSON: " + json.Unmarshal([]byte(`{"a": `), &probe).Error()
		if msg != want {
			t.Fatalf("message = %q, want %q", msg, want)
		}
	})

	t.Run("a number out of float64 range is valid JSON, as JSON.parse reads it", func(t *testing.T) {
		res := raw(t, port, "/api/echo", withBody("POST", hdr("x-kalfa-token", testToken, "content-type", "application/json"), `{"n":1e999}`))
		if res.status != 200 || res.body != `{"got":{"n":null}}` {
			t.Fatalf("got %d %q", res.status, res.body)
		}
	})

	t.Run("a body cut short is 500, not an implicit 200", func(t *testing.T) {
		conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
		fmt.Fprintf(conn, "POST /api/echo HTTP/1.1\r\nHost: 127.0.0.1:%d\r\nx-kalfa-token: %s\r\n"+
			"content-type: application/json\r\ncontent-length: 10\r\n\r\n{\"a\"", port, testToken)
		_ = conn.(*net.TCPConn).CloseWrite()
		res, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: "POST"})
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 500 {
			t.Fatalf("status = %d (%q)", res.StatusCode, body)
		}
		if code, _ := errorOf(t, string(body)); code != "internal" {
			t.Fatalf("code = %q", code)
		}
	})

	t.Run("the 413 message names the limit", func(t *testing.T) {
		big := strings.Repeat(" ", MAX_BODY_BYTES+1)
		res := raw(t, port, "/api/echo", withBody("POST", hdr("x-kalfa-token", testToken, "content-type", "application/json"), big))
		if msg := expectError(t, res, 413, "payload_too_large"); msg != "request body is over 1048576 bytes" {
			t.Fatalf("message = %q", msg)
		}
	})
}

func TestPanelServerLifecycle(t *testing.T) {
	t.Run("a port in use is a PortInUseError naming the port", func(t *testing.T) {
		_, port := startServer(t, ServerOptions{Cwd: t.TempDir()})
		_, err := NewServer(ServerOptions{Cwd: t.TempDir(), Port: port}).Listen()
		var inUse *PortInUseError
		if !errors.As(err, &inUse) || inUse.Port != port {
			t.Fatalf("err = %v", err)
		}
		want := fmt.Sprintf("port %d is already in use — pick another with --port <n>, or --port 0 for any free port", port)
		if err.Error() != want {
			t.Fatalf("message = %q", err.Error())
		}
	})

	t.Run("Close runs every cleanup even when one fails, and without Listen", func(t *testing.T) {
		var ran []string
		s := NewServer(ServerOptions{Cwd: t.TempDir(), Routes: func(ctx *Context) []Route {
			ctx.OnClose(func() error { ran = append(ran, "a"); return errors.New("a failed") })
			ctx.OnClose(func() error { ran = append(ran, "b"); panic("b panicked") })
			ctx.OnClose(func() error { ran = append(ran, "c"); return nil })
			return nil
		}})
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if strings.Join(ran, "") != "abc" {
			t.Fatalf("ran %v", ran)
		}
		if err := s.Close(); err != nil || len(ran) != 3 {
			t.Fatalf("a second Close: %v, ran %v", err, ran)
		}
	})

	t.Run("Close cancels an in-flight handler", func(t *testing.T) {
		entered := make(chan struct{})
		cancelled := make(chan struct{})
		s, port := startServer(t, ServerOptions{Cwd: t.TempDir(), Token: testToken, Routes: func(*Context) []Route {
			return []Route{{Method: GET, Path: "/api/wait", Handle: func(req Request) (Response, error) {
				close(entered)
				<-req.Ctx.Done()
				close(cancelled)
				return JSON(200, nil), nil
			}}}
		}})
		go func() {
			conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
			if err == nil {
				fmt.Fprintf(conn, "GET /api/wait HTTP/1.1\r\nHost: 127.0.0.1:%d\r\nx-kalfa-token: %s\r\n\r\n", port, testToken)
				_, _ = io.ReadAll(conn)
				conn.Close()
			}
		}()
		<-entered
		_ = s.Close()
		select {
		case <-cancelled:
		case <-time.After(10 * time.Second):
			t.Fatal("Close did not cancel the handler")
		}
	})

	t.Run("URL and Origin name the loopback address, port and token", func(t *testing.T) {
		s, port := startServer(t, ServerOptions{Cwd: t.TempDir(), Token: "a b+/"})
		if s.Origin() != fmt.Sprintf("http://127.0.0.1:%d", port) || s.Port() != port {
			t.Fatalf("Origin = %q, Port = %d", s.Origin(), s.Port())
		}
		if s.URL() != fmt.Sprintf("http://127.0.0.1:%d/?token=a%%20b%%2B%%2F", port) {
			t.Fatalf("URL = %q", s.URL())
		}
	})
}

// ---------------------------------------------------------------------------
// tests/panel-security.test.ts: the cases that need the running server.

// secServer is the TypeScript's beforeAll: the fixture UI, the real routes,
// an echo route, a stream, and a stream sharing its path with a POST.
func secServer(t *testing.T) (*Server, int, string, string) {
	t.Helper()
	base, ui := uiFixture(t)
	root, err := os.OpenRoot(ui)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	s, port := startServer(t, ServerOptions{
		Cwd:     base,
		Token:   testToken,
		Version: testVersion,
		UI:      root.FS(),
		Routes: func(ctx *Context) []Route {
			return append(BuildRoutes(ctx),
				Route{Method: POST, Path: "/api/echo", Handle: func(req Request) (Response, error) {
					return JSON(200, map[string]any{"got": req.Body}), nil
				}},
				Route{Method: GET, Path: "/api/events", Stream: true, Handle: func(Request) (Response, error) {
					return SSE(func(stream *SSEStream) error {
						_ = stream.Send("hello", map[string]any{"n": 1})
						stream.Close()
						return nil
					}), nil
				}},
				Route{Method: GET, Path: "/api/shared", Stream: true, Handle: func(Request) (Response, error) {
					return SSE(func(stream *SSEStream) error {
						_ = stream.Send("shared", map[string]any{"n": 1})
						stream.Close()
						return nil
					}), nil
				}},
				Route{Method: POST, Path: "/api/shared", Handle: func(req Request) (Response, error) {
					return JSON(200, map[string]any{"posted": req.Body}), nil
				}},
			)
		},
	})
	return s, port, base, ui
}

func TestPanelSecurityServer(t *testing.T) {
	s, port, base, ui := secServer(t)
	auth := hdr("x-kalfa-token", testToken)
	jsonAuth := hdr("x-kalfa-token", testToken, "content-type", "application/json")

	t.Run("listens on 127.0.0.1 and nowhere else", func(t *testing.T) {
		if host, _, _ := net.SplitHostPort(s.addr.String()); host != "127.0.0.1" {
			t.Fatalf("listening on %s", s.addr)
		}
		if !regexp.MustCompile(fmt.Sprintf(`^http://127\.0\.0\.1:%d/\?token=`, port)).MatchString(s.URL()) {
			t.Fatalf("URL = %q", s.URL())
		}
	})

	t.Run("refuses /api without a token with 401 and a JSON error", func(t *testing.T) {
		msg := expectError(t, raw(t, port, "/api/ping", rawOpts{}), 401, "unauthorized")
		if msg != "missing or wrong token — open the URL `kalfa panel` printed" {
			t.Fatalf("message = %q", msg)
		}
	})

	t.Run("refuses a wrong token, including one that is a prefix of the right one", func(t *testing.T) {
		for _, wrong := range []string{"wrong", testToken[:len(testToken)-1], testToken + "x"} {
			if res := raw(t, port, "/api/ping", rawOpts{headers: hdr("x-kalfa-token", wrong)}); res.status != 401 {
				t.Fatalf("token %q: status %d", wrong, res.status)
			}
		}
	})

	t.Run("answers ping with the right token in the header", func(t *testing.T) {
		res := raw(t, port, "/api/ping", rawOpts{headers: auth})
		if res.status != 200 {
			t.Fatalf("status = %d", res.status)
		}
		expectJSON(t, res.body, map[string]any{"ok": true, "version": testVersion, "cwd": base})
	})

	t.Run("does not accept ?token= on an ordinary endpoint", func(t *testing.T) {
		if res := raw(t, port, "/api/ping?token="+testToken, rawOpts{}); res.status != 401 {
			t.Fatalf("status = %d", res.status)
		}
	})

	t.Run("accepts ?token= on a server-sent-event endpoint, and only the right one", func(t *testing.T) {
		if res := raw(t, port, "/api/events?token=nope", rawOpts{}); res.status != 401 {
			t.Fatalf("wrong token: status = %d", res.status)
		}
		res := raw(t, port, "/api/events?token="+testToken, rawOpts{})
		if res.status != 200 {
			t.Fatalf("status = %d", res.status)
		}
		if !strings.HasPrefix(res.header.Get("Content-Type"), "text/event-stream") {
			t.Fatalf("Content-Type = %q", res.header.Get("Content-Type"))
		}
		if !strings.Contains(res.body, "event: hello\ndata: {\"n\":1}\n\n") {
			t.Fatalf("body = %q", res.body)
		}
	})

	t.Run("accepts ?token= only for the stream route the method selects, not for a POST sharing its path", func(t *testing.T) {
		stream := raw(t, port, "/api/shared?token="+testToken, rawOpts{})
		if stream.status != 200 || !strings.Contains(stream.body, "event: shared\n") {
			t.Fatalf("stream: %d %q", stream.status, stream.body)
		}
		post := raw(t, port, "/api/shared?token="+testToken, withBody("POST", hdr("content-type", "application/json"), `{"a":1}`))
		expectError(t, post, 401, "unauthorized")
		withHeader := raw(t, port, "/api/shared", withBody("POST", jsonAuth, `{"a":1}`))
		if withHeader.status != 200 {
			t.Fatalf("with the header: status = %d", withHeader.status)
		}
		expectJSON(t, withHeader.body, map[string]any{"posted": map[string]any{"a": 1}})
	})

	t.Run("refuses an unknown /api path without the token with 401, not 404", func(t *testing.T) {
		if res := raw(t, port, "/api/nope", rawOpts{}); res.status != 401 {
			t.Fatalf("without the token: %d", res.status)
		}
		if res := raw(t, port, "/api/nope", rawOpts{headers: auth}); res.status != 404 {
			t.Fatalf("with the token: %d", res.status)
		}
	})

	t.Run("serves static files without a token", func(t *testing.T) {
		res := raw(t, port, "/", rawOpts{})
		if res.status != 200 || !strings.Contains(res.body, "<title>ui</title>") {
			t.Fatalf("got %d %q", res.status, res.body)
		}
	})

	t.Run("accepts 127.0.0.1:<port> and localhost:<port>", func(t *testing.T) {
		for _, host := range []string{fmt.Sprintf("127.0.0.1:%d", port), fmt.Sprintf("localhost:%d", port)} {
			if res := raw(t, port, "/api/ping", rawOpts{headers: hdr("x-kalfa-token", testToken, "host", host)}); res.status != 200 {
				t.Fatalf("Host %s: %d", host, res.status)
			}
		}
	})

	for _, c := range []struct {
		label string
		host  string
	}{
		{"a foreign name", fmt.Sprintf("evil.example:%d", port)},
		{"a rebinding name with the right port", fmt.Sprintf("attacker.test:%d", port)},
		{"the right name on another port", fmt.Sprintf("127.0.0.1:%d", port+1)},
		{"no port", "127.0.0.1"},
		{"localhost with no port", "localhost"},
	} {
		t.Run("refuses "+c.label+" with 403, for the API and static files alike", func(t *testing.T) {
			api := raw(t, port, "/api/ping", rawOpts{headers: hdr("x-kalfa-token", testToken, "host", c.host)})
			expectError(t, api, 403, "forbidden_host")
			file := raw(t, port, "/index.html", rawOpts{headers: hdr("host", c.host)})
			if file.status != 403 {
				t.Fatalf("static: %d", file.status)
			}
		})
	}

	t.Run("accepts the panel’s own origin and a request with no Origin", func(t *testing.T) {
		res := raw(t, port, "/api/ping", rawOpts{headers: hdr("x-kalfa-token", testToken, "origin", fmt.Sprintf("http://127.0.0.1:%d", port))})
		if res.status != 200 {
			t.Fatalf("own origin: %d", res.status)
		}
		res = raw(t, port, "/api/ping", rawOpts{headers: hdr("x-kalfa-token", testToken,
			"host", fmt.Sprintf("localhost:%d", port), "origin", fmt.Sprintf("http://localhost:%d", port))})
		if res.status != 200 {
			t.Fatalf("localhost origin: %d", res.status)
		}
	})

	for _, c := range []struct{ label, host, origin string }{
		{"Host 127.0.0.1, Origin localhost", fmt.Sprintf("127.0.0.1:%d", port), fmt.Sprintf("http://localhost:%d", port)},
		{"Host localhost, Origin 127.0.0.1", fmt.Sprintf("localhost:%d", port), fmt.Sprintf("http://127.0.0.1:%d", port)},
	} {
		t.Run("refuses an Origin that is not the origin of the request’s own Host ("+c.label+") with 403", func(t *testing.T) {
			res := raw(t, port, "/api/ping", rawOpts{headers: hdr("x-kalfa-token", testToken, "host", c.host, "origin", c.origin)})
			expectError(t, res, 403, "forbidden_origin")
		})
	}

	for _, origin := range []string{"https://evil.example", "null", "http://127.0.0.1:1"} {
		t.Run("refuses Origin "+origin+" with 403", func(t *testing.T) {
			res := raw(t, port, "/api/ping", rawOpts{headers: hdr("x-kalfa-token", testToken, "origin", origin)})
			expectError(t, res, 403, "forbidden_origin")
		})
	}

	// Not a case of the TypeScript: Node joins repeated Origin headers with
	// ", ", so a request carrying the panel's own origin and another one
	// names no origin the panel accepts, whichever comes first.
	for _, c := range []struct{ label, first, second string }{
		{"its own origin first", fmt.Sprintf("http://127.0.0.1:%d", port), "https://evil.example"},
		{"its own origin second", "https://evil.example", fmt.Sprintf("http://127.0.0.1:%d", port)},
		{"its own origin twice", fmt.Sprintf("http://127.0.0.1:%d", port), fmt.Sprintf("http://127.0.0.1:%d", port)},
	} {
		t.Run("refuses repeated Origin headers ("+c.label+") with 403, as Node joins them", func(t *testing.T) {
			res := rawSocket(t, port, fmt.Sprintf("GET /api/ping HTTP/1.1\r\nhost: 127.0.0.1:%d\r\nx-kalfa-token: %s\r\n"+
				"origin: %s\r\norigin: %s\r\nconnection: close\r\n\r\n", port, testToken, c.first, c.second))
			expectError(t, res, 403, "forbidden_origin")
		})
	}

	// Node hands `OPTIONS *` to the panel's handler: past the Host and
	// Origin checks, the target is not /api, and static files are GET only.
	t.Run("answers OPTIONS * as a static request: 405 with Allow, the security headers and no-store", func(t *testing.T) {
		res := rawSocket(t, port, fmt.Sprintf("OPTIONS * HTTP/1.1\r\nhost: 127.0.0.1:%d\r\nconnection: close\r\n\r\n", port))
		expectError(t, res, 405, "method_not_allowed")
		if res.header.Get("Allow") != "GET, HEAD" || res.header.Get("Cache-Control") != "no-store" ||
			res.header.Get("X-Content-Type-Options") != "nosniff" || res.header.Get("Referrer-Policy") != "no-referrer" {
			t.Fatalf("headers: %v", res.header)
		}
	})

	t.Run("applies the Host and Origin checks to OPTIONS *", func(t *testing.T) {
		host := rawSocket(t, port, "OPTIONS * HTTP/1.1\r\nhost: evil.example\r\nconnection: close\r\n\r\n")
		expectError(t, host, 403, "forbidden_host")
		origin := rawSocket(t, port, fmt.Sprintf("OPTIONS * HTTP/1.1\r\nhost: 127.0.0.1:%d\r\norigin: https://evil.example\r\nconnection: close\r\n\r\n", port))
		expectError(t, origin, 403, "forbidden_origin")
	})

	t.Run("refuses a foreign-origin POST before it reaches the route", func(t *testing.T) {
		res := raw(t, port, "/api/echo", withBody("POST",
			hdr("x-kalfa-token", testToken, "origin", "https://evil.example", "content-type", "application/json"), `{"a":1}`))
		if res.status != 403 {
			t.Fatalf("status = %d", res.status)
		}
	})

	expectHeaders := func(t *testing.T, h http.Header) {
		t.Helper()
		if h.Get("Content-Security-Policy") != "default-src 'self'; img-src 'self' blob:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'" {
			t.Errorf("Content-Security-Policy = %q", h.Get("Content-Security-Policy"))
		}
		if h.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("X-Content-Type-Options = %q", h.Get("X-Content-Type-Options"))
		}
		if h.Get("Referrer-Policy") != "no-referrer" {
			t.Errorf("Referrer-Policy = %q", h.Get("Referrer-Policy"))
		}
	}

	for _, c := range []struct {
		label  string
		send   func(t *testing.T) rawResponse
		status int
	}{
		{"a static file (200)", func(t *testing.T) rawResponse { return raw(t, port, "/", rawOpts{}) }, 200},
		{"a missing static file (404)", func(t *testing.T) rawResponse { return raw(t, port, "/nope.html", rawOpts{}) }, 404},
		{"an API answer (200)", func(t *testing.T) rawResponse { return raw(t, port, "/api/ping", rawOpts{headers: auth}) }, 200},
		{"a missing token (401)", func(t *testing.T) rawResponse { return raw(t, port, "/api/ping", rawOpts{}) }, 401},
		{"a forged Host (403)", func(t *testing.T) rawResponse {
			return raw(t, port, "/", rawOpts{headers: hdr("host", "evil.example")})
		}, 403},
		{"a foreign Origin (403)", func(t *testing.T) rawResponse {
			return raw(t, port, "/api/ping", rawOpts{headers: hdr("x-kalfa-token", testToken, "origin", "https://x.example")})
		}, 403},
		{"an event stream (200)", func(t *testing.T) rawResponse {
			return raw(t, port, "/api/events?token="+testToken, rawOpts{})
		}, 200},
		{"malformed JSON (400)", func(t *testing.T) rawResponse {
			return raw(t, port, "/api/echo", withBody("POST", jsonAuth, "{"))
		}, 400},
	} {
		t.Run("on "+c.label, func(t *testing.T) {
			res := c.send(t)
			if res.status != c.status {
				t.Fatalf("status = %d, want %d", res.status, c.status)
			}
			expectHeaders(t, res.header)
		})
	}

	// net/http answers these three before any handler runs, with its own
	// status and no panel headers or JSON: ADR 0269. Node answers them
	// through the panel's checks (ADR 0039); the Go port cannot.
	expectGoAnswer := func(t *testing.T, res rawResponse, status int) {
		t.Helper()
		if res.status != status {
			t.Fatalf("status = %d, want net/http's %d (ADR 0269)", res.status, status)
		}
		if res.header.Get("Content-Security-Policy") != "" || strings.HasPrefix(res.body, "{") {
			t.Fatalf("the panel answered, not net/http: %v %q", res.header, res.body)
		}
	}

	for _, c := range []struct {
		label  string
		send   func(t *testing.T) rawResponse
		status int
	}{
		{"an HTTP/1.1 request to the API with no Host header", func(t *testing.T) rawResponse {
			return rawSocket(t, port, "GET /api/ping HTTP/1.1\r\nx-kalfa-token: "+testToken+"\r\nConnection: close\r\n\r\n")
		}, 400},
		{"an HTTP/1.1 request for a static file with no Host header", func(t *testing.T) rawResponse {
			return rawSocket(t, port, "GET / HTTP/1.1\r\nConnection: close\r\n\r\n")
		}, 400},
		{"an unsupported Expect header", func(t *testing.T) rawResponse {
			return raw(t, port, "/api/ping", rawOpts{headers: hdr("x-kalfa-token", testToken, "expect", "x-unsupported")})
		}, 417},
	} {
		t.Run("answers "+c.label+" with the panel’s own status, headers and JSON error", func(t *testing.T) {
			// Go: net/http's own 400 or 417, per ADR 0269.
			expectGoAnswer(t, c.send(t), c.status)
		})
	}

	t.Run("documents the panel 417 for unsupported expectations as an option under RFC 9110", func(t *testing.T) {
		// Go: the 417 is net/http's (ADR 0269), still a 417.
		res := raw(t, port, "/", rawOpts{headers: hdr("expect", "x-unsupported")})
		expectGoAnswer(t, res, 417)

		// The TypeScript reads ADR 0039 through /api/docs/file, a data route
		// a later task ports; until then the record is read from disk.
		text, err := os.ReadFile(filepath.Join("..", "..", "docs", "adr", "0039-node-pre-handler-answers-go-through-the-panel-admission-checks.md"))
		if err != nil {
			t.Fatal(err)
		}
		adr := strings.Join(strings.Fields(string(text)), " ")
		rfc := "https://www.rfc-editor.org/rfc/rfc9110.html#section-10.1.1"
		for _, want := range []string{
			fmt.Sprintf("[RFC 9110 §10.1.1](%s) permits a `%d` response", rfc, res.status),
			fmt.Sprintf("The panel returns `%d` to tell clients that their expectation could not be met.", res.status),
		} {
			if !strings.Contains(adr, want) {
				t.Errorf("ADR 0039 does not say %q", want)
			}
		}
	})

	t.Run("applies the Host and Origin checks before answering an unsupported Expect header", func(t *testing.T) {
		// Go: net/http answers 417 before the Host and Origin checks can
		// run (ADR 0269), so both requests get its 417, not the panel's 403.
		host := raw(t, port, "/api/ping", rawOpts{headers: hdr("x-kalfa-token", testToken, "host", "evil.example", "expect", "x-unsupported")})
		expectGoAnswer(t, host, 417)
		origin := raw(t, port, "/api/ping", rawOpts{headers: hdr("x-kalfa-token", testToken, "origin", "https://evil.example", "expect", "x-unsupported")})
		expectGoAnswer(t, origin, 417)
	})

	t.Run("still serves a request that sends Expect: 100-continue", func(t *testing.T) {
		res := raw(t, port, "/api/echo", withBody("POST",
			hdr("x-kalfa-token", testToken, "content-type", "application/json", "expect", "100-continue"), `{"a":1}`))
		if res.status != 200 {
			t.Fatalf("status = %d", res.status)
		}
		expectJSON(t, res.body, map[string]any{"got": map[string]any{"a": 1}})
	})

	for _, target := range []string{
		"/../secret.json",
		"/css/../../secret.json",
		"/%2e%2e/secret.json",
		"/%2E%2E/secret.json",
		"/css/%2e%2e/%2e%2e/secret.json",
		"/%2e%2e%2fsecret.json",
		"/..%2fsecret.json",
		"/..%5csecret.json",
		`/..\secret.json`,
		`/css\..\..\secret.json`,
		"/%5c..%5csecret.json",
		"//etc/passwd",
		"/%2fetc%2fpasswd",
		"/C:/Windows/win.ini",
		"/C:%5cWindows%5cwin.ini",
		"/" + encodeURIComponent(filepath.Join(os.TempDir(), "x")),
		"/css/%00a.css",
		"/%",
		"/./index.html",
	} {
		t.Run("answers "+target+" with 404 and nothing from outside the UI directory", func(t *testing.T) {
			res := raw(t, port, target, rawOpts{})
			want := 404
			if target == "/%" {
				// Go: net/http refuses a target that does not parse with
				// its own 400 before the handler runs (ADR 0269).
				want = 400
			}
			if res.status != want {
				t.Fatalf("status = %d, want %d", res.status, want)
			}
			if strings.Contains(res.body, "SECRET-OUTSIDE-UI") {
				t.Fatal("served a file from outside the UI")
			}
		})
	}

	t.Run("serves a file inside, with its content type and no caching", func(t *testing.T) {
		res := raw(t, port, "/css/a.css", rawOpts{})
		if res.status != 200 || res.header.Get("Content-Type") != "text/css; charset=utf-8" || res.header.Get("Cache-Control") != "no-store" {
			t.Fatalf("got %d %v", res.status, res.header)
		}
	})

	t.Run("does not serve a file whose type is not on the list", func(t *testing.T) {
		if res := raw(t, port, "/notes.txt", rawOpts{}); res.status != 404 {
			t.Fatalf("status = %d", res.status)
		}
	})

	t.Run("serves the absolute path of a file that exists inside the UI only through the UI path", func(t *testing.T) {
		target := "/" + filepath.ToSlash(filepath.Join(ui, "index.html"))
		if res := raw(t, port, target, rawOpts{}); res.status != 404 {
			t.Fatalf("%s: status = %d", target, res.status)
		}
	})

	// docs/PANEL.md's limit, owned by the test: deriving it from the
	// server's constant would let a changed limit pass.
	const specBodyLimit = 1_048_576
	post := func(t *testing.T, body string, contentType string) rawResponse {
		return raw(t, port, "/api/echo", withBody("POST", hdr("x-kalfa-token", testToken, "content-type", contentType), body))
	}

	t.Run("parses a JSON body and hands it to the route", func(t *testing.T) {
		res := post(t, `{"a":[1,2]}`, "application/json")
		if res.status != 200 {
			t.Fatalf("status = %d", res.status)
		}
		expectJSON(t, res.body, map[string]any{"got": map[string]any{"a": []any{1, 2}}})
	})

	t.Run("refuses a body over 1 MB with 413 as a JSON error", func(t *testing.T) {
		expectError(t, post(t, strings.Repeat(" ", specBodyLimit+1), "application/json"), 413, "payload_too_large")
	})

	t.Run("accepts a body of exactly 1 MB", func(t *testing.T) {
		payload := `"` + strings.Repeat("a", specBodyLimit-2) + `"`
		if len(payload) != specBodyLimit {
			t.Fatal("payload size")
		}
		if res := post(t, payload, "application/json"); res.status != 200 {
			t.Fatalf("status = %d", res.status)
		}
	})

	t.Run("refuses malformed JSON with 400 as a JSON error", func(t *testing.T) {
		msg := expectError(t, post(t, `{"a": `, "application/json"), 400, "bad_json")
		if !strings.HasPrefix(msg, "request body is not valid JSON: ") {
			t.Fatalf("message = %q", msg)
		}
	})

	t.Run("refuses a POST that is not content-type: application/json", func(t *testing.T) {
		expectError(t, post(t, "a=1", "application/x-www-form-urlencoded"), 415, "unsupported_media_type")
	})

	t.Run("refuses a state-changing method on a GET route", func(t *testing.T) {
		if res := raw(t, port, "/api/ping", withBody("POST", jsonAuth, "{}")); res.status != 405 {
			t.Fatalf("status = %d", res.status)
		}
	})
}

// ---------------------------------------------------------------------------
// tests/panel-ui-static.test.ts: 'panel UI: served', against the embedded UI.

func TestPanelUIServed(t *testing.T) {
	_, port := startServer(t, ServerOptions{Cwd: t.TempDir(), Token: testToken})
	types := map[string]string{
		".css":  "text/css; charset=utf-8",
		".js":   "text/javascript; charset=utf-8",
		".svg":  "image/svg+xml",
		".html": "text/html; charset=utf-8",
	}

	t.Run("GET / and every css, js and svg file under internal/panelui/ui answer 200 with the right Content-Type", func(t *testing.T) {
		root := raw(t, port, "/", rawOpts{})
		if root.status != 200 || root.header.Get("Content-Type") != "text/html; charset=utf-8" {
			t.Fatalf("GET / = %d %q", root.status, root.header.Get("Content-Type"))
		}
		// The files on disk, not the embedded ones: a file the embed
		// patterns dropped must fail here.
		dir := filepath.Join("..", "panelui", "ui")
		count := 0
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			rel, err := filepath.Rel(dir, p)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			want, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			count++
			res := raw(t, port, "/"+rel, rawOpts{})
			if res.status != 200 {
				t.Errorf("%s: status %d", rel, res.status)
			}
			if got := res.header.Get("Content-Type"); got != types[path.Ext(rel)] {
				t.Errorf("%s: Content-Type %q", rel, got)
			}
			if !bytes.Equal([]byte(res.body), want) {
				t.Errorf("%s: body differs from the file", rel)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if count == 0 {
			t.Fatal("no UI files found")
		}
	})

	t.Run("HEAD answers like GET without a body", func(t *testing.T) {
		res := raw(t, port, "/css/base.css", rawOpts{method: "HEAD"})
		if res.status != 200 || res.header.Get("Content-Type") != "text/css; charset=utf-8" || res.body != "" {
			t.Fatalf("got %d %q %d bytes", res.status, res.header.Get("Content-Type"), len(res.body))
		}
		info, err := os.Stat(filepath.Join("..", "panelui", "ui", "css", "base.css"))
		if err != nil {
			t.Fatal(err)
		}
		if res.header.Get("Content-Length") != fmt.Sprint(info.Size()) {
			t.Fatalf("Content-Length = %q, want %d", res.header.Get("Content-Length"), info.Size())
		}
	})

	t.Run("POST to a static path is 405 with Allow: GET, HEAD", func(t *testing.T) {
		res := raw(t, port, "/index.html", withBody("POST", hdr("content-type", "application/json"), "{}"))
		if msg := expectError(t, res, 405, "method_not_allowed"); msg != "static files are GET only" {
			t.Fatalf("message = %q", msg)
		}
		if res.header.Get("Allow") != "GET, HEAD" {
			t.Fatalf("Allow = %q", res.header.Get("Allow"))
		}
	})
}
