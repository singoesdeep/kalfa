package state

import (
	"reflect"
	"strings"
	"testing"
)

// Ports the describe('Redactor') block of tests/observability.test.ts.
//
// Artifacts exist to be read, attached to issues and pasted into chat. That
// makes them the worst possible place for a token to end up, which is why
// nothing reaches disk without passing the redactor.
//
// The TypeScript passes the environment as an object; NewRedactor takes it
// as os.Environ-style "NAME=value" entries.
func TestRedactor(t *testing.T) {
	t.Run("masks the value of a secret-looking environment variable", func(t *testing.T) {
		redactor := NewRedactor(nil, []string{"GITHUB_TOKEN=s3cr3t-value-9999", "PATH=/usr/bin"})
		result := redactor.Redact(`curl -H "Authorization: s3cr3t-value-9999" https://api`)

		if strings.Contains(result.Text, "s3cr3t-value-9999") {
			t.Errorf("text still holds the secret: %q", result.Text)
		}
		if !strings.Contains(result.Text, "[redacted:GITHUB_TOKEN]") {
			t.Errorf("text lacks the label: %q", result.Text)
		}
		if !result.Redacted {
			t.Error("Redacted = false")
		}
	})

	t.Run("leaves an env var that is not secret-looking alone", func(t *testing.T) {
		redactor := NewRedactor(nil, []string{"HOME=/home/someone"})
		if got := redactor.Redact("cd /home/someone").Text; got != "cd /home/someone" {
			t.Errorf("text = %q", got)
		}
	})

	t.Run("ignores a secret too short to distinguish from ordinary text", func(t *testing.T) {
		redactor := NewRedactor(nil, []string{"API_KEY=test"})
		if redactor.Redact("this is a test of the thing").Redacted {
			t.Error("Redacted = true")
		}
	})

	t.Run("catches well-known credential shapes that never touched the environment", func(t *testing.T) {
		redactor := NewRedactor(nil, nil)
		for _, secret := range []string{"sk-abcdefghijklmnopqrstuvwx", "ghp_abcdefghijklmnopqrstuvwxyz", "AKIAIOSFODNN7EXAMPLE"} {
			result := redactor.Redact("leaked " + secret + " here")
			if strings.Contains(result.Text, secret) {
				t.Errorf("%s: text = %q", secret, result.Text)
			}
			if !result.Redacted {
				t.Errorf("%s: Redacted = false", secret)
			}
		}
	})

	t.Run("applies user-configured patterns", func(t *testing.T) {
		redactor := NewRedactor([]string{"INTERNAL-[0-9]{4}"}, nil)
		if got := redactor.Redact("ticket INTERNAL-4821 filed").Text; got != "ticket [redacted] filed" {
			t.Errorf("text = %q", got)
		}
	})

	t.Run("survives a pattern that does not compile, and reports it separately", func(t *testing.T) {
		// NewRedactor has no error to return; not panicking is the port of
		// not.toThrow().
		if NewRedactor([]string{"([unclosed"}, nil) == nil {
			t.Fatal("NewRedactor returned nil")
		}
		if got := InvalidPatterns([]string{"([unclosed", "fine"}); !reflect.DeepEqual(got, []string{"([unclosed"}) {
			t.Errorf("InvalidPatterns = %q", got)
		}
	})

	t.Run("reports nothing redacted when nothing matched", func(t *testing.T) {
		if NewRedactor(nil, nil).Redact("ordinary output").Redacted {
			t.Error("Redacted = true")
		}
	})
}

// Ports the describe('Redactor.redactWithCoverage') block of
// tests/journal-redact.test.ts.
func TestRedactorRedactWithCoverage(t *testing.T) {
	t.Run("matches redact and maps a later match over a placeholder back to the original range", func(t *testing.T) {
		redactor := NewRedactor([]string{`a\[redacted:API_TOKEN\]z`, "q*"}, []string{"API_TOKEN=secret-value-1"})
		text := "xx asecret-value-1z yy"
		result := redactor.RedactWithCoverage(text)
		if want := redactor.Redact(text).Text; result.Text != want {
			t.Fatalf("text = %q, redact gives %q", result.Text, want)
		}
		want := [2]int{3, 4 + len("secret-value-1") + 1}
		found := false
		for _, c := range result.Covered {
			found = found || c == want
		}
		if !found {
			t.Errorf("covered = %v, want it to contain %v", result.Covered, want)
		}
	})
}

// The cases below are not in the TypeScript tests; they pin the Go-only
// decisions of ADR 0187. Every expected Covered value was printed by the
// TypeScript redactWithCoverage on Node.
func TestRedactorGoPort(t *testing.T) {
	t.Run("reports a pattern only JavaScript can run, and does not apply it", func(t *testing.T) {
		// Lookbehind: valid JavaScript, not RE2. (?i)x: valid RE2, not JavaScript.
		patterns := []string{`(?<=id=)\d+`, `(?i)secret`, `token-\d+`}
		if got := InvalidPatterns(patterns); !reflect.DeepEqual(got, []string{`(?<=id=)\d+`, `(?i)secret`}) {
			t.Errorf("InvalidPatterns = %q", got)
		}
		got := NewRedactor(patterns, nil).Redact("id=42 SECRET token-7").Text
		if got != "id=42 SECRET [redacted]" {
			t.Errorf("text = %q", got)
		}
	})

	t.Run("reports a pattern both dialects compile with different meanings", func(t *testing.T) {
		patterns := []string{`\Aabc`, `end\z`, `\p{L}+`, `\x{41}`, `\Q.\E`, `[[:alpha:]]`, `[a[:digit:]]`,
			`[]a]`, `[^]a]`, "😀{2}", "[😀]", `\d+\s\w\.\x41`, `[\]]`, `[^\]]`}
		want := patterns[:len(patterns)-3]
		if got := InvalidPatterns(patterns); !reflect.DeepEqual(got, want) {
			t.Errorf("InvalidPatterns = %q, want %q", got, want)
		}
	})

	// Review finding 20261208-214933 T2: digit escapes. V8's Annex B reads
	// `\400` as `\40` then `0` where RE2 reads one octal rune, U+0100, and reads
	// `\10` as a backreference once the pattern has ten groups where RE2 reads
	// an octal backspace.
	t.Run("reports digit escapes both dialects compile with different meanings", func(t *testing.T) {
		tenGroups := strings.Repeat("(a)", 10)
		patterns := []string{`x\400`, `[\777]`, tenGroups + `\10`, tenGroups + `[\10]`,
			`y\40`, `\377`, `\012`, `\0`, `(z)\12`, tenGroups + `\11`}
		want := patterns[:4]
		if got := InvalidPatterns(patterns); !reflect.DeepEqual(got, want) {
			t.Errorf("InvalidPatterns = %q, want %q", got, want)
		}
		cases := []struct {
			patterns   []string
			text, want string
		}{
			{[]string{`x\400`, `y\40`}, "xĀ x 0 y 0", "xĀ x 0 [redacted]0"},
			{[]string{tenGroups + `\10`}, strings.Repeat("a", 10) + "\b", strings.Repeat("a", 10) + "\b"},
			{[]string{`(z)\12`}, "z\n", "[redacted]"},
			{[]string{tenGroups + `\11`}, strings.Repeat("a", 10) + "\t", "[redacted]"},
		}
		for _, c := range cases {
			if got := NewRedactor(c.patterns, nil).Redact(c.text).Text; got != c.want {
				t.Errorf("%q on %q = %q, want %q", c.patterns, c.text, got, c.want)
			}
		}
	})

	t.Run("masks the longest secret first, and the first of equal ones by environment order", func(t *testing.T) {
		env := []string{"SHORT_TOKEN=abcdefgh", "LONG_TOKEN=abcdefgh-ijkl", "OTHER_KEY=abcdefgh", "=C:=C:\\x"}
		got := NewRedactor(nil, env).Redact("abcdefgh-ijkl abcdefgh").Text
		if got != "[redacted:LONG_TOKEN] [redacted:SHORT_TOKEN]" {
			t.Errorf("text = %q", got)
		}
	})

	t.Run("matches secret names in ASCII case only, as non-unicode /i does", func(t *testing.T) {
		env := []string{"api_key=lowercase-secret", "\u212aEY_X=kelvin-not-a-key", "PA\u017f\u017fWORD=long-s-not-a-key"}
		got := NewRedactor(nil, env).Redact("lowercase-secret kelvin-not-a-key long-s-not-a-key").Text
		if got != "[redacted:api_key] kelvin-not-a-key long-s-not-a-key" {
			t.Errorf("text = %q", got)
		}
	})

	t.Run("measures the minimum secret length in UTF-16 code units", func(t *testing.T) {
		// Four astral characters: 16 bytes, 4 runes, 8 UTF-16 units.
		env := []string{"API_TOKEN=😀😀😀😀", "SHORT_TOKEN=ééé"}
		got := NewRedactor(nil, env).Redact("😀😀😀😀 ééé").Text
		if got != "[redacted:API_TOKEN] ééé" {
			t.Errorf("text = %q", got)
		}
	})

	t.Run("redacts a PEM private key across lines", func(t *testing.T) {
		pem := "-----BEGIN RSA PRIVATE KEY-----\nMIIabc\n-----END RSA PRIVATE KEY-----"
		if got := NewRedactor(nil, nil).Redact("a " + pem + " b").Text; got != "a [redacted] b" {
			t.Errorf("text = %q", got)
		}
	})

	t.Run("coverage runs built-in patterns before user patterns", func(t *testing.T) {
		redactor := NewRedactor([]string{`\[redacted:API_TOKEN\]-x`}, []string{"API_TOKEN=supersecret"})
		text := "é supersecret-x and sk-abcdefghijklmnopqrstuvwx"
		got := redactor.RedactWithCoverage(text)
		if want := redactor.Redact(text); got.RedactionResult != want {
			t.Fatalf("coverage result %+v, redact %+v", got.RedactionResult, want)
		}
		if got.Text != "é [redacted] and [redacted]" {
			t.Fatalf("text = %q", got.Text)
		}
		want := [][2]int{{2, 13}, {20, 47}, {2, 15}}
		if !reflect.DeepEqual(got.Covered, want) {
			t.Errorf("covered = %v, want %v", got.Covered, want)
		}
	})

	t.Run("coverage ranges are UTF-16 offsets through astral and multi-byte text", func(t *testing.T) {
		// A later pattern that swallows the earlier placeholder covers the
		// whole original range it stood for.
		redactor := NewRedactor([]string{`x \[redacted:API_TOKEN\]`}, []string{"API_TOKEN=pässwörd-ü"})
		text := "日本😀 x pässwörd-ü y 😀 sk-abcdefghijklmnopqrstuvwx"
		got := redactor.RedactWithCoverage(text)
		if got.Text != "日本😀 [redacted] y 😀 [redacted]" || got.Text != redactor.Redact(text).Text {
			t.Fatalf("text = %q", got.Text)
		}
		want := [][2]int{{7, 17}, {23, 50}, {5, 17}}
		if !reflect.DeepEqual(got.Covered, want) {
			t.Errorf("covered = %v, want %v", got.Covered, want)
		}
	})

	t.Run("an empty-matching pattern gives the TypeScript text when no match is non-empty", func(t *testing.T) {
		redactor := NewRedactor([]string{`a\[redacted:API_TOKEN\]z`, "q*"}, []string{"API_TOKEN=secret-value-1"})
		got := redactor.RedactWithCoverage("xx asecret-value-1z yy")
		m := "[redacted]"
		want := m + "x" + m + "x" + m + " " + m + "[" + m + "r" + m + "e" + m + "d" + m + "a" + m + "c" + m + "t" +
			m + "e" + m + "d" + m + "]" + m + " " + m + "y" + m + "y" + m
		if got.Text != want {
			t.Errorf("text = %q, want %q", got.Text, want)
		}
		if w := [][2]int{{4, 18}, {3, 19}}; !reflect.DeepEqual(got.Covered, w) {
			t.Errorf("covered = %v, want %v", got.Covered, w)
		}
	})

	t.Run("coverage of empty text is empty", func(t *testing.T) {
		got := NewRedactor(nil, nil).RedactWithCoverage("")
		if got.Text != "" || got.Redacted || len(got.Covered) != 0 {
			t.Errorf("got %+v", got)
		}
	})
}
