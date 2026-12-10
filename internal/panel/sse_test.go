package panel

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// sseGolden is what src/panel/sse.ts's openSse wrote for the calls in
// TestSSEWireFormat, captured by running the built dist/panel/sse.js against
// a fake response (end() is not part of the bytes).
const sseGolden = ": open\n\n" +
	"event: hello\ndata: {\"n\":1,\"b\":\"x<y>&\",\"u\":\" \",\"f\":1.5,\"z\":[true,null]}\n\n" +
	"event: text\ndata: line1\ndata: line2\ndata: line3\ndata: line4\n\n" +
	"event: empty\ndata: \n\n" +
	"id: id\nevent: evil\ndata: x\n\n" +
	"id: 7\nevent: num\ndata: 42\n\n" +
	"event: null\ndata: null\n\n" +
	": \n\n" +
	": keep-alive\n\n" +
	": a  b\n\n"

func TestSSEWireFormat(t *testing.T) {
	rec := httptest.NewRecorder()
	s := OpenSSE(rec, map[string]string{"X-A": "1", "Cache-Control": "max-age=5"})

	hello := jsstr.NewObject()
	hello.Set("n", 1)
	hello.Set("b", "x<y>&")
	hello.Set("u", " ")
	hello.Set("f", 1.5)
	hello.Set("z", []any{true, nil})
	steps := []error{
		s.Send("hello", hello),
		s.Send("text", "line1\r\nline2\rline3\nline4"),
		s.Send("empty", ""),
		s.SendID("ev\r\nil", "x", "i\nd"),
		s.SendID("num", 42, "7"),
		s.Send("null", nil),
	}
	for i, err := range steps {
		if err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
	}
	s.Comment("")
	s.Comment("keep-alive")
	s.Comment("a\r\nb")
	s.Close()
	if err := s.Send("after", "close"); err != nil {
		t.Fatal(err)
	}
	s.Comment("after close")

	if got := rec.Body.String(); got != sseGolden {
		t.Fatalf("wire bytes:\n got %q\nwant %q", got, sseGolden)
	}
	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	wantHeaders := map[string]string{
		"X-A":           "1",
		"Cache-Control": "no-store",
		"Content-Type":  "text/event-stream; charset=utf-8",
		"Connection":    "keep-alive",
	}
	for name, value := range wantHeaders {
		if got := rec.Header().Get(name); got != value {
			t.Errorf("header %s = %q, want %q", name, got, value)
		}
	}
	if !rec.Flushed {
		t.Error("not flushed")
	}
}

// flushCounter counts flushes, to check every write is flushed.
type flushCounter struct {
	*httptest.ResponseRecorder
	flushes int
	writes  int
}

func (f *flushCounter) Write(b []byte) (int, error) {
	f.writes++
	return f.ResponseRecorder.Write(b)
}

func (f *flushCounter) Flush() {
	f.flushes++
	f.ResponseRecorder.Flush()
}

func TestSSEFlushesEveryWrite(t *testing.T) {
	w := &flushCounter{ResponseRecorder: httptest.NewRecorder()}
	s := OpenSSE(w, nil)
	_ = s.Send("a", "1")
	s.Comment("x")
	if w.writes != 3 || w.flushes != 3 {
		t.Fatalf("writes %d, flushes %d", w.writes, w.flushes)
	}
}

func TestSSECloseRunsCleanupsOnce(t *testing.T) {
	s := OpenSSE(httptest.NewRecorder(), nil)
	var order []int
	s.OnClose(func() { order = append(order, 1) })
	s.OnClose(func() { panic("a failing cleanup") })
	s.OnClose(func() { order = append(order, 2) })
	s.Close()
	s.Close()
	s.Abort()
	if len(order) != 2 || order[0] != 1 || order[1] != 2 {
		t.Fatalf("cleanups ran %v", order)
	}
	if !s.Closed() || s.Aborted() {
		t.Fatalf("closed %v aborted %v", s.Closed(), s.Aborted())
	}
	select {
	case <-s.Done():
	default:
		t.Fatal("Done not closed")
	}
	ran := false
	s.OnClose(func() { ran = true })
	if !ran {
		t.Fatal("OnClose after close did not run at once")
	}
}

// failingWriter is a client that has gone away.
type failingWriter struct{ *httptest.ResponseRecorder }

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

func TestSSEFailedWriteAborts(t *testing.T) {
	s := OpenSSE(failingWriter{httptest.NewRecorder()}, nil)
	if !s.Closed() || !s.Aborted() {
		t.Fatalf("closed %v aborted %v", s.Closed(), s.Aborted())
	}
}

func TestSSEKeepAlive(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := OpenSSE(w, nil)
		s.KeepAlive(10 * time.Millisecond)
		select {
		case <-r.Context().Done():
			s.Close()
		case <-time.After(5 * time.Second):
			s.Close()
		}
		<-s.Done()
	}))
	defer srv.Close()

	res, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	buf := make([]byte, 0, 64)
	chunk := make([]byte, 64)
	for len(buf) < len(": open\n\n: keep-alive\n\n") {
		n, err := res.Body.Read(chunk)
		if err != nil {
			t.Fatal(err)
		}
		buf = append(buf, chunk[:n]...)
	}
	if got := string(buf[:len(": open\n\n: keep-alive\n\n")]); got != ": open\n\n: keep-alive\n\n" {
		t.Fatalf("got %q", got)
	}
}

func TestSSEWriteTimeoutAbortsASlowClient(t *testing.T) {
	result := make(chan *SSEStream, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := OpenSSE(w, nil)
		s.SetWriteTimeout(100 * time.Millisecond)
		big := strings.Repeat("x", 64*1024)
		for i := 0; i < 10000 && !s.Closed(); i++ {
			_ = s.Send("output", big)
		}
		result <- s
		if s.Aborted() {
			panic(http.ErrAbortHandler)
		}
	}))
	defer srv.Close()

	// A client that sends a request and never reads the answer.
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n")); err != nil {
		t.Fatal(err)
	}

	select {
	case s := <-result:
		if !s.Aborted() {
			t.Fatal("a client that never reads was not aborted")
		}
		select {
		case <-s.Done():
		case <-time.After(5 * time.Second):
			t.Fatal("Done not closed after abort")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the stream never gave up on a client that never reads")
	}
}

func TestSSEWriteTimeoutDoesNotOutliveAWrite(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := OpenSSE(w, nil)
		s.SetWriteTimeout(50 * time.Millisecond)
		_ = s.Send("a", "1")
		time.Sleep(200 * time.Millisecond) // idle past the deadline, then end: the server's last flush must not inherit it
		s.Close()
	}))
	defer srv.Close()
	res, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if want := ": open\n\nevent: a\ndata: 1\n\n"; string(body) != want {
		t.Fatalf("got %q, want %q", body, want)
	}
}
