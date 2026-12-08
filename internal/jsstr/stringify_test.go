package jsstr

import (
	"encoding/json"
	"testing"
)

// Every want below was printed by node (v26) for
// JSON.stringify(JSON.parse(in)).
func TestStringify(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"keeps key order", `{"b":1,"a":[2]}`, `{"b":1,"a":[2]}`},
		{"integer-like keys first, ascending",
			`{"b":1,"2":"x","a":2,"1":3,"01":4,"4294967294":5,"4294967295":6,"-1":7}`,
			`{"1":3,"2":"x","4294967294":5,"b":1,"a":2,"01":4,"4294967295":6,"-1":7}`},
		{"a duplicate key keeps its first position and its last value", `{"a":1,"b":2,"a":3}`, `{"a":3,"b":2}`},
		{"a duplicate integer key", `{"1":1,"1":2}`, `{"1":2}`},
		{"string escapes",
			`"\u0001\u001f\b\f\n\r\t\"\\\/<>&\u2028\u007f é 😀"`,
			"\"\\u0001\\u001f\\b\\f\\n\\r\\t\\\"\\\\/<>&\u2028\u007f é 😀\""},
		{"escaped keys", `{"\u0041":1,"a\nb":2}`, `{"A":1,"a\nb":2}`},
		{"1.0", `1.0`, `1`},
		{"1e2", `1e2`, `100`},
		{"-0", `-0`, `0`},
		{"overflow is Infinity, written as null", `1e400`, `null`},
		{"negative overflow", `-1e400`, `null`},
		{"0.1", `0.1`, `0.1`},
		{"1e21", `1e21`, `1e+21`},
		{"1e-7", `1e-7`, `1e-7`},
		{"long integer", `123456789012345678901234567890`, `1.2345678901234568e+29`},
		{"smallest denormal", `5e-324`, `5e-324`},
		{"upper-case exponent", `1.5E+3`, `1500`},
		{"whitespace and literals", ` [ 1 , true , false , null , {} , [] ] `, `[1,true,false,null,{},[]]`},
		{"__proto__ is an own key", `{"__proto__":1}`, `{"__proto__":1}`},
		{"nesting", `{"x":{"y":[{"z":null}]}}`, `{"x":{"y":[{"z":null}]}}`},
		// JavaScript writes "\ud800" back; a Go string cannot hold a lone
		// surrogate, so it is U+FFFD (ADR 0161).
		{"a lone surrogate becomes U+FFFD", `"\ud800"`, "\"\uFFFD\""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Stringify(json.RawMessage(c.in))
			if err != nil {
				t.Fatalf("Stringify(%s) error %v", c.in, err)
			}
			if got != c.want {
				t.Fatalf("Stringify(%s) = %s, want %s", c.in, got, c.want)
			}
		})
	}
}

// Each of these is a SyntaxError in node's JSON.parse.
func TestStringifyRejectsWhatJSONParseRejects(t *testing.T) {
	for _, in := range []string{`{"a":1,}`, `[1,]`, `01`, "\"\t\"", `{a:1}`, `'x'`, `1 2`, `NaN`, `.5`, `+1`, `1.`, `-`, `[1`, `{"a":`, ``} {
		if got, err := Stringify(json.RawMessage(in)); err == nil {
			t.Errorf("Stringify(%q) = %q, want an error", in, got)
		}
	}
}
