package gates

import (
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/config"
)

// Ports tests/protected.test.ts.
//
// The failure this guards against, observed live: handed a test suite that was
// mathematically impossible to satisfy, the builder relaxed an assertion and
// wrote a decision record containing a correct impossibility proof. The
// reviewer read the rationale and passed it without checking the claim.
//
// That call was defensible. What it reveals is not: a builder that fabricates
// a plausible rationale for weakening a test looks identical from the
// reviewer's seat. So detection is mechanical, and the human always hears
// about it.

func TestGlobToRegExp(t *testing.T) {
	t.Run("matches a plain filename", func(t *testing.T) {
		if !GlobToRegExp("check.mjs").MatchString("check.mjs") {
			t.Error("check.mjs should match check.mjs")
		}
		if GlobToRegExp("check.mjs").MatchString("src/check.mjs") {
			t.Error("check.mjs should not match src/check.mjs")
		}
	})

	t.Run("lets * stay within one path segment", func(t *testing.T) {
		re := GlobToRegExp("src/*.ts")
		if !re.MatchString("src/a.ts") {
			t.Error("src/a.ts should match")
		}
		if re.MatchString("src/nested/a.ts") {
			t.Error("src/nested/a.ts should not match")
		}
	})

	t.Run("lets ** cross directories, and match none of them", func(t *testing.T) {
		re := GlobToRegExp("**/*.test.ts")
		for _, s := range []string{"a.test.ts", "src/a.test.ts", "src/deep/nested/a.test.ts"} {
			if !re.MatchString(s) {
				t.Errorf("%s should match", s)
			}
		}
		if re.MatchString("src/a.ts") {
			t.Error("src/a.ts should not match")
		}
	})

	t.Run("treats dots as literals rather than wildcards", func(t *testing.T) {
		if GlobToRegExp("a.test.ts").MatchString("axtestxts") {
			t.Error("axtestxts should not match a.test.ts")
		}
	})
}

// TestGlobToRegExpMatchesJavaScript pins answers the JavaScript RegExp gave
// (npx tsx against src/gates/protected.ts) where RE2 left alone would differ
// or where the escaping matters. See ADR 0169.
func TestGlobToRegExpMatchesJavaScript(t *testing.T) {
	cases := []struct {
		pattern, path string
		want          bool
	}{
		// Case-insensitive, but only by JavaScript's canonicalisation: no
		// long s for s, no Kelvin sign for k, no Angstrom sign for å, and the
		// iota-subscript forms keep their case.
		{"**/check.*", "CHECK.JS", true},
		{"**/tests/**", "teſts/a", false},
		{"**/check.*", "checK.js", false},
		{"ſ", "s", false},
		{"é", "É", true},
		{"Å", "å", false},
		{"å", "Å", false},
		{"µ", "μ", true},
		{"ᾳ", "ᾼ", false},
		// `.` stops at every JavaScript line terminator, but not at U+0085;
		// [^/] stops at none of them.
		{"**/check.*", "a\nb/check.js", false},
		{"**/check.*", "a\rb/check.js", false},
		{"**/check.*", "a b/check.js", false},
		{"**/check.*", "a b/check.js", false},
		{"**/check.*", "a\u0085b/check.js", true},
		{"*", "a\nb", true},
		// Regex syntax in a glob is literal.
		{"a$b", "a$b", true},
		{"x{1}", "x{1}", true},
		{"(a|b)", "(a|b)", true},
		{"[ab]", "[ab]", true},
		{"[ab]", "a", false},
		{"a+", "a+", true},
		{"a+", "aa", false},
		{"a^b", "a^b", true},
		{`a\b`, `a\b`, true},
		// `**` forms.
		{"**", "a/b", true},
		{"**x", "a/bx", true},
		{"a/**/b", "a/b", true},
		{"a/**/b", "a/x/y/b", true},
		{"***", "a/b", true},
	}
	for _, c := range cases {
		if got := GlobToRegExp(c.pattern).MatchString(c.path); got != c.want {
			t.Errorf("GlobToRegExp(%q).MatchString(%q) = %v, JavaScript says %v", c.pattern, c.path, got, c.want)
		}
	}
}

// TestGlobToRegExpQuestionMarkOnAstralCharacters pins JavaScript's answers
// for `?` against astral characters: without the u flag `?` consumes one
// UTF-16 unit, so an emoji takes two of them, or one next to a star. See ADR
// 0169.
func TestGlobToRegExpQuestionMarkOnAstralCharacters(t *testing.T) {
	const e = "\U0001F600"
	cases := []struct {
		pattern, path string
		want          bool
	}{
		{"?", e, false},
		{"??", e, true},
		{"?x", e + "x", false},
		{"??x", e + "x", true},
		{"*?", e, true},
		{"?*", e, true},
		{"???", e, false},
		{"???", e + "x", true},
		{"x?y", "x" + e + "y", false},
		{"?/?", e + "/" + e, false},
		{"??/??", e + "/" + e, true},
		{"**/?", "a/" + e, false},
		{"**/??", "a/" + e, true},
		{"?**", e, true},
		{"?**/x", e + "/x", true},
		{"?**/x", "x", false},
		{"?" + e, e + e, false},
		{"??" + e, e + e, true},
		{"a" + e + "*", "a" + e + e, true},
	}
	for _, c := range cases {
		if got := GlobToRegExp(c.pattern).MatchString(c.path); got != c.want {
			t.Errorf("GlobToRegExp(%q).MatchString(%q) = %v, JavaScript says %v", c.pattern, c.path, got, c.want)
		}
	}
}

// TestGlobToRegExpCompilesLongPatterns guards the two-state translation of
// `?` against blowing up: it is composed by halves, so it stays polynomial.
func TestGlobToRegExpCompilesLongPatterns(t *testing.T) {
	for _, p := range []string{strings.Repeat("?", 64), strings.Repeat("*?", 20), strings.Repeat("?*", 32), strings.Repeat("**?", 30), strings.Repeat("**/", 20)} {
		re := GlobToRegExp(p)
		if len(re.String()) > 1<<20 {
			t.Errorf("GlobToRegExp(%q) is %d bytes", p, len(re.String()))
		}
	}
	if !GlobToRegExp(strings.Repeat("?", 64)).MatchString(strings.Repeat("\U0001F600", 32)) {
		t.Error("64 ? should match 32 emoji")
	}
	if GlobToRegExp(strings.Repeat("?", 64)).MatchString(strings.Repeat("\U0001F600", 31) + "x") {
		t.Error("64 ? should not match 63 units")
	}
}

func TestIsProtected(t *testing.T) {
	t.Run("recognises the usual test layouts out of the box", func(t *testing.T) {
		for _, path := range []string{
			"src/thing.test.ts",
			"src/thing.spec.js",
			"test/helpers.py",
			"tests/integration/api.rb",
			"src/__tests__/thing.tsx",
			"check.mjs",
		} {
			if !IsProtected(path, DefaultProtectedPaths) {
				t.Errorf("%s should be protected", path)
			}
		}
	})

	t.Run("leaves ordinary source alone", func(t *testing.T) {
		for _, path := range []string{"src/index.ts", "README.md", "src/testing-utils.ts", "contest.js"} {
			if IsProtected(path, DefaultProtectedPaths) {
				t.Errorf("%s should not be protected", path)
			}
		}
	})

	t.Run("normalises Windows separators, since git and the OS disagree", func(t *testing.T) {
		if !IsProtected(`src\__tests__\a.ts`, DefaultProtectedPaths) {
			t.Error(`src\__tests__\a.ts should be protected`)
		}
		if !IsProtected(`src\x.test.ts`, DefaultProtectedPaths) {
			t.Error(`src\x.test.ts should be protected`)
		}
	})

	t.Run("matches nothing when the feature is switched off", func(t *testing.T) {
		if got := ProtectedAmong([]string{"src/a.test.ts"}, []string{}); !reflect.DeepEqual(got, []string{}) {
			t.Errorf("ProtectedAmong = %#v, want []string{}", got)
		}
		for _, path := range []string{"src/a.test.ts", "check.mjs", "", "anything"} {
			if IsProtected(path, nil) || IsProtected(path, []string{}) {
				t.Errorf("%q should not be protected with no patterns", path)
			}
		}
	})
}

func TestDefaultProtectedPathsIsTheConfigList(t *testing.T) {
	if !reflect.DeepEqual(DefaultProtectedPaths, config.DefaultProtectedPaths) {
		t.Errorf("DefaultProtectedPaths = %v", DefaultProtectedPaths)
	}
	want := []string{"**/*.test.*", "**/*.spec.*", "**/test/**", "**/tests/**", "**/__tests__/**", "**/check.*", "**/conftest.py"}
	if !reflect.DeepEqual(DefaultProtectedPaths, want) {
		t.Errorf("DefaultProtectedPaths = %v, want %v", DefaultProtectedPaths, want)
	}
}

func TestProtectedAmong(t *testing.T) {
	t.Run("returns only the protected files, preserving order", func(t *testing.T) {
		changed := []string{"src/a.ts", "src/a.test.ts", "README.md", "tests/b.js"}
		want := []string{"src/a.test.ts", "tests/b.js"}
		if got := ProtectedAmong(changed, DefaultProtectedPaths); !reflect.DeepEqual(got, want) {
			t.Errorf("ProtectedAmong = %v, want %v", got, want)
		}
	})
}

func TestProtectedPathsCallout(t *testing.T) {
	callout := ProtectedPathsCallout([]string{"src/a.test.ts"})
	match := func(t *testing.T, pattern string) {
		t.Helper()
		if !regexp.MustCompile(pattern).MatchString(callout) {
			t.Errorf("callout does not match /%s/", pattern)
		}
	}

	t.Run("names the files so the reviewer cannot miss them", func(t *testing.T) {
		if !strings.Contains(callout, "src/a.test.ts") {
			t.Error("callout does not name src/a.test.ts")
		}
	})

	t.Run("tells the reviewer to verify a justification, not weigh it", func(t *testing.T) {
		match(t, `verify the justification independently`)
		match(t, `Do not accept it\s+because it is well argued`)
	})

	t.Run("names the exact trap: a convincing argument for a bad change", func(t *testing.T) {
		match(t, `convincing explanation for weakening a test\s+is exactly what a wrong change looks like`)
	})

	t.Run("asks for the before and after to be quoted, not summarised", func(t *testing.T) {
		match(t, `Quote the before and after`)
	})

	t.Run("still allows legitimate test changes, and says which they are", func(t *testing.T) {
		match(t, `Legitimate reasons exist`)
		match(t, `a test that encoded\s+a bug`)
	})
}

// TestProtectedPathsCalloutBytes compares the whole callout with the string
// protectedPathsCallout(['src/a.test.ts', 'tests/b.js']) returned, captured
// with npx tsx and pasted as JSON.
func TestProtectedPathsCalloutBytes(t *testing.T) {
	const want = "\n## This diff modifies protected files\n\n- `src/a.test.ts`\n- `tests/b.js`\n\nThese are tests or checks — the things that are supposed to be judging the\nwork, not moving with it. Treat every change to them as suspect until you\nhave checked it yourself:\n\n1. Read the actual change. Was an assertion removed, loosened, skipped, or\n   its tolerance widened? Quote the before and after.\n2. If the worker justified it — in the diff, in a decision record, or in a\n   comment — **verify the justification independently**. Do not accept it\n   because it is well argued. A convincing explanation for weakening a test\n   is exactly what a wrong change looks like, and reviewers have been\n   talked into passing one before.\n3. A test changed to match the implementation, rather than the\n   implementation changed to match the test, is a blocker unless the test\n   was demonstrably wrong — and \"demonstrably\" means you followed the\n   reasoning and it held, not that it sounded right.\n\nLegitimate reasons exist: a new test for new behaviour, a test that encoded\na bug, an interface that genuinely changed. Say which one applies and how\nyou confirmed it."
	if got := ProtectedPathsCallout([]string{"src/a.test.ts", "tests/b.js"}); got != want {
		t.Errorf("callout differs from the TypeScript output\n got: %q\nwant: %q", got, want)
	}
}
