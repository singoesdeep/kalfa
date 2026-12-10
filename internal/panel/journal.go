package panel

import (
	"math"
	"path/filepath"
	"strconv"
	"time"

	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// journal.go is the port of src/panel/data/journal.ts: the journal as the
// panel serves it (ADR 0040, ADR 0042).
//
// Every event gets a seq: its 1-based position among the valid events of
// .kalfa/journal.jsonl, read by the same journal.Tail that `kalfa status
// --watch` uses. GET /api/journal?after=n returns the events with seq > n,
// and the stream sends each event with its seq as the SSE id, so a client
// that reconnects can ask for exactly what it missed.
//
// A complete line that is not JSON, and an entry that is JSON but not an
// event — an array, a number, an object with no string runId — is not
// numbered, filtered or described: it is counted and reported as a problem,
// and the entries after it are still served (ADR 0040). An unfinished last
// line is neither: the tail holds it back for the next read.

// DescribedEvent is one numbered event.
type DescribedEvent struct {
	Seq int `json:"seq"`
	// Event is the line as it was written, keys in its order.
	Event *jsstr.Object `json:"event"`
	// Description is the one-line description `kalfa status --watch`
	// prints; null when it prints none.
	Description *string `json:"description"`

	// value is Event in encoding/json's form, for the filters.
	value map[string]any
}

// runID is event.runId, a string on every valid event.
func (e DescribedEvent) runID() string {
	s, _ := e.value["runId"].(string)
	return s
}

func journalPath(cwd, stateDir string) string {
	return filepath.Join(cwd, stateDir, "journal.jsonl")
}

// isJournalEvent checks the fields every journal event has, with the types
// describe and the filters rely on. value is in encoding/json's form; a key
// present with null is not absent.
func isJournalEvent(value any) bool {
	e, ok := value.(map[string]any)
	if !ok {
		return false
	}
	isString := func(key string) bool {
		_, ok := e[key].(string)
		return ok
	}
	absentOr := func(key string, check func(any) bool) bool {
		v, present := e[key]
		return !present || check(v)
	}
	str := func(v any) bool {
		_, ok := v.(string)
		return ok
	}
	finite := func(v any) bool {
		f, ok := v.(float64)
		return ok && !math.IsInf(f, 0) && !math.IsNaN(f)
	}
	return isString("at") && isString("runId") && isString("type") &&
		absentOr("taskId", str) && absentOr("attempt", finite) && absentOr("phase", str)
}

// describeSafely is journal.Describe, never panicking. Describe trusts the
// optional fields of each event type (results is an array, over is a list
// of strings) and panics where the TypeScript throws (ADR 0196); an event
// that is well-formed at the top but odd inside gets no description rather
// than taking the request or the stream down.
func describeSafely(event map[string]any) (out *string) {
	defer func() {
		if recover() != nil {
			out = nil
		}
	}()
	line, ok := journal.Describe(event)
	if !ok {
		return nil
	}
	return &line
}

func described(seq int, entry journal.TailEntry) DescribedEvent {
	value, _ := entry.Value.(map[string]any)
	ordered, _ := entry.Ordered.(*jsstr.Object)
	return DescribedEvent{Seq: seq, Event: ordered, Description: describeSafely(value), value: value}
}

func invalidEntriesProblem(n int) string {
	if n == 1 {
		return "1 journal entry is not a valid event and was skipped"
	}
	return strconv.Itoa(n) + " journal entries are not a valid event and were skipped"
}

// sortRead splits what the tail read into valid events and a count of the
// rest, lines that were not JSON included.
func sortRead(read journal.TailRead) ([]journal.TailEntry, int) {
	events := []journal.TailEntry{}
	invalid := read.Malformed
	for _, entry := range read.Entries {
		if isJournalEvent(entry.Value) {
			events = append(events, entry)
		} else {
			invalid++
		}
	}
	return events, invalid
}

// JournalRead is every valid event in the journal, in order.
type JournalRead struct {
	Events []DescribedEvent `json:"events"`
	// Problem is set when some complete lines were not events; null when
	// every line was.
	Problem *string `json:"problem"`
}

// readJournal reads the whole journal. A missing journal is empty; an
// unreadable one is a problem.
func readJournal(cwd, stateDir string) JournalRead {
	read, err := journal.NewTail(journalPath(cwd, stateDir)).ReadDetailed()
	if err != nil {
		message := stateDir + "/journal.jsonl could not be read: " + err.Error()
		return JournalRead{Events: []DescribedEvent{}, Problem: &message}
	}
	events, invalid := sortRead(read)
	out := JournalRead{Events: make([]DescribedEvent, 0, len(events))}
	for i, e := range events {
		out.Events = append(out.Events, described(i+1, e))
	}
	if invalid > 0 {
		message := invalidEntriesProblem(invalid)
		out.Problem = &message
	}
	return out
}

// goalsByRun is each run's goal, from its latest run_start event (the state
// file carries none).
func goalsByRun(events []DescribedEvent) map[string]string {
	goals := map[string]string{}
	for _, e := range events {
		if e.value["type"] != "run_start" {
			continue
		}
		if goal, ok := e.value["goal"].(string); ok {
			goals[e.runID()] = goal
		}
	}
	return goals
}

// StreamOptions configure followJournal.
type StreamOptions struct {
	Cwd      string
	StateDir string
	// RunID keeps only this run's events; every event when nil.
	RunID *string
	// PollInterval is how often the journal is looked at.
	PollInterval time.Duration
	// KeepAlive is how often a keep-alive comment is sent.
	KeepAlive time.Duration
}

// journalFollower follows the journal for one stream.
type journalFollower struct {
	opts StreamOptions
	tail *journal.Tail
	seq  int
}

// newJournalFollower reads what is already there, which is history served
// by GET /api/journal, so that only what is appended after this call is
// sent. The route calls it before the stream opens: a client that appends
// as soon as it sees the stream open must have its event delivered.
func newJournalFollower(opts StreamOptions) *journalFollower {
	f := &journalFollower{opts: opts, tail: journal.NewTail(journalPath(opts.Cwd, opts.StateDir))}
	if read, err := f.tail.ReadDetailed(); err == nil {
		events, _ := sortRead(read)
		f.seq = len(events)
	}
	// Unreadable right now: the poll reads it from the start.
	return f
}

// followJournal is followJournal(stream, opts): send every event appended
// after it is called.
func followJournal(stream *SSEStream, opts StreamOptions) {
	newJournalFollower(opts).follow(stream)
}

// follow polls the byte offset, not a file watcher, for the reason
// journal.Tail gives. The poll stops when the stream closes — client gone
// or server closing — so nothing is left running. An appended entry that is
// not an event is sent as a problem event and skipped; nothing a poll does
// can escape it. When the tail finds the file shrank and starts over, the
// numbering starts over with it, so a stream id is always the seq GET
// /api/journal gives the same event.
func (f *journalFollower) follow(stream *SSEStream) {
	ticker := time.NewTicker(f.opts.PollInterval)
	stop := make(chan struct{})
	go f.run(stream, ticker.C, stop)
	stream.OnClose(func() {
		ticker.Stop()
		close(stop)
	})
	stream.KeepAlive(f.opts.KeepAlive)
}

// run polls on every tick until stop is closed.
func (f *journalFollower) run(stream *SSEStream, tick <-chan time.Time, stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case <-tick:
			f.poll(stream)
		}
	}
}

func (f *journalFollower) poll(stream *SSEStream) {
	// The file went away between its stat and its open, a write failed on
	// a closing socket, or anything else: look again next tick.
	defer func() { _ = recover() }()
	if stream.Closed() {
		return
	}
	read, err := f.tail.ReadDetailed()
	if err != nil {
		return
	}
	if read.Reset {
		f.seq = 0
	}
	events, invalid := sortRead(read)
	for _, entry := range events {
		f.seq++
		e := described(f.seq, entry)
		if f.opts.RunID != nil && e.runID() != *f.opts.RunID {
			continue
		}
		_ = stream.SendID("journal", e, strconv.Itoa(f.seq))
	}
	if invalid > 0 {
		_ = stream.Send("problem", problemText(invalidEntriesProblem(invalid)))
	}
}
