package panel

// The port of tests/panel-jobs.test.ts, except 'jobs through the real CLI'
// and 'serves the dangerous autopilot command with the CLI help for its
// initial plan', which need internal/cli and live in jobs_cli_test.go
// (package panel_test, ADR 0277), together with the TestMain that turns the
// re-executed test binary into the children the TypeScript writes as
// `node -e` scripts. See ADR 0280 for where the port departs from it.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// jobsHelperEnv names the helper the re-executed test binary becomes; see
// TestMain in jobs_cli_test.go.
const jobsHelperEnv = "KALFA_PANEL_JOBS_HELPER"

// fakeCLI is never run: every spawn in this file goes through a spawner the
// test controls.
var fakeCLI = CliInvocation{Path: "kalfa-node", Args: []string{"--fake-flag", "kalfa-entry.js"}}

type spawnCall struct {
	name string
	args []string
	opts SpawnOptions
}

// recorder is a spawner that records every call and hands it to make.
type recorder struct {
	mu    sync.Mutex
	calls []spawnCall
	make  func(spawnCall) (Process, error)
}

func (r *recorder) spawn(name string, args []string, opts SpawnOptions) (Process, error) {
	call := spawnCall{name, append([]string{}, args...), opts}
	r.mu.Lock()
	r.calls = append(r.calls, call)
	r.mu.Unlock()
	return r.make(call)
}

func (r *recorder) snapshot() []spawnCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]spawnCall{}, r.calls...)
}

// neverShell: every call started the CLI itself, with its own arguments —
// no shell in between.
func (r *recorder) neverShell(t *testing.T, cli CliInvocation) {
	t.Helper()
	calls := r.snapshot()
	if len(calls) == 0 {
		t.Fatal("nothing was spawned")
	}
	for _, c := range calls {
		if c.name != cli.Path || !reflect.DeepEqual(c.args[:len(cli.Args)], cli.Args) {
			t.Fatalf("spawned %q %q, not the CLI %q %q", c.name, c.args, cli.Path, cli.Args)
		}
	}
}

// script starts the test binary as the named helper, whatever the job's
// argv says, with the job's own options — `spawn(process.execPath, ['-e',
// source], call.options)`.
func script(t *testing.T, helper string) func(spawnCall) (Process, error) {
	exe, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	return func(call spawnCall) (Process, error) {
		opts := call.opts
		opts.Env = append(os.Environ(), jobsHelperEnv+"="+helper)
		return DefaultSpawner(exe, nil, opts)
	}
}

// fakeProc is a scripted process. With no pid, nothing — not even the
// panel's shutdown — can kill a real process by mistake.
type fakeProc struct {
	pid              int
	stdinR           *io.PipeReader
	stdinW           *io.PipeWriter
	stdoutR, stderrR *io.PipeReader
	stdoutW, stderrW *io.PipeWriter
	exit             chan ExitStatus
	endOnce          sync.Once
	killMu           sync.Mutex
	killed           int
	opts             SpawnOptions
}

func newFakeProc(opts SpawnOptions) *fakeProc {
	p := &fakeProc{exit: make(chan ExitStatus, 1), opts: opts}
	if opts.Stdin {
		p.stdinR, p.stdinW = io.Pipe()
		go func() { _, _ = io.Copy(io.Discard, p.stdinR) }()
	}
	if opts.Output == nil {
		p.stdoutR, p.stdoutW = io.Pipe()
		p.stderrR, p.stderrW = io.Pipe()
	}
	return p
}

func (p *fakeProc) Pid() (int, bool) { return p.pid, p.pid != 0 }

func (p *fakeProc) Stdin() io.WriteCloser {
	if p.stdinW == nil {
		return nil
	}
	return p.stdinW
}

func (p *fakeProc) Stdout() io.ReadCloser {
	if p.stdoutR == nil {
		return nil
	}
	return p.stdoutR
}

func (p *fakeProc) Stderr() io.ReadCloser {
	if p.stderrR == nil {
		return nil
	}
	return p.stderrR
}

func (p *fakeProc) Wait() (ExitStatus, error) { return <-p.exit, nil }

func (p *fakeProc) Kill() {
	p.killMu.Lock()
	p.killed++
	p.killMu.Unlock()
}

// write is the fake's stdout.write.
func (p *fakeProc) write(t *testing.T, text string) {
	t.Helper()
	if _, err := io.WriteString(p.stdoutW, text); err != nil {
		t.Fatal(err)
	}
}

// end ends the fake process: its exit, and the end of its pipes.
func (p *fakeProc) end(code int) {
	p.endOnce.Do(func() {
		if p.stdoutW != nil {
			_ = p.stdoutW.Close()
			_ = p.stderrW.Close()
		}
		p.exit <- ExitStatus{Code: &code}
	})
}

// fakes is a recorder of fake processes.
type fakes struct {
	*recorder
	mu       sync.Mutex
	children []*fakeProc
}

func newFakes(t *testing.T, setup func(*fakeProc, spawnCall)) *fakes {
	f := &fakes{}
	f.recorder = &recorder{make: func(call spawnCall) (Process, error) {
		p := newFakeProc(call.opts)
		if setup != nil {
			setup(p, call)
		}
		f.mu.Lock()
		f.children = append(f.children, p)
		f.mu.Unlock()
		return p, nil
	}}
	t.Cleanup(func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, c := range f.children {
			c.end(0)
		}
	})
	return f
}

func (f *fakes) child(i int) *fakeProc {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.children[i]
}

type jobsPanel struct {
	t      *testing.T
	server *Server
	port   int
	cwd    string
	jobs   *JobManager
	client *http.Client
}

type jobsOpts struct {
	spawner Spawner
	cli     *CliInvocation
	cwd     string
	now     int64
	deps    JobDeps
}

type fixedClock int64

func (c fixedClock) Now() int64 { return int64(c) }

func startJobs(t *testing.T, o jobsOpts) *jobsPanel {
	t.Helper()
	p := &jobsPanel{t: t, cwd: o.cwd}
	if p.cwd == "" {
		p.cwd = t.TempDir()
	}
	cli := fakeCLI
	if o.cli != nil {
		cli = *o.cli
	}
	var clock Clock
	if o.now != 0 {
		clock = fixedClock(o.now)
	}
	deps := o.deps
	p.server = NewServer(ServerOptions{
		Cwd:     p.cwd,
		Token:   "jobs-test-token",
		Clock:   clock,
		CLI:     cli,
		Spawner: o.spawner,
		Routes: func(ctx *Context) []Route {
			routes, jobs := jobRoutes(ctx, deps)
			p.jobs = jobs
			return append(coreRoutes(ctx), routes...)
		},
	})
	port, err := p.server.Listen()
	if err != nil {
		t.Fatal(err)
	}
	p.port = port
	p.client = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 30 * time.Second}
	t.Cleanup(func() { _ = p.server.Close() })
	return p
}

type apiResult struct {
	status int
	json   map[string]any
}

func (p *jobsPanel) api(method, target string, body any) apiResult {
	p.t.Helper()
	var reader io.Reader
	if method == "POST" {
		if body == nil {
			body = map[string]any{}
		}
		text, ok := body.(string)
		if !ok {
			b, err := json.Marshal(body)
			if err != nil {
				p.t.Fatal(err)
			}
			text = string(b)
		}
		reader = strings.NewReader(text)
	}
	req, err := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", p.port, target), reader)
	if err != nil {
		p.t.Fatal(err)
	}
	req.Header.Set("X-Kalfa-Token", p.server.Token())
	if method == "POST" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := p.client.Do(req)
	if err != nil {
		p.t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		p.t.Fatal(err)
	}
	out := apiResult{status: res.StatusCode}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &out.json); err != nil {
			p.t.Fatalf("%s %s: not JSON: %q", method, target, data)
		}
	}
	return out
}

func (p *jobsPanel) job(id string) map[string]any {
	p.t.Helper()
	res := p.api("GET", "/api/jobs/"+id, nil)
	if res.status != 200 {
		p.t.Fatalf("GET job %s: %d %v", id, res.status, res.json)
	}
	return res.json["job"].(map[string]any)
}

func (r apiResult) job() map[string]any {
	j, _ := r.json["job"].(map[string]any)
	return j
}

func (r apiResult) errorCode() string {
	e, _ := r.json["error"].(map[string]any)
	code, _ := e["code"].(string)
	return code
}

func (r apiResult) errorMessage() string {
	e, _ := r.json["error"].(map[string]any)
	msg, _ := e["message"].(string)
	return msg
}

// until polls fn every 25ms for up to 30s.
func until[T any](t *testing.T, what string, fn func() (T, bool)) T {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		if v, ok := fn(); ok {
			return v
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func outputOf(job map[string]any) string {
	var b strings.Builder
	chunks, _ := job["output"].([]any)
	for _, c := range chunks {
		b.WriteString(c.(map[string]any)["text"].(string))
	}
	return b.String()
}

type sseEvent struct {
	event string
	data  any
}

// jobStream is a stream client: connectSSE's raw socket, read as events.
type jobStream struct {
	c *sseClient
}

func (p *jobsPanel) openStream(id string) *jobStream {
	p.t.Helper()
	return &jobStream{c: connectSSE(p.t, p.port, "/api/jobs/"+id+"/stream?token="+url.QueryEscape(p.server.Token()))}
}

func parseEvents(t *testing.T, text string) []sseEvent {
	t.Helper()
	var events []sseEvent
	for {
		at := strings.Index(text, "\n\n")
		if at == -1 {
			return events
		}
		frame := text[:at]
		text = text[at+2:]
		event := "message"
		var data []string
		for _, line := range strings.Split(frame, "\n") {
			if strings.HasPrefix(line, "event: ") {
				event = line[7:]
			} else if strings.HasPrefix(line, "data: ") {
				data = append(data, line[6:])
			}
		}
		if len(data) > 0 {
			var v any
			if err := json.Unmarshal([]byte(strings.Join(data, "\n")), &v); err != nil {
				t.Fatalf("event %s: bad data %q", event, data)
			}
			events = append(events, sseEvent{event, v})
		}
	}
}

func (s *jobStream) events() []sseEvent {
	s.c.mu.Lock()
	text := s.c.got.String()
	s.c.mu.Unlock()
	return parseEvents(s.c.t, text)
}

// ended waits for the server to end the stream and returns its events.
func (s *jobStream) ended() []sseEvent {
	s.c.t.Helper()
	select {
	case <-s.c.closed:
	case <-time.After(30 * time.Second):
		s.c.t.Fatal("timed out waiting for the stream to end")
	}
	return s.events()
}

func textOf(events []sseEvent, stream string) string {
	var b strings.Builder
	for _, e := range events {
		if e.event != "output" {
			continue
		}
		chunk := e.data.(map[string]any)
		if stream == "" || chunk["stream"] == stream {
			b.WriteString(chunk["text"].(string))
		}
	}
	return b.String()
}

func lastEvent(t *testing.T, events []sseEvent) sseEvent {
	t.Helper()
	if len(events) == 0 {
		t.Fatal("no events")
	}
	return events[len(events)-1]
}

func field(e sseEvent, key string) any { return e.data.(map[string]any)[key] }

func notRunning(p *jobsPanel, id string) func() (map[string]any, bool) {
	return func() (map[string]any, bool) {
		j := p.job(id)
		return j, j["status"] != "running"
	}
}

func TestPanelJobOutputInputAndCancellation(t *testing.T) {
	t.Run("replays output produced before the client connected, then follows new output", func(t *testing.T) {
		rec := &recorder{make: script(t, "burst")}
		p := startJobs(t, jobsOpts{spawner: rec.spawn})
		res := p.api("POST", "/api/jobs", map[string]any{"command": "spec", "values": map[string]any{"goal": "a thing"}})
		id := res.job()["id"].(string)

		// The first burst is out before anyone is listening.
		until(t, "the first burst", func() (bool, bool) {
			return true, strings.Contains(outputOf(p.job(id)), "first burst")
		})

		stream := p.openStream(id)
		until(t, "the replay", func() (bool, bool) {
			return true, strings.Contains(textOf(stream.events(), ""), "first burst")
		})
		if strings.Contains(textOf(stream.events(), ""), "second burst") {
			t.Fatal("the second burst came before the input")
		}

		// Now the child prints its second burst, live.
		if r := p.api("POST", "/api/jobs/"+id+"/input", map[string]any{"text": "go"}); r.status != 200 {
			t.Fatalf("input: %d %v", r.status, r.json)
		}
		events := stream.ended()
		text := textOf(events, "stdout")
		first, second := strings.Index(text, "first burst"), strings.Index(text, "second burst")
		if first == -1 || second == -1 || first > second {
			t.Fatalf("stdout out of order: %q", text)
		}
		exit := lastEvent(t, events)
		if exit.event != "exit" || field(exit, "exitCode") != float64(0) {
			t.Fatalf("last event: %#v", exit)
		}
		rec.neverShell(t, fakeCLI)
	})

	t.Run("delivers a line to the child's stdin", func(t *testing.T) {
		rec := &recorder{make: script(t, "echo")}
		p := startJobs(t, jobsOpts{spawner: rec.spawn})
		job := p.api("POST", "/api/jobs", map[string]any{"command": "plan", "values": map[string]any{"goal": "x"}}).job()
		if job["acceptsInput"] != true {
			t.Fatalf("acceptsInput: %v", job["acceptsInput"])
		}
		if opts := rec.snapshot()[0].opts; !opts.Stdin || opts.Output != nil {
			t.Fatalf("stdio is not pipe, pipe, pipe: %#v", opts)
		}
		id := job["id"].(string)

		if r := p.api("POST", "/api/jobs/"+id+"/input", map[string]any{"text": "hello there"}); r.status != 200 {
			t.Fatalf("input: %d", r.status)
		}
		until(t, "the echo", func() (bool, bool) {
			return true, strings.Contains(outputOf(p.job(id)), "echo:hello there")
		})
		// One line per request: a line break inside would answer two
		// questions at once.
		if r := p.api("POST", "/api/jobs/"+id+"/input", map[string]any{"text": "a\nb"}); r.status != 400 {
			t.Fatalf("a\\nb: %d", r.status)
		}
		if r := p.api("POST", "/api/jobs/"+id+"/input", map[string]any{"text": "quit"}); r.status != 200 {
			t.Fatalf("quit: %d", r.status)
		}

		done := until(t, "the exit", notRunning(p, id))
		if done["exitCode"] != float64(3) {
			t.Fatalf("exitCode: %v", done["exitCode"])
		}
		// What was sent is part of the record, tagged as stdin.
		var sent []string
		for _, c := range done["output"].([]any) {
			if chunk := c.(map[string]any); chunk["stream"] == "stdin" {
				sent = append(sent, chunk["text"].(string))
			}
		}
		if !reflect.DeepEqual(sent, []string{"hello there\n", "quit\n"}) {
			t.Fatalf("stdin chunks: %q", sent)
		}
		if r := p.api("POST", "/api/jobs/"+id+"/input", map[string]any{"text": "late"}); r.status != 409 {
			t.Fatalf("late: %d", r.status)
		}
		rec.neverShell(t, fakeCLI)
	})

	t.Run("refuses input to a job that does not read stdin", func(t *testing.T) {
		f := newFakes(t, nil)
		p := startJobs(t, jobsOpts{spawner: f.spawn})
		job := p.api("POST", "/api/jobs", map[string]any{"command": "validate"}).job()
		if job["acceptsInput"] != false {
			t.Fatalf("acceptsInput: %v", job["acceptsInput"])
		}
		res := p.api("POST", "/api/jobs/"+job["id"].(string)+"/input", map[string]any{"text": "hi"})
		if res.status != 409 || res.errorCode() != "no_input" {
			t.Fatalf("input: %d %v", res.status, res.json)
		}
		if res.errorMessage() != "job 1 does not read input" {
			t.Fatalf("message: %q", res.errorMessage())
		}
		// --no-interview: nothing will ever read stdin, so it is not piped.
		f.child(0).end(0)
		spec := p.api("POST", "/api/jobs", map[string]any{"command": "spec", "values": map[string]any{"goal": "g", "noInterview": true}})
		if spec.job()["acceptsInput"] != false || f.snapshot()[1].opts.Stdin {
			t.Fatalf("spec --no-interview: %v %#v", spec.json, f.snapshot()[1].opts)
		}
		f.child(1).end(0)
	})

	t.Run("cancels a long-running child and records that it was cancelled", func(t *testing.T) {
		rec := &recorder{make: script(t, "ready")}
		p := startJobs(t, jobsOpts{spawner: rec.spawn})
		id := p.api("POST", "/api/jobs", map[string]any{"command": "contract"}).job()["id"].(string)
		until(t, "ready", func() (bool, bool) { return true, strings.Contains(outputOf(p.job(id)), "ready") })

		stream := p.openStream(id)
		res := p.api("POST", "/api/jobs/"+id+"/cancel", nil)
		if res.status != 200 || res.job()["cancelled"] != true {
			t.Fatalf("cancel: %d %v", res.status, res.json)
		}

		exit := lastEvent(t, stream.ended())
		if exit.event != "exit" || field(exit, "status") != "cancelled" || field(exit, "cancelled") != true || field(exit, "endedAt") == nil {
			t.Fatalf("exit: %#v", exit)
		}
		if r := p.api("POST", "/api/jobs/"+id+"/cancel", nil); r.status != 409 {
			t.Fatalf("second cancel: %d", r.status)
		}
		rec.neverShell(t, fakeCLI)
	})

	// Not a case of the TypeScript, whose start spawns synchronously: a
	// cancel that lands while the process is still being spawned kills it
	// once it exists, instead of letting it run to the end.
	t.Run("kills a child cancelled while it was being spawned", func(t *testing.T) {
		entered := make(chan struct{})
		release := make(chan struct{})
		f := newFakes(t, nil)
		gated := func(name string, args []string, opts SpawnOptions) (Process, error) {
			close(entered)
			<-release
			return f.spawn(name, args, opts)
		}
		p := startJobs(t, jobsOpts{spawner: gated})

		started := make(chan int, 1)
		go func() {
			req, _ := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d/api/jobs", p.port), strings.NewReader(`{"command":"contract"}`))
			req.Header.Set("X-Kalfa-Token", p.server.Token())
			req.Header.Set("Content-Type", "application/json")
			res, err := p.client.Do(req)
			if err != nil {
				started <- 0
				return
			}
			_ = res.Body.Close()
			started <- res.StatusCode
		}()
		select {
		case <-entered:
		case <-time.After(30 * time.Second):
			t.Fatal("the spawner was never called")
		}

		list := p.api("GET", "/api/jobs", nil)
		jobs, _ := list.json["jobs"].([]any)
		if len(jobs) != 1 {
			t.Fatalf("jobs: %v", list.json)
		}
		id := jobs[0].(map[string]any)["id"].(string)
		res := p.api("POST", "/api/jobs/"+id+"/cancel", nil)
		if res.status != 200 || res.job()["cancelled"] != true {
			t.Fatalf("cancel: %d %v", res.status, res.json)
		}

		close(release)
		if status := <-started; status != 201 {
			t.Fatalf("start: %d", status)
		}
		child := f.child(0)
		child.killMu.Lock()
		killed := child.killed
		child.killMu.Unlock()
		if killed != 1 {
			t.Fatalf("killed %d times, want 1", killed)
		}
		child.end(1)
		job := until(t, "the job to end", notRunning(p, id))
		if job["status"] != "cancelled" || job["cancelled"] != true {
			t.Fatalf("job: %v", job)
		}
	})
}

var stamp = time.Date(2026, 12, 4, 17, 10, 53, 123_000_000, time.UTC).UnixMilli()

func TestPanelDangerousAndConcurrentJobs(t *testing.T) {
	t.Run("refuses a real run without confirm: true, and starts it detached into .kalfa/panel/ with it", func(t *testing.T) {
		f := newFakes(t, func(p *fakeProc, call spawnCall) {
			p.pid = 4242
			// The detached child's stdout and stderr are the log file.
			if _, err := io.WriteString(call.opts.Output, "run says hi\n"); err != nil {
				t.Error(err)
			}
		})
		p := startJobs(t, jobsOpts{spawner: f.spawn, now: stamp})

		refused := p.api("POST", "/api/jobs", map[string]any{"command": "run", "values": map[string]any{}})
		if refused.status != 409 || refused.errorCode() != "confirmation_required" {
			t.Fatalf("refused: %d %v", refused.status, refused.json)
		}
		if r := p.api("POST", "/api/jobs", map[string]any{"command": "run", "confirm": "yes"}); r.status != 400 {
			t.Fatalf("confirm: yes: %d", r.status)
		}
		if r := p.api("POST", "/api/jobs", map[string]any{"command": "run", "confirm": nil}); r.status != 400 {
			t.Fatalf("confirm: null: %d", r.status)
		}
		if n := len(f.snapshot()); n != 0 {
			t.Fatalf("%d spawns before confirmation", n)
		}

		res := p.api("POST", "/api/jobs", map[string]any{"command": "run", "values": map[string]any{"verbose": true}, "confirm": true})
		if res.status != 201 {
			t.Fatalf("run: %d %v", res.status, res.json)
		}
		job := res.job()
		calls := f.snapshot()
		if len(calls) != 1 {
			t.Fatalf("%d spawns", len(calls))
		}
		call := calls[0]
		if call.name != fakeCLI.Path {
			t.Fatalf("name: %q", call.name)
		}
		if want := append(append([]string{}, fakeCLI.Args...), "run", "--verbose"); !reflect.DeepEqual(call.args, want) {
			t.Fatalf("args: %q, want %q", call.args, want)
		}
		if !call.opts.Detached || call.opts.Stdin || call.opts.Output == nil || call.opts.Dir != p.cwd {
			t.Fatalf("options: %#v", call.opts)
		}

		if job["detached"] != true || job["pid"] != float64(4242) || job["logPath"] == nil {
			t.Fatalf("job: %v", job)
		}
		logPath := job["logPath"].(string)
		if filepath.Dir(logPath) != filepath.Join(p.cwd, ".kalfa", "panel") {
			t.Fatalf("log dir: %q", logPath)
		}
		if filepath.Base(logPath) != "run-2026-12-04T17-10-53-123Z.log" {
			t.Fatalf("log name: %q", logPath)
		}
		if b, err := os.ReadFile(logPath); err != nil || string(b) != "run says hi\n" {
			t.Fatalf("log: %q %v", b, err)
		}
		// The panel writes nothing under .kalfa/ but its own logs.
		if _, err := os.Stat(filepath.Join(p.cwd, ".kalfa", ".gitignore")); !os.IsNotExist(err) {
			t.Fatalf(".kalfa/.gitignore: %v", err)
		}

		// The stream tails the log, then ends when the run exits.
		stream := p.openStream(job["id"].(string))
		until(t, "the tailed log", func() (bool, bool) {
			return true, strings.Contains(textOf(stream.events(), ""), "run says hi")
		})
		f.child(0).end(0)
		exit := lastEvent(t, stream.ended())
		if exit.event != "exit" || field(exit, "exitCode") != float64(0) {
			t.Fatalf("exit: %#v", exit)
		}
		f.neverShell(t, fakeCLI)
	})

	t.Run("runs a dry run without confirmation, piped and not detached", func(t *testing.T) {
		f := newFakes(t, nil)
		p := startJobs(t, jobsOpts{spawner: f.spawn})
		res := p.api("POST", "/api/jobs", map[string]any{"command": "run", "values": map[string]any{"dryRun": true}})
		if res.status != 201 || res.job()["detached"] != false {
			t.Fatalf("dry run: %d %v", res.status, res.json)
		}
		call := f.snapshot()[0]
		if call.opts.Detached || call.opts.Output != nil {
			t.Fatalf("options: %#v", call.opts)
		}
		if got := call.args[len(call.args)-2:]; !reflect.DeepEqual(got, []string{"run", "--dry-run"}) {
			t.Fatalf("args: %q", call.args)
		}
		f.child(0).end(0)
		f.neverShell(t, fakeCLI)
	})

	t.Run("confirms autopilot, tails its detached log and excludes other mutating jobs", func(t *testing.T) {
		f := newFakes(t, func(p *fakeProc, call spawnCall) {
			// One file for stdout and stderr.
			if _, err := io.WriteString(call.opts.Output, "autopilot started\n"); err != nil {
				t.Error(err)
			}
		})
		p := startJobs(t, jobsOpts{spawner: f.spawn, now: stamp})
		values := map[string]any{"maxRounds": 2, "fixSeverity": "minor", "maxCost": 1.25}
		refused := p.api("POST", "/api/jobs", map[string]any{"command": "auto", "values": values})
		if refused.status != 409 || refused.errorCode() != "confirmation_required" {
			t.Fatalf("refused: %d %v", refused.status, refused.json)
		}
		if n := len(f.snapshot()); n != 0 {
			t.Fatalf("%d spawns before confirmation", n)
		}

		started := p.api("POST", "/api/jobs", map[string]any{"command": "auto", "values": values, "confirm": true})
		if started.status != 201 {
			t.Fatalf("auto: %d %v", started.status, started.json)
		}
		job := started.job()
		wantLog := filepath.Join(p.cwd, ".kalfa", "panel", "auto-2026-12-04T17-10-53-123Z.log")
		if job["detached"] != true || job["logPath"] != wantLog {
			t.Fatalf("job: %v", job)
		}
		if b, err := os.ReadFile(wantLog); err != nil || string(b) != "autopilot started\n" {
			t.Fatalf("log: %q %v", b, err)
		}
		calls := f.snapshot()
		if len(calls) != 1 || !calls[0].opts.Detached {
			t.Fatalf("calls: %#v", calls)
		}
		want := append(append([]string{}, fakeCLI.Args...), "auto", "--max-rounds", "2", "--fix-severity", "minor", "--max-cost", "1.25")
		if !reflect.DeepEqual(calls[0].args, want) {
			t.Fatalf("args: %q, want %q", calls[0].args, want)
		}
		busy := p.api("POST", "/api/jobs", map[string]any{"command": "run", "values": map[string]any{"dryRun": true}})
		if busy.status != 409 || busy.errorCode() != "job_active" {
			t.Fatalf("busy: %d %v", busy.status, busy.json)
		}

		stream := p.openStream(job["id"].(string))
		until(t, "the autopilot log", func() (bool, bool) {
			return true, strings.Contains(textOf(stream.events(), ""), "autopilot started")
		})
		f.child(0).end(0)
		exit := lastEvent(t, stream.ended())
		if exit.event != "exit" || field(exit, "exitCode") != float64(0) {
			t.Fatalf("exit: %#v", exit)
		}
		f.neverShell(t, fakeCLI)
	})

	t.Run("refuses stop, --force and --new without confirm: true", func(t *testing.T) {
		f := newFakes(t, nil)
		p := startJobs(t, jobsOpts{spawner: f.spawn})
		dangerous := []map[string]any{
			{"command": "stop"},
			{"command": "init", "values": map[string]any{"force": true}},
			{"command": "followup", "values": map[string]any{"force": true}},
			{"command": "spec", "values": map[string]any{"goal": "g", "force": true}},
			{"command": "plan", "values": map[string]any{"force": true}},
			{"command": "run", "values": map[string]any{"dryRun": true, "force": true}},
			{"command": "run", "values": map[string]any{"dryRun": true, "new": true}},
		}
		for _, body := range dangerous {
			res := p.api("POST", "/api/jobs", body)
			if res.status != 409 || res.errorCode() != "confirmation_required" {
				t.Fatalf("%v: %d %v", body, res.status, res.json)
			}
			withFalse := map[string]any{"confirm": false}
			for k, v := range body {
				withFalse[k] = v
			}
			if r := p.api("POST", "/api/jobs", withFalse); r.status != 409 {
				t.Fatalf("%v with confirm: false: %d", body, r.status)
			}
		}
		if n := len(f.snapshot()); n != 0 {
			t.Fatalf("%d spawns", n)
		}

		// Confirmed, stop is an ordinary job — here a fake; no test runs the
		// real one.
		stop := p.api("POST", "/api/jobs", map[string]any{"command": "stop", "confirm": true})
		if stop.status != 201 {
			t.Fatalf("stop: %d %v", stop.status, stop.json)
		}
		if args := f.snapshot()[0].args; args[len(args)-1] != "stop" {
			t.Fatalf("args: %q", args)
		}
		f.child(0).end(0)
		f.neverShell(t, fakeCLI)
	})

	t.Run("refuses a second mutating job while one is active, naming the active job", func(t *testing.T) {
		f := newFakes(t, nil)
		p := startJobs(t, jobsOpts{spawner: f.spawn})
		first := p.api("POST", "/api/jobs", map[string]any{"command": "spec", "values": map[string]any{"goal": "g"}})
		if first.status != 201 {
			t.Fatalf("first: %d", first.status)
		}
		id := first.job()["id"].(string)

		for _, body := range []map[string]any{
			{"command": "plan"},
			{"command": "init"},
			{"command": "followup"},
			{"command": "run", "values": map[string]any{"dryRun": true}},
			{"command": "spec", "values": map[string]any{"goal": "other"}},
		} {
			res := p.api("POST", "/api/jobs", body)
			if res.status != 409 || res.errorCode() != "job_active" {
				t.Fatalf("%v: %d %v", body, res.status, res.json)
			}
			msg := res.errorMessage()
			if !strings.Contains(msg, "job "+id) || !strings.Contains(msg, "spec") {
				t.Fatalf("%v: message %q", body, msg)
			}
		}
		// A read-only command is still fine.
		if r := p.api("POST", "/api/jobs", map[string]any{"command": "contract"}); r.status != 201 {
			t.Fatalf("contract: %d", r.status)
		}
		f.child(1).end(0)

		f.child(0).end(0)
		until(t, "the spec job to end", notRunning(p, id))
		if r := p.api("POST", "/api/jobs", map[string]any{"command": "plan"}); r.status != 201 {
			t.Fatalf("plan: %d %v", r.status, r.json)
		}
		f.child(2).end(0)
		f.neverShell(t, fakeCLI)
	})

	t.Run("answers bad requests with 400 and unknown jobs with 404", func(t *testing.T) {
		f := newFakes(t, nil)
		p := startJobs(t, jobsOpts{spawner: f.spawn})
		bad := []map[string]any{
			{"command": "rm"},
			{"command": "panel"},
			{"command": "validate", "values": map[string]any{"plan": "--force"}},
			{"command": "validate", "values": map[string]any{"nope": 1}},
			{"command": "spec", "values": map[string]any{"goal": "g", "questions": "many"}},
			{"values": map[string]any{}},
		}
		for _, body := range bad {
			if r := p.api("POST", "/api/jobs", body); r.status != 400 {
				t.Fatalf("%v: %d", body, r.status)
			}
		}
		// The ArgvError's message is the answer.
		r := p.api("POST", "/api/jobs", map[string]any{"command": "validate", "values": map[string]any{"nope": 1}})
		if r.errorCode() != ArgvUnknownOption || r.errorMessage() != "validate has no option nope" {
			t.Fatalf("argv error: %v", r.json)
		}
		if n := len(f.snapshot()); n != 0 {
			t.Fatalf("%d spawns", n)
		}
		if r := p.api("GET", "/api/jobs/99", nil); r.status != 404 {
			t.Fatalf("get: %d", r.status)
		}
		if r := p.api("POST", "/api/jobs/99/cancel", nil); r.status != 404 {
			t.Fatalf("cancel: %d", r.status)
		}
		if r := p.api("POST", "/api/jobs/99/input", map[string]any{"text": "x"}); r.status != 404 {
			t.Fatalf("input: %d", r.status)
		}
	})

	t.Run("serves the catalog", func(t *testing.T) {
		f := newFakes(t, nil)
		p := startJobs(t, jobsOpts{spawner: f.spawn})
		res := p.api("GET", "/api/commands", nil)
		if res.status != 200 {
			t.Fatalf("status %d", res.status)
		}
		var ids []string
		for _, c := range res.json["commands"].([]any) {
			ids = append(ids, c.(map[string]any)["id"].(string))
		}
		if !strings.Contains(" "+strings.Join(ids, " ")+" ", " run ") {
			t.Fatalf("ids: %q", ids)
		}
		if len(res.json["excluded"].([]any)) == 0 {
			t.Fatal("nothing excluded")
		}
	})
}

// gatedWriter is a client that has stopped reading: the first write (the
// stream's ": open") goes through, every later one blocks until its write
// deadline — the Go form of the TypeScript's cork(), which keeps the queued
// bytes independent of the OS socket buffers.
type gatedWriter struct {
	header   http.Header
	mu       sync.Mutex
	writes   int
	deadline time.Time
	kick     chan struct{}
}

func newGatedWriter() *gatedWriter {
	return &gatedWriter{header: http.Header{}, kick: make(chan struct{}, 1)}
}

func (w *gatedWriter) Header() http.Header { return w.header }
func (w *gatedWriter) WriteHeader(int)     {}

func (w *gatedWriter) SetWriteDeadline(t time.Time) error {
	w.mu.Lock()
	w.deadline = t
	w.mu.Unlock()
	select {
	case w.kick <- struct{}{}:
	default:
	}
	return nil
}

func (w *gatedWriter) blocked() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.writes
}

func (w *gatedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.writes++
	first := w.writes == 1
	w.mu.Unlock()
	if first {
		return len(p), nil
	}
	for {
		w.mu.Lock()
		deadline := w.deadline
		w.mu.Unlock()
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			return 0, os.ErrDeadlineExceeded
		}
		select {
		case <-w.kick:
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func TestPanelJobLimits(t *testing.T) {
	for _, trigger := range []string{"last output chunk", "keep-alive"} {
		t.Run(fmt.Sprintf("disconnects a paused job stream when the %s crosses the backlog limit", trigger), func(t *testing.T) {
			f := newFakes(t, nil)
			ticks := make(chan time.Time)
			ctx := &Context{Cwd: t.TempDir(), StateDir: ".kalfa", Clock: SystemClock{}, CLI: fakeCLI}
			m := NewJobManager(ctx, JobDeps{Spawner: f.spawn, ticker: func(time.Duration) (<-chan time.Time, func()) {
				return ticks, func() {}
			}})
			body, err := jsstr.Parse([]byte(`{"command":"contract"}`))
			if err != nil {
				t.Fatal(err)
			}
			v, err := m.Start(body)
			if err != nil {
				t.Fatal(err)
			}
			w := newGatedWriter()
			stream := OpenSSE(w, nil)
			if err := m.Stream(v.ID, stream); err != nil {
				t.Fatal(err)
			}
			m.mu.Lock()
			j := m.find(v.ID)
			var sub *jobSubscriber
			for s := range j.listeners {
				sub = s
			}
			m.mu.Unlock()
			pending := func() int {
				sub.mu.Lock()
				defer sub.mu.Unlock()
				return sub.pending
			}
			limit := sub.limit
			if limit != MAX_SSE_PENDING_BYTES {
				t.Fatalf("limit %d with nothing replayed", limit)
			}
			out := func(text string) { m.append(j, StreamStdout, text, false) }

			chunk := strings.Repeat("x", 64*1024)
			out(chunk)
			// The client takes nothing more: the first frame is stuck in its
			// write, and everything after it queues.
			until(t, "the stuck write", func() (bool, bool) { return true, w.blocked() == 2 })
			// The keep-alive case leaves room for a sample frame and a fill
			// frame both longer than the sample chunk.
			fill := limit/len(chunk) - 4
			if trigger == "last output chunk" {
				fill = limit/len(chunk) - 2
			}
			for i := 1; i < fill; i++ {
				out(chunk)
			}

			if trigger == "keep-alive" {
				// Measure a frame's overhead at this sequence length and fill
				// exactly to the limit.
				before := pending()
				out(chunk)
				overhead := pending() - before - len(chunk)
				rest := limit - pending() - overhead
				if rest <= len(chunk) {
					t.Fatalf("fill %d", rest)
				}
				out(strings.Repeat("x", rest))
				if pending() != limit {
					t.Fatalf("pending %d, want %d", pending(), limit)
				}
				if stream.Closed() {
					t.Fatal("dropped at the limit, not past it")
				}
				select {
				case ticks <- time.Now():
				case <-time.After(5 * time.Second):
					t.Fatal("the keep-alive did not fire")
				}
			} else {
				// Stop producing output on the first write that crosses the
				// limit.
				for i := 0; i < 3 && !stream.Closed() && pending() <= limit; i++ {
					out(chunk)
				}
			}

			select {
			case <-stream.Done():
			case <-time.After(10 * time.Second):
				t.Fatal("the stream was not dropped")
			}
			if !stream.Aborted() {
				t.Fatal("the stream was closed, not dropped")
			}
			if got, _ := m.Get(v.ID); got.Status != JobRunning {
				t.Fatalf("status %s", got.Status)
			}
			f.child(0).end(0)
		})
	}

	t.Run("caps output at 4 MB, dropping the oldest chunks and saying so", func(t *testing.T) {
		f := newFakes(t, nil)
		p := startJobs(t, jobsOpts{spawner: f.spawn})
		id := p.api("POST", "/api/jobs", map[string]any{"command": "contract"}).job()["id"].(string)
		megabyte := strings.Repeat("x", 1024*1024)
		child := f.child(0)
		for i := 0; i < 6; i++ {
			child.write(t, fmt.Sprint(i)+megabyte)
		}
		child.write(t, "the end")
		child.end(0)
		job := until(t, "the job to end", notRunning(p, id))
		kept := outputOf(job)
		if len(kept) > MAX_OUTPUT_BYTES {
			t.Fatalf("kept %d bytes", len(kept))
		}
		if job["truncated"] != true || job["droppedBytes"].(float64) < 2*1024*1024 {
			t.Fatalf("truncated %v, droppedBytes %v", job["truncated"], job["droppedBytes"])
		}
		if strings.HasPrefix(kept, "0") || !strings.HasSuffix(kept, "the end") {
			t.Fatalf("kept %q...%q", kept[:10], kept[len(kept)-10:])
		}

		events := p.openStream(id).ended()
		if len(events) == 0 || events[0].event != "truncated" {
			t.Fatalf("first event: %#v", events)
		}
	})

	t.Run("keeps the last 50 finished jobs", func(t *testing.T) {
		f := newFakes(t, func(p *fakeProc, _ spawnCall) { go p.end(0) })
		p := startJobs(t, jobsOpts{spawner: f.spawn})
		total := MAX_FINISHED_JOBS + 5
		for i := 0; i < total; i++ {
			id := p.api("POST", "/api/jobs", map[string]any{"command": "contract"}).job()["id"].(string)
			until(t, "the job to end", notRunning(p, id))
		}
		jobs := p.api("GET", "/api/jobs", nil).json["jobs"].([]any)
		if len(jobs) != MAX_FINISHED_JOBS {
			t.Fatalf("%d jobs", len(jobs))
		}
		if first := jobs[0].(map[string]any)["id"]; first != "6" {
			t.Fatalf("first %v", first)
		}
		if last := jobs[len(jobs)-1].(map[string]any)["id"]; last != fmt.Sprint(total) {
			t.Fatalf("last %v", last)
		}
		if r := p.api("GET", "/api/jobs/1", nil); r.status != 404 {
			t.Fatalf("job 1: %d", r.status)
		}
	})

	t.Run("evicts finished jobs in the order they finished, so the first job started and last to finish is kept", func(t *testing.T) {
		var n int
		var nmu sync.Mutex
		f := newFakes(t, func(p *fakeProc, _ spawnCall) {
			nmu.Lock()
			n++
			first := n == 1
			nmu.Unlock()
			// Every job but the first ends straight away; the first runs
			// until told.
			if !first {
				go p.end(0)
			}
		})
		p := startJobs(t, jobsOpts{spawner: f.spawn})
		if id := p.api("POST", "/api/jobs", map[string]any{"command": "contract"}).job()["id"]; id != "1" {
			t.Fatalf("first id %v", id)
		}
		for i := 0; i < MAX_FINISHED_JOBS; i++ {
			id := p.api("POST", "/api/jobs", map[string]any{"command": "contract"}).job()["id"].(string)
			until(t, "the job to end", notRunning(p, id))
		}
		f.child(0).end(0)
		res := until(t, "job 1 to finish or be forgotten", func() (apiResult, bool) {
			r := p.api("GET", "/api/jobs/1", nil)
			return r, r.status != 200 || r.job()["status"] != "running"
		})
		if res.status != 200 || res.job()["status"] != "exited" {
			t.Fatalf("job 1: %d %v", res.status, res.json)
		}

		jobs := p.api("GET", "/api/jobs", nil).json["jobs"].([]any)
		if len(jobs) != MAX_FINISHED_JOBS {
			t.Fatalf("%d jobs", len(jobs))
		}
		// Still listed oldest-started first; job 2, the first to finish, is
		// the one forgotten.
		if a, b := jobs[0].(map[string]any)["id"], jobs[1].(map[string]any)["id"]; a != "1" || b != "3" {
			t.Fatalf("listed %v, %v", a, b)
		}
		if r := p.api("GET", "/api/jobs/2", nil); r.status != 404 {
			t.Fatalf("job 2: %d", r.status)
		}
		if e := lastEvent(t, p.openStream("1").ended()); e.event != "exit" {
			t.Fatalf("last event %#v", e)
		}
	})

	t.Run("disconnects a stream client that stops reading, instead of queueing live output for it without bound", func(t *testing.T) {
		f := newFakes(t, nil)
		p := startJobs(t, jobsOpts{spawner: f.spawn})
		id := p.api("POST", "/api/jobs", map[string]any{"command": "contract"}).job()["id"].(string)

		conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", p.port))
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		target := "/api/jobs/" + id + "/stream?token=" + url.QueryEscape(p.server.Token())
		if _, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nhost: 127.0.0.1:%d\r\n\r\n", target, p.port); err != nil {
			t.Fatal(err)
		}
		br := bufio.NewReader(conn)
		_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
		res, err := http.ReadResponse(br, &http.Request{Method: "GET"})
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != 200 {
			t.Fatalf("status %d", res.StatusCode)
		}
		// A client that has stopped reading: nothing it is sent leaves the
		// socket buffers.

		megabyte := strings.Repeat("x", 1024*1024)
		total := 4 * MAX_SSE_PENDING_BYTES
		child := f.child(0)
		for sent := 0; sent < total; sent += len(megabyte) {
			child.write(t, megabyte)
		}

		// Now read: the server dropped the connection, so this ends.
		_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		received, err := io.Copy(io.Discard, res.Body)
		if ne, ok := err.(net.Error); ok && ne.Timeout() {
			t.Fatal("the server kept the client")
		}
		// The server dropped the client while the job still ran; it can
		// reconnect and replay.
		if received >= int64(total) {
			t.Fatalf("received %d of %d", received, total)
		}
		if s := p.job(id)["status"]; s != "running" {
			t.Fatalf("status %v", s)
		}
		child.end(0)
	})
}

func TestPanelShutdown(t *testing.T) {
	t.Run("refuses a job whose request finishes while shutdown waits for a piped child, and spawns nothing", func(t *testing.T) {
		f := newFakes(t, nil)
		p := startJobs(t, jobsOpts{spawner: f.spawn})
		if r := p.api("POST", "/api/jobs", map[string]any{"command": "contract"}); r.status != 201 {
			t.Fatalf("first: %d", r.status)
		}

		body := `{"command":"contract"}`
		conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", p.port))
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
		fmt.Fprintf(conn, "POST /api/jobs HTTP/1.1\r\nhost: 127.0.0.1:%d\r\nx-kalfa-token: %s\r\ncontent-type: application/json\r\ncontent-length: %d\r\n\r\n%s",
			p.port, p.server.Token(), len(body), body[:5])
		// Let the server read the headers and start waiting for the body.
		time.Sleep(100 * time.Millisecond)

		// The fake child never exits, so shutdown waits for it with the
		// server still answering.
		closed := make(chan struct{})
		go func() {
			_ = p.server.Close()
			close(closed)
		}()
		until(t, "shutdown to start", func() (bool, bool) {
			p.jobs.mu.Lock()
			defer p.jobs.mu.Unlock()
			return true, p.jobs.closing
		})
		_, _ = io.WriteString(conn, body[5:])
		res, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: "POST"})
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(res.Body)
		var late apiResult
		late.status = res.StatusCode
		_ = json.Unmarshal(data, &late.json)
		if late.status != 503 || late.errorCode() != "shutting_down" {
			t.Fatalf("late: %d %s", late.status, data)
		}
		if n := len(f.snapshot()); n != 1 {
			t.Fatalf("%d spawns", n)
		}
		select {
		case <-closed:
		case <-time.After(30 * time.Second):
			t.Fatal("close did not return")
		}
	})
}

// Not a case of the TypeScript, which leans on StringDecoder: a character
// split across two reads of a job's pipe arrives whole, and an incomplete
// one at the end is U+FFFD.
func TestPanelJobsDecodeSplitCharacters(t *testing.T) {
	f := newFakes(t, nil)
	p := startJobs(t, jobsOpts{spawner: f.spawn})
	id := p.api("POST", "/api/jobs", map[string]any{"command": "contract"}).job()["id"].(string)
	child := f.child(0)
	euro := "€" // three bytes
	child.write(t, "a"+euro[:1])
	until(t, "the first read", func() (bool, bool) { return true, outputOf(p.job(id)) == "a" })
	child.write(t, euro[1:]+"b"+euro[:2])
	child.end(0)
	job := until(t, "the job to end", notRunning(p, id))
	if got := outputOf(job); got != "a€b�" {
		t.Fatalf("output %q", got)
	}
}

// Not a case of the TypeScript: output that is not valid UTF-8 decodes as
// StringDecoder decodes it, one U+FFFD per invalid sequence — a truncated
// sequence before ASCII is one, adjacent Latin-1 bytes are one each, in a
// read and at the end of the stream.
func TestPanelJobsDecodeInvalidUTF8LikeNode(t *testing.T) {
	f := newFakes(t, nil)
	p := startJobs(t, jobsOpts{spawner: f.spawn})
	id := p.api("POST", "/api/jobs", map[string]any{"command": "contract"}).job()["id"].(string)
	child := f.child(0)
	child.write(t, "x\xe2\x82A\xe9\xe9")
	child.end(0)
	job := until(t, "the job to end", notRunning(p, id))
	if got, want := outputOf(job), "x\uFFFDA\uFFFD\uFFFD"; got != want {
		t.Fatalf("output %q, want %q", got, want)
	}
}

// rawBody is one API answer's exact text.
func (p *jobsPanel) rawBody(method, target, body string) (int, string) {
	p.t.Helper()
	req, err := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", p.port, target), strings.NewReader(body))
	if err != nil {
		p.t.Fatal(err)
	}
	req.Header.Set("X-Kalfa-Token", p.server.Token())
	if method == "POST" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := p.client.Do(req)
	if err != nil {
		p.t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		p.t.Fatal(err)
	}
	return res.StatusCode, string(data)
}

// Not a case of the TypeScript: the JobView's exact JSON — key order, nulls
// and the output key only on a single job — and a spawn that fails, which
// still answers 201 with the job already failed (ADR 0029).
func TestPanelJobsViewJSON(t *testing.T) {
	rec := &recorder{make: func(spawnCall) (Process, error) { return nil, fmt.Errorf("spawn kalfa-node ENOENT") }}
	p := startJobs(t, jobsOpts{spawner: rec.spawn, now: stamp})
	at := "2026-12-04T17:10:53.123Z"
	view := `{"id":"1","command":"contract","argv":["contract"],"status":"failed","startedAt":"` + at + `","endedAt":"` + at +
		`","exitCode":null,"signal":null,"cancelled":false,"error":"spawn kalfa-node ENOENT","pid":null,"logPath":null,` +
		`"detached":false,"acceptsInput":false,"truncated":false,"droppedChunks":0,"droppedBytes":0`
	if status, body := p.rawBody("POST", "/api/jobs", `{"command":"contract"}`); status != 201 || body != `{"job":`+view+`}}` {
		t.Fatalf("POST: %d %s", status, body)
	}
	if status, body := p.rawBody("GET", "/api/jobs/1", ""); status != 200 || body != `{"job":`+view+`,"output":[]}}` {
		t.Fatalf("GET: %d %s", status, body)
	}
	if status, body := p.rawBody("GET", "/api/jobs", ""); status != 200 || body != `{"jobs":[`+view+`}]}` {
		t.Fatalf("list: %d %s", status, body)
	}
	if _, body := p.rawBody("POST", "/api/jobs/1/cancel", "{}"); body != `{"error":{"code":"not_running","message":"job 1 has finished"}}` {
		t.Fatalf("cancel: %s", body)
	}
}

// Not a case of the TypeScript, whose detached cases use fakes: a real
// detached child, its output tailed from the log it appends to, cancelled
// through its process tree.
func TestPanelJobsRealDetachedChild(t *testing.T) {
	rec := &recorder{make: script(t, "ready")}
	p := startJobs(t, jobsOpts{spawner: rec.spawn, deps: JobDeps{TailPoll: 20 * time.Millisecond}})
	res := p.api("POST", "/api/jobs", map[string]any{"command": "run", "confirm": true})
	if res.status != 201 || res.job()["detached"] != true || res.job()["pid"] == nil {
		t.Fatalf("run: %d %v", res.status, res.json)
	}
	id := res.job()["id"].(string)
	stream := p.openStream(id)
	until(t, "the tailed log", func() (bool, bool) { return true, strings.Contains(textOf(stream.events(), "stdout"), "ready") })
	if r := p.api("POST", "/api/jobs/"+id+"/cancel", nil); r.status != 200 {
		t.Fatalf("cancel: %d", r.status)
	}
	exit := lastEvent(t, stream.ended())
	if exit.event != "exit" || field(exit, "status") != "cancelled" {
		t.Fatalf("exit: %#v", exit)
	}
}
