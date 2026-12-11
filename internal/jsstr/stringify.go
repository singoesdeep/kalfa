package jsstr

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/validation"
)

// Stringify is JSON.stringify(JSON.parse(raw)): raw re-serialised minified.
//
//   - Object keys keep their order, except that integer-like keys (canonical
//     array indices, below 2^32-1) come first in ascending numeric order, as
//     V8 orders an object's own properties.
//   - A duplicate key keeps the position of its first occurrence and takes
//     the value of its last.
//   - Numbers are written in JavaScript's shortest form
//     (validation.FormatNumber); one that overflows to ±Infinity is written
//     as null, and -0 as 0.
//   - Strings escape the quote, the backslash, \b \f \n \r \t and every other
//     control character as a lowercase \u00XX, and nothing else: no HTML
//     escaping, and U+2028, U+2029 and U+007F are written raw.
//
// A lone surrogate (an escaped "\ud800") becomes U+FFFD, because a Go string
// cannot hold one (ADR 0161); JavaScript would write it back as "\ud800".
//
// raw that JSON.parse would reject returns an error.
func Stringify(raw json.RawMessage) (string, error) {
	value, err := Parse(raw)
	if err != nil {
		return "", err
	}
	return Encode(value), nil
}

// Object is a JSON object with JavaScript's own-property semantics: every
// key is an own data property (a key named "__proto__" included), a key set
// again keeps its first position and takes the new value, and Keys
// enumerates integer-like keys first in ascending order, then the rest in
// insertion order, as V8 does for Object.keys and JSON.stringify.
//
// The zero value is not usable; use NewObject.
type Object struct {
	keys   []string
	values map[string]any
}

// NewObject returns an empty Object.
func NewObject() *Object {
	return &Object{values: map[string]any{}}
}

// Set is Object.defineProperty(o, key, {value, enumerable, writable,
// configurable}): a new key is appended, an existing one keeps its position.
func (o *Object) Set(key string, value any) {
	if _, seen := o.values[key]; !seen {
		o.keys = append(o.keys, key)
	}
	o.values[key] = value
}

// Get returns the value of key and whether o has it as an own property.
func (o *Object) Get(key string) (any, bool) {
	v, ok := o.values[key]
	return v, ok
}

// Keys returns o's keys in the order JavaScript enumerates them.
func (o *Object) Keys() []string {
	return jsKeyOrder(o)
}

// Len is the number of keys.
func (o *Object) Len() int {
	return len(o.keys)
}

// MarshalJSON writes o as Encode does, so an Object nested in a value given
// to encoding/json keeps its key order. A value inside o that Encode cannot
// write (one outside Parse's form, such as an int64 or a struct) is an
// error here rather than Encode's panic, so encoding/json and FromGo report
// it to their caller.
func (o *Object) MarshalJSON() ([]byte, error) {
	if err := checkEncodable(o); err != nil {
		return nil, err
	}
	return []byte(Encode(o)), nil
}

// checkEncodable reports the first value in v that writeValue would panic on.
func checkEncodable(v any) error {
	switch v := v.(type) {
	case nil, bool, json.Number, float64, int, string:
		return nil
	case []any:
		for _, item := range v {
			if err := checkEncodable(item); err != nil {
				return err
			}
		}
		return nil
	case *Object:
		for _, k := range v.keys {
			if err := checkEncodable(v.values[k]); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("jsstr: Encode cannot write %T; convert it with FromGo", v)
	}
}

// Parse is JSON.parse(raw) keeping what JavaScript keeps: object key order
// (as *Object), duplicate keys collapsed as JavaScript collapses them, and
// __proto__ as an own key. Values are nil, bool, json.Number, string, []any
// and *Object. raw that JSON.parse would reject returns an error.
func Parse(raw []byte) (any, error) {
	if !json.Valid(raw) {
		return nil, errors.New("jsstr: invalid JSON")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	return decodeOrdered(dec)
}

// Encode is JSON.stringify(v) for a value in Parse's form (nil, bool,
// json.Number, string, []any, *Object), with the rules Stringify documents.
// float64 and int are also accepted, a non-finite float64 written as null.
// Any other type is a programming error and panics; convert it with FromGo.
func Encode(v any) string {
	var b strings.Builder
	writeValue(&b, v)
	return b.String()
}

// FromGo converts any value encoding/json can marshal into Parse's form, so
// Encode writes it as JSON.stringify would: struct fields in declaration
// order, map keys sorted (a Go map has no insertion order), json.RawMessage
// and *Object in their own order. A non-finite float64 at the top level is
// nil, as JSON.stringify writes null; nested, encoding/json rejects it and
// FromGo returns that error.
func FromGo(v any) (any, error) {
	if f, ok := v.(float64); ok && (math.IsInf(f, 0) || math.IsNaN(f)) {
		return nil, nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return Parse(buf.Bytes()) // the encoder's trailing newline is JSON whitespace
}

// Marshal is JSON.stringify(v) for any value encoding/json can marshal:
// FromGo then Encode. Strings are written with no HTML escaping and with
// U+2028 and U+2029 raw, numbers in JavaScript's form, and a
// json.RawMessage or *Object keeps its key order. Use it, not json.Marshal,
// for any text the TypeScript writes with JSON.stringify.
func Marshal(v any) (string, error) {
	value, err := FromGo(v)
	if err != nil {
		return "", err
	}
	return Encode(value), nil
}

// MarshalIndent is JSON.stringify(v, null, indent) for any value
// encoding/json can marshal, written as StringifyIndent writes it.
func MarshalIndent(v any, indent string) (string, error) {
	value, err := FromGo(v)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if indent == "" {
		writeValue(&b, value)
	} else {
		writeIndented(&b, value, indent, "")
	}
	return b.String(), nil
}

func decodeOrdered(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			obj := NewObject()
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, ok := keyTok.(string)
				if !ok {
					return nil, errors.New("jsstr: object key is not a string")
				}
				v, err := decodeOrdered(dec)
				if err != nil {
					return nil, err
				}
				obj.Set(key, v)
			}
			if _, err := dec.Token(); err != nil { // '}'
				return nil, err
			}
			return obj, nil
		case '[':
			arr := []any{}
			for dec.More() {
				v, err := decodeOrdered(dec)
				if err != nil {
					return nil, err
				}
				arr = append(arr, v)
			}
			if _, err := dec.Token(); err != nil { // ']'
				return nil, err
			}
			return arr, nil
		}
		return nil, errors.New("jsstr: unexpected delimiter")
	default:
		return tok, nil
	}
}

// jsKeyOrder returns obj's keys in the order JavaScript enumerates them.
func jsKeyOrder(obj *Object) []string {
	var ints, rest []string
	for _, k := range obj.keys {
		if validation.IsArrayIndex(k) {
			ints = append(ints, k)
		} else {
			rest = append(rest, k)
		}
	}
	sort.Slice(ints, func(i, j int) bool {
		a, _ := strconv.ParseUint(ints[i], 10, 64)
		b, _ := strconv.ParseUint(ints[j], 10, 64)
		return a < b
	})
	return append(ints, rest...)
}

func writeValue(b *strings.Builder, value any) {
	switch v := value.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		if v {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case json.Number:
		// JSON.parse reads an out-of-range literal as ±Infinity; ParseFloat
		// returns the same with ErrRange, which is not a failure here.
		f, _ := strconv.ParseFloat(string(v), 64)
		if math.IsInf(f, 0) || math.IsNaN(f) {
			b.WriteString("null")
		} else {
			b.WriteString(validation.FormatNumber(f))
		}
	case float64:
		if math.IsInf(v, 0) || math.IsNaN(v) {
			b.WriteString("null")
		} else {
			b.WriteString(validation.FormatNumber(v))
		}
	case int:
		b.WriteString(strconv.Itoa(v))
	case string:
		writeString(b, v)
	case []any:
		b.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				b.WriteByte(',')
			}
			writeValue(b, item)
		}
		b.WriteByte(']')
	case *Object:
		b.WriteByte('{')
		for i, k := range jsKeyOrder(v) {
			if i > 0 {
				b.WriteByte(',')
			}
			writeString(b, k)
			b.WriteByte(':')
			writeValue(b, v.values[k])
		}
		b.WriteByte('}')
	default:
		panic(fmt.Sprintf("jsstr: Encode cannot write %T; convert it with FromGo", value))
	}
}

const hexDigits = "0123456789abcdef"

// writeString writes s quoted as JSON.stringify quotes a string.
func writeString(b *strings.Builder, s string) {
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if c < 0x20 {
				b.WriteString(`\u00`)
				b.WriteByte(hexDigits[c>>4])
				b.WriteByte(hexDigits[c&0xF])
			} else {
				b.WriteByte(c)
			}
		}
	}
	b.WriteByte('"')
}

// StringifyIndent is JSON.stringify(JSON.parse(raw), null, indent): raw
// re-serialised with each nesting level on its own lines, indented by indent.
//
// Keys, numbers and strings are written as Stringify writes them. As in
// JavaScript, an empty object or array stays "{}" or "[]", a key is followed
// by ": ", and there is no trailing newline. An empty indent gives Stringify's
// minified text.
//
// raw that JSON.parse would reject returns an error.
func StringifyIndent(raw json.RawMessage, indent string) (string, error) {
	value, err := Parse(raw)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if indent == "" {
		writeValue(&b, value)
	} else {
		writeIndented(&b, value, indent, "")
	}
	return b.String(), nil
}

// writeIndented writes value as JSON.stringify with a gap of indent writes
// it, at a nesting level whose own indentation is prefix.
func writeIndented(b *strings.Builder, value any, indent, prefix string) {
	inner := prefix + indent
	switch v := value.(type) {
	case []any:
		if len(v) == 0 {
			b.WriteString("[]")
			return
		}
		b.WriteString("[\n")
		for i, item := range v {
			if i > 0 {
				b.WriteString(",\n")
			}
			b.WriteString(inner)
			writeIndented(b, item, indent, inner)
		}
		b.WriteString("\n" + prefix + "]")
	case *Object:
		keys := jsKeyOrder(v)
		if len(keys) == 0 {
			b.WriteString("{}")
			return
		}
		b.WriteString("{\n")
		for i, k := range keys {
			if i > 0 {
				b.WriteString(",\n")
			}
			b.WriteString(inner)
			writeString(b, k)
			b.WriteString(": ")
			writeIndented(b, v.values[k], indent, inner)
		}
		b.WriteString("\n" + prefix + "}")
	default:
		writeValue(b, value)
	}
}
