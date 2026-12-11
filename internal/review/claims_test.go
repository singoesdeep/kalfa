package review

import (
	"reflect"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/types"
)

func sp(s string) *string { return &s }

func claimPtr(c types.ReviewClaim) *types.ReviewClaim { return &c }

// claim is the tests' claim() helper: a blocker that claims the diff
// changed src/a.test.ts.
func claim(over func(*types.ReviewFinding)) types.ReviewFinding {
	f := types.ReviewFinding{
		Severity: "blocker",
		Summary:  "the test file was weakened",
		File:     sp("src/a.test.ts"),
		Claim:    claimPtr(types.ClaimFileChanged),
	}
	if over != nil {
		over(&f)
	}
	return f
}

func TestNormalizeClaimPath(t *testing.T) {
	eq := func(t *testing.T, in, want string) {
		t.Helper()
		if got := NormalizeClaimPath(in); got != want {
			t.Errorf("NormalizeClaimPath(%q) = %q, want %q", in, got, want)
		}
	}
	t.Run("strips the decorations a model writes around a path", func(t *testing.T) {
		eq(t, "`src/a.ts`", "src/a.ts")
		eq(t, `"src/a.ts"`, "src/a.ts")
		eq(t, "./src/a.ts", "src/a.ts")
		eq(t, "  src/a.ts  ", "src/a.ts")
	})
	t.Run("strips the a/ and b/ prefixes of the diff it was reading", func(t *testing.T) {
		eq(t, "b/src/a.ts", "src/a.ts")
	})
	t.Run("drops a line, and a line:column, reference", func(t *testing.T) {
		eq(t, "src/a.ts:42", "src/a.ts")
		eq(t, "src/a.ts:42:9", "src/a.ts")
	})
	t.Run("normalizes windows separators, since git never uses them", func(t *testing.T) {
		eq(t, `src\a.ts`, "src/a.ts")
	})
	// Not a TypeScript case: pins JavaScript's trim and the order of the
	// replacements.
	t.Run("go: trims javascript whitespace and strips leading slashes", func(t *testing.T) {
		eq(t, "\ufeff\u00a0/abs/repo/src/a.ts\u3000", "abs/repo/src/a.ts")
		eq(t, "'a/b.ts:1:2'", "b.ts")
		eq(t, "src/a.ts:x", "src/a.ts:x")
	})
}

func TestPathsMatch(t *testing.T) {
	is := func(t *testing.T, claimPath, changed string, want bool) {
		t.Helper()
		if got := PathsMatch(claimPath, changed); got != want {
			t.Errorf("PathsMatch(%q, %q) = %v, want %v", claimPath, changed, got, want)
		}
	}
	t.Run("matches identical paths, case-insensitively", func(t *testing.T) {
		is(t, "src/a.ts", "src/a.ts", true)
		is(t, "SRC/A.ts", "src/a.ts", true)
	})
	t.Run("matches when one path is a suffix of the other", func(t *testing.T) {
		is(t, "home/you/repo/src/a.ts", "src/a.ts", true)
		is(t, "a.ts", "src/a.ts", true)
	})
	t.Run("matches a bare filename against the file anywhere in the tree", func(t *testing.T) {
		is(t, "a.test.ts", "packages/core/a.test.ts", true)
	})
	t.Run("matches a directory claim against anything under it", func(t *testing.T) {
		is(t, "tests/", "tests/unit/a.ts", true)
		is(t, "tests/", "src/tests/a.ts", true)
		is(t, "tests/", "src/a.ts", false)
	})
	t.Run("does not match a different file", func(t *testing.T) {
		is(t, "src/a.ts", "src/b.ts", false)
	})
	t.Run("does not match on a partial filename", func(t *testing.T) {
		is(t, "b.ts", "lib.ts", false)
	})
}

func TestCheckClaim(t *testing.T) {
	t.Run("supports a claim about a file the diff really touches", func(t *testing.T) {
		check := CheckClaim(claim(nil), []string{"src/a.test.ts", "src/a.ts"})
		if check.Status != "supported" {
			t.Errorf("status = %q", check.Status)
		}
	})
	t.Run("refutes a claim about a file the diff never touched", func(t *testing.T) {
		check := CheckClaim(claim(nil), []string{"src/a.ts"})
		if check.Status != "unsupported" {
			t.Errorf("status = %q", check.Status)
		}
		if check.Reason == nil || !strings.Contains(*check.Reason, "src/a.test.ts") {
			t.Errorf("reason = %v", check.Reason)
		}
	})
	t.Run("leaves a finding alone when the reviewer did not claim a change", func(t *testing.T) {
		check := CheckClaim(claim(func(f *types.ReviewFinding) { f.Claim = claimPtr(types.ClaimOther) }), []string{"src/a.ts"})
		if check.Status != "unverifiable" {
			t.Errorf("status = %q", check.Status)
		}
	})
	t.Run("never refutes an unclassified finding, however specific it is", func(t *testing.T) {
		unlabelled := claim(func(f *types.ReviewFinding) { f.Claim = nil; f.File = sp("src/never-touched.ts") })
		if got := CheckClaim(unlabelled, []string{"src/a.ts"}).Status; got != "unverifiable" {
			t.Errorf("status = %q", got)
		}
	})
	t.Run("cannot refute a claim that names no file", func(t *testing.T) {
		if got := CheckClaim(claim(func(f *types.ReviewFinding) { f.File = nil }), []string{"src/a.ts"}).Status; got != "unverifiable" {
			t.Errorf("no file: status = %q", got)
		}
		if got := CheckClaim(claim(func(f *types.ReviewFinding) { f.File = sp("   ") }), []string{"src/a.ts"}).Status; got != "unverifiable" {
			t.Errorf("blank file: status = %q", got)
		}
	})
	// Not a TypeScript case: the exact reasons.
	t.Run("go: reasons are byte-identical", func(t *testing.T) {
		got := CheckClaim(claim(nil), []string{"src/a.ts", "b"})
		want := types.ClaimCheck{Status: "unsupported", Reason: sp("claims this diff changed `src/a.test.ts`, but git shows it untouched (2 file(s) changed)")}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %+v", got)
		}
		got = CheckClaim(claim(nil), []string{`src\a.test.ts`})
		if got.Reason == nil || *got.Reason != `src\a.test.ts is in the diff` {
			t.Errorf("supported reason = %v", got.Reason)
		}
		got = CheckClaim(claim(func(f *types.ReviewFinding) { f.File = sp("``") }), nil)
		if !reflect.DeepEqual(got, types.ClaimCheck{Status: "unverifiable"}) {
			t.Errorf("decoration-only path: %+v", got)
		}
	})
}

func TestCheckFindings(t *testing.T) {
	findings := func() []types.ReviewFinding {
		return []types.ReviewFinding{
			claim(func(f *types.ReviewFinding) { f.Summary = "invented"; f.File = sp("src/ghost.test.ts") }),
			claim(func(f *types.ReviewFinding) { f.Summary = "real"; f.File = sp("src/a.ts") }),
			claim(func(f *types.ReviewFinding) {
				f.Summary = "behavioural"
				f.Claim = claimPtr(types.ClaimOther)
				f.File = sp("src/ghost.ts")
			}),
		}
	}
	summaries := func(fs []types.ReviewFinding) []string {
		out := []string{}
		for _, f := range fs {
			out = append(out, f.Summary)
		}
		return out
	}

	t.Run("splits the refuted findings out of the ones still eligible to block", func(t *testing.T) {
		checked := CheckFindings(findings(), []string{"src/a.ts"})
		if got := summaries(checked.Discarded); !reflect.DeepEqual(got, []string{"invented"}) {
			t.Errorf("discarded = %v", got)
		}
		if got := summaries(checked.Standing); !reflect.DeepEqual(got, []string{"real", "behavioural"}) {
			t.Errorf("standing = %v", got)
		}
	})
	t.Run("keeps every finding, verdict attached, so nothing vanishes from the record", func(t *testing.T) {
		checked := CheckFindings(findings(), []string{"src/a.ts"})
		if len(checked.All) != 3 {
			t.Fatalf("all has %d findings", len(checked.All))
		}
		var statuses []string
		for _, f := range checked.All {
			if f.Check == nil {
				t.Fatalf("finding %q has no check", f.Summary)
			}
			statuses = append(statuses, f.Check.Status)
		}
		if !reflect.DeepEqual(statuses, []string{"unsupported", "supported", "unverifiable"}) {
			t.Errorf("statuses = %v", statuses)
		}
	})
	t.Run("does not mutate the findings it was given", func(t *testing.T) {
		given := findings()
		CheckFindings(given, []string{"src/a.ts"})
		for i, f := range given {
			if f.Check != nil {
				t.Errorf("findings[%d].Check = %+v, want nil", i, f.Check)
			}
		}
	})
	// Not a TypeScript case: empty lists marshal as [], as the TypeScript's do.
	t.Run("go: empty input gives empty, non-nil lists", func(t *testing.T) {
		checked := CheckFindings(nil, nil)
		if checked.All == nil || checked.Discarded == nil || checked.Standing == nil {
			t.Errorf("got %+v", checked)
		}
	})
}

// formatDiscarded has no TypeScript test; these pin what node prints.
func TestFormatDiscarded(t *testing.T) {
	t.Run("go: collapses javascript whitespace and keeps an empty reason", func(t *testing.T) {
		got := FormatDiscarded([]types.ReviewFinding{{
			Severity: "minor",
			Summary:  "a\u00a0\u2028 b\t\nc",
			Check:    &types.ClaimCheck{Status: "unsupported", Reason: sp("")},
		}})
		if !reflect.DeepEqual(got, []string{"[minor] a b c — "}) {
			t.Errorf("got %q", got)
		}
	})
	t.Run("go: falls back to a default reason", func(t *testing.T) {
		got := FormatDiscarded([]types.ReviewFinding{{Severity: "major", Summary: "x"}})
		if !reflect.DeepEqual(got, []string{"[major] x — unsupported by the diff"}) {
			t.Errorf("got %q", got)
		}
	})
	// ADR 0184: node prints 89 a's, U+FFFD for the cut surrogate, then "…".
	t.Run("go: cuts at 90 utf-16 units and splits a surrogate pair as node does", func(t *testing.T) {
		got := FormatDiscarded([]types.ReviewFinding{{Severity: "major", Summary: strings.Repeat("a", 89) + "\U0001F600tail"}})
		want := "[major] " + strings.Repeat("a", 89) + "\ufffd… — unsupported by the diff"
		if len(got) != 1 || got[0] != want {
			t.Errorf("got %q", got)
		}
		exact := strings.Repeat("b", 90)
		if got := FormatDiscarded([]types.ReviewFinding{{Severity: "minor", Summary: exact}}); got[0] != "[minor] "+exact+" — unsupported by the diff" {
			t.Errorf("90 units should not be cut: %q", got[0])
		}
	})
}
