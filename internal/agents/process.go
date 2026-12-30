package agents

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/process"
)

// RunOptions are runProcess's options. The TypeScript AbortSignal is the ctx
// argument of RunProcess.
type RunOptions struct {
	Cwd     string
	Timeout time.Duration
	// Called per complete stdout line, for vendors that stream JSONL.
	OnLine   func(line string)
	OnSpawn  func(SpawnInfo)
	OnOutput func(stream, chunk string)
	// Env is added to Kalfa's own environment for the child; a later entry
	// for a name wins. Nil inherits the environment unchanged.
	Env []string
}

// SpawnResult is what runProcess resolves with.
type SpawnResult struct {
	Stdout string
	Stderr string
	// Exit code; nil when the process was killed by a signal.
	Code        *int
	TimedOut    bool
	CommandLine string
	Pid         int
	// "" when the child produced no output.
	LastOutputAt string
}

// errMultiLine is the TypeScript's refusal, byte for byte.
var errMultiLine = errors.New("refusing to pass a multi-line argument through cmd.exe — use a file")

// procRun is the state one RunProcess call shares with its stream writers,
// its timer and its abort callback.
type procRun struct {
	mu           sync.Mutex
	stdout       strings.Builder
	stderr       strings.Builder
	pending      string
	timedOut     bool
	settled      bool
	lastOutputAt string
	opts         *RunOptions
}

// take records one decoded chunk. Node emits no data event for an empty
// chunk, so neither does this.
func (r *procRun) take(stream, text string) {
	if text == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.settled {
		return
	}
	if stream == "stdout" {
		r.stdout.WriteString(text)
	} else {
		r.stderr.WriteString(text)
	}
	r.lastOutputAt = jsstr.ISOString(time.Now())
	if r.opts.OnOutput != nil {
		r.opts.OnOutput(stream, text)
	}
	if stream != "stdout" || r.opts.OnLine == nil {
		return
	}
	r.pending += text
	lines := strings.Split(r.pending, "\n")
	r.pending = lines[len(lines)-1]
	for _, line := range lines[:len(lines)-1] {
		if jsstr.Trim(line) != "" {
			r.opts.OnLine(line)
		}
	}
}

// procWriter is one stream's io.Writer: an incremental UTF-8 decoder, so a
// multi-byte character split across two reads is not two U+FFFD (ADR 0178).
type procWriter struct {
	run     *procRun
	stream  string
	pending []byte
}

func (w *procWriter) Write(p []byte) (int, error) {
	buf := append(w.pending, p...)
	cut := len(buf) - incompleteTail(buf)
	text := decodeUTF8(buf[:cut])
	w.pending = append([]byte(nil), buf[cut:]...)
	w.run.take(w.stream, text)
	return len(p), nil
}

// flush decodes what is held back at the end of the stream.
func (w *procWriter) flush() {
	if len(w.pending) == 0 {
		return
	}
	text := decodeUTF8(w.pending)
	w.pending = nil
	w.run.take(w.stream, text)
}

// RunProcess is runProcess: spawn command with args, write input to its
// stdin and close it, and collect its output, with a hard timeout. Cancelling
// ctx kills the process tree. A non-nil error means the process was refused
// or could not be started.
//
// Windows needs a shell, because `claude` and `codex` are .cmd shims that
// cannot be executed directly; the command line is built here, every part
// quoted with QuoteForCmd, so the quoting is under Kalfa's control. On POSIX
// command and args are executed directly, without a shell.
func RunProcess(ctx context.Context, command string, args []string, input string, opts RunOptions) (SpawnResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	isWindows := runtime.GOOS == "windows"
	// cmd.exe ends the command at a line break, silently: everything after
	// it never reaches the program. Multi-line content goes in a file.
	if isWindows {
		for _, arg := range args {
			if strings.ContainsAny(arg, "\r\n") {
				return SpawnResult{}, errMultiLine
			}
		}
	}
	// The command is quoted like every argument: an absolute path under
	// "C:\Program Files\" is otherwise split at the space by cmd.exe.
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, QuoteForCmd(command))
	for _, arg := range args {
		parts = append(parts, QuoteForCmd(arg))
	}
	commandLine := strings.Join(parts, " ")

	var cmd *exec.Cmd
	if isWindows {
		cmd = process.ShellCommand(commandLine)
	} else {
		cmd = exec.Command(command, args...)
	}
	cmd.Stdin = strings.NewReader(input)
	// TODO(port): ADR 0178. A listener added to an already-aborted signal
	// never fires, and runProcess does not check signal.aborted (runShell
	// in src/gates does): a context already done when the process starts
	// does not kill it, and the process runs to its end or its timeout.
	return runCmd(ctx, cmd, commandLine, opts, process.KillTreeOptions{}, false)
}

// runCmd is the part of RunProcess every command shares: start cmd in its
// own group, collect its output, and end its process tree, with killOpts, on
// the timeout or when ctx is cancelled. commandLine is what is reported.
// killIfDone says whether a ctx already done when the command has started
// kills it too.
func runCmd(ctx context.Context, cmd *exec.Cmd, commandLine string, opts RunOptions, killOpts process.KillTreeOptions, killIfDone bool) (SpawnResult, error) {
	cmd.Dir = opts.Cwd
	if len(opts.Env) > 0 {
		cmd.Env = append(os.Environ(), opts.Env...)
	}
	run := &procRun{opts: &opts}
	stdout := &procWriter{run: run, stream: "stdout"}
	stderr := &procWriter{run: run, stream: "stderr"}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	// `close` is the preferred settle, but a grandchild that inherited the
	// pipes keeps them open after the child is gone, so the child's exit
	// starts a bounded drain (ADR 0178).
	cmd.WaitDelay = process.StdioDrain

	// In its own job object or process group, ended once the run is over,
	// however it ends: nothing the CLI left running outlives it (ADR 0311).
	group, startErr := process.Start(cmd)
	pid := 0
	if startErr == nil {
		pid = cmd.Process.Pid
	}
	// Node calls onSpawn right after spawn(), before a spawn error arrives.
	if opts.OnSpawn != nil {
		opts.OnSpawn(SpawnInfo{CommandLine: commandLine, Pid: pid})
	}
	if startErr != nil {
		return SpawnResult{}, startErr
	}

	kill := func() { process.KillTree(cmd.Process, killOpts) }
	timer := time.AfterFunc(opts.Timeout, func() {
		run.mu.Lock()
		if run.settled {
			run.mu.Unlock()
			return
		}
		run.timedOut = true
		run.mu.Unlock()
		kill()
	})
	stopAbort := func() bool { return false }
	if killIfDone || ctx.Err() == nil {
		stopAbort = context.AfterFunc(ctx, func() {
			run.mu.Lock()
			settled := run.settled
			run.mu.Unlock()
			if !settled {
				kill()
			}
		})
	}

	// Wait returns at the pipes' end, or once the drain after the child's
	// exit ran out and it closed them. No Write runs after it.
	_ = cmd.Wait()
	group.Kill()
	stdout.flush()
	stderr.flush()

	run.mu.Lock()
	defer run.mu.Unlock()
	run.settled = true
	timer.Stop()
	stopAbort()
	// A vendor that never terminates its last line would otherwise have it
	// dropped, taking the result object with it.
	if opts.OnLine != nil && jsstr.Trim(run.pending) != "" {
		opts.OnLine(run.pending)
	}
	res := SpawnResult{
		Stdout:       run.stdout.String(),
		Stderr:       run.stderr.String(),
		TimedOut:     run.timedOut,
		CommandLine:  commandLine,
		Pid:          pid,
		LastOutputAt: run.lastOutputAt,
	}
	if cmd.ProcessState != nil {
		if code := cmd.ProcessState.ExitCode(); code >= 0 {
			res.Code = &code
		}
	}
	return res, nil
}

// The decoder below is the one internal/gates uses (ADR 0167), copied: the
// gates copy is unexported, and both packages port Node's setEncoding('utf8').

// seqLen is the length of the UTF-8 sequence lead byte b starts, or 0 when
// b cannot start one.
func seqLen(b byte) int {
	switch {
	case b < 0x80:
		return 1
	case b >= 0xC2 && b <= 0xDF:
		return 2
	case b >= 0xE0 && b <= 0xEF:
		return 3
	case b >= 0xF0 && b <= 0xF4:
		return 4
	}
	return 0
}

// validContinuation reports whether b may follow lead at position i (1-based)
// of a well-formed sequence.
func validContinuation(lead, b byte, i int) bool {
	lo, hi := byte(0x80), byte(0xBF)
	if i == 1 {
		switch lead {
		case 0xE0:
			lo = 0xA0
		case 0xED:
			hi = 0x9F
		case 0xF0:
			lo = 0x90
		case 0xF4:
			hi = 0x8F
		}
	}
	return b >= lo && b <= hi
}

// prefixLen is how many bytes at the start of b are a valid prefix of one
// well-formed sequence (at most its full length).
func prefixLen(b []byte) int {
	n := seqLen(b[0])
	if n == 0 {
		return 0
	}
	i := 1
	for i < n && i < len(b) && validContinuation(b[0], b[i], i) {
		i++
	}
	return i
}

// incompleteTail is the length of a valid but unfinished sequence at the end
// of b, which is held back for the next write.
func incompleteTail(b []byte) int {
	for k := 1; k <= 3 && k <= len(b); k++ {
		start := len(b) - k
		n := seqLen(b[start])
		if n == 0 {
			continue
		}
		if n > k && prefixLen(b[start:]) == k {
			return k
		}
		return 0
	}
	return 0
}

// decodeUTF8 decodes b, replacing each maximal invalid subpart with one
// U+FFFD, as V8 and the WHATWG decoder do.
func decodeUTF8(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	out := make([]byte, 0, len(b)+8)
	for len(b) > 0 {
		r, size := utf8.DecodeRune(b)
		if r != utf8.RuneError || size > 1 {
			out = append(out, b[:size]...)
			b = b[size:]
			continue
		}
		skip := prefixLen(b)
		if skip == 0 {
			skip = 1
		}
		out = utf8.AppendRune(out, utf8.RuneError)
		b = b[skip:]
	}
	return string(out)
}
