package jsstr

import (
	"strings"
	"testing"
)

const fffd = "\uFFFD"

// Every want below was printed by node (v26) for
// Buffer.from(in).toString('utf8').
func TestDecodeUTF8(t *testing.T) {
	cases := []struct {
		name string
		in   []byte
		want string
	}{
		{"valid", []byte("é😀a"), "é😀a"},
		{"a truncated sequence before ASCII is one U+FFFD", []byte{0xE2, 0x82, 0x41}, fffd + "A"},
		{"adjacent Latin-1 bytes are one U+FFFD each", []byte{0xE9, 0xE9}, fffd + fffd},
		{"a surrogate encoding is three", []byte{0xED, 0xA0, 0x80}, fffd + fffd + fffd},
		{"an overlong two-byte form is two", []byte{0xC0, 0x80}, fffd + fffd},
		{"past U+10FFFF is four", []byte{0xF4, 0x90, 0x80, 0x80}, strings.Repeat(fffd, 4)},
		{"a truncated four-byte sequence at the end is one", []byte{0xF0, 0x9F, 0x98}, fffd},
		{"a truncated four-byte sequence before ASCII is one", []byte{0xF0, 0x9F, 0x98, 0x41}, fffd + "A"},
		{"an overlong three-byte form is three", []byte{0xE0, 0x80, 0x80}, fffd + fffd + fffd},
		{"FF is one", []byte{0xFF, 0x41}, fffd + "A"},
		{"a five-byte form is five", []byte{0xF8, 0x88, 0x80, 0x80, 0x80}, strings.Repeat(fffd, 5)},
		{"a stray continuation byte", []byte{0x61, 0x80, 0x62}, "a" + fffd + "b"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := DecodeUTF8(c.in); got != c.want {
				t.Errorf("DecodeUTF8(% x) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

// Every want below was printed by node (v26) as the concatenation of
// StringDecoder('utf8') writes of the chunks and its end().
func TestUTF8Decoder(t *testing.T) {
	cases := []struct {
		name   string
		chunks [][]byte
		want   string
	}{
		{"a character split across every byte", [][]byte{{0xF0}, {0x9F}, {0x98}, {0x80}}, "😀"},
		{"a truncated sequence then ASCII", [][]byte{{0xE2, 0x82}, {0x41}}, fffd + "A"},
		{"a lead byte then ASCII", [][]byte{{0xE2}, {0x41}}, fffd + "A"},
		{"a truncated sequence then a lead byte at the end", [][]byte{{0xE2, 0x82}, {0xE2}}, fffd + fffd},
		{"a split character then Latin-1 bytes", [][]byte{{0xF0, 0x9F}, {0x98, 0x80, 0xE9, 0xE9}}, "😀" + fffd + fffd},
		{"Latin-1 bytes then a held lead byte", [][]byte{{0xE9, 0xE9, 0xE2}, {0x41}}, fffd + fffd + fffd + "A"},
		{"a surrogate encoding split after its lead", [][]byte{{0xED}, {0xA0, 0x80}}, fffd + fffd + fffd},
		{"a surrogate encoding split before its last byte", [][]byte{{0xED, 0xA0}, {0x80}}, fffd + fffd + fffd},
		{"a held invalid tail decoded at end", [][]byte{{0xED, 0xA0}}, fffd + fffd},
		{"an overlong tail", [][]byte{{0xF0, 0x80}, {0x80, 0x80}}, strings.Repeat(fffd, 4)},
		{"a truncated character at end", [][]byte{{0xF0, 0x9F, 0x98}}, fffd},
		{"a truncated sequence then a whole character", [][]byte{{0xE2, 0x82}, {0xE2, 0x82, 0xAC}}, fffd + "€"},
		{"a lone lead byte repeated", [][]byte{{0xC2}, {0xC2}, {0xA9}}, fffd + "©"},
		{"a stray continuation byte", [][]byte{{0x80}}, fffd},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var d UTF8Decoder
			var got strings.Builder
			var all []byte
			for _, chunk := range c.chunks {
				got.WriteString(d.Write(chunk))
				all = append(all, chunk...)
			}
			got.WriteString(d.End())
			if got.String() != c.want {
				t.Errorf("decoded %q, want %q", got.String(), c.want)
			}
			if whole := DecodeUTF8(all); whole != c.want {
				t.Errorf("DecodeUTF8 of the whole = %q, want %q", whole, c.want)
			}
		})
	}

	t.Run("holds back a split character until it completes", func(t *testing.T) {
		var d UTF8Decoder
		if got := d.Write([]byte{0x61, 0xE2, 0x82}); got != "a" {
			t.Errorf("first write %q", got)
		}
		if got := d.Write([]byte{0xAC}); got != "€" {
			t.Errorf("second write %q", got)
		}
		if got := d.End(); got != "" {
			t.Errorf("end %q", got)
		}
	})
}

// Every want below was printed by node (v26) for s.toLowerCase().
func TestToLowerCase(t *testing.T) {
	cases := []struct{ in, want string }{
		{"ABC", "abc"},
		{"İSTANBUL", "i\u0307stanbul"},
		{"Σ", "σ"},
		{"ΑΣΣ", "ασς"},
		{"A.Σ", "a.ς"},
		{"AΣ'", "aς'"},
		{"AΣ'B", "aσ'b"},
		{"AΣ\u0301", "aς\u0301"},
		{"AΣ\u0301b", "aσ\u0301b"},
		{"1Σ", "1σ"},
		{"ΣA", "σa"},
		{"AΣ1", "aς1"},
		{"AΣ:B", "aσ:b"},
		{"AΣ\u00ADx", "aσ\u00ADx"},
		{"AΣ\u00AD", "aς\u00AD"},
		{"aʼΣ", "aʼς"},
		{"ǅΣ", "ǆς"},
		{"ʰΣ", "ʰσ"},
		{"AʰΣ", "aʰς"},
		{"AΣʰa", "aσʰa"},
		{"AΣʰ", "aςʰ"},
	}
	for _, c := range cases {
		if got := ToLowerCase(c.in); got != c.want {
			t.Errorf("ToLowerCase(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
