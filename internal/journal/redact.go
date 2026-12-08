package journal

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/state"
)

const redacted = "[redacted]"

// EventRedactor is the part of the Redactor that journal redaction needs.
// RedactWithCoverage must report ranges in UTF-16 code units, as
// *state.Redactor does.
type EventRedactor interface {
	Redact(text string) state.RedactionResult
	RedactWithCoverage(text string) state.CoverageResult
}

// RedactEvent redacts a serialized event so the result is always one valid
// JSON line (redactEvent in src/journal/journal.ts, ADRs 0083, 0093, 0102 and
// 0109).
//
// serialized is the event as JSON.stringify wrote it; Journal.Event passes
// jsstr.Encode of its ordered event (ADR 0194).
//
// The serialized line is redacted whole first. Only when that breaks JSON
// syntax — a pattern matched quotes, a colon or a brace — does redaction go
// finer. Every value the whole-line pass touched is masked to `[redacted]`
// first, along with the value of any key it touched — and the key itself
// unless the match took the whole field — so no later step can restore what
// a match covered. The finer pass then redacts each value, then each
// `"key":value` pair, in its own serialized form, and a pair whose match
// still crosses syntax keeps its key with the value replaced by
// `[redacted]`. A match spanning several fields leaves only the masked
// event's envelope, each part redacted on its own.
//
// serialized that is not JSON at all has no TypeScript counterpart (the
// TypeScript serializes the event itself); its whole-line redaction is
// returned if that parses, and otherwise `{"redacted":"event"}`.
func RedactEvent(serialized string, redactor EventRedactor) string {
	redact := func(text string) string { return redactor.Redact(text).Text }
	whole := redact(serialized)
	if parses(whole) {
		return whole
	}
	envelope := jsstr.NewObject()
	envelope.Set("redacted", "event")
	plain, err := jsstr.Parse([]byte(serialized))
	if err != nil {
		return jsstr.Encode(envelope)
	}
	masked := maskCovered(serialized, plain, redactor.RedactWithCoverage(serialized).Covered)
	line := redact(jsstr.Encode(redactJSON(masked, redact)))
	if parses(line) {
		return line
	}
	if obj, ok := masked.(*jsstr.Object); ok {
		for _, key := range []string{"at", "runId", "type", "taskId", "attempt", "phase"} {
			if v, ok := obj.Get(key); ok {
				envelope.Set(key, redactJSON(v, redact))
			}
		}
	}
	return jsstr.Encode(envelope)
}

// span is a [start, end) range in UTF-16 code units.
type span [2]int

// spannedNode is a parsed JSON value with the offsets of each part in its
// serialization. Exactly one of the three shapes is set.
type spannedNode struct {
	// leaf
	isLeaf bool
	span   span
	value  any
	// array
	items []*spannedNode
	// object
	isObject bool
	entries  []spannedEntry
}

type spannedEntry struct {
	key        string
	span       span
	valueStart int
	node       *spannedNode
}

// maskCovered is the event parsed back from serialized (plain), with every
// primitive whose text intersects a covered range replaced by `[redacted]`,
// and each entry whose key intersects one masked as mask describes. If the
// offsets cannot be trusted because re-serializing does not reproduce the
// line, every value is masked.
func maskCovered(serialized string, plain any, covered [][2]int) any {
	var b strings.Builder
	units := 0
	node := spanned(plain, &b, &units)
	everything := []span{{0, jsstr.Len(serialized) + 1}}
	var hits func(span) []span
	if b.String() == serialized {
		hits = func(s span) []span {
			var out []span
			for _, c := range covered {
				if c[0] < s[1] && s[0] < c[1] {
					out = append(out, span(c))
				}
			}
			return out
		}
	} else {
		hits = func(span) []span { return everything }
	}
	return mask(node, hits)
}

// spanned writes value's serialization to b, advancing units by its length
// in UTF-16 code units, and returns its node.
func spanned(value any, b *strings.Builder, units *int) *spannedNode {
	write := func(s string) {
		b.WriteString(s)
		*units += jsstr.Len(s)
	}
	switch v := value.(type) {
	case []any:
		write("[")
		node := &spannedNode{items: []*spannedNode{}}
		for i, item := range v {
			if i > 0 {
				write(",")
			}
			node.items = append(node.items, spanned(item, b, units))
		}
		write("]")
		return node
	case *jsstr.Object:
		write("{")
		node := &spannedNode{isObject: true}
		for i, key := range v.Keys() {
			if i > 0 {
				write(",")
			}
			keyText := jsstr.Encode(key)
			start := *units
			write(keyText)
			keySpan := span{start, *units}
			write(":")
			valueStart := *units
			item, _ := v.Get(key)
			inner := spanned(item, b, units)
			node.entries = append(node.entries, spannedEntry{key: key, span: keySpan, valueStart: valueStart, node: inner})
		}
		write("}")
		return node
	default:
		start := *units
		write(jsstr.Encode(v))
		return &spannedNode{isLeaf: true, span: span{start, *units}, value: v}
	}
}

// mask masks node by what the whole-line pass covered (ADRs 0093, 0102,
// 0109). A match that consumed an entry's whole key and went on into its
// value was about the field: the key is kept and its value masked. Any other
// match touching the key, including one that stops at the colon, redacted
// the key's own text, so the key becomes `[redacted]`; its value is masked
// whole only when such a match also reached into it.
func mask(node *spannedNode, hits func(span) []span) any {
	if node.isLeaf {
		if len(hits(node.span)) > 0 {
			return redacted
		}
		return node.value
	}
	if !node.isObject {
		out := make([]any, 0, len(node.items))
		for _, item := range node.items {
			out = append(out, mask(item, hits))
		}
		return out
	}
	out := jsstr.NewObject()
	for _, e := range node.entries {
		onKey := hits(e.span)
		if len(onKey) == 0 {
			out.Set(e.key, mask(e.node, hits))
			continue
		}
		start := e.span[0]
		keepsKey, reachesValue := true, false
		for _, r := range onKey {
			if !(r[0] <= start && r[1] > e.valueStart) {
				keepsKey = false
			}
			if r[1] > e.valueStart {
				reachesValue = true
			}
		}
		key := redacted
		if keepsKey {
			key = e.key
		}
		if reachesValue {
			out.Set(key, redacted)
		} else {
			out.Set(key, mask(e.node, hits))
		}
	}
	return out
}

// parses is whether JSON.parse would accept text.
func parses(text string) bool {
	return json.Valid([]byte(text))
}

// redactJSON redacts value through its own serialization, going finer only
// where a match crosses JSON syntax. value is in jsstr.Parse's form.
func redactJSON(value any, redact func(string) string) any {
	serialized := jsstr.Encode(value)
	out := redact(serialized)
	if out == serialized {
		return value
	}
	if parsed, err := jsstr.Parse([]byte(out)); err == nil {
		return parsed
	}
	switch v := value.(type) {
	case string:
		raw := redact(v)
		if raw == v {
			return redacted
		}
		return raw
	case []any:
		items := make([]any, 0, len(v))
		for _, item := range v {
			items = append(items, redactJSON(item, redact))
		}
		return items
	case *jsstr.Object:
		obj := jsstr.NewObject()
		for _, key := range v.Keys() {
			item, _ := v.Get(key)
			inner := redactJSON(item, redact)
			pair := "{" + jsstr.Encode(key) + ":" + jsstr.Encode(inner) + "}"
			redactedPair := redact(pair)
			if redactedPair == pair {
				obj.Set(key, inner)
				continue
			}
			if parsed, err := jsstr.Parse([]byte(redactedPair)); err == nil {
				switch p := parsed.(type) {
				case *jsstr.Object:
					for _, k := range p.Keys() {
						pv, _ := p.Get(k)
						obj.Set(k, pv)
					}
				case []any:
					// Object.entries of an array: its indices.
					for i, pv := range p {
						obj.Set(strconv.Itoa(i), pv)
					}
				}
				// A pair redacted into another primitive contributes nothing.
				// Object.entries of a string would yield its code units and
				// of null would throw; neither is reproduced (ADR 0194).
				continue
			}
			obj.Set(jsString(redactJSON(key, redact)), redacted)
		}
		return obj
	default:
		return redacted
	}
}

// jsString is String(v) for a value in jsstr.Parse's form.
func jsString(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		if x {
			return "true"
		}
		return "false"
	case string:
		return x
	case json.Number:
		// Encode writes the number as JavaScript would print it.
		return jsstr.Encode(x)
	case []any:
		parts := make([]string, len(x))
		for i, item := range x {
			if item != nil {
				parts[i] = jsString(item)
			}
		}
		return strings.Join(parts, ",")
	case *jsstr.Object:
		return "[object Object]"
	default:
		return jsstr.Encode(x)
	}
}
