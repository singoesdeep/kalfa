// Package journal is the morning report (src/journal/journal.ts).
//
// Kalfa's whole bargain is that you trade synchronous approval for
// asynchronous review. That only works if what happened overnight is legible
// in five minutes. Three artifacts, each with one job:
//
//	docs/adr/            — every decision the worker made instead of asking you
//	BLOCKED.md           — what it refused to do, and why
//	.kalfa/journal.jsonl — the machine-readable event log
//
// Describe, the one-line description of an event that `kalfa watch` prints,
// is ported from describe() in src/cli/watch.ts. It lives here rather than
// in the CLI because docs/GOPORT.md assigns event descriptions to
// internal/journal.
package journal

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/state"
)

// Field is one key and value of an event, in the order Event writes it.
// Value is anything encoding/json can marshal; see jsstr.FromGo for how it
// is written (ADR 0195).
type Field struct {
	Key   string
	Value any
}

// Journal appends a run's events to <state dir>/journal.jsonl and its
// blocked entries to BLOCKED.md.
type Journal struct {
	cwd      string
	runID    string
	path     string
	redactor EventRedactor
	onEvent  func(map[string]any)
	// onLine, when not nil, receives each written line as it was appended,
	// before onEvent: the key order a decoded map loses (ADR 0263).
	onLine func(string)
	now    func() time.Time
	mu     sync.Mutex
}

// New opens the journal of runID under cwd's state directory (".kalfa" when
// stateDir is empty), creating the directory. A nil redactor is the
// TypeScript default `new Redactor()`: built-in patterns and this process's
// environment. onEvent, when not nil, receives each written line decoded.
func New(cwd, runID, stateDir string, redactor *state.Redactor, onEvent func(map[string]any)) (*Journal, error) {
	if stateDir == "" {
		stateDir = ".kalfa"
	}
	dir, err := state.EnsureStateDir(cwd, stateDir)
	if err != nil {
		return nil, err
	}
	if redactor == nil {
		redactor = state.NewRedactor(nil, os.Environ())
	}
	return &Journal{
		cwd:      cwd,
		runID:    runID,
		path:     filepath.Join(dir, "journal.jsonl"),
		redactor: redactor,
		onEvent:  onEvent,
		now:      time.Now,
	}, nil
}

// Path is where the stream lives, so a run can tell an operator what to
// follow.
func (j *Journal) Path() string {
	return j.path
}

// Event appends one event: {at, runId, type, ...fields} with JavaScript
// object semantics. A field whose key is already present keeps that key's
// position and takes the field's value; integer-like keys come first. The
// line is redacted with RedactEvent, so it always parses, and onEvent
// receives it decoded.
//
// A field value encoding/json cannot marshal (a channel, a nested NaN) is
// an error and nothing is written.
func (j *Journal) Event(typ string, fields ...Field) error {
	event := jsstr.NewObject()
	event.Set("at", jsstr.ISOString(j.now()))
	event.Set("runId", j.runID)
	event.Set("type", typ)
	for _, f := range fields {
		v, err := jsstr.FromGo(f.Value)
		if err != nil {
			return err
		}
		event.Set(f.Key, v)
	}
	// Redacting the serialized line rather than each field is both simpler
	// and more complete: it cannot miss a secret nested three objects deep in
	// a gate result. A configured pattern may also match JSON syntax
	// (`"max_rounds":6`), so the redacted line is kept valid JSON: see
	// RedactEvent and ADRs 0083 and 0093.
	line := RedactEvent(jsstr.Encode(event), j.redactor)

	j.mu.Lock()
	err := appendFile(j.path, line+"\n")
	j.mu.Unlock()
	if err != nil {
		return err
	}
	if j.onEvent != nil || j.onLine != nil {
		var decoded map[string]any
		if err := json.Unmarshal([]byte(line), &decoded); err == nil {
			if j.onLine != nil {
				j.onLine(line)
			}
			if j.onEvent != nil {
				j.onEvent(decoded)
			}
		}
	}
	return nil
}

// SetOnLine makes the journal hand each line it appends, redacted and
// without its newline, to f. A nil f hands out nothing.
func (j *Journal) SetOnLine(f func(line string)) {
	j.onLine = f
}

// Read reads back the journal's events, for `kalfa report`. Blank lines,
// lines that do not parse and lines that are not JSON objects are skipped;
// a journal that is missing or cannot be read gives an empty slice.
func (j *Journal) Read() []map[string]any {
	events := []map[string]any{}
	data, err := os.ReadFile(j.path)
	if err != nil {
		return events
	}
	for _, line := range strings.Split(string(data), "\n") {
		if jsstr.Trim(line) == "" {
			continue
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil || event == nil {
			continue
		}
		events = append(events, event)
	}
	return events
}

// RecordBlocked appends Kalfa's own blocked entry. Workers append here too,
// per the contract.
//
// dir is the tree the run works in — with worktree isolation, the worktree,
// while this journal stays in the main checkout's state directory. BLOCKED.md
// is committed on the run branch, so it belongs with the work. An empty dir
// is the journal's cwd. An empty detail writes no fenced block; a longer one
// is cut at 4000 UTF-16 code units.
func (j *Journal) RecordBlocked(taskID, title, reason, detail, dir string) error {
	lines := []string{
		"",
		"## " + taskID + ": " + title,
		"- **When:** " + jsstr.ISOString(j.now()),
		"- **Reason:** " + reason,
	}
	if detail != "" {
		lines = append(lines, "", "```", jsstr.Slice(detail, 0, 4000), "```")
	}
	lines = append(lines, "")
	return j.AppendBlocked(strings.Join(lines, "\n"), dir)
}

// AppendBlocked appends markdown, redacted, to BLOCKED.md under whatever
// entry precedes it — used to say what a replan decided right below the
// block that caused it. The '# Blocked' heading is written only when the
// file does not exist yet. An empty dir is the journal's cwd.
//
// The existence check and the append hold the journal's lock, the one Event
// appends under, so goroutines blocking tasks at once write one heading.
func (j *Journal) AppendBlocked(markdown, dir string) error {
	if dir == "" {
		dir = j.cwd
	}
	path, err := git.CheckedTreePath(dir, "BLOCKED.md", "file")
	if err != nil {
		return err
	}
	text := j.redactor.Redact(markdown).Text
	j.mu.Lock()
	defer j.mu.Unlock()
	heading := ""
	if _, err := os.Stat(path); err != nil {
		heading = "# Blocked\n\nTasks Kalfa would not finish on its own. These need you.\n"
	}
	return appendFile(path, heading+text)
}

// appendFile is appendFileSync(path, text, 'utf8').
func appendFile(path, text string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o666)
	if err != nil {
		return err
	}
	_, werr := f.WriteString(text)
	cerr := f.Close()
	return errors.Join(werr, cerr)
}
