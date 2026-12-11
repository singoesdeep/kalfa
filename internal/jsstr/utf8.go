package jsstr

import (
	"strings"
	"unicode/utf8"
)

// DecodeUTF8 is Buffer.from(b).toString('utf8'): b decoded as UTF-8, with
// one U+FFFD for each maximal subpart of an ill-formed sequence, as the
// WHATWG decoder and Node do. A lead byte followed by valid continuation
// bytes that stop short ("e2 82" then "A") is one U+FFFD; a byte that can
// never start a character (80..BF, C0, C1, F5..FF) is one U+FFFD on its own;
// a second byte outside the range its lead allows (E0 needs A0..BF, ED
// 80..9F, F0 90..BF, F4 80..8F) ends the subpart at the lead.
//
// strings.ToValidUTF8 replaces a whole run of invalid bytes with a single
// U+FFFD, and utf8.DecodeRune one per byte; neither matches Node.
func DecodeUTF8(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var out strings.Builder
	out.Grow(len(b) + 8)
	for i := 0; i < len(b); {
		c := b[i]
		if c < utf8.RuneSelf {
			out.WriteByte(c)
			i++
			continue
		}
		need, lo, hi := leadByte(c)
		if need == 0 {
			out.WriteRune(utf8.RuneError)
			i++
			continue
		}
		j := i + 1
		complete := true
		for k := 0; k < need; k++ {
			if j >= len(b) || b[j] < lo || b[j] > hi {
				complete = false
				break
			}
			lo, hi = 0x80, 0xBF
			j++
		}
		if complete {
			out.Write(b[i:j])
		} else {
			out.WriteRune(utf8.RuneError)
		}
		i = j
	}
	return out.String()
}

// leadByte returns how many continuation bytes c needs and the range its
// first continuation byte must fall in. need is 0 when c cannot start a
// multi-byte character.
func leadByte(c byte) (need int, lo, hi byte) {
	switch {
	case c >= 0xC2 && c <= 0xDF:
		return 1, 0x80, 0xBF
	case c == 0xE0:
		return 2, 0xA0, 0xBF
	case c == 0xED:
		return 2, 0x80, 0x9F
	case c >= 0xE1 && c <= 0xEF:
		return 2, 0x80, 0xBF
	case c == 0xF0:
		return 3, 0x90, 0xBF
	case c == 0xF4:
		return 3, 0x80, 0x8F
	case c >= 0xF1 && c <= 0xF3:
		return 3, 0x80, 0xBF
	}
	return 0, 0, 0
}

// UTF8Decoder is Node's StringDecoder('utf8'): it decodes bytes that arrive
// in pieces, keeping a character split across two writes whole. The
// concatenation of every Write and End equals DecodeUTF8 of all the bytes,
// as it does in Node. The zero value is ready to use.
//
// Like Node, it holds back a trailing lead byte and the bytes after it when
// the lead byte's length says more are to come, whether or not they are
// valid so far; where a write ends on such a tail, Node and this decoder
// may place a U+FFFD in different writes, never in a different position of
// the whole.
type UTF8Decoder struct {
	pending []byte
}

// Write decodes b after what was held back, holding back an incomplete
// character at the end.
func (d *UTF8Decoder) Write(b []byte) string {
	data := b
	if len(d.pending) > 0 {
		data = append(d.pending, b...)
		d.pending = nil
	}
	cut := len(data) - incompleteTail(data)
	if cut < len(data) {
		d.pending = append([]byte(nil), data[cut:]...)
	}
	return DecodeUTF8(data[:cut])
}

// End decodes what was held back: an incomplete character becomes U+FFFD.
func (d *UTF8Decoder) End() string {
	if len(d.pending) == 0 {
		return ""
	}
	s := DecodeUTF8(d.pending)
	d.pending = nil
	return s
}

// incompleteTail is how many bytes at the end of data start a character
// whose lead byte announces more bytes than data holds, as Node's
// utf8CheckIncomplete counts them: it looks back at most three bytes for a
// lead byte (110xxxxx, 1110xxxx or 11110xxx) past continuation bytes.
// A lead byte never continues an earlier character, so decoding the bytes
// before it on their own gives the same characters as decoding them all.
func incompleteTail(data []byte) int {
	for k := 1; k <= 3 && k <= len(data); k++ {
		c := data[len(data)-k]
		if c&0xC0 == 0x80 {
			continue // a continuation byte: keep looking for its lead
		}
		var size int
		switch {
		case c&0xE0 == 0xC0:
			size = 2
		case c&0xF0 == 0xE0:
			size = 3
		case c&0xF8 == 0xF0:
			size = 4
		}
		if size > k {
			return k
		}
		return 0
	}
	return 0
}
