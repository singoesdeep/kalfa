package jsstr

import (
	"math"
	"testing"
)

func TestNumber(t *testing.T) {
	cases := []struct {
		in   string
		want float64
	}{
		{"", 0},
		{"   ", 0},
		{" 1500 ", 1500},
		{"-2.5e3", -2500},
		{".5", 0.5},
		{"5.", 5},
		{"+Infinity", math.Inf(1)},
		{"-Infinity", math.Inf(-1)},
		{"0x10", 16},
		{"0b101", 5},
		{"0o17", 15},
		{"1e400", math.Inf(1)},
	}
	for _, c := range cases {
		if got := Number(c.in); got != c.want {
			t.Errorf("Number(%q) = %v, want %v", c.in, got, c.want)
		}
	}
	for _, in := range []string{"abc", "1_000", "-0x10", "0x", "1e", ".", "infinity", "12px"} {
		if got := Number(in); !math.IsNaN(got) {
			t.Errorf("Number(%q) = %v, want NaN", in, got)
		}
	}
}
