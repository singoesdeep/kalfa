package panel

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// The journal cases of tests/panel-data.test.ts ('GET /api/journal: events
// for a run...' and 'survives journal entries that are JSON but not
// events...') and every case of tests/panel-journal-stream.test.ts, named
// after the originals.

func TestPanelDataJournal(t *testing.T) {
	t.Parallel()

	t.Run("survives journal entries that are JSON but not events: reported as a problem, later events still served", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		appendText(t, f.journal, strings.Join([]string{
			"[1, 2, 3]",
			"42",
			"null",
			`"a string"`,
			jsonLine(t, ev("type", "task_done", "at", "x", "runId", 7)),
			jsonLine(t, ev("type", "task_done", "runId", repoRunID)),
			jsonLine(t, ev("type", "task_done", "at", "x", "runId", repoRunID, "taskId", ev("nested", true))),
			// Well-formed at the top, odd inside: describe would throw on these.
			jsonLine(t, ev("at", "2026-12-01T12:30:00.000Z", "runId", repoRunID, "type", "gates_done", "taskId", "R1", "results", "oops")),
			jsonLine(t, ev("at", "2026-12-01T12:30:01.000Z", "runId", repoRunID, "type", "task_landed", "taskId", "R1", "over", "R2")),
			jsonLine(t, ev("at", "2026-12-01T12:31:00.000Z", "runId", repoRunID, "type", "task_done", "taskId", "R1", "attempt", 1, "commit", "0123456789ab")),
		}, "\n")+"\n")
		p := startPanel(t, f.cwd, DataDeps{})

		res := p.get("/api/journal")
		wantStatus(t, res, 200, "/api/journal")
		wantEqual(t, at(res.body, "problem"), "7 journal entries are not a valid event and were skipped", "problem")
		wantEqual(t, listed(at(res.body, "events"), "seq"), []any{3.0, 4.0, 5.0, 6.0, 7.0}, "seqs")
		wantEqual(t, at(res.body, "events", 2, "seq"), 5.0, "events[2].seq")
		wantEqual(t, at(res.body, "events", 2, "description"), nil, "events[2].description")
		wantEqual(t, at(res.body, "events", 3, "seq"), 6.0, "events[3].seq")
		wantEqual(t, at(res.body, "events", 3, "description"), nil, "events[3].description")
		wantEqual(t, at(res.body, "events", 4, "description"), "R1/1 DONE 01234567", "events[4].description")

		wantStatus(t, p.get("/api/runs"), 200, "/api/runs")
		detail := p.get("/api/runs/" + repoRunID)
		wantStatus(t, detail, 200, "run detail")
		wantEqual(t, at(detail.body, "goal"), "Ship the thing", "goal")
		// The TypeScript case also checks GET /api/overview is 200; that
		// assertion returns when the overview route is ported.
	})

	t.Run("GET /api/journal: events for a run with their one-line descriptions, after a sequence number", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		p := startPanel(t, f.cwd, DataDeps{})

		current := p.get("/api/journal")
		wantEqual(t, at(current.body, "runId"), repoRunID, "runId")
		wantEqual(t, listed(at(current.body, "events"), "seq"), []any{3.0, 4.0}, "seqs")
		wantEqual(t, at(current.body, "events", 0, "description"), "run started — 3 tasks on kalfa/x", "events[0].description")
		wantEqual(t, at(current.body, "events", 1, "description"), "R2/1 DONE abcdef01", "events[1].description")
		wantEqual(t, at(current.body, "events", 1, "event", "type"), "task_done", "events[1].event.type")
		// Not in the TypeScript case: the event is the line as written,
		// keys in its order, and the body's keys are in the TypeScript's.
		wantEqual(t, current.text[:len(`{"runId":"`+repoRunID+`","events":[{"seq":3,"event":{"at":`)], `{"runId":"`+repoRunID+`","events":[{"seq":3,"event":{"at":`, "body start")
		if !strings.HasSuffix(current.text, `"description":"R2/1 DONE abcdef01"}],"problem":null}`) {
			t.Fatalf("body = %s", current.text)
		}

		parent := p.get("/api/journal?runId=" + repoParentID)
		types := []any{}
		for _, e := range at(parent.body, "events").([]any) {
			types = append(types, at(e, "event", "type"))
		}
		wantEqual(t, types, []any{"run_start", "run_end"}, "parent types")
		wantEqual(t, at(parent.body, "events", 1, "description"), "run finished", "parent events[1].description")

		after := p.get("/api/journal?after=3")
		wantEqual(t, listed(at(after.body, "events"), "seq"), []any{4.0}, "after=3 seqs")

		wantStatus(t, p.get("/api/journal?after=-1"), 400, "after=-1")
		wantStatus(t, p.get("/api/journal?runId=.."), 404, "runId=..")
		wantStatus(t, p.get("/api/journal?runId=nope"), 404, "runId=nope")
	})
}

// sseClient is the stream test's Client: one request over its own
// connection, with everything received kept.
type sseClient struct {
	t      *testing.T
	conn   net.Conn
	res    *http.Response
	mu     sync.Mutex
	got    strings.Builder
	notify chan struct{}
	closed chan struct{}
}

func connectSSE(t *testing.T, port int, target string) *sseClient {
	t.Helper()
	conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if _, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nhost: 127.0.0.1:%d\r\nconnection: close\r\n\r\n", target, port); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	res, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: "GET"})
	if err != nil {
		t.Fatal(err)
	}
	c := &sseClient{t: t, conn: conn, res: res, notify: make(chan struct{}, 1), closed: make(chan struct{})}
	go func() {
		defer close(c.closed)
		buf := make([]byte, 4096)
		for {
			n, err := res.Body.Read(buf)
			if n > 0 {
				c.mu.Lock()
				c.got.Write(buf[:n])
				c.mu.Unlock()
				select {
				case c.notify <- struct{}{}:
				default:
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return c
}

// waitFor returns everything received once pattern has appeared.
func (c *sseClient) waitFor(pattern string) string {
	c.t.Helper()
	re := regexp.MustCompile(pattern)
	deadline := time.After(5 * time.Second)
	for {
		c.mu.Lock()
		got := c.got.String()
		c.mu.Unlock()
		if re.MatchString(got) {
			return got
		}
		select {
		case <-c.notify:
		case <-c.closed:
			c.mu.Lock()
			got := c.got.String()
			c.mu.Unlock()
			if re.MatchString(got) {
				return got
			}
			c.t.Fatalf("stream closed waiting for %s; got:\n%s", pattern, got)
		case <-deadline:
			c.t.Fatalf("timed out waiting for %s; got:\n%s", pattern, got)
		}
	}
}

// destroy is req.destroy(), waiting for the close.
func (c *sseClient) destroy() {
	c.conn.Close()
	<-c.closed
}

func streamTarget(p *testPanel, extra string) string {
	return "/api/journal/stream?token=" + url.QueryEscape(p.server.Token()) + extra
}

// liveTimers counts the goroutines that are the stream's timers — the
// journal poll and the keep-alive — the Go form of the TypeScript's
// wrapped setInterval/clearInterval (see ADR 0274).
func liveTimers() int {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	n := 0
	for _, g := range strings.Split(string(buf), "\n\n") {
		if strings.Contains(g, "panel.(*journalFollower).run(") || strings.Contains(g, "panel.(*SSEStream).KeepAlive.func") {
			n++
		}
	}
	return n
}

// waitTimers waits up to a second for liveTimers to be want.
func waitTimers(want int) int {
	got := liveTimers()
	for i := 0; i < 200 && got != want; i++ {
		time.Sleep(5 * time.Millisecond)
		got = liveTimers()
	}
	return got
}

func TestPanelJournalStream(t *testing.T) {
	t.Parallel()
	fast := DataDeps{PollInterval: 20 * time.Millisecond}

	t.Run("delivers an event appended after the client connected, with its description, and only that", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		p := startPanel(t, f.cwd, fast)
		client := connectSSE(t, p.port, streamTarget(p, ""))
		wantEqual(t, client.res.StatusCode, 200, "status")
		wantEqual(t, client.res.Header.Get("Content-Type"), "text/event-stream; charset=utf-8", "content-type")
		client.waitFor(`: open`)

		appendText(t, f.journal, jsonLine(t, ev("at", "2026-12-01T12:30:00.000Z", "runId", repoRunID, "type", "task_blocked", "taskId", "R1", "attempt", 2, "reason", "gates kept failing"))+"\n")
		got := client.waitFor(`event: journal`)
		frame := got[strings.Index(got, "id: "):]
		if !regexp.MustCompile(`^id: 5\nevent: journal\ndata: `).MatchString(frame) {
			t.Fatalf("frame = %q", frame)
		}
		var data map[string]any
		if err := json.Unmarshal([]byte(regexp.MustCompile(`data: (.*)\n`).FindStringSubmatch(frame)[1]), &data); err != nil {
			t.Fatal(err)
		}
		wantEqual(t, data["seq"], 5.0, "seq")
		wantEqual(t, at(data, "event", "type"), "task_blocked", "event.type")
		wantEqual(t, data["description"], "R1/2 BLOCKED — gates kept failing", "description")
		// The backlog is not replayed on the stream.
		if strings.Contains(got, "run_start") {
			t.Fatalf("backlog replayed:\n%s", got)
		}
		client.destroy()
	})

	t.Run("keeps streaming past entries that are not events, reports them, and the server stays up", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		p := startPanel(t, f.cwd, fast)
		client := connectSSE(t, p.port, streamTarget(p, ""))
		client.waitFor(`: open`)

		appendText(t, f.journal, strings.Join([]string{"[1]", "42", jsonLine(t, ev("type", "run_end", "runId", nil, "at", "x"))}, "\n")+"\n")
		appendText(t, f.journal, jsonLine(t, ev("at", "x", "runId", repoRunID, "type", "gates_done", "taskId", "R1", "results", "oops"))+"\n")
		appendText(t, f.journal, jsonLine(t, ev("at", "y", "runId", repoRunID, "type", "task_blocked", "taskId", "R1", "reason", "still here"))+"\n")
		client.waitFor(`BLOCKED — still here`)
		// The problem frame is written after the poll's events and can
		// arrive in a later chunk than the last of them.
		got := client.waitFor(`event: problem\ndata: .*not a valid event`)
		if !strings.Contains(got, "id: 5\n") || !strings.Contains(got, "id: 6\n") {
			t.Fatalf("got:\n%s", got)
		}

		// The process did not die and the server still answers.
		wantStatus(t, p.get("/api/journal"), 200, "/api/journal")
		client.destroy()
	})

	t.Run("filters by runId, and refuses a runId that is not a run", func(t *testing.T) {
		t.Parallel()
		f := fabricate(t)
		p := startPanel(t, f.cwd, fast)
		client := connectSSE(t, p.port, streamTarget(p, "&runId="+repoRunID))
		client.waitFor(`: open`)
		appendText(t, f.journal, jsonLine(t, ev("at", "x", "runId", "someone-else", "type", "run_end"))+"\n")
		appendText(t, f.journal, jsonLine(t, ev("at", "y", "runId", repoRunID, "type", "run_end"))+"\n")
		got := client.waitFor(`run finished`)
		if strings.Contains(got, "someone-else") || !strings.Contains(got, "id: 6\n") {
			t.Fatalf("got:\n%s", got)
		}
		client.destroy()

		wantStatus(t, p.get(streamTarget(p, "&runId=..")), 404, "runId=..")
	})

	t.Run("needs the token", func(t *testing.T) {
		t.Parallel()
		p := startPanel(t, gitRepo(t, false), DataDeps{})
		client := connectSSE(t, p.port, "/api/journal/stream")
		wantEqual(t, client.res.StatusCode, 401, "status")
		client.destroy()
	})

	t.Run("sends keep-alive comments, and works before the journal exists", func(t *testing.T) {
		t.Parallel()
		p := startPanel(t, gitRepo(t, false), DataDeps{PollInterval: 20 * time.Millisecond, KeepAlive: 30 * time.Millisecond})
		client := connectSSE(t, p.port, streamTarget(p, ""))
		client.waitFor(`: keep-alive`)
		client.destroy()
	})
}

// The two timer cases count goroutines across the process, so they run on
// their own: not in parallel with any other test.
func TestPanelJournalStreamTimers(t *testing.T) {
	fast := DataDeps{PollInterval: 20 * time.Millisecond}

	t.Run("server close() resolves while a client is still connected, and stops its timers", func(t *testing.T) {
		f := fabricate(t)
		p := startPanel(t, f.cwd, fast)
		if n := waitTimers(0); n != 0 {
			t.Fatalf("%d stream timers before the test", n)
		}
		client := connectSSE(t, p.port, streamTarget(p, ""))
		client.waitFor(`: open`)
		// The poll and the keep-alive.
		if n := waitTimers(2); n != 2 {
			t.Fatalf("%d stream timers, want 2", n)
		}

		closed := make(chan error, 1)
		go func() { closed <- p.server.Close() }()
		select {
		case <-closed:
		case <-time.After(5 * time.Second):
			t.Fatal("server close() did not return")
		}
		<-client.closed
		if n := waitTimers(0); n != 0 {
			t.Fatalf("%d stream timers after close, want 0", n)
		}
	})

	t.Run("stops its timers when the client disconnects", func(t *testing.T) {
		f := fabricate(t)
		p := startPanel(t, f.cwd, fast)
		if n := waitTimers(0); n != 0 {
			t.Fatalf("%d stream timers before the test", n)
		}
		client := connectSSE(t, p.port, streamTarget(p, ""))
		client.waitFor(`: open`)
		if n := waitTimers(2); n != 2 {
			t.Fatalf("%d stream timers, want 2", n)
		}
		client.destroy()
		if n := waitTimers(0); n != 0 {
			t.Fatalf("%d stream timers after disconnect, want 0", n)
		}
	})
}
