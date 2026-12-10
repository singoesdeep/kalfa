package review

import (
	"reflect"
	"testing"

	"github.com/singoesdeep/kalfa/internal/types"
)

// f is the tests' f() helper: a major finding, with a file when one is given.
func f(summary string, file ...string) types.ReviewFinding {
	finding := types.ReviewFinding{Severity: "major", Summary: summary}
	if len(file) > 0 && file[0] != "" {
		finding.File = sp(file[0])
	}
	return finding
}

func TestSameFinding(t *testing.T) {
	t.Run("matches a rephrased complaint about the same file", func(t *testing.T) {
		if !SameFinding(
			f("parser drops the last hunk when the diff is truncated", "src/diff.ts"),
			f("Truncated diff: the last hunk is dropped by the parser", "./src/diff.ts"),
		) {
			t.Error("want true")
		}
	})
	t.Run("does not match different complaints", func(t *testing.T) {
		if SameFinding(f("quoted paths with tabs are not unescaped"), f("binary file headers lose the rename")) {
			t.Error("want false")
		}
	})
	t.Run("does not match the same words about different files", func(t *testing.T) {
		if SameFinding(f("missing null check", "a.ts"), f("missing null check", "b.ts")) {
			t.Error("want false")
		}
	})
	// Not TypeScript cases: the fallbacks the parity golden also covers.
	t.Run("go: summaries with no long words compare trimmed and lower-cased", func(t *testing.T) {
		if !SameFinding(f(" Ok \u00a0"), f("ok")) {
			t.Error("want true")
		}
		if SameFinding(f("ok"), f("no")) {
			t.Error("want false")
		}
	})
	t.Run("go: a file that normalises to nothing counts as no file", func(t *testing.T) {
		if !SameFinding(f("missing null check", "./"), f("missing null check", "b.ts")) {
			t.Error("want true")
		}
	})
	t.Run("go: word length counts utf-16 units", func(t *testing.T) {
		// "a" + U+1D400 (a letter) is three UTF-16 units, so it is a word.
		if !SameFinding(f("a\U0001D400"), f("a\U0001D400 zzz")) {
			t.Error("want true")
		}
	})
}

func TestDetectNonConvergence(t *testing.T) {
	t.Run("reports every round blocked on something new", func(t *testing.T) {
		nc := DetectNonConvergence([][]types.ReviewFinding{
			{f("quoted paths with tabs are not unescaped")},
			{f("binary file headers lose the rename"), f("CRLF in hunk headers miscounts lines")},
			{f("mode-only changes are reported as edits")},
		})
		want := &NonConvergence{Attempts: 3, BlockingPerAttempt: []int{1, 2, 1}}
		if !reflect.DeepEqual(nc, want) {
			t.Errorf("got %+v", nc)
		}
	})
	t.Run("is an ordinary failure when a finding comes back", func(t *testing.T) {
		if nc := DetectNonConvergence([][]types.ReviewFinding{
			{f("quoted paths with tabs are not unescaped")},
			{f("binary file headers lose the rename")},
			{f("quoted paths containing tabs still are not unescaped")},
		}); nc != nil {
			t.Errorf("got %+v", nc)
		}
	})
	t.Run("needs at least two rounds", func(t *testing.T) {
		if nc := DetectNonConvergence([][]types.ReviewFinding{{f("anything")}}); nc != nil {
			t.Errorf("got %+v", nc)
		}
	})
	t.Run("go: a round with no blocking findings is not non-convergence", func(t *testing.T) {
		if nc := DetectNonConvergence([][]types.ReviewFinding{{f("anything")}, {}}); nc != nil {
			t.Errorf("got %+v", nc)
		}
	})
}
