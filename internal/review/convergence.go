package review

import (
	"regexp"
	"strings"

	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/types"
)

// NonConvergence describes a review loop that cannot converge: every attempt
// reached review, every review blocked, and no blocking finding repeated an
// earlier attempt's.
type NonConvergence struct {
	// How many attempts were reviewed and blocked.
	Attempts int `json:"attempts"`
	// Blocking findings per attempt, in order.
	BlockingPerAttempt []int `json:"blockingPerAttempt"`
}

const minWord = 3

// wordSplit is /[^\p{L}\p{N}_]+/u.
var wordSplit = regexp.MustCompile(`[^\pL\pN_]+`)

func words(text string) map[string]struct{} {
	set := map[string]struct{}{}
	for _, w := range wordSplit.Split(strings.ToLower(text), -1) {
		// w.length counts UTF-16 units.
		if jsstr.Len(w) >= minWord {
			set[w] = struct{}{}
		}
	}
	return set
}

var leadingDotSlash = regexp.MustCompile(`^\./`)

// attemptOutput is the attempt in the path of a gate's output. Each attempt
// has its own copy of what is the same screenshot.
var attemptOutput = regexp.MustCompile(`(/artifacts/[^/]+)/[0-9]+(/gates/)`)

// normFile returns the normalised file and whether it is truthy in
// JavaScript: an absent file and one that normalises to "" are both falsy.
func normFile(file *string) (string, bool) {
	if file == nil {
		return "", false
	}
	n := strings.ToLower(leadingDotSlash.ReplaceAllLiteralString(strings.ReplaceAll(*file, `\`, "/"), ""))
	n = attemptOutput.ReplaceAllString(n, "$1$2")
	return n, n != ""
}

// SameFinding reports whether two findings are the same complaint:
// the same file (or no file on either side) and half the summary's words in
// common.
func SameFinding(a, b types.ReviewFinding) bool {
	fa, oka := normFile(a.File)
	fb, okb := normFile(b.File)
	if oka && okb && fa != fb {
		return false
	}
	wa := words(a.Summary)
	wb := words(b.Summary)
	if len(wa) == 0 || len(wb) == 0 {
		return strings.ToLower(jsstr.Trim(a.Summary)) == strings.ToLower(jsstr.Trim(b.Summary))
	}
	shared := 0
	for w := range wa {
		if _, ok := wb[w]; ok {
			shared++
		}
	}
	return float64(shared)/float64(min(len(wa), len(wb))) >= 0.5
}

// DetectNonConvergence takes the blocking findings of each attempt that
// reached review, in order, and returns nil unless every round blocked on
// something new. The caller passes these only when every attempt of the task
// reached review and blocked there.
func DetectNonConvergence(rounds [][]types.ReviewFinding) *NonConvergence {
	if len(rounds) < 2 {
		return nil
	}
	for _, r := range rounds {
		if len(r) == 0 {
			return nil
		}
	}
	for i := 1; i < len(rounds); i++ {
		var earlier []types.ReviewFinding
		for _, r := range rounds[:i] {
			earlier = append(earlier, r...)
		}
		for _, f := range rounds[i] {
			for _, e := range earlier {
				if SameFinding(f, e) {
					return nil
				}
			}
		}
	}
	per := make([]int, len(rounds))
	for i, r := range rounds {
		per[i] = len(r)
	}
	return &NonConvergence{Attempts: len(rounds), BlockingPerAttempt: per}
}
