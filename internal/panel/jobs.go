package panel

// jobs.go is the port of src/panel/jobs.ts: the command and job API
// (docs/PANEL.md, P3).
//
// A job is one spawned CLI invocation: the same CLI that runs the panel
// (ctx.CLI.Path and ctx.CLI.Args), with the argv BuildArgv made from the
// catalog. Never through a shell. Jobs live in memory only.
//
// Node runs every callback on one thread; here the pipe readers, the
// waiters, the log tails and the stream writers are goroutines, and the
// manager's state is behind one mutex that nothing blocks under: spawning,
// killing, writing to a child's stdin and writing to a stream client all
// happen outside it. See ADR 0279.

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/process"
)

// MAX_OUTPUT_BYTES is the output kept per job; older chunks are dropped
// past it, and the job says so.
const MAX_OUTPUT_BYTES = 4 * 1024 * 1024

// MAX_FINISHED_JOBS is how many finished jobs are kept in memory; the
// longest-finished beyond it are forgotten.
const MAX_FINISHED_JOBS = 50

// TAIL_POLL_MS is how often a detached job's log file is checked for new
// output.
const TAIL_POLL_MS = 200 * time.Millisecond

// TAIL_READ_BYTES is the largest single read from a detached job's log
// file.
const TAIL_READ_BYTES = 64 * 1024

// MAX_SSE_PENDING_BYTES is the live output a stream client may leave unread
// before it is disconnected. It can reconnect and replay what the job still
// keeps.
const MAX_SSE_PENDING_BYTES = 2 * MAX_OUTPUT_BYTES

// JOB_STREAM_WRITE_TIMEOUT bounds one write to a job stream client, so a
// client that takes nothing at all cannot hold the stream (and the panel's
// close) forever. See ADR 0279.
const JOB_STREAM_WRITE_TIMEOUT = 2 * KEEP_ALIVE_MS

// pipeReadBytes is the largest single read from a piped job's stdout or
// stderr, Node's pipe chunk size.
const pipeReadBytes = 64 * 1024

// The chunk streams. stdin chunks are the lines the panel sent to the job,
// kept so a replay reads as a conversation.
const (
	StreamStdout = "stdout"
	StreamStderr = "stderr"
	StreamStdin  = "stdin"
)

// The job statuses.
const (
	JobRunning   = "running"
	JobExited    = "exited"
	JobCancelled = "cancelled"
	JobFailed    = "failed"
)

// OutputChunk is one piece of a job's output.
type OutputChunk struct {
	Seq    int    `json:"seq"`
	Stream string `json:"stream"`
	Text   string `json:"text"`
}

// JobView is a job as the API shows it, with the TypeScript's keys in its
// order. The pointer fields are null when absent; Output is left out of a
// listing and is [] (never null) for a single job with no output yet.
type JobView struct {
	ID      string `json:"id"`
	Command string `json:"command"`
	// Argv is the argv after the CLI, for display: `kalfa <argv...>`.
	Argv      []string `json:"argv"`
	Status    string   `json:"status"`
	StartedAt string   `json:"startedAt"`
	EndedAt   *string  `json:"endedAt"`
	ExitCode  *int     `json:"exitCode"`
	Signal    *string  `json:"signal"`
	Cancelled bool     `json:"cancelled"`
	// Error is why the process could not be started or failed outside its
	// own exit code.
	Error *string `json:"error"`
	Pid   *int    `json:"pid"`
	// LogPath is the file a detached job's output goes to, which the stream
	// tails.
	LogPath  *string `json:"logPath"`
	Detached bool    `json:"detached"`
	// AcceptsInput: POST /api/jobs/:id/input reaches it (while it runs).
	AcceptsInput bool `json:"acceptsInput"`
	// Truncated: output was over the cap and the oldest chunks were dropped.
	Truncated     bool           `json:"truncated"`
	DroppedChunks int            `json:"droppedChunks"`
	DroppedBytes  int            `json:"droppedBytes"`
	Output        *[]OutputChunk `json:"output,omitempty"`
}

// SpawnOptions are how a job's process is started. It is never started
// through a shell, and never with a visible window on Windows.
type SpawnOptions struct {
	// Dir is the working directory, ctx.Cwd.
	Dir string
	// Stdin pipes the child's stdin (Process.Stdin); otherwise it is the
	// null device.
	Stdin bool
	// Detached starts the child out of the panel's process group (and
	// console), so it outlives the panel, as Node's detached: true.
	Detached bool
	// Output, when set, is the file both stdout and stderr are written to
	// (a detached job's log); otherwise both are piped. The spawner must not
	// close it; the caller closes its own copy after the spawn.
	Output *os.File
	// Env is the child's environment; nil inherits the panel's. The jobs
	// never set it; it is for test stand-ins.
	Env []string
}

// ExitStatus is how a process ended, Node's exit (code, signal): Code is
// nil when a signal ended it, Signal is a name like "SIGKILL" or nil.
type ExitStatus struct {
	Code   *int
	Signal *string
}

// Process is a started job process.
type Process interface {
	// Pid is the process id; false when there is none.
	Pid() (int, bool)
	// Stdin is nil unless SpawnOptions.Stdin was set.
	Stdin() io.WriteCloser
	// Stdout and Stderr are nil when SpawnOptions.Output was set.
	Stdout() io.ReadCloser
	Stderr() io.ReadCloser
	// Wait returns once the process has exited — not when its output has
	// ended, which a grandchild holding the pipes can delay. An error is a
	// failure to wait, not an exit code.
	Wait() (ExitStatus, error)
	// Kill ends the process and everything it started.
	Kill()
}

// Spawner starts a job's process: name with args, never through a shell.
// An error means it did not start.
type Spawner func(name string, args []string, opts SpawnOptions) (Process, error)

// DefaultSpawner starts the process with os/exec.
func DefaultSpawner(name string, args []string, opts SpawnOptions) (Process, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = opts.Dir
	cmd.Env = opts.Env
	cmd.SysProcAttr = jobSysProcAttr(opts.Detached)
	p := &osProcess{cmd: cmd}

	// The child's ends, closed here once it has its own copies; the
	// parent's ends, closed if the spawn fails.
	var childEnds, parentEnds []*os.File
	fail := func(err error) (Process, error) {
		for _, f := range append(childEnds, parentEnds...) {
			_ = f.Close()
		}
		return nil, err
	}
	if opts.Stdin {
		r, w, err := os.Pipe()
		if err != nil {
			return fail(err)
		}
		cmd.Stdin = r
		childEnds = append(childEnds, r)
		parentEnds = append(parentEnds, w)
		p.stdin = w
	}
	if opts.Output != nil {
		cmd.Stdout = opts.Output
		cmd.Stderr = opts.Output
	} else {
		// Our own pipes rather than StdoutPipe: Wait then returns at the
		// child's exit, and the readers decide when the output has ended.
		for _, dst := range []**os.File{&p.stdout, &p.stderr} {
			r, w, err := os.Pipe()
			if err != nil {
				return fail(err)
			}
			childEnds = append(childEnds, w)
			parentEnds = append(parentEnds, r)
			*dst = r
		}
		cmd.Stdout = childEnds[len(childEnds)-2]
		cmd.Stderr = childEnds[len(childEnds)-1]
	}
	if err := cmd.Start(); err != nil {
		return fail(err)
	}
	for _, f := range childEnds {
		_ = f.Close()
	}
	return p, nil
}

// osProcess is DefaultSpawner's Process.
type osProcess struct {
	cmd                   *exec.Cmd
	stdin, stdout, stderr *os.File
}

func (p *osProcess) Pid() (int, bool) { return p.cmd.Process.Pid, true }

func (p *osProcess) Stdin() io.WriteCloser {
	if p.stdin == nil {
		return nil
	}
	return p.stdin
}

func (p *osProcess) Stdout() io.ReadCloser {
	if p.stdout == nil {
		return nil
	}
	return p.stdout
}

func (p *osProcess) Stderr() io.ReadCloser {
	if p.stderr == nil {
		return nil
	}
	return p.stderr
}

func (p *osProcess) Wait() (ExitStatus, error) {
	err := p.cmd.Wait()
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		return ExitStatus{}, err
	}
	return exitStatusOf(p.cmd.ProcessState), nil
}

func (p *osProcess) Kill() {
	process.KillTree(p.cmd.Process, process.KillTreeOptions{Descendants: true, Fallback: true})
}

// JobDeps are the job routes' seams; zero values are the real ones.
type JobDeps struct {
	// Spawner starts the processes; ctx.Spawner, then DefaultSpawner, when
	// nil.
	Spawner Spawner
	// KeepAlive is how often a job stream sends a keep-alive comment;
	// KEEP_ALIVE_MS when zero.
	KeepAlive time.Duration
	// TailPoll is how often a detached job's log is read; TAIL_POLL_MS when
	// zero.
	TailPoll time.Duration
	// StdioDrain is how long a piped job's output may stay open after its
	// process exited; process.StdioDrain when zero.
	StdioDrain time.Duration

	// ticker makes the stream keep-alive's ticker; time.NewTicker when nil.
	// Tests fire it by hand.
	ticker func(d time.Duration) (<-chan time.Time, func())
}

type jobEvent struct {
	exit  bool
	chunk OutputChunk
}

type job struct {
	id           string
	command      string
	argv         []string
	mutating     bool
	detached     bool
	acceptsInput bool
	startedAt    int64
	ended        bool
	endedAt      int64
	// finishedSeq is the order the job finished in, for evicting the
	// longest-finished first.
	finishedSeq   int
	exitCode      *int
	signal        *string
	cancelled     bool
	err           *string
	pid           *int
	logPath       *string
	chunks        []OutputChunk
	bytes         int
	nextSeq       int
	droppedChunks int
	droppedBytes  int
	proc          Process
	listeners     map[*jobSubscriber]struct{}
	// stopTail stops the log tail of a detached job.
	stopTail func()
	done     chan struct{}
	// stdinMu keeps the lines sent to stdin whole and in order.
	stdinMu sync.Mutex
}

func (j *job) running() bool { return !j.ended }

func statusOf(j *job) string {
	switch {
	case j.running():
		return JobRunning
	case j.cancelled:
		return JobCancelled
	case j.err != nil && j.exitCode == nil && j.signal == nil:
		return JobFailed
	}
	return JobExited
}

func isoMs(ms int64) string { return jsstr.ISOString(time.UnixMilli(ms)) }

func view(j *job, withOutput bool) JobView {
	v := JobView{
		ID:            j.id,
		Command:       j.command,
		Argv:          append([]string{}, j.argv...),
		Status:        statusOf(j),
		StartedAt:     isoMs(j.startedAt),
		ExitCode:      j.exitCode,
		Signal:        j.signal,
		Cancelled:     j.cancelled,
		Error:         j.err,
		Pid:           j.pid,
		LogPath:       j.logPath,
		Detached:      j.detached,
		AcceptsInput:  j.acceptsInput,
		Truncated:     j.droppedChunks > 0,
		DroppedChunks: j.droppedChunks,
		DroppedBytes:  j.droppedBytes,
	}
	if j.ended {
		at := isoMs(j.endedAt)
		v.EndedAt = &at
	}
	if withOutput {
		out := append([]OutputChunk{}, j.chunks...)
		v.Output = &out
	}
	return v
}

// JobManager starts, follows, feeds and cancels jobs.
type JobManager struct {
	ctx  *Context
	deps JobDeps

	mu              sync.Mutex
	jobs            []*job
	counter         int
	finishedCounter int
	// closing is set once shutdown starts; no job starts after it.
	closing bool
}

// NewJobManager makes a manager for ctx.
func NewJobManager(ctx *Context, deps JobDeps) *JobManager {
	if deps.Spawner == nil {
		deps.Spawner = ctx.Spawner
	}
	if deps.Spawner == nil {
		deps.Spawner = DefaultSpawner
	}
	if deps.KeepAlive == 0 {
		deps.KeepAlive = KEEP_ALIVE_MS
	}
	if deps.TailPoll == 0 {
		deps.TailPoll = TAIL_POLL_MS
	}
	if deps.StdioDrain == 0 {
		deps.StdioDrain = process.StdioDrain
	}
	if deps.ticker == nil {
		deps.ticker = func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(d)
			return t.C, t.Stop
		}
	}
	return &JobManager{ctx: ctx, deps: deps}
}

func (m *JobManager) now() int64 {
	if m.ctx.Clock == nil {
		return SystemClock{}.Now()
	}
	return m.ctx.Clock.Now()
}

// List is every job kept, in start order, without output.
func (m *JobManager) List() []JobView {
	m.mu.Lock()
	defer m.mu.Unlock()
	views := make([]JobView, 0, len(m.jobs))
	for _, j := range m.jobs {
		views = append(views, view(j, false))
	}
	return views
}

// Get is one job with its output; false when there is no such job.
func (m *JobManager) Get(id string) (JobView, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j := m.find(id)
	if j == nil {
		return JobView{}, false
	}
	return view(j, true), true
}

func (m *JobManager) find(id string) *job {
	for _, j := range m.jobs {
		if j.id == id {
			return j
		}
	}
	return nil
}

func (m *JobManager) require(id string) (*job, error) {
	j := m.find(id)
	if j == nil {
		return nil, &HttpError{Status: 404, Code: "not_found", Message: "no such job: " + id}
	}
	return j, nil
}

func badRequest(message string) error {
	return &HttpError{Status: 400, Code: "bad_request", Message: message}
}

// bodyObject is body as a plain object; false for anything else.
func bodyObject(body any) (*jsstr.Object, bool) {
	o, ok := body.(*jsstr.Object)
	return o, ok && o != nil
}

// Start validates and starts a job. Every refusal is an *HttpError.
func (m *JobManager) Start(body any) (JobView, error) {
	m.mu.Lock()
	closing := m.closing
	m.mu.Unlock()
	if closing {
		return JobView{}, &HttpError{Status: 503, Code: "shutting_down", Message: "the panel is shutting down — no new jobs start"}
	}
	obj, ok := bodyObject(body)
	if !ok {
		return JobView{}, badRequest("body must be a JSON object")
	}
	commandValue, _ := obj.Get("command")
	values, _ := obj.Get("values")
	confirm, hasConfirm := obj.Get("confirm")
	command, ok := commandValue.(string)
	if !ok {
		return JobView{}, badRequest("command must be a string")
	}
	if _, isBool := confirm.(bool); hasConfirm && !isBool {
		return JobView{}, badRequest("confirm must be true or false")
	}

	argv, err := BuildArgv(command, values)
	if err != nil {
		var argvErr *ArgvError
		if errors.As(err, &argvErr) {
			return JobView{}, &HttpError{Status: 400, Code: argvErr.Code, Message: argvErr.Message}
		}
		return JobView{}, err
	}
	entry := FindCommand(command)
	opts, ok := plainObject(values)
	if !ok {
		opts = emptyValues()
	}
	isTrue := func(key string) bool { v, _ := opts.get(key); return v == true }

	if IsDangerous(command, values) && confirm != true {
		return JobView{}, &HttpError{
			Status:  409,
			Code:    "confirmation_required",
			Message: "kalfa " + strings.Join(argv, " ") + " needs confirmation — send it again with confirm: true",
		}
	}

	detached := command == "auto" || (command == "run" && !isTrue("dryRun"))
	acceptsInput := entry.AcceptsInput && !isTrue("noInterview")

	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		return JobView{}, &HttpError{Status: 503, Code: "shutting_down", Message: "the panel is shutting down — no new jobs start"}
	}
	if entry.Mutating {
		for _, active := range m.jobs {
			if active.mutating && active.running() {
				m.mu.Unlock()
				return JobView{}, &HttpError{
					Status: 409,
					Code:   "job_active",
					Message: "job " + active.id + " (kalfa " + strings.Join(active.argv, " ") +
						") is still running — wait for it or cancel it first",
				}
			}
		}
	}
	j := m.create(command, argv, entry.Mutating, detached, acceptsInput)
	m.mu.Unlock()

	if detached {
		err = m.spawnDetached(j)
	} else {
		err = m.spawnPiped(j)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		msg := err.Error()
		j.err = &msg
		m.finish(j)
	}
	return view(j, false), nil
}

// Input sends one line to the job's stdin.
func (m *JobManager) Input(id string, body any) error {
	m.mu.Lock()
	j, err := m.require(id)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	obj, ok := bodyObject(body)
	var text string
	if ok {
		v, _ := obj.Get("text")
		text, ok = v.(string)
	}
	if !ok {
		m.mu.Unlock()
		return badRequest(`body must be { "text": "<one line>" }`)
	}
	if strings.ContainsAny(text, "\r\n") {
		m.mu.Unlock()
		return badRequest("text must be one line, without line breaks")
	}
	if !j.running() {
		m.mu.Unlock()
		return &HttpError{Status: 409, Code: "not_running", Message: "job " + j.id + " has finished"}
	}
	var stdin io.WriteCloser
	if j.proc != nil {
		stdin = j.proc.Stdin()
	}
	if !j.acceptsInput || stdin == nil {
		m.mu.Unlock()
		return &HttpError{Status: 409, Code: "no_input", Message: "job " + j.id + " does not read input"}
	}
	m.mu.Unlock()

	line := text + "\n"
	j.stdinMu.Lock()
	defer j.stdinMu.Unlock()
	// Recorded first, so the line always comes before the child's answer
	// to it, as Node's synchronous write-then-append guarantees.
	m.append(j, StreamStdin, line, false)
	// A child that exits before reading stdin must not fail the request.
	_, _ = io.WriteString(stdin, line)
	return nil
}

// Cancel ends the job's process tree.
func (m *JobManager) Cancel(id string) (JobView, error) {
	m.mu.Lock()
	j, err := m.require(id)
	if err != nil {
		m.mu.Unlock()
		return JobView{}, err
	}
	if !j.running() {
		m.mu.Unlock()
		return JobView{}, &HttpError{Status: 409, Code: "not_running", Message: "job " + j.id + " has finished"}
	}
	j.cancelled = true
	proc := j.proc
	v := view(j, false)
	m.mu.Unlock()
	if proc != nil {
		proc.Kill()
	}
	return v, nil
}

// Stream replays the output so far, then follows, then sends an exit event.
func (m *JobManager) Stream(id string, stream *SSEStream) error {
	stream.SetWriteTimeout(JOB_STREAM_WRITE_TIMEOUT)
	sub := newJobSubscriber(stream)

	// Snapshot and subscribe under one lock, so no chunk falls between.
	m.mu.Lock()
	j, err := m.require(id)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	if j.droppedChunks > 0 {
		sub.enqueue("truncated", truncatedBody{j.droppedChunks, j.droppedBytes}, nil)
	}
	for _, chunk := range j.chunks {
		id := strconv.Itoa(chunk.Seq)
		sub.enqueue("output", chunk, &id)
	}
	if !j.running() {
		sub.enqueue("exit", view(j, false), nil)
		sub.closeAfter()
		m.mu.Unlock()
		go sub.run()
		return nil
	}
	// The replay is bounded by the job's history. Live output and
	// keep-alives share a limit.
	sub.limit = sub.pending + MAX_SSE_PENDING_BYTES
	j.listeners[sub] = struct{}{}
	m.mu.Unlock()

	stream.OnClose(func() {
		m.mu.Lock()
		delete(j.listeners, sub)
		m.mu.Unlock()
	})
	// Keep-alives are queued from their own goroutine, as Node's interval
	// fires while a write is stuck on the client.
	ticks, stop := m.deps.ticker(m.deps.KeepAlive)
	stream.OnClose(stop)
	go func() {
		for {
			select {
			case <-ticks:
				sub.push(commentFrame("keep-alive"))
			case <-stream.Done():
				return
			}
		}
	}()
	go sub.run()
	return nil
}

type truncatedBody struct {
	DroppedChunks int `json:"droppedChunks"`
	DroppedBytes  int `json:"droppedBytes"`
}

// Shutdown is the panel closing: it ends piped jobs and stops tailing
// detached jobs, which keep running after the panel closes.
func (m *JobManager) Shutdown() {
	m.mu.Lock()
	// First, so a request that arrives while the sweep waits starts nothing.
	m.closing = true
	var kills []Process
	var waits []chan struct{}
	for _, j := range m.jobs {
		if !j.running() {
			continue
		}
		if j.detached {
			if j.stopTail != nil {
				j.stopTail()
			}
			j.listeners = map[*jobSubscriber]struct{}{}
			continue
		}
		j.cancelled = true
		if j.proc != nil {
			kills = append(kills, j.proc)
		}
		waits = append(waits, j.done)
	}
	m.mu.Unlock()

	for _, p := range kills {
		p.Kill()
	}
	timeout := time.NewTimer(2 * m.deps.StdioDrain)
	defer timeout.Stop()
	for _, done := range waits {
		select {
		case <-done:
		case <-timeout.C:
			return
		}
	}
}

// create adds a running job; m.mu is held.
func (m *JobManager) create(command string, argv []string, mutating, detached, acceptsInput bool) *job {
	m.counter++
	j := &job{
		id:           strconv.Itoa(m.counter),
		command:      command,
		argv:         argv,
		mutating:     mutating,
		detached:     detached,
		acceptsInput: acceptsInput,
		startedAt:    m.now(),
		chunks:       []OutputChunk{},
		listeners:    map[*jobSubscriber]struct{}{},
		done:         make(chan struct{}),
	}
	m.jobs = append(m.jobs, j)
	return j
}

// finish ends a job once; m.mu is held.
func (m *JobManager) finish(j *job) {
	if !j.running() {
		return
	}
	if j.stopTail != nil {
		j.stopTail()
	}
	j.ended = true
	j.endedAt = m.now()
	m.finishedCounter++
	j.finishedSeq = m.finishedCounter
	if p := j.proc; p != nil {
		// Off the lock: closing a pipe a reader is blocked on may wait for
		// that read on some systems.
		go func() {
			for _, c := range []io.Closer{p.Stdout(), p.Stderr(), p.Stdin()} {
				if c != nil {
					_ = c.Close()
				}
			}
		}()
	}
	j.proc = nil
	for sub := range j.listeners {
		sub.exit(view(j, false))
	}
	j.listeners = map[*jobSubscriber]struct{}{}
	m.prune()
	close(j.done)
}

// prune forgets the jobs that finished longest ago; the listing stays in
// start order. m.mu is held.
func (m *JobManager) prune() {
	var finished []*job
	for _, j := range m.jobs {
		if !j.running() {
			finished = append(finished, j)
		}
	}
	excess := len(finished) - MAX_FINISHED_JOBS
	if excess <= 0 {
		return
	}
	sort.Slice(finished, func(a, b int) bool { return finished[a].finishedSeq < finished[b].finishedSeq })
	forget := map[*job]bool{}
	for _, j := range finished[:excess] {
		forget[j] = true
	}
	kept := m.jobs[:0]
	for _, j := range m.jobs {
		if !forget[j] {
			kept = append(kept, j)
		}
	}
	for i := len(kept); i < len(m.jobs); i++ {
		m.jobs[i] = nil
	}
	m.jobs = kept
}

func (m *JobManager) args(j *job) []string {
	args := append([]string{}, m.ctx.CLI.Args...)
	return append(args, j.argv...)
}

func (m *JobManager) spawnPiped(j *job) error {
	proc, err := m.deps.Spawner(m.ctx.CLI.Path, m.args(j), SpawnOptions{Dir: m.ctx.Cwd, Stdin: j.acceptsInput})
	if err != nil {
		return err
	}
	m.adopt(j, proc)

	var readers sync.WaitGroup
	for _, pipe := range []struct {
		name string
		r    io.ReadCloser
	}{{StreamStdout, proc.Stdout()}, {StreamStderr, proc.Stderr()}} {
		if pipe.r == nil {
			continue
		}
		readers.Add(1)
		go func(name string, r io.Reader) {
			defer readers.Done()
			var dec utf8Decoder
			buf := make([]byte, pipeReadBytes)
			for {
				n, err := r.Read(buf)
				if n > 0 {
					m.append(j, name, dec.Write(buf[:n]), false)
				}
				if err != nil {
					m.append(j, name, dec.End(), false)
					return
				}
			}
		}(pipe.name, pipe.r)
	}
	ended := make(chan struct{})
	go func() {
		readers.Wait()
		close(ended)
	}()

	go func() {
		status, err := proc.Wait()
		m.mu.Lock()
		if err != nil {
			msg := err.Error()
			j.err = &msg
		} else {
			j.exitCode, j.signal = status.Code, status.Signal
		}
		m.mu.Unlock()
		// The output has ended (Node's close) — or a grandchild holding the
		// pipes must not keep the job running forever.
		drain := time.NewTimer(m.deps.StdioDrain)
		select {
		case <-ended:
		case <-drain.C:
		}
		drain.Stop()
		m.mu.Lock()
		m.finish(j)
		m.mu.Unlock()
	}()
	return nil
}

// adopt records a started process on its job. If shutdown began while it
// was being spawned, a piped job is killed as shutdown would have.
func (m *JobManager) adopt(j *job, proc Process) {
	m.mu.Lock()
	j.proc = proc
	if pid, ok := proc.Pid(); ok {
		j.pid = &pid
	}
	kill := m.closing && !j.detached
	if kill {
		j.cancelled = true
	}
	m.mu.Unlock()
	if kill {
		proc.Kill()
	}
}

var stampChars = strings.NewReplacer(":", "-", ".", "-")

// spawnDetached starts a build that outlives the panel, its output appended
// to a log in .kalfa/panel/ that is tailed.
func (m *JobManager) spawnDetached(j *job) error {
	// Only the log directory: run's own preflight claims .kalfa/ (its
	// .gitignore) before it checks for uncommitted work.
	dir := filepath.Join(m.ctx.Cwd, m.ctx.StateDir, "panel")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	logPath := filepath.Join(dir, j.command+"-"+stampChars.Replace(isoMs(m.now()))+".log")
	m.mu.Lock()
	j.logPath = &logPath
	m.mu.Unlock()

	f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	offset := info.Size()
	proc, err := m.deps.Spawner(m.ctx.CLI.Path, m.args(j), SpawnOptions{Dir: m.ctx.Cwd, Detached: true, Output: f})
	// The child holds its own copy; keeping ours would lock the file on
	// Windows.
	_ = f.Close()
	if err != nil {
		return err
	}
	m.adopt(j, proc)

	t := &logTail{m: m, j: j, path: logPath, offset: offset, stop: make(chan struct{})}
	m.mu.Lock()
	j.stopTail = t.halt
	m.mu.Unlock()
	go t.poll(m.deps.TailPoll)

	go func() {
		status, err := proc.Wait()
		m.mu.Lock()
		if err != nil {
			msg := err.Error()
			j.err = &msg
		} else {
			j.exitCode, j.signal = status.Code, status.Signal
		}
		m.mu.Unlock()
		t.end()
		m.mu.Lock()
		m.finish(j)
		m.mu.Unlock()
	}()
	return nil
}

// logTail follows a detached job's log file.
type logTail struct {
	m    *JobManager
	j    *job
	path string

	// mu serialises reads, so the final read and the decoder's flush never
	// interleave with a poll.
	mu      sync.Mutex
	offset  int64
	dec     utf8Decoder
	stopped atomic.Bool
	once    sync.Once
	stop    chan struct{}
}

// halt stops the tail. It never waits, so it may be called under m.mu.
func (t *logTail) halt() {
	t.stopped.Store(true)
	t.once.Do(func() { close(t.stop) })
}

func (t *logTail) poll(every time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-t.stop:
			return
		case <-ticker.C:
			t.mu.Lock()
			t.readNew()
			t.mu.Unlock()
		}
	}
}

// readNew appends what the log has gained since the last read; t.mu is
// held. A log that cannot be read for a moment is tried again next poll.
func (t *logTail) readNew() {
	if t.stopped.Load() {
		return
	}
	f, err := os.Open(t.path)
	if err != nil {
		return
	}
	defer f.Close()
	buf := make([]byte, TAIL_READ_BYTES)
	for {
		n, err := f.ReadAt(buf, t.offset)
		if n > 0 {
			t.offset += int64(n)
			t.m.append(t.j, StreamStdout, t.dec.Write(buf[:n]), true)
		}
		if err != nil || n == 0 {
			return
		}
	}
}

// end reads the rest of the log and flushes the decoder, unless the tail
// was stopped.
func (t *logTail) end() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stopped.Load() {
		return
	}
	t.readNew()
	t.m.append(t.j, StreamStdout, t.dec.End(), true)
}

// append adds output to a job and tells its listeners. onlyRunning drops it
// once the job has finished (a tail racing the job's end).
func (m *JobManager) append(j *job, stream, text string, onlyRunning bool) {
	if text == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if onlyRunning && !j.running() {
		return
	}
	chunk := OutputChunk{Seq: j.nextSeq, Stream: stream, Text: text}
	j.nextSeq++
	j.chunks = append(j.chunks, chunk)
	j.bytes += len(text)
	drop := 0
	for j.bytes > MAX_OUTPUT_BYTES && len(j.chunks)-drop > 1 {
		size := len(j.chunks[drop].Text)
		j.bytes -= size
		j.droppedChunks++
		j.droppedBytes += size
		drop++
	}
	if drop > 0 {
		j.chunks = append([]OutputChunk{}, j.chunks[drop:]...)
	}
	for sub := range j.listeners {
		sub.output(chunk)
	}
}

// jobSubscriber is one stream client of a job: a byte-counted queue of
// frames and the goroutine that writes them. Node queues a slow client's
// frames in the response and reports them as writableLength; Go blocks the
// writer instead, so the queue is kept here, where the listener can count
// it without waiting for the client. See ADR 0279.
type jobSubscriber struct {
	stream *SSEStream

	mu sync.Mutex
	// frames are waiting to be written; pending counts their bytes plus the
	// frame being written.
	frames  []string
	pending int
	// limit is the pending bytes past which the client is dropped; zero
	// while the stream only replays.
	limit  int
	closed bool // close the stream after the last frame
	dead   bool
	wake   chan struct{}
}

func newJobSubscriber(stream *SSEStream) *jobSubscriber {
	return &jobSubscriber{stream: stream, wake: make(chan struct{}, 1)}
}

func (s *jobSubscriber) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// enqueue adds an event frame. An unencodable value is dropped, as Send
// sends nothing for it.
func (s *jobSubscriber) enqueue(event string, data any, id *string) {
	frame, err := encodeFrame(event, data, id)
	if err != nil {
		return
	}
	s.push(frame)
}

// push queues a frame and drops the client once its backlog is over the
// limit. It never blocks, so the listener may call it under m.mu.
func (s *jobSubscriber) push(frame string) {
	s.mu.Lock()
	if s.dead || s.closed {
		s.mu.Unlock()
		return
	}
	s.frames = append(s.frames, frame)
	s.pending += len(frame)
	over := s.limit > 0 && s.pending > s.limit
	if over {
		s.dead = true
		s.frames = nil
	}
	s.mu.Unlock()
	if over {
		// Abort runs the stream's cleanups, which take m.mu.
		go s.stream.Abort()
		return
	}
	s.signal()
}

func (s *jobSubscriber) output(chunk OutputChunk) {
	id := strconv.Itoa(chunk.Seq)
	s.enqueue("output", chunk, &id)
}

func (s *jobSubscriber) exit(v JobView) {
	s.enqueue("exit", v, nil)
	s.closeAfter()
}

func (s *jobSubscriber) closeAfter() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.signal()
}

// run writes the queue to the client until the stream ends.
func (s *jobSubscriber) run() {
	for {
		s.mu.Lock()
		if s.dead {
			s.mu.Unlock()
			return
		}
		if len(s.frames) > 0 {
			frame := s.frames[0]
			s.frames[0] = ""
			s.frames = s.frames[1:]
			s.mu.Unlock()
			s.stream.write(frame)
			s.mu.Lock()
			s.pending -= len(frame)
			s.mu.Unlock()
			continue
		}
		closing := s.closed
		s.mu.Unlock()
		if closing {
			s.stream.Close()
			return
		}
		select {
		case <-s.wake:
		case <-s.stream.Done():
			return
		}
	}
}

// utf8Decoder is Node's StringDecoder('utf8'): it decodes bytes that arrive
// in pieces, keeping a character split across two reads whole. A byte that
// cannot start or continue a character becomes U+FFFD.
type utf8Decoder struct {
	pending []byte
}

// Write decodes b after what was held back, holding back an incomplete
// character at the end.
func (d *utf8Decoder) Write(b []byte) string {
	data := b
	if len(d.pending) > 0 {
		data = append(d.pending, b...)
		d.pending = nil
	}
	var out strings.Builder
	for i := 0; i < len(data); {
		if data[i] < utf8.RuneSelf {
			out.WriteByte(data[i])
			i++
			continue
		}
		if !utf8.FullRune(data[i:]) {
			d.pending = append([]byte{}, data[i:]...)
			break
		}
		r, size := utf8.DecodeRune(data[i:])
		out.WriteRune(r) // RuneError for an invalid byte, as U+FFFD
		i += size
	}
	return out.String()
}

// End flushes an incomplete character as U+FFFD.
func (d *utf8Decoder) End() string {
	if len(d.pending) == 0 {
		return ""
	}
	d.pending = nil
	return string(utf8.RuneError)
}

// JobRoutes are the command and job API: start an allow-listed CLI command,
// follow its output, feed its interview, cancel it.
func JobRoutes(ctx *Context, deps JobDeps) []Route {
	routes, _ := jobRoutes(ctx, deps)
	return routes
}

func jobRoutes(ctx *Context, deps JobDeps) ([]Route, *JobManager) {
	jobs := NewJobManager(ctx, deps)
	if ctx.OnClose != nil {
		ctx.OnClose(func() error {
			jobs.Shutdown()
			return nil
		})
	}

	return []Route{
		{
			Method: GET,
			Path:   "/api/commands",
			Handle: func(Request) (Response, error) {
				return JSON(200, commandsBody{Commands: Catalog, Excluded: Excluded}), nil
			},
		},
		{
			Method: GET,
			Path:   "/api/jobs",
			Handle: func(Request) (Response, error) {
				return JSON(200, jobsBody{Jobs: jobs.List()}), nil
			},
		},
		{
			Method: POST,
			Path:   "/api/jobs",
			Handle: func(req Request) (Response, error) {
				v, err := jobs.Start(req.Body)
				if err != nil {
					return Response{}, err
				}
				return JSON(201, jobBody{Job: v}), nil
			},
		},
		{
			Method: GET,
			Path:   "/api/jobs/:id",
			Handle: func(req Request) (Response, error) {
				id := req.Params["id"]
				v, ok := jobs.Get(id)
				if !ok {
					return Response{}, &HttpError{Status: 404, Code: "not_found", Message: "no such job: " + id}
				}
				return JSON(200, jobBody{Job: v}), nil
			},
		},
		{
			Method: GET,
			Path:   "/api/jobs/:id/stream",
			Stream: true,
			Handle: func(req Request) (Response, error) {
				id := req.Params["id"]
				if _, ok := jobs.Get(id); !ok {
					return Response{}, &HttpError{Status: 404, Code: "not_found", Message: "no such job: " + id}
				}
				return SSE(func(stream *SSEStream) error { return jobs.Stream(id, stream) }), nil
			},
		},
		{
			Method: POST,
			Path:   "/api/jobs/:id/input",
			Handle: func(req Request) (Response, error) {
				if err := jobs.Input(req.Params["id"], req.Body); err != nil {
					return Response{}, err
				}
				return JSON(200, okBody{OK: true}), nil
			},
		},
		{
			Method: POST,
			Path:   "/api/jobs/:id/cancel",
			Handle: func(req Request) (Response, error) {
				v, err := jobs.Cancel(req.Params["id"])
				if err != nil {
					return Response{}, err
				}
				return JSON(200, jobBody{Job: v}), nil
			},
		},
	}, jobs
}

type commandsBody struct {
	Commands []CatalogCommand `json:"commands"`
	Excluded []Exclusion      `json:"excluded"`
}

type jobsBody struct {
	Jobs []JobView `json:"jobs"`
}

type jobBody struct {
	Job JobView `json:"job"`
}

type okBody struct {
	OK bool `json:"ok"`
}
