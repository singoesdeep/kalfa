package runner

import (
	"time"

	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/state"
)

// Event is one RunnerEvent of src/runner/runner.ts: everything a live
// observer is entitled to know, as it happens. Fields keep the key order of
// the TypeScript object literal that builds the event, and a field whose
// TypeScript value would be undefined is left out. See ADR 0211.
type Event struct {
	Type   string
	Fields []journal.Field
}

// Get returns the value of the field named key and whether the event has it.
func (e Event) Get(key string) (any, bool) {
	for _, f := range e.Fields {
		if f.Key == key {
			return f.Value, true
		}
	}
	return nil, false
}

// field is a journal.Field literal.
func field(key string, value any) journal.Field {
	return journal.Field{Key: key, Value: value}
}

// fields collects event fields, leaving out the ones whose TypeScript value
// would be undefined.
type fields []journal.Field

func (fs fields) add(key string, value any) fields {
	return append(fs, field(key, value))
}

// str adds key only when value is not empty: the TypeScript's
// `...(value ? { key: value } : {})`, and also its plain `key: value` where
// value is undefined, which JSON.stringify drops.
func (fs fields) str(key, value string) fields {
	if value == "" {
		return fs
	}
	return fs.add(key, value)
}

// with adds more fields after these.
func (fs fields) with(more fields) fields {
	return append(fs, more...)
}

// ptr adds key only when value is not nil.
func (fs fields) ptr(key string, value *string) fields {
	if value == nil {
		return fs
	}
	return fs.add(key, *value)
}

func (r *Runner) emit(event Event) {
	if r.opts.OnEvent != nil {
		r.emitMu.Lock()
		defer r.emitMu.Unlock()
		r.opts.OnEvent(event)
	}
}

// event writes one journal event with its fields in the given order.
func (r *Runner) event(typ string, fs ...journal.Field) error {
	return r.opts.Journal.Event(typ, fs...)
}

// phase announces the active stage: emitted and journalled together, since
// they are the same fact.
func (r *Runner) phase(taskID string, attempt int, phase state.Phase, detail string) error {
	fs := fields{}.add("taskId", taskID).add("attempt", attempt).add("phase", string(phase)).str("detail", detail)
	r.emit(Event{Type: "phase", Fields: fs})
	return r.event("phase", fs...)
}

// commandStart reports a spawned child, as command_start and the journal's
// command_started.
func (r *Runner) commandStart(fs fields) error {
	r.emit(Event{Type: "command_start", Fields: fs})
	return r.event("command_started", fs...)
}

// commandEnd reports a finished child, as command_end and the journal's
// command_finished.
func (r *Runner) commandEnd(fs fields) error {
	r.emit(Event{Type: "command_end", Fields: fs})
	return r.event("command_finished", fs...)
}

// sinceMs is Date.now() - started.
func sinceMs(started time.Time) int64 {
	return time.Since(started).Milliseconds()
}

// unique is [...new Set(items)], never nil.
func unique(items []string) []string {
	seen := make(map[string]bool, len(items))
	out := []string{}
	for _, item := range items {
		if !seen[item] {
			seen[item] = true
			out = append(out, item)
		}
	}
	return out
}
