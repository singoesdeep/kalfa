package review

import (
	"encoding/json"
	"io"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/types"
)

// fencedBlock is /```(?:json)?\s*([\s\S]*?)```/ with JavaScript's \s.
var fencedBlock = regexp.MustCompile("```(?:json)?[" + jsSpaceClass + "]*((?s:.)*?)```")

// maxExactLine is 2^53: past it a JavaScript number no longer prints as the
// integer Go holds (ADR 0183).
const maxExactLine = 1 << 53

// ParseReviewPayload reads a reviewer's findings. Models wrap JSON in prose
// or fences even when handed a schema, so it tries the trimmed text, then the
// first fenced block, then the outermost brace pair. It returns false when no
// candidate is a valid payload, never an empty list.
func ParseReviewPayload(text string) ([]types.ReviewFinding, bool) {
	for _, candidate := range payloadCandidates(text) {
		if findings, ok := parseCandidate(candidate); ok {
			return findings, true
		}
	}
	return nil, false
}

// payloadCandidates are the parts of a reviewer's text that may be its JSON,
// in the order they are tried.
func payloadCandidates(text string) []string {
	candidates := []string{jsstr.Trim(text)}

	if m := fencedBlock.FindStringSubmatch(text); m != nil && m[1] != "" {
		candidates = append(candidates, jsstr.Trim(m[1]))
	}

	first := strings.Index(text, "{")
	last := strings.LastIndex(text, "}")
	if first != -1 && last > first {
		candidates = append(candidates, text[first:last+1])
	}
	return candidates
}

// parseCandidate is JSON.parse followed by ReviewPayloadSchema.safeParse.
func parseCandidate(candidate string) ([]types.ReviewFinding, bool) {
	obj, ok := decodeObject(candidate)
	if !ok {
		return nil, false
	}
	return parseFindings(obj)
}

// decodeObject is JSON.parse of a text that must be one object. Numbers decode
// as json.Number, so an out-of-range number in a key the schema strips does
// not fail the parse, as JSON.parse reads it as Infinity.
func decodeObject(candidate string) (map[string]any, bool) {
	dec := json.NewDecoder(strings.NewReader(candidate))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return nil, false
	}
	// JSON.parse rejects anything after the value.
	if _, err := dec.Token(); err != io.EOF {
		return nil, false
	}
	obj, ok := root.(map[string]any)
	return obj, ok
}

// parseFindings reads the `findings` of a payload. It returns false when they
// are missing or one of them is malformed.
func parseFindings(obj map[string]any) ([]types.ReviewFinding, bool) {
	items, ok := obj["findings"].([]any)
	if !ok {
		return nil, false
	}
	findings := make([]types.ReviewFinding, 0, len(items))
	for _, item := range items {
		f, ok := parseFinding(item)
		if !ok {
			return nil, false
		}
		findings = append(findings, f)
	}
	return findings, true
}

// parseFinding is FindingSchema: unknown keys are stripped, and a null
// optional field becomes absent.
func parseFinding(item any) (types.ReviewFinding, bool) {
	obj, ok := item.(map[string]any)
	if !ok {
		return types.ReviewFinding{}, false
	}
	var f types.ReviewFinding

	severity, ok := obj["severity"].(string)
	if !ok || (severity != "blocker" && severity != "major" && severity != "minor") {
		return f, false
	}
	f.Severity = severity
	if f.Summary, ok = obj["summary"].(string); !ok {
		return f, false
	}
	if f.File, ok = nullableString(obj, "file"); !ok {
		return f, false
	}
	if f.Suggestion, ok = nullableString(obj, "suggestion"); !ok {
		return f, false
	}

	switch v := obj["line"].(type) {
	case nil:
	case json.Number:
		// Like JSON.parse: overflow is Infinity, underflow is 0.
		n, _ := strconv.ParseFloat(string(v), 64)
		if math.IsInf(n, 0) || n != math.Trunc(n) {
			return f, false
		}
		// TODO(port): ADR 0183. The TypeScript keeps any integer; a line past
		// 2^53 in magnitude is dropped here instead of printed differently.
		if math.Abs(n) <= maxExactLine {
			line := int(n)
			f.Line = &line
		}
	default:
		return f, false
	}

	claim, ok := nullableString(obj, "claim")
	if !ok {
		return f, false
	}
	if claim != nil {
		c := types.ClaimOther
		if *claim == string(types.ClaimFileChanged) {
			c = types.ClaimFileChanged
		}
		f.Claim = &c
	}
	return f, true
}

// nullableString reads a string, null or absent key; null and absent are nil.
func nullableString(obj map[string]any, key string) (*string, bool) {
	switch v := obj[key].(type) {
	case nil:
		return nil, true
	case string:
		return &v, true
	default:
		return nil, false
	}
}

// BlockingFindings keeps the findings at or above threshold, in order.
func BlockingFindings(findings []types.ReviewFinding, threshold string) []types.ReviewFinding {
	least := config.SeverityRank[threshold]
	out := []types.ReviewFinding{}
	for _, f := range findings {
		if config.SeverityRank[f.Severity] >= least {
			out = append(out, f)
		}
	}
	return out
}

// FormatFindings renders findings for the retry prompt, worst first.
func FormatFindings(findings []types.ReviewFinding) string {
	order := append([]types.ReviewFinding(nil), findings...)
	sort.SliceStable(order, func(i, j int) bool {
		return config.SeverityRank[order[i].Severity] > config.SeverityRank[order[j].Severity]
	})
	parts := make([]string, len(order))
	for i, f := range order {
		where := ""
		if f.File != nil && *f.File != "" {
			loc := ""
			if f.Line != nil && *f.Line != 0 {
				loc = ":" + strconv.Itoa(*f.Line)
			}
			where = " (" + *f.File + loc + ")"
		}
		fix := ""
		if f.Suggestion != nil && *f.Suggestion != "" {
			fix = "\n  suggested fix: " + *f.Suggestion
		}
		parts[i] = "[" + f.Severity + "]" + where + " " + f.Summary + fix
	}
	return strings.Join(parts, "\n\n")
}
