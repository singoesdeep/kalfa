// Package review ports src/review: parsing a reviewer's payload, deciding
// which findings block, checking a finding's claim against the files the diff
// changed, and spotting a review loop that cannot converge.
//
// Only the single review call lives here. Asking a second reviewer for an
// opinion is orchestrated by the runner (ADR 0182).
package review

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/types"
)

// jsSpaceClass is the body of JavaScript's \s class: WhiteSpace and
// LineTerminator. RE2's \s is ASCII only and leaves out \v.
const jsSpaceClass = `\t\n\v\f\r \x{00A0}\x{1680}\x{2000}-\x{200A}\x{2028}\x{2029}\x{202F}\x{205F}\x{3000}\x{FEFF}`

var (
	claimQuotes      = regexp.MustCompile("^[`'\"]+|[`'\"]+$")
	claimLocation    = regexp.MustCompile(`:[0-9]+(?::[0-9]+)?$`)
	claimDiffPrefix  = regexp.MustCompile(`^[ab]/`)
	claimDotPrefix   = regexp.MustCompile(`^\./`)
	claimLeadSlashes = regexp.MustCompile(`^/+`)
	jsSpaceRun       = regexp.MustCompile(`[` + jsSpaceClass + `]+`)
)

// NormalizeClaimPath strips a reviewer-written path down to something
// comparable with git's.
func NormalizeClaimPath(raw string) string {
	s := jsstr.Trim(raw)
	// Models quote paths in backticks as often as not.
	s = claimQuotes.ReplaceAllLiteralString(s, "")
	s = strings.ReplaceAll(s, `\`, "/")
	// `src/a.ts:42` and `src/a.ts:42:9` — the location, not the name.
	s = claimLocation.ReplaceAllLiteralString(s, "")
	// The a/ and b/ prefixes of the diff it was reading.
	s = claimDiffPrefix.ReplaceAllLiteralString(s, "")
	s = claimDotPrefix.ReplaceAllLiteralString(s, "")
	// An absolute path is left as a long suffix; the match below handles it.
	s = claimLeadSlashes.ReplaceAllLiteralString(s, "")
	return jsstr.Trim(s)
}

func basename(path string) string {
	return path[strings.LastIndex(path, "/")+1:]
}

// PathsMatch reports whether a reviewer-written path refers to this changed
// file. Lenient on purpose: only a name that matches nothing at all is
// evidence of anything.
func PathsMatch(claimPath, changedPath string) bool {
	claim := strings.ToLower(claimPath)
	changed := strings.ToLower(strings.ReplaceAll(changedPath, `\`, "/"))
	if claim == "" {
		return false
	}

	// A directory, e.g. "tests/": anything under it counts.
	if strings.HasSuffix(claim, "/") {
		return strings.HasPrefix(changed, claim) || strings.Contains(changed, "/"+claim)
	}

	if claim == changed {
		return true
	}
	if strings.HasSuffix(claim, "/"+changed) || strings.HasSuffix(changed, "/"+claim) {
		return true
	}
	return basename(claim) == basename(changed)
}

func strPtr(s string) *string { return &s }

// CheckClaim judges one finding against the files this diff actually
// touches. "unverifiable" is the normal answer and not a criticism.
func CheckClaim(finding types.ReviewFinding, changedFiles []string) types.ClaimCheck {
	if finding.Claim == nil || *finding.Claim != types.ClaimFileChanged {
		return types.ClaimCheck{Status: "unverifiable"}
	}
	if finding.File == nil || jsstr.Trim(*finding.File) == "" {
		// It says the diff changed something and does not say what.
		return types.ClaimCheck{Status: "unverifiable", Reason: strPtr("claims a change but names no file")}
	}

	claimPath := NormalizeClaimPath(*finding.File)
	if claimPath == "" {
		return types.ClaimCheck{Status: "unverifiable"}
	}

	for _, changed := range changedFiles {
		if PathsMatch(claimPath, changed) {
			return types.ClaimCheck{Status: "supported", Reason: strPtr(changed + " is in the diff")}
		}
	}

	return types.ClaimCheck{
		Status: "unsupported",
		Reason: strPtr("claims this diff changed `" + *finding.File + "`, but git shows it untouched " +
			"(" + strconv.Itoa(len(changedFiles)) + " file(s) changed)"),
	}
}

// CheckedFindings is the outcome of CheckFindings.
type CheckedFindings struct {
	// Every finding, each carrying its verdict.
	All []types.ReviewFinding `json:"all"`
	// The ones git refutes. Reported, never enforced.
	Discarded []types.ReviewFinding `json:"discarded"`
	// The ones still eligible to block.
	Standing []types.ReviewFinding `json:"standing"`
}

// CheckFindings attaches a verdict to a copy of every finding and splits the
// refuted ones out. The findings it is given are left unchanged.
func CheckFindings(findings []types.ReviewFinding, changedFiles []string) CheckedFindings {
	out := CheckedFindings{
		All:       make([]types.ReviewFinding, 0, len(findings)),
		Discarded: []types.ReviewFinding{},
		Standing:  []types.ReviewFinding{},
	}
	for _, finding := range findings {
		check := CheckClaim(finding, changedFiles)
		finding.Check = &check
		out.All = append(out.All, finding)
	}
	for _, f := range out.All {
		if f.Check != nil && f.Check.Status == "unsupported" {
			out.Discarded = append(out.Discarded, f)
		} else {
			out.Standing = append(out.Standing, f)
		}
	}
	return out
}

// FormatDiscarded renders one line per discarded finding, for the run log and
// the board.
func FormatDiscarded(findings []types.ReviewFinding) []string {
	lines := make([]string, 0, len(findings))
	for _, f := range findings {
		summary := jsSpaceRun.ReplaceAllLiteralString(f.Summary, " ")
		if jsstr.Len(summary) > 90 {
			// TODO(port): ADR 0184. slice(0, 90) counts UTF-16 units and can
			// split a surrogate pair; jsstr.Slice keeps that, as U+FFFD.
			summary = jsstr.Slice(summary, 0, 90) + "…"
		}
		reason := "unsupported by the diff"
		if f.Check != nil && f.Check.Reason != nil {
			reason = *f.Check.Reason
		}
		lines = append(lines, "["+f.Severity+"] "+summary+" — "+reason)
	}
	return lines
}
