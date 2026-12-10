package panel

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// SSEStream is server-sent events: one open response the server writes
// event:/data: frames to, in the wire format of src/panel/sse.ts.
//
// A stream ends three ways — the handler closes it (a job's exit event), the
// client goes away, or the panel shuts down — and every cleanup registered
// with OnClose runs exactly once, whichever came first. OpenSSE is not given
// the request, so noticing the client going away is the server's job: it
// calls Close when the request's context is done (a failed write also closes
// the stream). The server's handler must not return before Done is closed,
// and when Aborted reports true it drops the connection
// (panic(http.ErrAbortHandler)) instead of ending the response. See ADR 0266.
type SSEStream struct {
	w  http.ResponseWriter
	rc *http.ResponseController

	// writeMu serialises writes; it is held across one write and its flush.
	writeMu sync.Mutex

	mu           sync.Mutex
	closed       bool
	aborted      bool
	cleanups     []func()
	writeTimeout time.Duration
	done         chan struct{}
}

// OpenSSE writes the event-stream status and headers — the given ones first,
// then Content-Type, Cache-Control and Connection, which override them — and
// an ": open" comment, flushed at once so the client's open event fires
// before the first event.
func OpenSSE(w http.ResponseWriter, headers map[string]string) *SSEStream {
	h := w.Header()
	for name, value := range headers {
		h.Set(name, value)
	}
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	s := &SSEStream{w: w, rc: http.NewResponseController(w), done: make(chan struct{})}
	s.write(": open\n\n")
	return s
}

var (
	stripCRLF   = strings.NewReplacer("\r", "", "\n", "")
	spaceCRLF   = strings.NewReplacer("\r", " ", "\n", " ")
	newlineCRLF = strings.NewReplacer("\r\n", "\n", "\r", "\n")
)

// Send sends one event. data is written as is when it is a string, and
// JSON-encoded as JSON.stringify would otherwise (through jsstr; a Go map's
// keys come out sorted, so use *jsstr.Object or a struct when order
// matters). An error is a value that cannot be encoded; nothing is sent.
func (s *SSEStream) Send(event string, data any) error {
	return s.send(event, data, nil)
}

// SendID sends one event with an id: line.
func (s *SSEStream) SendID(event string, data any, id string) error {
	return s.send(event, data, &id)
}

func (s *SSEStream) send(event string, data any, id *string) error {
	frame, err := encodeFrame(event, data, id)
	if err != nil {
		return err
	}
	s.write(frame)
	return nil
}

// encodeFrame is the wire text of one event, as send writes it.
func encodeFrame(event string, data any, id *string) (string, error) {
	payload, ok := data.(string)
	if !ok {
		v, err := jsstr.FromGo(data)
		if err != nil {
			return "", err
		}
		payload = jsstr.Encode(v)
	}
	var frame strings.Builder
	if id != nil {
		frame.WriteString("id: " + stripCRLF.Replace(*id) + "\n")
	}
	frame.WriteString("event: " + stripCRLF.Replace(event) + "\n")
	for _, line := range strings.Split(newlineCRLF.Replace(payload), "\n") {
		frame.WriteString("data: " + line + "\n")
	}
	frame.WriteString("\n")
	return frame.String(), nil
}

// Comment writes a comment line — ignored by EventSource, used as a
// keep-alive. CR and LF in text become spaces.
func (s *SSEStream) Comment(text string) {
	s.write(commentFrame(text))
}

// commentFrame is the wire text of one comment, as Comment writes it.
func commentFrame(text string) string {
	return ": " + spaceCRLF.Replace(text) + "\n\n"
}

// KeepAlive writes a ": keep-alive" comment every interval until the stream
// closes.
func (s *SSEStream) KeepAlive(interval time.Duration) {
	ticker := time.NewTicker(interval)
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-ticker.C:
				s.Comment("keep-alive")
			case <-stop:
				return
			}
		}
	}()
	s.OnClose(func() {
		ticker.Stop()
		close(stop)
	})
}

// SetWriteTimeout bounds every later write: one the client does not take
// within d aborts the stream. It is the Go form of keepAlive's
// maxPendingBytes and the pendingBytes check (ADR 0266): Go blocks a write
// to a slow client instead of queueing it, so the limit is on time, not
// bytes. Zero, the default, means no limit.
func (s *SSEStream) SetWriteTimeout(d time.Duration) {
	s.mu.Lock()
	s.writeTimeout = d
	s.mu.Unlock()
}

// OnClose runs fn once when the stream closes, for any reason; at once if it
// already has.
func (s *SSEStream) OnClose(fn func()) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		fn()
		return
	}
	s.cleanups = append(s.cleanups, fn)
	s.mu.Unlock()
}

// Close ends the stream from the server side. It waits for a write in
// progress, so nothing is written after it returns.
func (s *SSEStream) Close() { s.finish(false) }

// Abort drops the stream at once: a write blocked on a slow client is cut
// short, and the server drops the connection rather than ending the
// response.
func (s *SSEStream) Abort() { s.finish(true) }

// Closed reports whether the stream has closed.
func (s *SSEStream) Closed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// Aborted reports whether the stream was aborted (Abort or a failed write).
func (s *SSEStream) Aborted() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.aborted
}

// Done is closed once the stream has closed and its cleanups have run.
func (s *SSEStream) Done() <-chan struct{} { return s.done }

func (s *SSEStream) finish(abort bool) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.aborted = abort
	cleanups := s.cleanups
	s.cleanups = nil
	s.mu.Unlock()

	if abort {
		// Unblock a write stuck on the client; unsupported writers ignore it.
		_ = s.rc.SetWriteDeadline(time.Now())
	}
	// Wait for a write in progress; later writes see closed and do nothing.
	s.writeMu.Lock()
	s.writeMu.Unlock()

	for _, fn := range cleanups {
		runCleanup(fn)
	}
	close(s.done)
}

// runCleanup runs one cleanup; a failing one must not stop the others.
func runCleanup(fn func()) {
	defer func() { _ = recover() }()
	fn()
}

func (s *SSEStream) write(text string) {
	s.writeMu.Lock()
	s.mu.Lock()
	closed, timeout := s.closed, s.writeTimeout
	s.mu.Unlock()
	if closed {
		s.writeMu.Unlock()
		return
	}
	if timeout > 0 {
		_ = s.rc.SetWriteDeadline(time.Now().Add(timeout))
	}
	_, err := s.w.Write([]byte(text))
	if err == nil {
		if ferr := s.rc.Flush(); ferr != nil && !errors.Is(ferr, http.ErrNotSupported) {
			err = ferr
		}
	}
	if err == nil && timeout > 0 {
		// The deadline bounds this write only: an idle stream, the server's
		// last flush and a reused connection must not inherit it.
		_ = s.rc.SetWriteDeadline(time.Time{})
	}
	s.writeMu.Unlock()
	if err != nil {
		s.Abort()
	}
}
