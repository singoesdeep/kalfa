package validation

import (
	"math"
	"reflect"
	"testing"
)

func TestFormatIssues(t *testing.T) {
	t.Run("two issues, one at the root", func(t *testing.T) {
		got := FormatIssues([]Issue{
			{Path: []string{"a", "b"}, Message: "msg"},
			{Path: nil, Message: "msg"},
		}, "kalfa.yaml")
		want := "kalfa.yaml is not valid:\n  a.b: msg\n  (root): msg"
		if got != want {
			t.Fatalf("\n got: %q\nwant: %q", got, want)
		}
	})

	t.Run("an array index is a decimal path segment", func(t *testing.T) {
		got := FormatIssues([]Issue{
			StringTooShort(Join([]string{"tasks"}, Index(12), "id"), 1),
		}, "/p/kalfa.plan.json")
		want := "/p/kalfa.plan.json is not valid:\n  tasks.12.id: String must contain at least 1 character(s)"
		if got != want {
			t.Fatalf("\n got: %q\nwant: %q", got, want)
		}
	})
}

func TestFormatValidationErrors(t *testing.T) {
	got := FormatValidationErrors([]Issue{
		{Path: []string{"tasks", "0"}, Message: "Required"},
		{Path: []string{}, Message: "dependency cycle: A -> A"},
	})
	want := "tasks.0: Required\n(root): dependency cycle: A -> A"
	if got != want {
		t.Fatalf("\n got: %q\nwant: %q", got, want)
	}
}

// The expected messages were printed by zod 3.25.76.
func TestZodMessages(t *testing.T) {
	cases := []struct {
		got  Issue
		want string
	}{
		{Required(nil), "Required"},
		{InvalidType(nil, "string", Kind(float64(1))), "Expected string, received number"},
		{InvalidType(nil, "number", Kind("x")), "Expected number, received string"},
		{InvalidType(nil, "string", Kind(true)), "Expected string, received boolean"},
		{InvalidType(nil, "string", Kind(map[string]any{})), "Expected string, received object"},
		{InvalidType(nil, "string", Kind([]any{})), "Expected string, received array"},
		{InvalidType(nil, "string", Kind(nil)), "Expected string, received null"},
		{InvalidType(nil, "string", Kind(math.NaN())), "Expected string, received nan"},
		{InvalidType(nil, "string", Kind(3)), "Expected string, received number"},
		{InvalidEnum(nil, []string{"a", "b"}, "c"), "Invalid enum value. Expected 'a' | 'b', received 'c'"},
		{InvalidEnum(nil, []string{"a", "b"}, float64(5)), "Expected 'a' | 'b', received number"},
		{UnrecognizedKeys(nil, []string{"x", "y"}), "Unrecognized key(s) in object: 'x', 'y'"},
		{NumberTooSmall(nil, 0, false), "Number must be greater than 0"},
		{NumberTooSmall(nil, 1, true), "Number must be greater than or equal to 1"},
		{NumberTooSmall(nil, 5, false), "Number must be greater than 5"},
		{NumberTooBig(nil, 5, true), "Number must be less than or equal to 5"},
		{NumberTooBig(nil, 5, false), "Number must be less than 5"},
		{NumberTooBig(nil, 1e21, true), "Number must be less than or equal to 1e+21"},
		{NumberTooBig(nil, 0.0000001, true), "Number must be less than or equal to 1e-7"},
		{NotInteger(nil), "Expected integer, received float"},
		{NumberNotFinite(nil), "Number must be finite"},
		{StringTooShort(nil, 1), "String must contain at least 1 character(s)"},
		{StringTooShort(nil, 3), "String must contain at least 3 character(s)"},
		{ArrayTooShort(nil, 1), "Array must contain at least 1 element(s)"},
		{InvalidLiteral(nil, 1), "Invalid literal value, expected 1"},
		{InvalidLiteral(nil, "a"), `Invalid literal value, expected "a"`},
	}
	for _, c := range cases {
		t.Run(c.want, func(t *testing.T) {
			if c.got.Message != c.want {
				t.Fatalf("got %q", c.got.Message)
			}
		})
	}
}

func TestObjectKeys(t *testing.T) {
	// JavaScript lists integer-like keys first, ascending; the rest come in
	// insertion order, which a Go map has lost, so they are sorted.
	got := ObjectKeys(map[string]any{"b": 1, "a": 2, "10": 1, "2": 1, "01": 1})
	want := []string{"2", "10", "01", "a", "b"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q", got)
	}
}

func TestStringLength(t *testing.T) {
	// zod counts UTF-16 code units: z.string().min(2) accepts one emoji.
	if n := StringLength("😀"); n != 2 {
		t.Fatalf("got %d", n)
	}
}
