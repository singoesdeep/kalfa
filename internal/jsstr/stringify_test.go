package jsstr

import (
	"encoding/json"
	"math"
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

// Every want below was printed by node for
// JSON.stringify(JSON.parse(in), null, indent).
func TestStringifyIndent(t *testing.T) {
	cases := []struct{ name, in, indent, want string }{
		{"empty object", `{}`, "  ", `{}`},
		{"empty array", `[]`, "  ", `[]`},
		{"nesting, with empty containers inline",
			`{"a":{},"b":[],"c":[1,{"d":null}]}`, "  ",
			"{\n  \"a\": {},\n  \"b\": [],\n  \"c\": [\n    1,\n    {\n      \"d\": null\n    }\n  ]\n}"},
		{"integer-like keys first",
			`{"b":1,"2":"x","a":[2]}`, "  ",
			"{\n  \"2\": \"x\",\n  \"b\": 1,\n  \"a\": [\n    2\n  ]\n}"},
		{"no HTML escaping, U+2028 raw, JavaScript numbers",
			`{"k":"<&>\u2028","n":1e21}`, "  ",
			"{\n  \"k\": \"<&>\u2028\",\n  \"n\": 1e+21\n}"},
		{"tab indent", `[[[]]]`, "\t", "[\n\t[\n\t\t[]\n\t]\n]"},
		{"empty indent is minified", `{"a":[1]}`, "", `{"a":[1]}`},
		{"a scalar", `7`, "  ", `7`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := StringifyIndent(json.RawMessage(c.in), c.indent)
			if err != nil {
				t.Fatalf("StringifyIndent(%s) error %v", c.in, err)
			}
			if got != c.want {
				t.Fatalf("StringifyIndent(%s) = %q, want %q", c.in, got, c.want)
			}
		})
	}
	if got, err := StringifyIndent(json.RawMessage(`{"a":1,}`), "  "); err == nil {
		t.Errorf("StringifyIndent of invalid JSON = %q, want an error", got)
	}
}

func TestObject(t *testing.T) {
	t.Run("a key set again keeps its first position and takes the new value", func(t *testing.T) {
		o := NewObject()
		o.Set("b", 1)
		o.Set("a", 2)
		o.Set("b", 3)
		if got := Encode(o); got != `{"b":3,"a":2}` {
			t.Fatalf("Encode = %s", got)
		}
		if v, ok := o.Get("b"); !ok || v != 3 {
			t.Fatalf("Get(b) = %v, %v", v, ok)
		}
		if _, ok := o.Get("c"); ok {
			t.Fatal("Get(c) reported an absent key")
		}
		if o.Len() != 2 {
			t.Fatalf("Len = %d", o.Len())
		}
	})
	t.Run("Keys puts integer-like keys first, ascending", func(t *testing.T) {
		o := NewObject()
		for _, k := range []string{"z", "10", "a", "2", "01"} {
			o.Set(k, nil)
		}
		got := o.Keys()
		want := []string{"2", "10", "z", "a", "01"}
		if len(got) != len(want) {
			t.Fatalf("Keys = %v", got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("Keys = %v, want %v", got, want)
			}
		}
	})
	t.Run("__proto__ is an own key", func(t *testing.T) {
		v, err := Parse([]byte(`{"__proto__":{"polluted":true},"x":1}`))
		if err != nil {
			t.Fatal(err)
		}
		o := v.(*Object)
		if _, ok := o.Get("__proto__"); !ok {
			t.Fatal("__proto__ missing")
		}
		if got := Encode(o); got != `{"__proto__":{"polluted":true},"x":1}` {
			t.Fatalf("Encode = %s", got)
		}
	})
	t.Run("MarshalJSON keeps the order inside encoding/json", func(t *testing.T) {
		o := NewObject()
		o.Set("b", "<&>")
		o.Set("a", 1)
		raw, err := json.Marshal(map[string]any{"o": o})
		if err != nil {
			t.Fatal(err)
		}
		got, err := Stringify(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got != `{"o":{"b":"<&>","a":1}}` {
			t.Fatalf("got %s", got)
		}
	})
}

func TestParse(t *testing.T) {
	v, err := Parse([]byte(`{"a":[1,"x",null,true],"a":2.50}`))
	if err != nil {
		t.Fatal(err)
	}
	o, ok := v.(*Object)
	if !ok {
		t.Fatalf("Parse returned %T", v)
	}
	if n, _ := o.Get("a"); n != json.Number("2.50") {
		t.Fatalf("a = %#v", n)
	}
	if got := Encode(v); got != `{"a":2.5}` {
		t.Fatalf("Encode = %s", got)
	}
	for _, bad := range []string{``, `{"a":1,}`, `1 2`, `{'a':1}`} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("Parse(%q) succeeded", bad)
		}
	}
}

func TestEncode(t *testing.T) {
	cases := []struct {
		name string
		in   any
		want string
	}{
		{"float64 in JavaScript form", 1e21, `1e+21`},
		{"a non-finite float64 is null", math.Inf(1), `null`},
		{"int", 42, `42`},
		{"no HTML escaping", "<&>", `"<&>"`},
		{"array", []any{nil, false, "s", json.Number("1.0")}, `[null,false,"s",1]`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Encode(c.in); got != c.want {
				t.Fatalf("Encode(%v) = %s, want %s", c.in, got, c.want)
			}
		})
	}
	t.Run("an unconverted Go type panics", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Fatal("no panic")
			}
		}()
		Encode(struct{}{})
	})
}

func TestFromGo(t *testing.T) {
	type inner struct {
		Z int    `json:"z"`
		A string `json:"a"`
	}
	cases := []struct {
		name string
		in   any
		want string
	}{
		{"struct fields keep declaration order", inner{Z: 1, A: "<b>"}, `{"z":1,"a":"<b>"}`},
		{"map keys are sorted", map[string]int{"b": 1, "a": 2}, `{"a":2,"b":1}`},
		{"raw JSON keeps its order", json.RawMessage(`{"b":1,"a":0.10}`), `{"b":1,"a":0.1}`},
		{"a top-level NaN is null", math.NaN(), `null`},
		{"nil is null", nil, `null`},
		{"a float", 1e-7, `1e-7`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v, err := FromGo(c.in)
			if err != nil {
				t.Fatal(err)
			}
			if got := Encode(v); got != c.want {
				t.Fatalf("Encode(FromGo(%v)) = %s, want %s", c.in, got, c.want)
			}
		})
	}
	if _, err := FromGo([]float64{math.NaN()}); err == nil {
		t.Error("FromGo of a nested NaN succeeded")
	}
}

// Every want below was printed by node (v26) for JSON.stringify(v) and
// JSON.stringify(v, null, 2) of the JavaScript value the Go value stands for.
func TestMarshal(t *testing.T) {
	type rule struct {
		Deny []string `json:"deny"`
		Note string   `json:"note"`
	}
	v := rule{Deny: []string{"Bash(rm <a> & b)", "x\u2028y\u2029z"}, Note: ""}
	got, err := Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if want := "{\"deny\":[\"Bash(rm <a> & b)\",\"x\u2028y\u2029z\"],\"note\":\"\"}"; got != want {
		t.Errorf("Marshal = %q, want %q", got, want)
	}
	got, err = MarshalIndent(v, "  ")
	if err != nil {
		t.Fatal(err)
	}
	if want := "{\n  \"deny\": [\n    \"Bash(rm <a> & b)\",\n    \"x\u2028y\u2029z\"\n  ],\n  \"note\": \"\"\n}"; got != want {
		t.Errorf("MarshalIndent = %q, want %q", got, want)
	}
	if got, _ := MarshalIndent(map[string]any{}, "  "); got != "{}" {
		t.Errorf("MarshalIndent({}) = %q", got)
	}
	if _, err := Marshal(func() {}); err == nil {
		t.Error("Marshal of a func succeeded")
	}
}
