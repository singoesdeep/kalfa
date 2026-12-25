package panel

import (
	"context"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParsePort(t *testing.T) {
	cases := []struct {
		in   string
		want int
		ok   bool
	}{
		{"0", 0, true},
		{"4517", 4517, true},
		{"65535", 65535, true},
		{" 8080 ", 8080, true},
		{"\ufeff80\u00a0", 80, true},
		{"00080", 80, true},
		{"65536", 0, false},
		{"70000", 0, false},
		{"123456", 0, false},
		{"abc", 0, false},
		{"-1", 0, false},
		{"1.5", 0, false},
		{"", 0, false},
		{"1e3", 0, false},
		{"٣", 0, false},
	}
	for _, c := range cases {
		got, ok := ParsePort(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("ParsePort(%q) = %d, %v; want %d, %v", c.in, got, ok, c.want, c.ok)
		}
	}
	if DEFAULT_PANEL_PORT != 4517 {
		t.Errorf("DEFAULT_PANEL_PORT = %d", DEFAULT_PANEL_PORT)
	}
}

// RunPanelCommand itself: the server it hands OnListening is bound to
// 127.0.0.1, and a cancelled context closes it and returns 0.
func TestRunPanelCommandListensOnLoopback(t *testing.T) {
	cwd := gitRepo(t, false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	var out strings.Builder
	listening := make(chan *Server, 1)
	done := make(chan int, 1)
	go func() {
		done <- RunPanelCommand(ctx, CommandOptions{
			Cwd:     cwd,
			Port:    "0",
			Version: testVersion,
			Write: func(text string) {
				mu.Lock()
				out.WriteString(text)
				mu.Unlock()
			},
			OnListening: func(s *Server) { listening <- s },
		})
	}()
	var server *Server
	select {
	case server = <-listening:
	case <-time.After(10 * time.Second):
		t.Fatal("the panel never listened")
	}
	addr, ok := server.addr.(*net.TCPAddr)
	if !ok || addr.IP.String() != "127.0.0.1" {
		t.Errorf("bound to %v, want 127.0.0.1", server.addr)
	}
	mu.Lock()
	printed := out.String()
	mu.Unlock()
	if want := "kalfa panel  " + server.URL() + "\nCtrl-C stops the panel. It does not stop a run.\n"; printed != want {
		t.Errorf("printed %q, want %q", printed, want)
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("exit code %d, want 0", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the panel did not stop when its context was cancelled")
	}
	// A bare dial is not enough: on Windows the freed ephemeral port can be
	// handed to another process at once (a parallel test package, say), and
	// a connection to it says nothing about this panel. Ask the port whether
	// it is this panel: only this panel answers ping with its token and cwd.
	client := &http.Client{Timeout: time.Second}
	req, err := http.NewRequest("GET", "http://"+addr.String()+"/api/ping", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Kalfa-Token", server.Token())
	if resp, err := client.Do(req); err == nil {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode == 200 && strings.Contains(string(body), `"ok":true`) {
			t.Errorf("the panel still answers after it stopped: %s", body)
		}
	}
}

// tsRoutes is every /api route src/panel/app.ts, data.ts and jobs.ts
// register, as "METHOD path". Checked against the TypeScript when this test
// was written: the list given with the task matched it exactly, so nothing
// was corrected.
var tsRoutes = []string{
	"GET /api/ping",
	"GET /api/overview",
	"GET /api/auto",
	"GET /api/auto/:chainId/report",
	"GET /api/queue",
	"GET /api/plan",
	"GET /api/config",
	"GET /api/doctor",
	"GET /api/contract",
	"GET /api/runs",
	"GET /api/runs/:runId",
	"GET /api/runs/:runId/artifact",
	"GET /api/runs/:runId/product",
	"GET /api/journal",
	"GET /api/journal/stream",
	"GET /api/findings",
	"GET /api/docs",
	"GET /api/docs/file",
	"GET /api/commands",
	"GET /api/jobs",
	"GET /api/jobs/:id",
	"GET /api/jobs/:id/stream",
	"POST /api/jobs",
	"POST /api/jobs/:id/input",
	"POST /api/jobs/:id/cancel",
}

// The route table NewServer builds by default is the TypeScript's plus the
// product route (ADR 0351), route for route, with no duplicates, and the same routes marked as streams.
func TestBuildRoutesMatchesTypeScript(t *testing.T) {
	var routes []Route
	s := NewServer(ServerOptions{
		Cwd:   t.TempDir(),
		Token: "t",
		Routes: func(ctx *Context) []Route {
			routes = BuildRoutes(ctx)
			return routes
		},
	})
	defer s.Close()

	var got []string
	seen := map[string]bool{}
	for _, r := range routes {
		key := string(r.Method) + " " + r.Path
		if seen[key] {
			t.Errorf("route %s is registered twice", key)
		}
		seen[key] = true
		got = append(got, key)
		// stream: true in the TypeScript marks exactly these two.
		wantStream := key == "GET /api/journal/stream" || key == "GET /api/jobs/:id/stream"
		if r.Stream != wantStream {
			t.Errorf("route %s: Stream %v, want %v", key, r.Stream, wantStream)
		}
	}
	want := append([]string(nil), tsRoutes...)
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("route table:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
