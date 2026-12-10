package review

import (
	"reflect"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/types"
)

func mustParse(t *testing.T, text string) []types.ReviewFinding {
	t.Helper()
	findings, ok := ParseReviewPayload(text)
	if !ok {
		t.Fatalf("ParseReviewPayload(%q) failed", text)
	}
	return findings
}

func TestParseReviewPayload(t *testing.T) {
	t.Run("parses clean JSON", func(t *testing.T) {
		findings := mustParse(t, `{"findings":[{"severity":"major","summary":"off by one"}]}`)
		if len(findings) != 1 || findings[0].Severity != "major" {
			t.Errorf("got %+v", findings)
		}
	})
	t.Run("parses JSON wrapped in a fenced code block", func(t *testing.T) {
		text := "Here is my review:\n```json\n{\"findings\":[]}\n```\nHope that helps."
		findings := mustParse(t, text)
		if findings == nil || len(findings) != 0 {
			t.Errorf("got %#v, want []", findings)
		}
	})
	t.Run("parses JSON surrounded by prose without fences", func(t *testing.T) {
		text := `I reviewed it. {"findings":[{"severity":"blocker","summary":"deleted a test"}]} Done.`
		if findings := mustParse(t, text); findings[0].Severity != "blocker" {
			t.Errorf("got %+v", findings)
		}
	})
	t.Run("returns undefined for unparseable output rather than an empty pass", func(t *testing.T) {
		findings, ok := ParseReviewPayload("Looks good to me!")
		if ok || findings != nil {
			t.Errorf("got %#v, %v", findings, ok)
		}
	})
	t.Run("rejects a payload with an invalid severity", func(t *testing.T) {
		findings, ok := ParseReviewPayload(`{"findings":[{"severity":"critical","summary":"x"}]}`)
		if ok || findings != nil {
			t.Errorf("got %#v, %v", findings, ok)
		}
	})
	t.Run("normalizes the explicit nulls the output schema forces", func(t *testing.T) {
		findings := mustParse(t, `{"findings":[{"severity":"major","summary":"boom","file":null,"line":null,"suggestion":null}]}`)
		if len(findings) != 1 {
			t.Fatalf("got %+v", findings)
		}
		if findings[0].File != nil || findings[0].Line != nil || findings[0].Suggestion != nil {
			t.Errorf("got %+v", findings[0])
		}
	})
	t.Run("reads the claim label the mechanical check runs off", func(t *testing.T) {
		findings := mustParse(t, `{"findings":[{"severity":"blocker","summary":"x","claim":"file_changed"}]}`)
		if findings[0].Claim == nil || *findings[0].Claim != types.ClaimFileChanged {
			t.Errorf("claim = %v", findings[0].Claim)
		}
	})
	t.Run(`degrades an unrecognised claim label to "other" rather than failing the payload`, func(t *testing.T) {
		findings := mustParse(t, `{"findings":[{"severity":"blocker","summary":"x","claim":"file-changed"}]}`)
		if findings[0].Claim == nil || *findings[0].Claim != types.ClaimOther {
			t.Errorf("claim = %v", findings[0].Claim)
		}
	})
	t.Run("leaves the claim absent when the reviewer omitted it", func(t *testing.T) {
		findings := mustParse(t, `{"findings":[{"severity":"major","summary":"x","claim":null}]}`)
		if findings[0].Claim != nil {
			t.Errorf("claim = %v", *findings[0].Claim)
		}
	})
	t.Run("still accepts fields that are genuinely present", func(t *testing.T) {
		findings := mustParse(t, `{"findings":[{"severity":"blocker","summary":"x","file":"a.ts","line":4,"suggestion":"fix"}]}`)
		if findings[0].File == nil || *findings[0].File != "a.ts" {
			t.Errorf("file = %v", findings[0].File)
		}
		if findings[0].Line == nil || *findings[0].Line != 4 {
			t.Errorf("line = %v", findings[0].Line)
		}
	})

	// Not TypeScript cases. Each follows JSON.parse and zod; the parity
	// golden pins the same shapes against node.
	fails := func(t *testing.T, text string) {
		t.Helper()
		if findings, ok := ParseReviewPayload(text); ok {
			t.Errorf("ParseReviewPayload(%q) = %+v, want failure", text, findings)
		}
	}
	lineOf := func(t *testing.T, text string) *int {
		t.Helper()
		return mustParse(t, text)[0].Line
	}
	t.Run("go: a line must be an integer-valued number", func(t *testing.T) {
		for _, l := range []string{"3.0", "3e0", "-0", "1e-400"} {
			got := lineOf(t, `{"findings":[{"severity":"major","summary":"x","line":`+l+`}]}`)
			want := 3
			if l == "-0" || l == "1e-400" {
				want = 0
			}
			if got == nil || *got != want {
				t.Errorf("line %s = %v, want %d", l, got, want)
			}
		}
		for _, l := range []string{"2.5", "1e400", `"4"`, "true", "[]"} {
			fails(t, `{"findings":[{"severity":"major","summary":"x","line":`+l+`}]}`)
		}
	})
	t.Run("go: a line past 2^53 is dropped rather than misprinted", func(t *testing.T) {
		if got := lineOf(t, `{"findings":[{"severity":"major","summary":"x","line":9007199254740992}]}`); got == nil || *got != 9007199254740992 {
			t.Errorf("2^53: got %v", got)
		}
		if got := lineOf(t, `{"findings":[{"severity":"major","summary":"x","line":1e20}]}`); got != nil {
			t.Errorf("1e20: got %v, want absent (ADR 0183)", *got)
		}
	})
	t.Run("go: an out-of-range number in a stripped key does not fail the payload", func(t *testing.T) {
		if findings := mustParse(t, `{"findings":[],"x":1e400}`); len(findings) != 0 {
			t.Errorf("got %+v", findings)
		}
	})
	t.Run("go: trailing data after the value fails the candidate", func(t *testing.T) {
		fails(t, `{"findings":[]} {"findings":[1]}`)
	})
	t.Run("go: keys are case-sensitive and unknown ones are stripped", func(t *testing.T) {
		got := mustParse(t, `{"findings":[{"severity":"major","summary":"x","Severity":"y","extra":{"a":1}}]}`)
		if !reflect.DeepEqual(got, []types.ReviewFinding{{Severity: "major", Summary: "x"}}) {
			t.Errorf("got %+v", got)
		}
		fails(t, `{"Findings":[]}`)
	})
	t.Run("go: the fence takes javascript whitespace before the body", func(t *testing.T) {
		if findings := mustParse(t, "```json\u000b\u00a0{\"findings\":[]}```"); len(findings) != 0 {
			t.Errorf("got %+v", findings)
		}
	})
	t.Run("go: wrong shapes fail", func(t *testing.T) {
		for _, text := range []string{"[]", "null", `{"findings":{}}`, `{"findings":[1]}`, `{"findings":[{"severity":"major"}]}`,
			`{"findings":[{"severity":"major","summary":"x","file":3}]}`, `{"findings":[{"severity":"major","summary":"x","claim":false}]}`, "```\n```"} {
			fails(t, text)
		}
	})
}

func TestBlockingFindings(t *testing.T) {
	findings := []types.ReviewFinding{
		{Severity: "minor", Summary: "naming"},
		{Severity: "major", Summary: "race condition"},
		{Severity: "blocker", Summary: "test deleted"},
	}
	severities := func(fs []types.ReviewFinding) []string {
		out := []string{}
		for _, f := range fs {
			out = append(out, f.Severity)
		}
		return out
	}
	t.Run("blocks at or above the threshold", func(t *testing.T) {
		if got := severities(BlockingFindings(findings, "major")); !reflect.DeepEqual(got, []string{"major", "blocker"}) {
			t.Errorf("got %v", got)
		}
	})
	t.Run("blocks only blockers at the loosest threshold", func(t *testing.T) {
		if got := severities(BlockingFindings(findings, "blocker")); !reflect.DeepEqual(got, []string{"blocker"}) {
			t.Errorf("got %v", got)
		}
	})
	t.Run("blocks everything at the strictest threshold", func(t *testing.T) {
		if got := BlockingFindings(findings, "minor"); len(got) != 3 {
			t.Errorf("got %d", len(got))
		}
	})
}

func TestFormatFindings(t *testing.T) {
	t.Run("puts the worst finding first, since retries may not address them all", func(t *testing.T) {
		text := FormatFindings([]types.ReviewFinding{
			{Severity: "minor", Summary: "naming"},
			{Severity: "blocker", Summary: "test deleted"},
		})
		if b, m := strings.Index(text, "[blocker]"), strings.Index(text, "[minor]"); b < 0 || b >= m {
			t.Errorf("got %q", text)
		}
	})
	t.Run("includes file and line when the reviewer gave them", func(t *testing.T) {
		line := 42
		text := FormatFindings([]types.ReviewFinding{{Severity: "major", Summary: "boom", File: sp("src/a.ts"), Line: &line}})
		if !strings.Contains(text, "(src/a.ts:42)") {
			t.Errorf("got %q", text)
		}
	})
	t.Run("go: exact layout, stable order and javascript truthiness", func(t *testing.T) {
		zero := 0
		text := FormatFindings([]types.ReviewFinding{
			{Severity: "minor", Summary: "m1", File: sp(""), Suggestion: sp("")},
			{Severity: "major", Summary: "j1", File: sp("a.ts"), Line: &zero, Suggestion: sp("do it")},
			{Severity: "minor", Summary: "m2"},
			{Severity: "major", Summary: "j2"},
		})
		want := "[major] (a.ts) j1\n  suggested fix: do it\n\n[major] j2\n\n[minor] m1\n\n[minor] m2"
		if text != want {
			t.Errorf("got %q\nwant %q", text, want)
		}
		if FormatFindings(nil) != "" {
			t.Error("no findings should format as empty")
		}
	})
}

// The REVIEW_OUTPUT_SCHEMA describe of tests/review.test.ts is ported with
// the schema itself, in internal/prompts.
