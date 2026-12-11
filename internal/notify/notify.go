// Package notify is how the operator finds out the run needs them. It ports
// src/cli/notify.ts (ADR 0218).
//
// Kalfa deliberately owns no integrations. There is no Slack client here, no
// SMTP, no desktop toast — one shell command, a JSON payload on stdin, and
// KALFA_* in the environment for the one-liner case. That is enough to build
// any of those in three lines, and it keeps Kalfa out of the business of
// maintaining them.
//
// The hook makes no API calls and cannot change the run's outcome: it fires
// after the last commit, its failure is reported and never propagated, and it
// is killed if it hangs. A notification that could break a finished run would
// be worse than no notification.
package notify

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/process"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// Env is what the hook sees in its KALFA_* variables: the fields of the
// TypeScript payload that notify reads. Zero values stand for the
// TypeScript's missing fields: an empty string, or 0.
type Env struct {
	// Event is payload.event: 'completed', 'blocked', 'failed', 'auto_end'
	// or 'queue_end'.
	Event    string
	RunID    string
	Branch   string
	RunDir   string
	Worktree string
	// Done, Blocked and Skipped are payload.counts.
	Done    int
	Blocked int
	Skipped int
	CostUsd float64
}

// Notify fires the hook, if one is configured and env.Event is one it asked
// for. body is the exact text of JSON.stringify(payload, null, 2) for the
// caller's payload, written to the hook's stdin unchanged.
//
// It returns when the command exits, is killed on timeout, or fails to
// start. The returned string is a warning worth printing; "" means the hook
// either did not apply or worked.
func Notify(cfg config.Notify, env Env, body string, cwd string) string {
	if cfg.Command == nil || *cfg.Command == "" {
		return ""
	}
	// The end of an autopilot chain or a queue always fires: it is the one
	// moment an unattended night is over, whatever `on` lists for single runs.
	if env.Event != "auto_end" && env.Event != "queue_end" && !slices.Contains(cfg.On, env.Event) {
		return ""
	}

	cmd := process.ShellCommand(*cfg.Command)
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(),
		// The one-liner case: `notify-send "kalfa $KALFA_EVENT"`.
		"KALFA_EVENT="+env.Event,
		"KALFA_RUN_ID="+env.RunID,
		"KALFA_BRANCH="+env.Branch,
		"KALFA_DONE="+strconv.Itoa(env.Done),
		"KALFA_BLOCKED="+strconv.Itoa(env.Blocked),
		"KALFA_SKIPPED="+strconv.Itoa(env.Skipped),
		"KALFA_COST_USD="+validation.FormatNumber(env.CostUsd),
		"KALFA_RUN_DIR="+env.RunDir,
		"KALFA_WORKTREE="+env.Worktree,
	)
	// Stdout nil is the null device: Node's 'ignore'.
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	// A descendant that survived the kill and still holds stderr must not
	// keep Notify from returning (ADR 0219).
	// TODO(port): ADR 0219 — the TypeScript waits for stderr to close until
	// the timeout; this drain returns two seconds after the shell exits.
	cmd.WaitDelay = process.StdioDrain
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return startFailure(cmd, err)
	}
	if err := cmd.Start(); err != nil {
		return startFailure(cmd, err)
	}

	go func() {
		// A hook that never reads stdin is a perfectly reasonable hook: write
		// errors are ignored, and Wait closes the pipe once the hook exits.
		_, _ = stdin.Write([]byte(body))
		_ = stdin.Close()
	}()

	var mu sync.Mutex
	settled, timedOut := false, false
	timer := time.AfterFunc(time.Duration(cfg.TimeoutMs)*time.Millisecond, func() {
		mu.Lock()
		if settled {
			mu.Unlock()
			return
		}
		timedOut = true
		mu.Unlock()
		// The hook runs under a shell, so the real command is a grandchild
		// that holds stderr: killing only the shell leaves it running and
		// Wait waiting on the pipe. Take the whole tree (ADR 0219).
		process.KillTree(cmd.Process, process.KillTreeOptions{Descendants: true, Fallback: true})
	})

	waitErr := cmd.Wait()

	mu.Lock()
	settled = true
	timer.Stop()
	late := timedOut
	mu.Unlock()

	if late {
		return "notify command timed out after " + strconv.Itoa(cfg.TimeoutMs) + "ms"
	}
	var exitErr *exec.ExitError
	// TODO(port): ADR 0219 — a drained stderr counts as a normal exit.
	if waitErr != nil && !errors.As(waitErr, &exitErr) && !errors.Is(waitErr, exec.ErrWaitDelay) {
		// TODO(port): Go's error text, not Node's (ADR 0218).
		return "notify command failed: " + waitErr.Error()
	}
	code := cmd.ProcessState.ExitCode()
	if code == 0 {
		return ""
	}
	// Node's close code is null for a process ended by a signal.
	codeText := "null"
	if code > 0 {
		codeText = strconv.Itoa(code)
	}
	// Decoded once, at the end: a multi-byte character split across reads
	// must not become U+FFFD.
	text := jsstr.Slice(jsstr.Trim(decodeUTF8(stderr.Bytes())), 0, 400)
	return "notify command exited " + codeText + ": " + text
}

// startFailure is the warning for a hook that did not start, as Node
// reports it (ADR 0285). Node defers ENOENT, EACCES, EAGAIN, EMFILE and
// ENFILE to the 'error' event: "notify command failed: spawn <shell>
// <CODE>", the shell being what ShellCommand was given (%ComSpec% or
// /bin/sh). It throws every other libuv error from spawn, without the
// file: "notify command could not be started: spawn <CODE>".
func startFailure(cmd *exec.Cmd, err error) string {
	code, deferred, ok := nodeSpawnCode(err)
	if !ok {
		// TODO(port): Go's error text, not Node's (ADR 0285) — e.g. a NUL
		// byte, which Node rejects in argument validation.
		return "notify command could not be started: " + err.Error()
	}
	if deferred {
		return "notify command failed: spawn " + cmd.Args[0] + " " + code
	}
	return "notify command could not be started: spawn " + code
}

// The decoder below is the one internal/gates uses (ADR 0167), copied as
// internal/agents copies it: Node's utf8 decoder replaces each maximal
// invalid subpart with one U+FFFD, where Go's string conversion keeps the
// bytes.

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
