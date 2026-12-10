// Package validation holds the helpers every hand-written Go schema uses to
// reproduce zod v3's error output: the Issue type, the two formatters the
// TypeScript code prints issues with, constructors for zod's default
// messages, and the mapping from decoded JSON/YAML values to zod's type
// names.
//
// zod reports every issue it finds, in schema traversal order (object keys in
// schema declaration order, then the object's unrecognized keys, then
// refinements), and does not stop at the first. Some issues are fatal
// (invalid_type, invalid_literal, invalid_enum_value): they abort the value,
// so refinements over an enclosing value are skipped. Others (too_small,
// too_big, regex, unrecognized_keys, custom, and the integer check of
// z.number().int() even though its message reads like a type error) only make
// it dirty, and refinements still run. Status tracks that difference.
package validation

import (
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
)

// Issue is one zod issue: where it is and what it says. Array indices are
// decimal path segments.
type Issue struct {
	Path    []string
	Message string
}

// Status is a parse result's zod status.
type Status int

const (
	// Valid means no issue was found.
	Valid Status = iota
	// Dirty means issues were found, but the value was still built and
	// refinements over it still run.
	Dirty
	// Aborted means a fatal issue was found: refinements over the value, and
	// over every value that contains it, are skipped.
	Aborted
)

// Merge returns the worse of two statuses.
func (s Status) Merge(other Status) Status {
	if other > s {
		return other
	}
	return s
}

// where is the path text both formatters use.
func where(path []string) string {
	if len(path) == 0 {
		return "(root)"
	}
	return strings.Join(path, ".")
}

// FormatIssues reproduces formatIssues in src/config/load.ts.
func FormatIssues(issues []Issue, path string) string {
	return path + " is not valid:\n" + FormatIssueLines(issues)
}

// FormatIssueLines is the body formatIssues writes under its header, in
// src/config/load.ts and src/state/schema.ts alike: one
// `  <path>: <message>` line per issue, joined by newlines.
func FormatIssueLines(issues []Issue) string {
	lines := make([]string, len(issues))
	for i, issue := range issues {
		lines[i] = "  " + where(issue.Path) + ": " + issue.Message
	}
	return strings.Join(lines, "\n")
}

// FormatValidationErrors reproduces formatValidationErrors in
// src/plan/generate.ts: one `<path>: <message>` line per issue.
func FormatValidationErrors(issues []Issue) string {
	lines := make([]string, len(issues))
	for i, issue := range issues {
		lines[i] = where(issue.Path) + ": " + issue.Message
	}
	return strings.Join(lines, "\n")
}

// Join returns path extended by segments, without aliasing path's backing
// array.
func Join(path []string, segments ...string) []string {
	out := make([]string, 0, len(path)+len(segments))
	out = append(out, path...)
	return append(out, segments...)
}

// Index is an array index as a path segment.
func Index(i int) string { return strconv.Itoa(i) }

// Kind maps a decoded JSON or YAML value to the name zod reports as
// `received`: string, number, nan, boolean, object, array, null. Integers
// (yaml.v3 decodes them as int) and json.Number are numbers. Anything else is
// "unknown", as zod's getParsedType says for a type it does not know.
func Kind(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return "string"
	case bool:
		return "boolean"
	case float64:
		if math.IsNaN(x) {
			return "nan"
		}
		return "number"
	case float32:
		if math.IsNaN(float64(x)) {
			return "nan"
		}
		return "number"
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, json.Number:
		return "number"
	case map[string]any, map[any]any:
		return "object"
	case []any:
		return "array"
	}
	return "unknown"
}

// Number returns v as a float64 when Kind(v) is "number" or "nan".
func Number(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int8:
		return float64(x), true
	case int16:
		return float64(x), true
	case int32:
		return float64(x), true
	case int64:
		return float64(x), true
	case uint:
		return float64(x), true
	case uint8:
		return float64(x), true
	case uint16:
		return float64(x), true
	case uint32:
		return float64(x), true
	case uint64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	}
	return 0, false
}

// AsObject returns v as a string-keyed object when Kind(v) is "object". A
// YAML mapping with non-string keys has them converted the way JavaScript
// would name them.
func AsObject(v any) (map[string]any, bool) {
	switch x := v.(type) {
	case map[string]any:
		return x, true
	case map[any]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[jsKey(k)] = val
		}
		return out, true
	}
	return nil, false
}

func jsKey(k any) string {
	switch x := k.(type) {
	case string:
		return x
	case nil:
		return "null"
	case bool:
		if x {
			return "true"
		}
		return "false"
	}
	if f, ok := Number(k); ok {
		return FormatNumber(f)
	}
	b, err := json.Marshal(k)
	if err != nil {
		return ""
	}
	return string(b)
}

// ObjectKeys returns an object's keys in JavaScript's own-property order as
// far as a Go map allows: integer-like keys ascending, then every other key.
// A Go map has lost the insertion order JavaScript lists the other keys in,
// so they are sorted by byte order instead (see ADR 0154).
func ObjectKeys(obj map[string]any) []string {
	var ints, rest []string
	for k := range obj {
		if IsArrayIndex(k) {
			ints = append(ints, k)
		} else {
			rest = append(rest, k)
		}
	}
	sort.Slice(ints, func(i, j int) bool {
		if len(ints[i]) != len(ints[j]) {
			return len(ints[i]) < len(ints[j])
		}
		return ints[i] < ints[j]
	})
	sort.Strings(rest)
	return append(ints, rest...)
}

// IsArrayIndex reports whether JavaScript orders k as an integer key: a
// canonical decimal below 2^32-1.
func IsArrayIndex(k string) bool {
	if k == "" || (len(k) > 1 && k[0] == '0') {
		return false
	}
	for _, c := range k {
		if c < '0' || c > '9' {
			return false
		}
	}
	n, err := strconv.ParseUint(k, 10, 64)
	return err == nil && n < math.MaxUint32
}

// UnknownKeys returns the keys of the decoded object v that are not in
// known, in ObjectKeys order. It takes the decoded value rather than a map so
// that an order-preserving object type can be supported here alone (ADR
// 0154).
func UnknownKeys(v any, known []string) []string {
	obj, ok := AsObject(v)
	if !ok {
		return nil
	}
	var out []string
	for _, k := range ObjectKeys(obj) {
		found := false
		for _, kk := range known {
			if k == kk {
				found = true
				break
			}
		}
		if !found {
			out = append(out, k)
		}
	}
	return out
}

// StringLength is a string's JavaScript length, in UTF-16 code units, which
// is what zod's string min and max count.
func StringLength(s string) int {
	return len(utf16.Encode([]rune(s)))
}

// FormatNumber formats a number as JavaScript's String(n) does.
func FormatNumber(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case f == 0:
		return "0"
	}
	abs := math.Abs(f)
	if abs >= 1e21 || abs < 1e-6 {
		s := strconv.FormatFloat(f, 'e', -1, 64)
		// Go writes e-07 and e+21; JavaScript writes e-7 and e+21.
		mant, exp, _ := strings.Cut(s, "e")
		sign := exp[:1]
		digits := strings.TrimLeft(exp[1:], "0")
		return mant + "e" + sign + digits
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// Required is zod's message for a missing value (invalid_type, received
// undefined).
func Required(path []string) Issue {
	return Issue{Path: path, Message: "Required"}
}

// InvalidType is zod's invalid_type message: "Expected string, received
// number". received is a zod type name, usually Kind(value).
func InvalidType(path []string, expected, received string) Issue {
	return Issue{Path: path, Message: "Expected " + expected + ", received " + received}
}

// InvalidLiteral is z.literal's message. expected is written as JSON, as
// zod's JSON.stringify writes it.
func InvalidLiteral(path []string, expected any) Issue {
	var text string
	if f, ok := Number(expected); ok {
		text = FormatNumber(f)
	} else {
		b, err := json.Marshal(expected)
		if err != nil {
			text = ""
		} else {
			text = string(b)
		}
	}
	return Issue{Path: path, Message: "Invalid literal value, expected " + text}
}

// quote writes values as zod's joinValues does: each in single quotes,
// joined by sep.
func quote(values []string, sep string) string {
	quoted := make([]string, len(values))
	for i, o := range values {
		quoted[i] = "'" + o + "'"
	}
	return strings.Join(quoted, sep)
}

func joinOptions(options []string) string { return quote(options, " | ") }

// InvalidEnum is z.enum's message for a value that is not one of options.
// A non-string value is an invalid_type issue whose expected text is the
// option list: "Expected 'a' | 'b', received number".
func InvalidEnum(path []string, options []string, value any) Issue {
	s, ok := value.(string)
	if !ok {
		return InvalidType(path, joinOptions(options), Kind(value))
	}
	return Issue{Path: path, Message: "Invalid enum value. Expected " + joinOptions(options) + ", received '" + s + "'"}
}

// UnrecognizedKeys is a strict object's message for keys it does not know.
func UnrecognizedKeys(path []string, keys []string) Issue {
	return Issue{Path: path, Message: "Unrecognized key(s) in object: " + quote(keys, ", ")}
}

// NumberTooSmall is "Number must be greater than [or equal to] N".
func NumberTooSmall(path []string, minimum float64, inclusive bool) Issue {
	op := "greater than "
	if inclusive {
		op = "greater than or equal to "
	}
	return Issue{Path: path, Message: "Number must be " + op + FormatNumber(minimum)}
}

// NumberTooBig is "Number must be less than [or equal to] N".
func NumberTooBig(path []string, maximum float64, inclusive bool) Issue {
	op := "less than "
	if inclusive {
		op = "less than or equal to "
	}
	return Issue{Path: path, Message: "Number must be " + op + FormatNumber(maximum)}
}

// NotInteger is z.number().int()'s message. Despite its wording it is not an
// invalid_type issue: it makes the value Dirty, not Aborted, and zod still
// runs the number's other checks and the enclosing refinements.
func NotInteger(path []string) Issue {
	return InvalidType(path, "integer", "float")
}

// NumberNotFinite is z.number().finite()'s message (not_finite). Like the
// integer check it makes the value Dirty, not Aborted.
func NumberNotFinite(path []string) Issue {
	return Issue{Path: path, Message: "Number must be finite"}
}

// StringTooShort is "String must contain at least N character(s)".
func StringTooShort(path []string, minimum int) Issue {
	return Issue{Path: path, Message: "String must contain at least " + strconv.Itoa(minimum) + " character(s)"}
}

// ArrayTooShort is "Array must contain at least N element(s)".
func ArrayTooShort(path []string, minimum int) Issue {
	return Issue{Path: path, Message: "Array must contain at least " + strconv.Itoa(minimum) + " element(s)"}
}

// Custom is a refine or superRefine issue with its own message.
func Custom(path []string, message string) Issue {
	return Issue{Path: path, Message: message}
}
