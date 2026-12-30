package gates

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/process"
)

// The server a gate runs against (docs/VISUAL.md V4, ADR 0337). It is
// started before the gate command, in a group of its own, and ended before
// the gate's outputs are collected.

const (
	// readyPoll is how often ready_url is asked, readyRequest how long one
	// request may take.
	readyPoll    = 250 * time.Millisecond
	readyRequest = 2 * time.Second
	// serveTailLines is how much of the server's output a failure reports.
	serveTailLines = 50
	// serveLineBytes bounds one line of that tail; of a longer line the end
	// is kept.
	serveLineBytes = 4096
)

// portSet is the ports held by this process's serve gates. A picked port is
// free only until its server listens on it, so without the set two lanes
// could be given the same one.
type portSet struct {
	listen func() (net.Listener, error)

	mu   sync.Mutex
	held map[int]bool
}

var servePorts = &portSet{listen: func() (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") }}

// take picks a free port and holds it until release.
func (p *portSet) take() (port int, release func(), err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for {
		l, err := p.listen()
		if err != nil {
			return 0, nil, err
		}
		// Closed on return, not at once: a held port that stays bound is not
		// handed out again by the next round.
		defer func() { _ = l.Close() }()
		port := l.Addr().(*net.TCPAddr).Port
		if p.held[port] {
			continue
		}
		if p.held == nil {
			p.held = map[int]bool{}
		}
		p.held[port] = true
		return port, func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			delete(p.held, port)
		}, nil
	}
}

// withPort is a copy of gate with {port} replaced. The caller's gate, whose
// Serve is shared with every other run of it, is not changed.
func withPort(gate config.Gate, port int) config.Gate {
	replace := func(s string) string { return strings.ReplaceAll(s, "{port}", strconv.Itoa(port)) }
	serve := *gate.Serve
	serve.Run = replace(serve.Run)
	serve.ReadyURL = replace(serve.ReadyURL)
	gate.Serve = &serve
	gate.Run = replace(gate.Run)
	return gate
}

// HoldPort picks a free port that no serve gate of this process is given until
// release, which is to be called once.
func HoldPort() (port int, release func(), err error) { return servePorts.take() }

// WithPort is gate as it runs on port: {port} replaced in its commands and
// ready URL. A gate without serve is returned as it is, for there {port} is
// ordinary text.
func WithPort(gate config.Gate, port int) config.Gate {
	if gate.Serve == nil {
		return gate
	}
	return withPort(gate, port)
}

// serveOutput is where the server's output goes: the sink, and a bounded
// tail for a failure's report.
type serveOutput struct {
	sink *Sink

	mu    sync.Mutex
	lines []string
	line  string
}

func (o *serveOutput) take(_, text string) {
	if text == "" {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.sink != nil {
		o.sink.write(text)
	}
	for {
		line, rest, ended := strings.Cut(text, "\n")
		o.line = lineEnd(o.line + line)
		if !ended {
			return
		}
		o.lines = append(o.lines, strings.TrimSuffix(o.line, "\r"))
		o.line = ""
		if len(o.lines) > serveTailLines {
			o.lines = o.lines[1:]
		}
		text = rest
	}
}

// lineEnd is the last serveLineBytes of line, starting at a character.
func lineEnd(line string) string {
	if len(line) <= serveLineBytes {
		return line
	}
	cut := len(line) - serveLineBytes
	for cut < len(line) && !utf8.RuneStart(line[cut]) {
		cut++
	}
	// Cloned: a slice would keep the whole chunk in memory.
	return strings.Clone(line[cut:])
}

// tail is the last serveTailLines lines so far, an unfinished one included.
func (o *serveOutput) tail() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	lines := o.lines
	if o.line != "" {
		lines = append(lines[:len(lines):len(lines)], o.line)
	}
	if len(lines) > serveTailLines {
		lines = lines[len(lines)-serveTailLines:]
	}
	return strings.Join(lines, "\n")
}

// gateServer is a started server. The nil *gateServer is a gate without one.
type gateServer struct {
	cmd    *exec.Cmd
	group  *process.Group
	output *serveOutput
	// exited is closed once cmd.Wait has returned and the output is complete.
	exited chan struct{}
	once   sync.Once
}

// startServer starts command in cwd. extraEnv is runShell's.
func startServer(command, cwd string, extraEnv []string, sink *Sink) (*gateServer, error) {
	s := &gateServer{cmd: process.ShellCommand(command), output: &serveOutput{sink: sink}, exited: make(chan struct{})}
	s.cmd.Dir = cwd
	s.cmd.Env = gateEnv(extraEnv)
	// One writer for both streams gives them one pipe, so they are merged in
	// the order they were written.
	out := &streamWriter{run: s.output}
	s.cmd.Stdout = out
	s.cmd.Stderr = out
	s.cmd.WaitDelay = process.StdioDrain
	group, err := process.Start(s.cmd)
	if err != nil {
		return nil, err
	}
	s.group = group
	go func() {
		_ = s.cmd.Wait()
		out.flush()
		close(s.exited)
	}()
	return s, nil
}

func (s *gateServer) hasExited() bool {
	select {
	case <-s.exited:
		return true
	default:
		return false
	}
}

// stop ends the server and everything it started, and returns once they are
// gone and nothing more is written to the sink. It is idempotent.
func (s *gateServer) stop() {
	if s == nil {
		return
	}
	s.once.Do(func() {
		// The group alone is not enough: on Windows there may be no job. The
		// pid of a server that was already waited for may be another's.
		if !s.hasExited() {
			process.KillTree(s.cmd.Process, process.KillTreeOptions{Descendants: true, Fallback: true})
			<-s.exited
		}
		s.group.Kill()
	})
}

// waitReady waits until the server answers and returns "", or why the gate
// cannot run.
func (s *gateServer) waitReady(ctx context.Context, gate config.Gate) string {
	url, timeoutMs := gate.Serve.ReadyURL, gate.Serve.ReadyTimeoutMs
	wait, cancel := context.WithTimeout(ctx, time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	// Polled beside the wait, so that an exit or a cancel is seen while a
	// request is still pending.
	answered := make(chan struct{})
	go func() {
		if pollReady(wait, url) {
			close(answered)
		}
	}()
	ready := false
	select {
	case <-answered:
		ready = true
	case <-s.exited:
	case <-wait.Done():
	}
	switch {
	case ctx.Err() != nil:
		return abortedLine(gate)
	case s.hasExited():
		// Whatever answered, it was not this server.
		return fmt.Sprintf("server never became ready: it exited with code %d before %s answered", s.cmd.ProcessState.ExitCode(), url)
	case !ready:
		return fmt.Sprintf("server never became ready: %s gave no answer below 500 within %dms", url, timeoutMs)
	}
	return ""
}

// pollReady asks url until it answers with a status below 500, or ctx ends.
func pollReady(ctx context.Context, url string) bool {
	// A transport used directly follows no redirect; the zero Proxy is none.
	transport := &http.Transport{DisableKeepAlives: true}
	ticker := time.NewTicker(readyPoll)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if askReady(ctx, transport, url) {
			return true
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
		}
	}
	return false
}

func askReady(ctx context.Context, transport *http.Transport, url string) bool {
	ctx, cancel := context.WithTimeout(ctx, readyRequest)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	res, err := transport.RoundTrip(req)
	if err != nil {
		return false
	}
	_ = res.Body.Close()
	return res.StatusCode < 500
}

func abortedLine(gate config.Gate) string { return fmt.Sprintf("Gate \"%s\" was aborted.", gate.Name) }

// serveUntilReady starts gate's server and waits for it. failure is "" when
// the gate command may run; otherwise it is the first lines of the gate's
// output, and tail the server's own. The caller stops the server either way.
func serveUntilReady(ctx context.Context, gate config.Gate, cwd string, extraEnv []string, sink *Sink) (server *gateServer, failure, tail string) {
	if ctx.Err() != nil {
		return nil, abortedLine(gate), ""
	}
	server, err := startServer(gate.Serve.Run, cwd, extraEnv, sink)
	if err != nil {
		return nil, notStartedLine(err), ""
	}
	failure = server.waitReady(ctx, gate)
	if failure == "" {
		return server, "", ""
	}
	// Read before the kill, which can make a shell print about it.
	tail = server.output.tail()
	return server, fmt.Sprintf("%s\nlast %d lines of its output:", failure, serveTailLines), tail
}

func notStartedLine(err error) string { return "server could not be started: " + err.Error() }
