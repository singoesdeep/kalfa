package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/singoesdeep/kalfa/internal/board"
	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// This file ports src/cli/watch.ts: following a run that is happening
// somewhere else.
//
// `kalfa status` answers "where is it now?" once. It does not answer the
// other half of the unattended bargain — "how will I know when it needs me?"
// — and an operator away from the terminal was left polling by hand, unable
// to tell a run that was working from one that had blocked an hour ago.
//
// This watches `.kalfa/journal.jsonl`, the same append-only stream the run
// writes as it goes, and exits when the run reaches a terminal state. It
// makes no API calls and spends nothing: it reads local files and sleeps.
//
// Exit codes, which are the point of it — a script can branch on these:
//
//	0  the run finished and every task is done
//	2  the run finished with blocked or skipped tasks
//	3  the run stopped without finishing (killed, crashed, machine rebooted)
//	1  there was nothing to watch

// watchExit is WATCH_EXIT.
var watchExit = struct {
	Clean, NothingToWatch, NeedsYou, Died int
}{Clean: 0, NothingToWatch: 1, NeedsYou: 2, Died: 3}

// watchOptions are the options of watchRun (WatchOptions).
type watchOptions struct {
	Cwd string
	// Plan is the plan the final board is drawn from; nil for none.
	Plan *plan.Plan
	// JSON emits the raw journal events instead of prose.
	JSON bool
	// TTY: a TTY gets the board redrawn; a pipe gets one line per transition.
	TTY bool
	// PollMs is 1000 when 0.
	PollMs int
	// Write is where everything goes; required.
	Write func(text string)
	// Ctx stands for the AbortSignal: once it is done, the watch ends with
	// nothingToWatch at the top of its next tick. nil never ends.
	Ctx context.Context
	// Sleep is the injection seam for tests; nil sleeps for real, waking
	// early when Ctx is done.
	Sleep func(ctx context.Context, ms int)
	// StateDir is ".kalfa" when empty.
	StateDir string
	// IsAlive is the injection seam for tests: is this pid running? The
	// real check when nil.
	IsAlive func(pid int) bool
}

// realSleep waits ms milliseconds, or until ctx is done.
func realSleep(ctx context.Context, ms int) {
	timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
}

// watchEvent is one journal line that parsed as JSON: Value in the
// TypeScript's JSON.parse shape (map[string]any for an object, float64 for
// a number), and Text, JSON.stringify of it, for --json.
type watchEvent struct {
	Value any
	Text  string
}

func (e watchEvent) object() map[string]any {
	m, _ := e.Value.(map[string]any)
	return m
}

// field is event[name] and whether event has it; false for a non-object.
func (e watchEvent) field(name string) (any, bool) {
	m := e.object()
	if m == nil {
		return nil, false
	}
	v, ok := m[name]
	return v, ok
}

// watchRun is watchRun: it follows the run until it ends and returns the
// exit code. An error is where the TypeScript throws past watchRun (ADR
// 0255); everything else, the "nothing to watch" messages included, is
// written through opts.Write.
func watchRun(opts watchOptions) (code int, err error) {
	// journal.Describe panics where describe() throws (ADR 0196); the
	// TypeScript lets that escape watchRun, so it is an error here.
	defer func() {
		if r := recover(); r != nil {
			message, ok := r.(string)
			if !ok || !strings.HasPrefix(message, "TypeError: ") {
				panic(r)
			}
			code, err = 1, errors.New(strings.TrimPrefix(message, "TypeError: "))
		}
	}()

	write := opts.Write
	ctx := opts.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	sleep := opts.Sleep
	if sleep == nil {
		sleep = realSleep
	}
	pollMs := opts.PollMs
	if pollMs == 0 {
		pollMs = 1000
	}
	stateDir := opts.StateDir
	if stateDir == "" {
		stateDir = state.StateDir
	}
	isAlive := opts.IsAlive
	if isAlive == nil {
		isAlive = state.IsProcessAlive
	}

	initial, err := state.ReadRunRecord(opts.Cwd, stateDir)
	if err != nil {
		var stateErr *state.StateError
		if !errors.As(err, &stateErr) {
			return 1, err
		}
		write("kalfa: " + stateErr.Message + "\n  " + state.RemedyFor(stateErr.Problem) + "\n")
		return watchExit.NothingToWatch, nil
	}
	if initial == nil {
		write("kalfa: no run state found — nothing has been run in this repository yet\n")
		return watchExit.NothingToWatch, nil
	}

	runID := initial.RunID
	chains, err := state.ReadChains(opts.Cwd, stateDir)
	if err != nil {
		return 1, err
	}
	var chain *state.ChainState
	for i := range chains {
		for _, round := range chains[i].Runs {
			if round.RunID == runID {
				chain = &chains[i]
				break
			}
		}
		if chain != nil {
			break
		}
	}
	chainRuns := jsSet{}
	if chain != nil {
		for _, round := range chain.Runs {
			chainRuns.add(round.RunID, true)
		}
	}
	// The queue this chain runs a goal (or the initial plan) for, if any:
	// its queue_* events belong to what is being watched.
	queueID := ""
	if chain != nil {
		queueID = queueOf(opts.Cwd, chain.ChainID)
	}
	var autoEnd any
	matches := func(event watchEvent) (bool, error) {
		if queueID != "" {
			queue, err := jsStartsWith(event, "type", "queue_")
			if err != nil {
				return false, err
			}
			if queue {
				if id, ok := event.field("queueId"); ok && id == queueID {
					return true, nil
				}
			}
		}
		if event.Value == nil {
			// `event.runId` and `event.chainId` of null.
			// TODO(port): a null journal line throws in the TypeScript (ADR 0255).
			if chain == nil {
				return false, errors.New("Cannot read properties of null (reading 'runId')")
			}
			return false, errors.New("Cannot read properties of null (reading 'chainId')")
		}
		if chain == nil {
			id, ok := event.field("runId")
			return ok && id == runID, nil
		}
		if id, ok := event.field("chainId"); ok && id == chain.ChainID {
			if typ, _ := event.field("type"); typ == "auto_round" {
				id, ok := event.field("runId")
				chainRuns.add(id, ok)
			}
			if typ, _ := event.field("type"); typ == "auto_end" {
				autoEnd, _ = event.field("reason")
			}
			return true, nil
		}
		id, ok := event.field("runId")
		return chainRuns.has(id, ok), nil
	}
	journalPath := filepath.Join(opts.Cwd, stateDir, "journal.jsonl")
	reader := newJournalTail(journalPath)
	printer := &transitionPrinter{write: write, json: opts.JSON, runID: runID}

	// Catch up first. Starting from the end would be wrong: the whole reason
	// to attach to a running build is to find out where it got to, and half
	// of that answer is already in the file.
	events, err := reader.read()
	if err != nil {
		return 1, err
	}
	for _, event := range events {
		ok, err := matches(event)
		if err != nil {
			return 1, err
		}
		if ok {
			printer.catchUp(event)
		}
	}
	if err := printer.endCatchUp(initial); err != nil {
		return 1, err
	}

	for {
		if ctx.Err() != nil {
			return watchExit.NothingToWatch, nil
		}

		chainLive := false
		if chain != nil {
			lock := state.ReadLock(opts.Cwd, stateDir)
			if lock != nil && lock.Command == "kalfa auto" && !chainRuns.has(lock.RunID, true) {
				latest, err := state.ReadChains(opts.Cwd, stateDir)
				if err != nil {
					return 1, err
				}
				for _, candidate := range latest {
					if candidate.ChainID == chain.ChainID {
						for _, round := range candidate.Runs {
							chainRuns.add(round.RunID, true)
						}
						break
					}
				}
			}
			chainLive = lock != nil && chainRuns.has(lock.RunID, true) && isAlive(lock.Pid)
		}

		// The owner appends auto_end before releasing its lock. Read after
		// the liveness check so a final event cannot be overtaken by the
		// lock release.
		events, err := reader.read()
		if err != nil {
			return 1, err
		}
		for _, event := range events {
			ok, err := matches(event)
			if err != nil {
				return 1, err
			}
			if ok {
				if err := printer.live(event); err != nil {
					return 1, err
				}
			}
		}

		if chain != nil {
			if jsTruthy(autoEnd) && autoEnd != "interrupted" {
				switch autoEnd {
				case "converged", "max_rounds", "cost", "stalled":
					return watchExit.Clean, nil
				}
				return watchExit.NeedsYou, nil
			}
			if !chainLive {
				if !opts.JSON {
					write("autopilot " + chain.ChainID + " is no longer running. Resume with: kalfa auto --resume\n")
				}
				return watchExit.Died, nil
			}
			sleep(ctx, pollMs)
			continue
		}

		// The run owns this file and is rewriting it underneath us. A read
		// that comes back unreadable here is the watcher's problem to
		// survive, not to report: fall back to the last good record and look
		// again next tick.
		record := initial
		latest, err := state.ReadRunRecord(opts.Cwd, stateDir)
		if err != nil {
			var stateErr *state.StateError
			if !errors.As(err, &stateErr) {
				return 1, err
			}
		} else if latest != nil {
			record = latest
		}
		if printer.sawRunEnd || truthy(record.FinishedAt) {
			return report(write, opts, record), nil
		}
		// A run that is neither finished nor holding its lock is gone:
		// killed, crashed, or the machine rebooted under it. Waiting forever
		// for an event that will never arrive is the one failure mode a
		// watcher must not have.
		if !state.IsRunLive(opts.Cwd, runID, state.LiveOptions{StateDir: stateDir, IsAlive: opts.IsAlive}) {
			write("\nrun " + runID + " is no longer running and never finished.\n")
			write("resume it with: kalfa run --run-id " + runID + "\n")
			return watchExit.Died, nil
		}

		sleep(ctx, pollMs)
	}
}

// report is report(): the end-of-watch summary and the exit code.
func report(write func(string), opts watchOptions, record *state.RunRecord) int {
	counts := map[state.TaskStatus]int{}
	cost := 0.0
	for _, task := range record.Tasks.Values() {
		counts[task.Status]++
		cost += task.CostUsd
	}

	if opts.Plan != nil && !opts.JSON {
		write("\n" + board.RenderBoardPlain(*opts.Plan, record, board.PlainOptions{}) + "\n")
	}
	if !opts.JSON {
		write("\nrun " + record.RunID + " finished — " + strconv.Itoa(counts[state.TaskDone]) + " done, " +
			strconv.Itoa(counts[state.TaskBlocked]) + " blocked, " + strconv.Itoa(counts[state.TaskSkipped]) +
			" skipped  ·  " + board.CostLabel(cost, record, nil) + "\n")
		if truthy(record.StoppedEarly) {
			write("stopped early: " + *record.StoppedEarly + "\n")
		}
		if truthy(record.Worktree) {
			branch := "?"
			if record.Branch != nil {
				branch = *record.Branch
			}
			write("worktree " + *record.Worktree + "  branch " + branch + "\n")
		}
		if counts[state.TaskBlocked]+counts[state.TaskSkipped] > 0 {
			where := "BLOCKED.md"
			if truthy(record.Worktree) {
				where = "BLOCKED.md in the worktree"
			}
			write("read " + where + " for what needs you\n")
		}
		// Still `running` once the run has ended: interrupted in a parallel lane.
		if counts[state.TaskRunning] > 0 {
			write(strconv.Itoa(counts[state.TaskRunning]) +
				" task(s) were interrupted mid-task — resume with: kalfa run --run-id " + record.RunID + "\n")
		}
	}

	if counts[state.TaskBlocked]+counts[state.TaskSkipped]+counts[state.TaskRunning] > 0 {
		return watchExit.NeedsYou
	}
	return watchExit.Clean
}

// journalCheckpointBytes is JOURNAL_CHECKPOINT_BYTES: how many of the bytes
// last consumed a read checks again before it trusts its offset (ADR 0094):
// enough to cover the end of the last line read, which carries its own
// timestamp.
const journalCheckpointBytes = 256

// journalTailRead is JournalTailRead.
type journalTailRead struct {
	// Entries is each complete line that parsed as JSON, in order. Not
	// validated beyond that.
	Entries []watchEvent
	// Malformed counts complete, non-blank lines that were not JSON. An
	// unfinished last line is not counted: it is held back.
	Malformed int
	// Reset is true when the file had shrunk since the previous read, so
	// this read started again from byte zero.
	Reset bool
}

// journalTail is JournalTail: read whatever has been appended since last
// time.
//
// By byte offset rather than by watching the file: fs.watch semantics differ
// enough across platforms and network filesystems that a missed notification
// would silently stall the watcher, and the file is append-only, so an
// offset is both correct and cheap. A file that shrank was rotated or
// replaced, and is re-read from the start. So is one whose last consumed
// bytes changed: it was rewritten in place, to the same size or larger (ADR
// 0094).
//
// The unfinished last line is held back as bytes, not text, so a read that
// ends inside a multibyte character does not decode half of it.
type journalTail struct {
	path    string
	offset  int64
	partial []byte
	// checkpoint is the last bytes before offset, at most
	// journalCheckpointBytes of them.
	checkpoint   []byte
	resetPending bool
}

func newJournalTail(path string) *journalTail {
	return &journalTail{path: path}
}

// read is read(): the entries of readDetailed.
func (t *journalTail) read() ([]watchEvent, error) {
	out, err := t.readDetailed()
	return out.Entries, err
}

// readDetailed is read, also saying what it skipped and whether it started
// over. A reset is reported even when the shrunken file holds nothing new
// yet. An error is where the TypeScript throws: an open that fails other
// than for a missing file, or a read that fails.
func (t *journalTail) readDetailed() (journalTailRead, error) {
	out := journalTailRead{Entries: []watchEvent{}}
	info, err := os.Stat(t.path)
	if err != nil {
		// existsSync false, or statSync throwing: nothing to read.
		return out, nil
	}
	size := info.Size()
	// Keep an observed shrink across failed polls, even if the file grows
	// past the old offset before it can be read again.
	if size < t.offset {
		t.resetPending = true
	}
	if size == t.offset && len(t.checkpoint) == 0 && !t.resetPending {
		return out, nil
	}

	f, err := os.Open(t.path)
	if err != nil {
		// Gone between the stat and the open: nothing to read this time.
		if errors.Is(err, fs.ErrNotExist) {
			return out, nil
		}
		return out, err
	}
	offset, partial, checkpoint, chunk, done, err := func() (int64, []byte, []byte, []byte, bool, error) {
		defer f.Close()
		// The bytes already consumed must still be there: a file rewritten
		// in place to the same size or larger shows no shrink to notice.
		if !t.resetPending && len(t.checkpoint) > 0 {
			seen := make([]byte, len(t.checkpoint))
			n, err := readAt(f, seen, t.offset-int64(len(seen)))
			if err != nil {
				return 0, nil, nil, nil, false, err
			}
			if n != len(seen) || !bytes.Equal(seen, t.checkpoint) {
				t.resetPending = true
			}
		}
		out.Reset = t.resetPending
		offset, partial, checkpoint := t.offset, t.partial, t.checkpoint
		if out.Reset {
			offset, partial, checkpoint = 0, nil, nil
		}
		if size == offset && !out.Reset {
			return 0, nil, nil, nil, true, nil
		}
		length := size - offset
		if length < 0 {
			length = 0
		}
		chunk := make([]byte, length)
		n := 0
		if length > 0 {
			var err error
			n, err = readAt(f, chunk, offset)
			if err != nil {
				return 0, nil, nil, nil, false, err
			}
		}
		return offset + int64(n), partial, checkpoint, chunk[:n], false, nil
	}()
	if err != nil || done {
		return out, err
	}

	pending := append(append([]byte{}, partial...), chunk...)
	// A run appending as we read leaves the last line half-written; hold it
	// back rather than dropping the event it will become. A newline byte
	// never occurs inside a multibyte UTF-8 character, so this cut is safe.
	end := bytes.LastIndexByte(pending, '\n') + 1
	for _, line := range strings.Split(decodeUTF8(pending[:end]), "\n") {
		if jsstr.Trim(line) == "" {
			continue
		}
		event, ok := parseJournalLine(line)
		if !ok {
			out.Malformed++
			continue
		}
		out.Entries = append(out.Entries, event)
	}
	consumed := append(append([]byte{}, checkpoint...), chunk...)
	t.offset = offset
	t.partial = append([]byte{}, pending[end:]...)
	t.checkpoint = append([]byte{}, consumed[max(0, len(consumed)-journalCheckpointBytes):]...)
	t.resetPending = false
	return out, nil
}

// readAt is readSync at a position: the bytes it read, with end of file
// not an error.
func readAt(f *os.File, buf []byte, at int64) (int, error) {
	if at < 0 {
		return 0, fmt.Errorf("read %s: negative position %d", f.Name(), at)
	}
	n, err := f.ReadAt(buf, at)
	if err != nil && !errors.Is(err, io.EOF) {
		return n, err
	}
	return n, nil
}

// parseJournalLine is JSON.parse(line), as a watchEvent; false where
// JSON.parse throws.
func parseJournalLine(line string) (watchEvent, bool) {
	ordered, err := jsstr.Parse([]byte(line))
	if err != nil {
		return watchEvent{}, false
	}
	return watchEvent{Value: plainJSON(ordered), Text: jsstr.Encode(ordered)}, true
}

// plainJSON turns a value in jsstr.Parse's form into encoding/json's: a
// map[string]any for an object and a float64 for a number, which overflows
// to ±Inf as JSON.parse does.
func plainJSON(v any) any {
	switch v := v.(type) {
	case *jsstr.Object:
		m := make(map[string]any, v.Len())
		for _, k := range v.Keys() {
			value, _ := v.Get(k)
			m[k] = plainJSON(value)
		}
		return m
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = plainJSON(e)
		}
		return out
	case json.Number:
		f, _ := strconv.ParseFloat(string(v), 64)
		return f
	}
	return v
}

// decodeUTF8 is Buffer.toString('utf8'): b decoded with each maximal
// invalid subpart replaced by one U+FFFD, as V8 and the WHATWG decoder do.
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
		skip := invalidPrefixLen(b)
		if skip == 0 {
			skip = 1
		}
		out = utf8.AppendRune(out, utf8.RuneError)
		b = b[skip:]
	}
	return string(out)
}

// invalidPrefixLen is the length of the maximal subpart of an ill-formed
// sequence at the start of b: the lead byte and the continuation bytes that
// could still have completed it.
func invalidPrefixLen(b []byte) int {
	lead := b[0]
	var n int
	switch {
	case lead >= 0xC2 && lead <= 0xDF:
		n = 2
	case lead >= 0xE0 && lead <= 0xEF:
		n = 3
	case lead >= 0xF0 && lead <= 0xF4:
		n = 4
	default:
		return 0
	}
	i := 1
	for i < n && i < len(b) {
		c := b[i]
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
		if c < lo || c > hi {
			break
		}
		i++
	}
	return i
}

// transitionPrinter is TransitionPrinter: one line per thing that changed.
//
// Not a board redrawn on a timer: a pipe, a CI log or a file being tailed
// wants transitions, and dumping the whole board every second makes the one
// line that mattered impossible to find. A TTY gets the board once, at the
// end, when it is worth reading.
type transitionPrinter struct {
	write     func(string)
	json      bool
	runID     string
	sawRunEnd bool
	caughtUp  []watchEvent
}

func (p *transitionPrinter) catchUp(event watchEvent) {
	p.track(event)
	p.caughtUp = append(p.caughtUp, event)
}

// endCatchUp summarises the backlog, then starts printing live.
func (p *transitionPrinter) endCatchUp(record *state.RunRecord) error {
	if p.json {
		for _, event := range p.caughtUp {
			p.write(event.Text + "\n")
		}
		p.caughtUp = nil
		return nil
	}

	tasks := record.Tasks.Values()
	done := 0
	var running []string
	for _, task := range tasks {
		if task.Status == state.TaskDone {
			done++
		}
		if task.Status == state.TaskRunning {
			running = append(running, task.ID)
		}
	}
	total := "?"
	if n := record.Tasks.Len(); n > 0 {
		total = strconv.Itoa(n)
	}
	on := ""
	if truthy(record.Branch) {
		on = " on " + *record.Branch
	}
	p.write("watching run " + p.runID + on + "\n")
	// More than one at once, with parallel lanes: say which, so the lines
	// that follow — each tagged with its task — have somewhere to belong.
	if record.Parallel != nil && *record.Parallel > 1 {
		now := ""
		if len(running) > 0 {
			now = " — running now: " + strings.Join(running, ", ")
		}
		p.write("up to " + strconv.Itoa(*record.Parallel) + " tasks at once" + now + "\n")
	}
	if len(p.caughtUp) > 0 {
		p.write(strconv.Itoa(len(p.caughtUp)) + " events so far, " + strconv.Itoa(done) + "/" + total + " tasks done\n")
		// The tail of the backlog, so an operator attaching mid-run sees
		// where it actually is rather than only what happens next.
		for index, event := range p.caughtUp {
			if index < len(p.caughtUp)-5 {
				shown := false
				for _, prefix := range []string{"auto_", "queue_", "provider_"} {
					ok, err := jsStartsWith(event, "type", prefix)
					if err != nil {
						return err
					}
					if ok {
						shown = true
						break
					}
				}
				if !shown {
					continue
				}
			}
			if line, ok := journal.Describe(event.object()); ok && line != "" {
				p.write("  " + line + "\n")
			}
		}
	}
	p.write("\n")
	p.caughtUp = nil
	return nil
}

// track: a resume writes a fresh run_start after the previous run_end under
// the same run id. Only the latest of the two says whether it is over.
func (p *transitionPrinter) track(event watchEvent) {
	switch typ, _ := event.field("type"); typ {
	case "run_end":
		p.sawRunEnd = true
	case "run_start":
		p.sawRunEnd = false
	}
}

func (p *transitionPrinter) live(event watchEvent) error {
	p.track(event)
	if p.json {
		p.write(event.Text + "\n")
		return nil
	}
	line, ok := journal.Describe(event.object())
	if !ok || line == "" {
		return nil
	}
	at, err := jsSliceAt(event)
	if err != nil {
		return err
	}
	p.write(at + "  " + line + "\n")
	return nil
}

// jsSliceAt is `${event.at.slice(11, 19)}`, or the TypeError it throws.
// TODO(port): the TypeScript throws here on a matched event without a
// string `at`; ported as an error (ADR 0255).
func jsSliceAt(event watchEvent) (string, error) {
	at, ok := event.field("at")
	switch v := at.(type) {
	case string:
		return jsstr.Slice(v, 11, 19), nil
	case []any:
		// Array.prototype.slice, then the array in a template literal.
		start, end := min(11, len(v)), min(19, len(v))
		return jsArrayString(v[start:end]), nil
	case nil:
		if ok {
			return "", errors.New("Cannot read properties of null (reading 'slice')")
		}
		return "", errors.New("Cannot read properties of undefined (reading 'slice')")
	}
	return "", errors.New("event.at.slice is not a function")
}

// jsArrayString is String(array): its elements joined with commas, null
// and undefined as empty.
func jsArrayString(v []any) string {
	parts := make([]string, len(v))
	for i, e := range v {
		switch e := e.(type) {
		case nil:
		case string:
			parts[i] = e
		case bool:
			parts[i] = strconv.FormatBool(e)
		case float64:
			parts[i] = validation.FormatNumber(e)
		case []any:
			parts[i] = jsArrayString(e)
		default:
			parts[i] = "[object Object]"
		}
	}
	return strings.Join(parts, ",")
}

// jsStartsWith is event[name].startsWith(prefix), or the TypeError it
// throws when event[name] is not a string.
// TODO(port): a mistyped `type` throws in the TypeScript; ported as an
// error (ADR 0255).
func jsStartsWith(event watchEvent, name, prefix string) (bool, error) {
	if event.Value == nil {
		return false, fmt.Errorf("Cannot read properties of null (reading '%s')", name)
	}
	v, ok := event.field(name)
	switch v := v.(type) {
	case string:
		return strings.HasPrefix(v, prefix), nil
	case nil:
		if ok {
			return false, errors.New("Cannot read properties of null (reading 'startsWith')")
		}
		return false, errors.New("Cannot read properties of undefined (reading 'startsWith')")
	}
	return false, fmt.Errorf("event.%s.startsWith is not a function", name)
}

// jsTruthy is JavaScript truthiness for a JSON value.
func jsTruthy(v any) bool {
	switch v := v.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case float64:
		return v != 0 && v == v
	}
	return true
}

// jsSet is a JavaScript Set of JSON values, compared as SameValueZero
// compares them. An object or array is never equal to one parsed from
// another line, so it is neither stored nor found.
type jsSet map[string]bool

// jsSetKey is the key of v, present says whether it is defined at all;
// false for a value no other can equal.
func jsSetKey(v any, present bool) (string, bool) {
	if !present {
		return "u", true
	}
	switch v := v.(type) {
	case nil:
		return "null", true
	case string:
		return "s:" + v, true
	case bool:
		return "b:" + strconv.FormatBool(v), true
	case float64:
		if v != v {
			return "nan", true
		}
		if v == 0 {
			v = 0
		}
		return "n:" + strconv.FormatFloat(v, 'g', -1, 64), true
	}
	return "", false
}

func (s jsSet) add(v any, present bool) {
	if key, ok := jsSetKey(v, present); ok {
		s[key] = true
	}
}

func (s jsSet) has(v any, present bool) bool {
	key, ok := jsSetKey(v, present)
	return ok && s[key]
}

// queueOf is the queue whose goal or initial plan ran this chain, if any;
// an unreadable queue counts as none. "" for none.
func queueOf(cwd, chainID string) string {
	queues, err := state.ReadQueues(cwd)
	if err != nil {
		return ""
	}
	for _, queue := range queues {
		if queue.InitialPlan != nil && queue.InitialPlan.ChainID == chainID {
			return queue.QueueID
		}
		for _, goal := range queue.Goals {
			if goal.ChainID != nil && *goal.ChainID == chainID {
				return queue.QueueID
			}
		}
	}
	return ""
}
