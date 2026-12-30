// Package gates runs the configured gate commands. It ports
// src/gates/gates.ts.
//
// Gates are the thing that replaces your approval. They must be cheap,
// deterministic and non-interactive: a gate that opens a pager or waits on
// stdin will hang the run until its timeout.
package gates

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/process"
	"github.com/singoesdeep/kalfa/internal/types"
)

// GateObserver is how a caller watches a gate run. Every field is optional.
//
// Gate output used to exist in exactly one form: a trimmed tail, merged
// across both streams, buried in the state file. That is enough to feed a
// retry and not enough to diagnose one. The runner hands in sinks that keep
// the full streams separately on disk, and an OnOutput for --verbose, so a
// gate that takes six minutes is visibly doing something.
type GateObserver struct {
	// OnStart is called with the exact command, immediately before it is
	// spawned.
	OnStart func(gate config.Gate)
	// OnOutput is live output, stream-tagged ("stdout" or "stderr"). Called
	// per chunk, not per line.
	OnOutput func(gate config.Gate, stream, chunk string)
	// Sinks says where to persist the untruncated streams for this gate; nil
	// for nowhere.
	Sinks func(gate config.Gate) *GateSinks
	// SaveOutput copies one of the gate's declared outputs somewhere that
	// outlives the worktree, and returns the copy's path. rel is the
	// forward-slash path relative to the worktree, src the absolute file.
	// Without it nothing is copied, but the outputs are still checked for
	// and removed from the worktree.
	SaveOutput func(gate config.Gate, rel, src string) (path string, err error)
	// ServeLog says where to persist the output of the gate's server, both
	// streams merged; nil for nowhere. Only asked for a gate with serve.
	ServeLog func(gate config.Gate) *Sink
	// OnExit is called once after the gate's command ended, before OnFinish.
	// It is not called for a gate whose command was never started.
	OnExit func(gate config.Gate, exit GateExit)
	// OnFinish receives the result, after every sink is closed.
	OnFinish func(result types.GateResult)
}

// GateExit is what is known about how a gate's command ended beyond its
// types.GateResult, which is serialised into the run state.
type GateExit struct {
	// TimedOut is whether the command was killed at the gate's timeout.
	TimedOut bool
	// PeakMemoryBytes is 0 when unknown.
	PeakMemoryBytes uint64
}

// GateSinks are a gate's two untruncated output streams.
type GateSinks struct {
	Stdout Sink
	Stderr Sink
}

// Sink is one stream's persisted copy.
type Sink struct {
	Path  string
	Write func(chunk string)
	Close func()
}

func (s *Sink) write(chunk string) {
	if s.Write != nil {
		s.Write(chunk)
	}
}

func (s *Sink) close() {
	if s.Close != nil {
		s.Close()
	}
}

type shellResult struct {
	// code is the exit code, or nil when the process has none (killed by a
	// signal).
	code      *int
	output    string
	timedOut  bool
	cancelled bool
	// peakMemory is in bytes, 0 when unknown.
	peakMemory uint64
}

// shellRun is one runShell call's shared state. mu guards everything below
// it; the chunk callback runs under mu, so the merged output and the order
// of callbacks are the same, and nothing is delivered after settling.
type shellRun struct {
	onChunk func(stream, chunk string)

	mu        sync.Mutex
	output    strings.Builder
	timedOut  bool
	cancelled bool
	settled   bool
	// signalled: the Windows fallback killed the shell itself, which Node
	// reports as a null exit code (ADR 0287).
	signalled bool
}

func (r *shellRun) take(stream, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	// After a drain-settle a survivor may still write; the caller has
	// already closed its sinks and returned, so late output is dropped.
	if r.settled || text == "" {
		return
	}
	// The merged copy is what the agent reads back on failure; interleaving
	// the two streams in arrival order is how a human would have read them
	// in a terminal, and how a compiler's error lines line up with its
	// progress lines.
	r.output.WriteString(text)
	if r.onChunk != nil {
		r.onChunk(stream, text)
	}
}

// streamWriter is one stream's io.Writer: an incremental UTF-8 decoder, so a
// multi-byte character split across two reads is not two U+FFFD (ADR 0167).
type streamWriter struct {
	run     interface{ take(stream, text string) }
	stream  string
	pending []byte
}

func (w *streamWriter) Write(p []byte) (int, error) {
	buf := append(w.pending, p...)
	cut := len(buf) - incompleteTail(buf)
	text := decodeUTF8(buf[:cut])
	w.pending = append([]byte(nil), buf[cut:]...)
	w.run.take(w.stream, text)
	return len(p), nil
}

// flush decodes what is held back at the end of the stream.
func (w *streamWriter) flush() {
	if len(w.pending) == 0 {
		return
	}
	text := decodeUTF8(w.pending)
	w.pending = nil
	w.run.take(w.stream, text)
}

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

// gateEnv is the environment of a gate's processes. extraEnv is appended
// last, so it wins over the same name earlier on.
func gateEnv(extraEnv []string) []string {
	env := append(os.Environ(),
		"CI=1",
		// Keep tools from emitting colour codes into the agent's feedback.
		"NO_COLOR=1",
		"FORCE_COLOR=0",
	)
	return append(env, extraEnv...)
}

// runShell runs command under the platform shell. ctx plays the role of the
// TypeScript AbortSignal. A non-nil error means the command could not be
// started. extraEnv is gateEnv's.
func runShell(ctx context.Context, command, cwd string, timeoutMs int, extraEnv []string, onChunk func(stream, chunk string)) (shellResult, error) {
	cmd := process.ShellCommand(command)
	cmd.Dir = cwd
	// Stdin nil is the null device: a gate that reads stdin sees its end.
	cmd.Env = gateEnv(extraEnv)
	run := &shellRun{onChunk: onChunk}
	stdout := &streamWriter{run: run, stream: "stdout"}
	stderr := &streamWriter{run: run, stream: "stderr"}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	// As in runProcess: the pipes closing is preferred, but a descendant
	// that survived the kill and still holds a pipe must not keep the gate
	// from returning, so the process's exit starts a bounded drain.
	cmd.WaitDelay = process.StdioDrain

	// In its own job object or process group, ended once the gate is over,
	// however it ends: nothing the gate left running outlives it (ADR 0311).
	group, err := process.Start(cmd)
	if err != nil {
		return shellResult{}, err
	}

	// The gate runs under a shell, so the real command is a grandchild that
	// holds the pipes: killing only the shell leaves it running and the
	// pipes open. Take the whole tree.
	kill := func() {
		process.KillTree(cmd.Process, process.KillTreeOptions{
			Descendants: true,
			Fallback:    true,
			// Held across the kill, so the settle below cannot read the exit
			// code between the kill landing and it being recorded.
			OnFallbackKill: func(kill func() bool) {
				run.mu.Lock()
				defer run.mu.Unlock()
				if run.settled {
					return
				}
				run.signalled = kill()
			},
		})
	}
	timer := time.AfterFunc(time.Duration(timeoutMs)*time.Millisecond, func() {
		run.mu.Lock()
		if run.settled {
			run.mu.Unlock()
			return
		}
		run.timedOut = true
		run.mu.Unlock()
		kill()
	})
	// Set before the kill starts: on Windows taskkill is asynchronous, and a
	// gate that exits 0 before it lands must still not count as a pass.
	onAbort := func() {
		run.mu.Lock()
		if run.settled {
			run.mu.Unlock()
			return
		}
		run.cancelled = true
		run.mu.Unlock()
		kill()
	}
	var stopAbort func() bool
	if ctx.Err() != nil {
		// Already done: AfterFunc would run onAbort on another goroutine,
		// later; the kill starts now.
		onAbort()
	} else {
		stopAbort = context.AfterFunc(ctx, onAbort)
	}

	// Wait returns once both copiers have stopped: at the pipes' end, or
	// when the drain ran out and it closed them. Either way no Write runs
	// after it, and what each decoder holds back is flushed, as Node's
	// decoder does at a stream's end (ADR 0167).
	_ = cmd.Wait()
	// Before Kill, which releases what it is read from.
	peakMemory, _ := group.PeakMemory()
	group.Kill()
	stdout.flush()
	stderr.flush()

	run.mu.Lock()
	defer run.mu.Unlock()
	run.settled = true
	timer.Stop()
	if stopAbort != nil {
		stopAbort()
	}
	// An abort that happened before settling counts, even when its callback
	// has not run yet: in the TypeScript the abort listener runs
	// synchronously inside abort() (ADR 0167).
	if ctx.Err() != nil {
		run.cancelled = true
	}
	res := shellResult{output: run.output.String(), timedOut: run.timedOut, cancelled: run.cancelled, peakMemory: peakMemory}
	// A shell the Windows fallback killed has exit code 1 in Go; Node's
	// child.kill('SIGKILL') settles with a null code (ADR 0287).
	if cmd.ProcessState != nil && !run.signalled {
		if code := cmd.ProcessState.ExitCode(); code >= 0 {
			res.code = &code
		}
	}
	return res, nil
}

// TrimOutput keeps the tail, not the head: compilers and test runners put the
// summary and the failing cases at the end, and the head is usually
// boilerplate. Lengths are in UTF-16 code units.
func TrimOutput(output string, maxChars int) string {
	text := jsstr.Trim(output)
	n := jsstr.Len(text)
	if n <= maxChars {
		return text
	}
	return fmt.Sprintf("[... %d characters trimmed ...]\n%s", n-maxChars, jsstr.SliceFrom(text, -maxChars))
}

// RunGate runs one gate in cwd. A done ctx aborts it.
func RunGate(ctx context.Context, gate config.Gate, cwd string, obs *GateObserver) types.GateResult {
	return RunGateIn(ctx, gate, cwd, obs, Lane{})
}

// RunGateIn is RunGate for a gate run by lane. A heavy gate first waits for
// the lane's Admit, when it has one (ADRs 0314, 0333), then for one of the lane's
// slots, then for a machine-wide slot (ADR 0331); each wait comes before the
// gate starts, so it is
// neither part of its timeout nor of its duration, and OnStart is called
// once the slot is held. A ctx done while waiting ends the gate as aborted
// without starting it, and without any observer callback: there was no
// command to report.
//
// A gate with serve runs against a live server (ADR 0337). It is started
// once the slot is held, and is gone when RunGateIn returns.
func RunGateIn(ctx context.Context, gate config.Gate, cwd string, obs *GateObserver, lane Lane) types.GateResult {
	if ctx == nil {
		ctx = context.Background()
	}
	if obs == nil {
		obs = &GateObserver{}
	}
	release, slotEnv, underLoad, aborted := lane.acquire(ctx, gate)
	defer release()
	if aborted != "" {
		command := gate.Run
		return types.GateResult{
			Name:     gate.Name,
			Ok:       false,
			ExitCode: -1,
			Output:   TrimOutput(fmt.Sprintf("Gate \"%s\" was aborted while it waited for %s.", gate.Name, aborted), gate.MaxOutputChars),
			Command:  &command,
		}
	}
	env := append(process.LaneEnv(lane.Parallel), slotEnv...)
	env = append(env, lane.Env...)
	var portErr error
	if gate.Serve != nil {
		port, releasePort, err := servePorts.take()
		if err != nil {
			portErr = err
		} else {
			defer releasePort()
			// From here on the gate is the one that is really run.
			gate = withPort(gate, port)
			env = append(env, fmt.Sprintf("PORT=%d", port), fmt.Sprintf("KALFA_PORT=%d", port))
		}
	}
	outputs := startOutputs(gate, cwd)
	started := time.Now()
	var sinks *GateSinks
	if obs.Sinks != nil {
		sinks = obs.Sinks(gate)
	}
	var serveSink *Sink
	var serveLogPath *string
	if gate.Serve != nil && obs.ServeLog != nil {
		if serveSink = obs.ServeLog(gate); serveSink != nil {
			path := serveSink.Path
			serveLogPath = &path
		}
	}
	if obs.OnStart != nil {
		obs.OnStart(gate)
	}

	command := gate.Run
	var stdoutPath, stderrPath *string
	if sinks != nil {
		out, errPath := sinks.Stdout.Path, sinks.Stderr.Path
		stdoutPath, stderrPath = &out, &errPath
	}
	elapsed := func() float64 { return float64(time.Since(started).Milliseconds()) }

	finish := func(result types.GateResult) types.GateResult {
		if sinks != nil {
			sinks.Stdout.close()
			sinks.Stderr.close()
		}
		if serveSink != nil {
			serveSink.close()
		}
		if obs.OnFinish != nil {
			obs.OnFinish(result)
		}
		return result
	}

	var server *gateServer
	if gate.Serve != nil {
		var failure, tail string
		if portErr != nil {
			failure = notStartedLine(portErr)
		} else {
			server, failure, tail = serveUntilReady(ctx, gate, cwd, env, serveSink)
			defer server.stop()
		}
		if failure != "" {
			server.stop()
			// The first lines go in front after trimming, so they are never cut.
			trimmed := TrimOutput(tail, gate.MaxOutputChars)
			result := types.GateResult{
				Name:             gate.Name,
				Ok:               false,
				ExitCode:         -1,
				Output:           failure,
				DurationMs:       elapsed(),
				StartedUnderLoad: underLoadPtr(underLoad),
				Command:          &command,
				StdoutPath:       stdoutPath,
				StderrPath:       stderrPath,
				ServeLogPath:     serveLogPath,
				Truncated:        truncatedPtr(trimmed, tail),
			}
			if trimmed != "" {
				result.Output += "\n" + trimmed
			}
			return finish(result)
		}
	}

	res, err := runShell(ctx, gate.Run, cwd, gate.TimeoutMs, env, func(stream, chunk string) {
		if sinks != nil {
			if stream == "stdout" {
				sinks.Stdout.write(chunk)
			} else {
				sinks.Stderr.write(chunk)
			}
		}
		if obs.OnOutput != nil {
			obs.OnOutput(gate, stream, chunk)
		}
	})
	// Before the outputs are collected and the server's sink is closed.
	server.stop()
	if err != nil {
		// TODO(port): Go's start error text, not Node's (ADR 0168).
		return finish(types.GateResult{
			Name:             gate.Name,
			Ok:               false,
			ExitCode:         -1,
			Output:           fmt.Sprintf("Gate \"%s\" could not be started: %s", gate.Name, err.Error()),
			DurationMs:       elapsed(),
			StartedUnderLoad: underLoadPtr(underLoad),
			Command:          &command,
			StdoutPath:       stdoutPath,
			StderrPath:       stderrPath,
			ServeLogPath:     serveLogPath,
		})
	}

	if obs.OnExit != nil {
		obs.OnExit(gate, GateExit{TimedOut: res.timedOut, PeakMemoryBytes: res.peakMemory})
	}

	output := res.output
	if res.timedOut {
		output = fmt.Sprintf("Gate \"%s\" timed out after %dms.\n%s", gate.Name, gate.TimeoutMs, res.output)
	} else if res.cancelled {
		output = abortedLine(gate) + "\n" + res.output
	}
	trimmed := TrimOutput(output, gate.MaxOutputChars)
	exitCode := -1
	if res.code != nil {
		exitCode = *res.code
	}
	result := types.GateResult{
		Name:             gate.Name,
		Ok:               res.code != nil && *res.code == 0 && !res.timedOut && !res.cancelled,
		StartedUnderLoad: underLoadPtr(underLoad),
		ExitCode:         exitCode,
		Output:           trimmed,
		DurationMs:       elapsed(),
		Command:          &command,
		StdoutPath:       stdoutPath,
		StderrPath:       stderrPath,
		ServeLogPath:     serveLogPath,
		Truncated:        truncatedPtr(trimmed, output),
	}
	// The command's processes are gone (runShell), and OnFinish and
	// RunGatesIn have yet to read the result.
	outputs.collect(obs.SaveOutput, &result)
	return finish(result)
}

// truncatedPtr is GateResult.Truncated for output trimmed to trimmed.
//
// TODO(port): the trimmed text includes the marker, so a trim shorter than
// the marker leaves truncated unset (ADR 0168).
func truncatedPtr(trimmed, output string) *bool {
	if jsstr.Len(trimmed) >= jsstr.Len(jsstr.Trim(output)) {
		return nil
	}
	truncated := true
	return &truncated
}

// underLoadPtr is GateResult.StartedUnderLoad for a reason, nil for "".
func underLoadPtr(reason string) *string {
	if reason == "" {
		return nil
	}
	return &reason
}

// RunGates runs gates in declaration order, stopping at the first required
// failure. A type error makes the test output noise, and the agent is better
// served by one real error than by a cascade.
func RunGates(ctx context.Context, gates []config.Gate, cwd string, obs *GateObserver) []types.GateResult {
	return RunGatesIn(ctx, gates, cwd, obs, Lane{})
}

// RunGatesIn is RunGates for gates run by lane: each heavy gate takes a slot
// for as long as it runs (RunGateIn), and gives it back before the next.
func RunGatesIn(ctx context.Context, gates []config.Gate, cwd string, obs *GateObserver, lane Lane) []types.GateResult {
	results := []types.GateResult{}
	halted := false
	for _, gate := range gates {
		if halted {
			skipped := true
			command := gate.Run
			results = append(results, types.GateResult{
				Name:       gate.Name,
				Ok:         false,
				ExitCode:   -1,
				Output:     "",
				DurationMs: 0,
				Skipped:    &skipped,
				Command:    &command,
			})
			continue
		}
		result := RunGateIn(ctx, gate, cwd, obs, lane)
		results = append(results, result)
		if !result.Ok && gate.Required {
			halted = true
		}
	}
	return results
}

// BlockingFailures is the gates that failed and are allowed to force a
// retry. A result whose gate is not in gates counts as required.
func BlockingFailures(results []types.GateResult, gates []config.Gate) []types.GateResult {
	required := make(map[string]bool, len(gates))
	for _, g := range gates {
		required[g.Name] = g.Required
	}
	out := []types.GateResult{}
	for _, r := range results {
		if r.Ok || (r.Skipped != nil && *r.Skipped) {
			continue
		}
		if req, known := required[r.Name]; known && !req {
			continue
		}
		out = append(out, r)
	}
	return out
}

// GatesForTask selects the gates a task asked for, preserving config order.
// nil names selects all of them.
func GatesForTask(all []config.Gate, names []string) []config.Gate {
	if names == nil {
		return all
	}
	wanted := make(map[string]bool, len(names))
	for _, n := range names {
		wanted[n] = true
	}
	out := []config.Gate{}
	for _, g := range all {
		if wanted[g.Name] {
			out = append(out, g)
		}
	}
	return out
}
