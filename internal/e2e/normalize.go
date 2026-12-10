// Package e2e is the end-to-end parity suite of the Go port: the scenarios
// under testdata/parity/e2e run through the Go binary and are compared with
// what the TypeScript CLI did for them (scripts/e2e-parity.mjs, ADR 0283).
//
// The normaliser here is the Go twin of `normalize` in scripts/e2e-parity.mjs:
// the same rules, applied in the same order. normalize-cases.json and
// normalize-expected.json hold the vectors both are checked against.
package e2e

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"

	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// Paths lists every known spelling of the scenario repository and of the other
// temp directories a scenario uses.
type Paths struct {
	Repo []string `json:"repo"`
	Tmp  []string `json:"tmp"`
}

var (
	pathTailRE     = regexp.MustCompile(`(<REPO>|<TMP>)((?:(?:\\\\|\\|/)[\w.\-~@+]+)+)`)
	timeRE         = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})?`)
	runIDRE        = regexp.MustCompile(`\b\d{8}-\d{6}\b`)
	durationRE     = regexp.MustCompile(`\b\d+\.\ds\b`)
	durationJSONRE = regexp.MustCompile(`("durationMs":\s*)\d+`)
	pidJSONRE      = regexp.MustCompile(`("pid":\s*)\d+`)
	shaRE          = regexp.MustCompile(`\b(?:[0-9a-f]{40}|[0-9a-f]{7,12})\b`)
)

// pathForms is every spelling of path a program may print: as given, with
// either separator, JSON-escaped, and each of those lower-cased (kalfa gc
// prints its roots lower-cased on Windows, where it compares paths that way).
func pathForms(path string) []string {
	var forms []string
	seen := map[string]bool{}
	add := func(s string) {
		if !seen[s] {
			seen[s] = true
			forms = append(forms, s)
		}
	}
	add(path)
	add(strings.ReplaceAll(path, `\`, "/"))
	add(strings.ReplaceAll(path, "/", `\`))
	for _, form := range append([]string(nil), forms...) {
		if strings.Contains(form, `\`) {
			add(strings.ReplaceAll(form, `\`, `\\`))
		}
	}
	for _, form := range append([]string(nil), forms...) {
		add(strings.ToLower(form))
	}
	return forms
}

// Normalize rewrites text for comparison:
//
//   - CRLF becomes LF;
//   - every spelling of the repository becomes <REPO> and of the other temp
//     directories <TMP>, the longest spelling first, and the separators of a
//     path directly below either placeholder become `/`;
//   - ISO-8601 timestamps become <TIME>;
//   - run ids (\d{8}-\d{6}) become <RUN_ID>;
//   - durations as Kalfa prints them (12.3s, and "durationMs": n) become
//     <DURATION>;
//   - "pid": n becomes "pid": <PID>;
//   - full and abbreviated (7-12) lower-case hex shas become <SHA>.
//
// Nothing else changes.
func Normalize(text string, paths Paths) string {
	out := strings.ReplaceAll(text, "\r\n", "\n")
	type pair struct{ from, to string }
	var pairs []pair
	for _, p := range paths.Repo {
		for _, form := range pathForms(p) {
			pairs = append(pairs, pair{form, "<REPO>"})
		}
	}
	for _, p := range paths.Tmp {
		for _, form := range pathForms(p) {
			pairs = append(pairs, pair{form, "<TMP>"})
		}
	}
	sort.SliceStable(pairs, func(i, j int) bool {
		a, b := pairs[i].from, pairs[j].from
		if len(a) != len(b) {
			return len(a) > len(b)
		}
		return a < b
	})
	for _, p := range pairs {
		if p.from != "" {
			out = strings.ReplaceAll(out, p.from, p.to)
		}
	}
	out = pathTailRE.ReplaceAllStringFunc(out, func(m string) string {
		sub := pathTailRE.FindStringSubmatch(m)
		tail := strings.ReplaceAll(sub[2], `\\`, "/")
		return sub[1] + strings.ReplaceAll(tail, `\`, "/")
	})
	out = timeRE.ReplaceAllString(out, "<TIME>")
	out = runIDRE.ReplaceAllString(out, "<RUN_ID>")
	out = durationRE.ReplaceAllString(out, "<DURATION>")
	out = durationJSONRE.ReplaceAllString(out, "${1}<DURATION>")
	out = pidJSONRE.ReplaceAllString(out, "${1}<PID>")
	out = shaRE.ReplaceAllString(out, "<SHA>")
	return out
}

// ComparedAsJSONValue reports whether a collected file is compared as a JSON
// value rather than as text: run state under .kalfa/. A record the Go port
// creates is written in schema key order, the TypeScript's in insertion order
// (ADR 0188), so these files are compared with their keys sorted.
func ComparedAsJSONValue(rel string) bool {
	return strings.HasPrefix(rel, ".kalfa/") && strings.HasSuffix(rel, ".json")
}

// CanonicalJSON is text parsed and written again with every object's keys
// sorted, indented by two spaces: canonicalJson in scripts/e2e-parity.mjs.
func CanonicalJSON(text string) (string, error) {
	value, err := jsstr.Parse([]byte(text))
	if err != nil {
		return "", err
	}
	return jsstr.StringifyIndent(json.RawMessage(jsstr.Encode(sortKeys(value))), "  ")
}

func sortKeys(value any) any {
	switch v := value.(type) {
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = sortKeys(item)
		}
		return out
	case *jsstr.Object:
		keys := append([]string(nil), v.Keys()...)
		sort.Strings(keys)
		out := jsstr.NewObject()
		for _, k := range keys {
			item, _ := v.Get(k)
			out.Set(k, sortKeys(item))
		}
		return out
	default:
		return value
	}
}
