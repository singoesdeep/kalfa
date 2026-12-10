package journal

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// tail.go is JournalTail from src/cli/watch.ts, shared by `kalfa status
// --watch` (internal/cli) and the panel's journal routes (internal/panel),
// which cannot import internal/cli. See ADR 0272.

// TailEntry is one complete journal line that parsed as JSON.
type TailEntry struct {
	// Ordered is the line in jsstr.Parse's form, keeping its key order.
	Ordered any
	// Value is the line in encoding/json's form (map[string]any, float64).
	Value any
	// Text is JSON.stringify(JSON.parse(line)).
	Text string
}

// checkpointBytes is JOURNAL_CHECKPOINT_BYTES: how many of the bytes
// last consumed a read checks again before it trusts its offset (ADR 0094):
// enough to cover the end of the last line read, which carries its own
// timestamp.
const checkpointBytes = 256

// TailRead is JournalTailRead.
type TailRead struct {
	// Entries is each complete line that parsed as JSON, in order. Not
	// validated beyond that.
	Entries []TailEntry
	// Malformed counts complete, non-blank lines that were not JSON. An
	// unfinished last line is not counted: it is held back.
	Malformed int
	// Reset is true when the file had shrunk since the previous read, so
	// this read started again from byte zero.
	Reset bool
}

// Tail is JournalTail from src/cli/watch.ts: read whatever has been appended since last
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
type Tail struct {
	path    string
	offset  int64
	partial []byte
	// checkpoint is the last bytes before offset, at most
	// checkpointBytes of them.
	checkpoint   []byte
	resetPending bool
}

func NewTail(path string) *Tail {
	return &Tail{path: path}
}

// ReadDetailed is read(), also saying what it skipped and whether it started
// over. A reset is reported even when the shrunken file holds nothing new
// yet. An error is where the TypeScript throws: an open that fails other
// than for a missing file, or a read that fails.
func (t *Tail) ReadDetailed() (TailRead, error) {
	out := TailRead{Entries: []TailEntry{}}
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
		event, ok := parseLine(line)
		if !ok {
			out.Malformed++
			continue
		}
		out.Entries = append(out.Entries, event)
	}
	consumed := append(append([]byte{}, checkpoint...), chunk...)
	t.offset = offset
	t.partial = append([]byte{}, pending[end:]...)
	t.checkpoint = append([]byte{}, consumed[max(0, len(consumed)-checkpointBytes):]...)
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

// parseLine is JSON.parse(line), as a TailEntry; false where
// JSON.parse throws.
func parseLine(line string) (TailEntry, bool) {
	ordered, err := jsstr.Parse([]byte(line))
	if err != nil {
		return TailEntry{}, false
	}
	return TailEntry{Ordered: ordered, Value: PlainJSON(ordered), Text: jsstr.Encode(ordered)}, true
}

// PlainJSON turns a value in jsstr.Parse's form into encoding/json's: a
// map[string]any for an object and a float64 for a number, which overflows
// to ±Inf as JSON.parse does.
func PlainJSON(v any) any {
	switch v := v.(type) {
	case *jsstr.Object:
		m := make(map[string]any, v.Len())
		for _, k := range v.Keys() {
			value, _ := v.Get(k)
			m[k] = PlainJSON(value)
		}
		return m
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = PlainJSON(e)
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
