package review

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/singoesdeep/kalfa/internal/types"
)

var reviewParityDir = filepath.Join("..", "..", "testdata", "parity", "review")

// reviewCases is testdata/parity/review/cases.json.
type reviewCases struct {
	ParseReviewPayload []struct {
		Name string `json:"name"`
		Text string `json:"text"`
	} `json:"parseReviewPayload"`
	FormatFindings []struct {
		Name     string                `json:"name"`
		Findings []types.ReviewFinding `json:"findings"`
	} `json:"formatFindings"`
	BlockingFindings []struct {
		Name     string                `json:"name"`
		Findings []types.ReviewFinding `json:"findings"`
	} `json:"blockingFindings"`
	NormalizeClaimPath []string `json:"normalizeClaimPath"`
	CheckFindings      []struct {
		Name         string                `json:"name"`
		Findings     []types.ReviewFinding `json:"findings"`
		ChangedFiles []string              `json:"changedFiles"`
	} `json:"checkFindings"`
	SameFinding []struct {
		Name string              `json:"name"`
		A    types.ReviewFinding `json:"a"`
		B    types.ReviewFinding `json:"b"`
	} `json:"sameFinding"`
	DetectNonConvergence []struct {
		Name   string                  `json:"name"`
		Rounds [][]types.ReviewFinding `json:"rounds"`
	} `json:"detectNonConvergence"`
}

// normalized round-trips v through json.Marshal so it compares with a decoded
// golden value.
func normalized(t *testing.T, v any) any {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestReviewParity(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(reviewParityDir, "cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases reviewCases
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	raw, err = os.ReadFile(filepath.Join(reviewParityDir, "expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}

	got := map[string]any{}

	var parsed []any
	for _, c := range cases.ParseReviewPayload {
		var findings any
		if fs, ok := ParseReviewPayload(c.Text); ok {
			findings = fs
		}
		parsed = append(parsed, map[string]any{"name": c.Name, "findings": findings})
	}
	got["parseReviewPayload"] = parsed

	var formatted []any
	for _, c := range cases.FormatFindings {
		formatted = append(formatted, map[string]any{"name": c.Name, "text": FormatFindings(c.Findings)})
	}
	got["formatFindings"] = formatted

	var blocking []any
	for _, c := range cases.BlockingFindings {
		blocking = append(blocking, map[string]any{
			"name":    c.Name,
			"minor":   BlockingFindings(c.Findings, "minor"),
			"major":   BlockingFindings(c.Findings, "major"),
			"blocker": BlockingFindings(c.Findings, "blocker"),
		})
	}
	got["blockingFindings"] = blocking

	var paths []any
	for _, in := range cases.NormalizeClaimPath {
		paths = append(paths, map[string]any{"input": in, "output": NormalizeClaimPath(in)})
	}
	got["normalizeClaimPath"] = paths

	var checked []any
	for _, c := range cases.CheckFindings {
		result := CheckFindings(c.Findings, c.ChangedFiles)
		checked = append(checked, map[string]any{
			"name":           c.Name,
			"checked":        result,
			"discardedLines": FormatDiscarded(result.Discarded),
		})
	}
	got["checkFindings"] = checked

	var same []any
	for _, c := range cases.SameFinding {
		same = append(same, map[string]any{"name": c.Name, "same": SameFinding(c.A, c.B)})
	}
	got["sameFinding"] = same

	var converge []any
	for _, c := range cases.DetectNonConvergence {
		var result any
		if nc := DetectNonConvergence(c.Rounds); nc != nil {
			result = nc
		}
		converge = append(converge, map[string]any{"name": c.Name, "result": result})
	}
	got["detectNonConvergence"] = converge

	if len(want) != len(got) {
		t.Fatalf("golden has sections %v, Go produced %d", reflect.ValueOf(want).MapKeys(), len(got))
	}
	for section, w := range want {
		g := normalized(t, got[section])
		wl, _ := w.([]any)
		gl, _ := g.([]any)
		if len(wl) != len(gl) {
			t.Errorf("%s: %d entries, golden has %d", section, len(gl), len(wl))
			continue
		}
		for i := range wl {
			if !reflect.DeepEqual(gl[i], wl[i]) {
				gj, _ := json.Marshal(gl[i])
				wj, _ := json.Marshal(wl[i])
				t.Errorf("%s[%d]:\n got: %s\nwant: %s", section, i, gj, wj)
			}
		}
	}
}
